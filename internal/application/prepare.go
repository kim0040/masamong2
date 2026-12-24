package application

import (
	"context"
	"strings"
	"sync"
	"time"

	"masamong/internal/action"
	"masamong/internal/memory/blocks"
	"masamong/internal/memory/store"
	"masamong/internal/observability"
	"masamong/internal/tools"
)

// Preparation is what is made ready for a turn while the connector still holds its messages, in case more of the
// request comes (Held): the turn's first model calls. The hold is a second and a half in which nothing happened. Nearly
// always no more comes, and the turn then finds those calls made, or on their way.
//
// Only calls are made. Nothing is looked up, sent, kept or counted against a limit on replies, and nothing is decided:
// the turn reads the conversation and checks everything for itself, and takes over the calls it would make in the same
// words (aheadCalls). When the request turns out longer, or something in the room changed, it asks as it always did.
type Preparation struct {
	turnID string // the turn's, so that the books have its calls together
	calls  aheadCalls

	mu     sync.Mutex
	at     time.Time          // when the last run began: the time in what it asked
	stop   context.CancelFunc // ends that run
	over   bool               // no run begins any more
	unused func()             // hears that calls were made and no turn came
	runs   int                // the runs that had a place
	places int                // the ones that have it now; together it is one (Service.preparing)
}

const (
	// preparedFor is how old the time in a turn's prompts may be: they give it to the second, for what is asked in days,
	// hours and minutes. A turn that waited longer for its place is asked anew.
	preparedFor = 10 * time.Second
	// preparedRuns is how many times one turn is made ready: again for each further message of a request, which loses
	// the calls made without it.
	preparedRuns = 3
	// unusedPerDay is how many preparations without a turn a person gets in a day. Those cost something and count against
	// no limit on replies, so somebody who takes back each call right after sending it could have calls made all day.
	unusedPerDay = 5
)

func NewPreparation() *Preparation { return &Preparation{turnID: newID("turn_")} }

// begin starts a run, which takes the place of the one before it. false when the turn has begun, or never will, and
// after preparedRuns. unused is called once if it all was for nothing.
func (p *Preparation) begin(ctx context.Context, unused func()) (context.Context, time.Time, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stop != nil {
		p.stop() // what it asks is no longer the whole request
	}
	if p.over || p.runs == preparedRuns {
		return nil, time.Time{}, false
	}
	p.unused = unused
	ctx, p.stop = context.WithCancel(ctx)
	p.at = time.Now()
	return ctx, p.at, true
}

// End is the end of the preparation: nothing more is asked for it. What is on its way ends by itself.
func (p *Preparation) End() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.over {
		return
	}
	p.endLocked()
	if p.unused != nil && p.calls.any() {
		p.unused()
	}
}

func (p *Preparation) endLocked() {
	if p.over = true; p.stop != nil {
		p.stop()
	}
}

// id is the turn's ID.
func (p *Preparation) id() string {
	if p == nil {
		return newID("turn_")
	}
	return p.turnID
}

// handOver ends the preparation for the turn that begins now, and gives it the calls and the time they were made with,
// when that is recent enough and still the same day in tz.
func (p *Preparation) handOver(now time.Time, tz *time.Location) (*aheadCalls, time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.endLocked()
	if !p.calls.any() || now.Sub(p.at) > preparedFor || p.at.In(tz).Day() != now.In(tz).Day() {
		return &p.calls, now
	}
	return &p.calls, p.at
}

// takePlace gives a run one of the service's places, of which there are as many as turns may be answered at once. The
// runs of one preparation share theirs. leavePlace gives it back.
func (p *Preparation) takePlace(s *Service) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.places == 0 && int(s.preparing.Add(1)) > s.Doc().Limits.ConcurrentTurns() {
		s.preparing.Add(-1)
		return false
	}
	p.runs++
	p.places++
	return true
}

func (p *Preparation) leavePlace(s *Service) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.places--; p.places == 0 {
		s.preparing.Add(-1)
	}
}

// unusedPreparations counts the ones no turn came of, by person, for one day.
type unusedPreparations struct {
	mu  sync.Mutex
	day string
	of  map[string]int
}

func (u *unusedPreparations) add(day, person string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.day != day {
		u.day, u.of = day, map[string]int{}
	}
	u.of[person]++
}

func (u *unusedPreparations) left(day, person string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.day != day || u.of[person] < unusedPerDay
}

// PrepareTurn makes the calls the turn for in would begin with. in is what the connector would call ChatTurn with if no
// more came, without its callbacks. It returns when all of them have ended or the turn has begun, and at once where no
// turn is prepared.
func (s *Service) PrepareTurn(ctx context.Context, p *Preparation, in ChatInput) {
	ctx, now, ok := p.begin(observability.WithTurn(ctx, p.turnID), func() {
		day, _ := s.toolDay()
		s.unusedPreps.add(day, in.SpeakerID)
	})
	if !ok || !s.preparesTurns(ctx, in) || !p.takePlace(s) {
		return
	}
	defer p.leavePlace(s)
	in.turnID, in.now, in.started, in.clockStart = p.turnID, now, now, s.Clock.Now()
	in.sourceRefs, in.context = &[]string{}, map[string]any{}
	t, err := s.openTurn(&in)
	if err != nil || t.llm.ahead == nil {
		return
	}
	t.llm.ahead, t.llm.leads = &p.calls, true
	s.turnTools(in, t)
	s.readTurnContext(ctx, &in, t)
	s.firstCallsAhead(ctx, in, t)
	p.calls.ended(ctx)
}

// preparesTurns reports whether a turn for in would be answered at the moment, and right away. It counts nothing.
func (s *Service) preparesTurns(ctx context.Context, in ChatInput) bool {
	if s.Store == nil || !s.Doc().Chat.PrepareAheadOn() || in.NameOnly || strings.TrimSpace(in.Message) == "" {
		return false
	}
	if s.turns.busy(blocks.ChannelKey(in.GuildID, in.ChannelID)) {
		return false // the answer being written will be part of the conversation
	}
	// a message changed or deleted a moment ago may still be read in its old words
	if !store.AwaitChanges(ctx, s.Store, 0, s.turnReads(in.GuildID, in.ChannelID)) {
		return false
	}
	day, _ := s.toolDay()
	return s.unusedPreps.left(day, in.SpeakerID) && s.chatOpen(in) == nil && s.replyLeft(in)
}

// replyLeft reports whether the limits on replies leave one for this person here.
func (s *Service) replyLeft(in ChatInput) bool {
	u := s.toolUsage()
	if u == nil {
		return in.GuildID != "" // chatGate: without a count a server is answered, a direct message is not
	}
	day, now := s.toolDay()
	for _, r := range s.replyReservations(in) {
		if dec, err := u.Peek(day, now, r.Tool, r.Limits, r.Caller); err != nil || !dec.OK {
			return false
		}
	}
	return true
}

// replyReservations are what one reply counts against: the limits of chat.respond and, in a direct message, dm.chat's.
func (s *Service) replyReservations(in ChatInput) (out []tools.Reservation) {
	if in.GuildID == "" {
		dm := s.Doc().DM
		out = append(out, tools.Reservation{Tool: "dm.chat", Limits: tools.Limits{PerUserPerDay: dm.UserDaily(), PerDay: dm.Daily()}, Caller: tools.Caller{UserID: in.SpeakerID}})
	}
	if r, ok := tools.Find(s.toolRegistry(), "chat.respond"); ok {
		out = append(out, tools.Reservation{Tool: r.ID, Limits: r.Limits,
			Caller: tools.Caller{UserID: in.SpeakerID, Channel: channelKeyOf(&action.Invoker{GuildID: in.GuildID, ChannelID: in.ChannelID})}})
	}
	return out
}
