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
	place  preparedPlace

	mu    sync.Mutex
	runs  int                // begun so far
	stop  context.CancelFunc // ends the last one
	at    time.Time          // when the last one that got to ask began to: the time in what it asked
	over  bool               // no run begins any more
	repay func()             // gives the person's share of the day back (unusedPreparations)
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
// after preparedRuns.
func (p *Preparation) begin(ctx context.Context) (context.Context, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stop != nil {
		p.stop() // what it asks is no longer the whole request
	}
	if p.over || p.runs == preparedRuns {
		return nil, false
	}
	p.runs++
	ctx, p.stop = context.WithCancel(ctx)
	return ctx, true
}

// enter lets the run ask, at the time it returns. false when another run or the turn has begun, when the service has no
// place for it, and when the person has had their share of the day.
func (p *Preparation) enter(run context.Context, s *Service, person string) (time.Time, bool) {
	day, _ := s.toolDay()
	p.mu.Lock()
	defer p.mu.Unlock()
	if run.Err() != nil || !p.place.take(s) {
		return time.Time{}, false
	}
	if p.repay == nil {
		if p.repay = s.unusedPreps.take(day, person); p.repay == nil {
			p.place.leave(s)
			return time.Time{}, false
		}
	}
	p.at = time.Now()
	return p.at, true
}

// End is the end of the preparation without a turn: nothing more is asked for it. What is on its way ends by itself.
func (p *Preparation) End() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.endLocked() && p.repay != nil && !p.calls.any() {
		p.repay()
	}
}

// endLocked reports whether this was the end, and not one before it.
func (p *Preparation) endLocked() bool {
	if p.over {
		return false
	}
	if p.over = true; p.stop != nil {
		p.stop()
	}
	return true
}

// id is the turn's ID.
func (p *Preparation) id() string {
	if p == nil {
		return newID("turn_")
	}
	return p.turnID
}

// handOver ends the preparation for the turn that begins now, and gives it the calls and the time they were made with,
// when that is recent enough and still the same day in tz. After End the turn has the calls for its record only.
func (p *Preparation) handOver(now time.Time, tz *time.Location) (*aheadCalls, time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.endLocked() {
		return &p.calls, now
	}
	if p.repay != nil {
		p.repay()
	}
	if !p.calls.any() || now.Sub(p.at) > preparedFor || p.at.In(tz).Day() != now.In(tz).Day() {
		return &p.calls, now
	}
	return &p.calls, p.at
}

// preparedPlace is a preparation's place among those of the service, of which there are as many as turns may be answered
// at once. Its runs and what they asked for have it together, until the last of them has ended. A nil one is a turn's,
// which has a place of its own (turnGate).
type preparedPlace struct {
	mu   sync.Mutex
	held int
}

func (l *preparedPlace) take(s *Service) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.held == 0 && int(s.preparing.Add(1)) > s.Doc().Limits.ConcurrentTurns() {
		s.preparing.Add(-1)
		return false
	}
	l.held++
	return true
}

func (l *preparedPlace) leave(s *Service) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.held--; l.held == 0 {
		s.preparing.Add(-1)
	}
}

// run has call made in the background by one that has the place, and keeps the place until it ends: a call that is paid
// for goes on when nobody wants it any more. It does not end with ctx. false when the service is closing.
func (l *preparedPlace) run(ctx context.Context, s *Service, name string, call func(context.Context)) bool {
	if l != nil {
		l.mu.Lock()
		l.held++
		l.mu.Unlock()
	}
	ok := s.ownedGoContext(name, context.WithoutCancel(ctx), func(ctx context.Context) {
		defer l.leave(s)
		call(ctx)
	})
	if !ok {
		l.leave(s)
	}
	return ok
}

// unusedPreparations counts the preparations no turn came of, by person, for one day. One that goes on is counted too,
// until its turn comes.
type unusedPreparations struct {
	mu  sync.Mutex
	day string
	of  map[string]int
}

// take counts one more for person and returns what takes it back; nil when the person has had all of the day's.
func (u *unusedPreparations) take(day, person string) (back func()) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.day != day {
		u.day, u.of = day, map[string]int{}
	}
	if u.of[person] >= unusedPerDay {
		return nil
	}
	u.of[person]++
	return func() {
		u.mu.Lock()
		defer u.mu.Unlock()
		if u.day == day {
			u.of[person]--
		}
	}
}

// PrepareTurn makes the calls the turn for in would begin with. in is what the connector would call ChatTurn with if no
// more came, without its callbacks. It returns when they are on their way or the turn has begun, and at once where no
// turn is prepared.
func (s *Service) PrepareTurn(ctx context.Context, p *Preparation, in ChatInput) {
	ctx, ok := p.begin(observability.WithTurn(ctx, p.turnID))
	if !ok || !s.preparesTurns(ctx, in) {
		return
	}
	now, ok := p.enter(ctx, s, in.SpeakerID)
	if !ok {
		return
	}
	defer p.place.leave(s)
	in.turnID, in.now, in.started, in.clockStart = p.turnID, now, now, s.Clock.Now()
	in.sourceRefs, in.context = &[]string{}, map[string]any{}
	t, err := s.openTurn(&in)
	if err != nil || t.llm.ahead == nil {
		return
	}
	t.llm.ahead, t.llm.place = &p.calls, &p.place
	s.turnTools(in, t)
	s.readTurnContext(ctx, &in, t)
	s.firstCallsAhead(ctx, in, t)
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
	return s.chatOpen(in) == nil && s.replyLeft(in)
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
