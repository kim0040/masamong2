package application

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"masamong/internal/config"
	"masamong/internal/memory/engine"
	"masamong/internal/testutil"
)

// The memory of a channel is deleted, or its capture switched off, while a catch-up reads the channel. What the catch-up
// holds was posted before that moment, and none of it is stored any more.

// saidNow is a message posted from now on: an ID counts milliseconds.
func saidNow(words string) HistoryMessage {
	at := time.Now().Add(20 * time.Millisecond)
	return HistoryMessage{ID: snowflakeAt(at), AuthorID: "100100000000000101", AuthorName: "member", Content: words, At: at}
}

func TestARunStoresNothingInARoomWhoseMemoryWasDeleted(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		bots bool // the page has nothing that is stored: only the mark could come back
		full bool // the run may ask for this one page only
		then func(*Service, *awayGateway) error
	}{
		{name: "its page arrives after that"},
		{name: "its page fails after that", then: func(*Service, *awayGateway) error { return errors.New("unavailable") }},
		{name: "its last page has nothing to store", bots: true, full: true},
		{name: "the connection is lost too", then: func(s *Service, g *awayGateway) error { loseConnection(s, g); return nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, g := awayService(t)
			if tc.full {
				awayConfig(t, s, func(d *config.Document) { d.Memory.BackfillMaxMessages = 100 })
			}
			msgs := said(120)
			for i := range msgs[1:] {
				msgs[i+1].Bot = tc.bots
			}
			g.post(msgs...)
			live(t, s, msgs[0])
			loseConnection(s, g)
			newSession(g)
			var moment string // just before the deletion
			g.before = func(int) error {
				moment = snowflakeAt(time.Now())
				deleteBlockOf(t, s, awayRoomKey)
				if tc.then != nil {
					return tc.then(s, g)
				}
				return nil
			}
			rep, failed, err := s.catchUpOn(context.Background(), "connect", s.catchUpTargets())
			if err != nil || len(failed) != 0 || rep.Channels[0].Truncated || rep.Channels[0].Skipped != "" {
				t.Errorf("the run says %+v, to be tried again: %v, err=%v", rep.Channels, failed, err)
			}
			holds(t, s, nil)
			if m := marked(t, s); m != "" && idLess(m, moment) {
				t.Errorf("the mark %s is from before the deletion, %s", m, moment)
			}
			if n := len(g.asked()); n != 1 {
				t.Errorf("%d requests, want none after the deletion", n)
			}
			g.before = nil
			after := saidNow("said after the deletion")
			g.post(after)
			newSession(g)
			connectRun(t, s)
			holds(t, s, []HistoryMessage{after})
		})
	}
}

// The deletion comes between two messages of a page. It waits for the one that is being stored, and is the last word.
func TestADeletionBetweenTwoMessagesOfAPage(t *testing.T) {
	t.Parallel()
	s, g := awayService(t)
	msgs := said(90)
	g.post(msgs...)
	live(t, s, msgs[0])
	// storing takes a while: the deletion comes long before the end of the page
	if _, err := s.Store.DB.Exec(`CREATE TRIGGER slow_store AFTER INSERT ON memory_observations BEGIN SELECT length(hex(randomblob(500000))); END`); err != nil {
		t.Fatal(err)
	}
	loseConnection(s, g)
	newSession(g)
	ended := make(chan BackfillReport, 1)
	go func() {
		rep, _ := s.Backfill(context.Background(), "connect", "", "")
		ended <- rep
	}()
	testutil.WaitFor(t, 20*time.Second, "the first messages of the page", func() bool {
		var n int
		return s.Store.Reader().QueryRow(`SELECT COUNT(*) FROM memory_observations`).Scan(&n) == nil && n > 3
	})
	deleteBlockOf(t, s, awayRoomKey)
	holds(t, s, nil)
	rep := <-ended
	holds(t, s, nil)
	if m := marked(t, s); m != "" {
		t.Errorf("the run left the mark %s", m)
	}
	t.Logf("%d of %d messages were stored before the deletion", rep.Stored, len(msgs)-1)
}

// otherChannelGateway serves the history of a second channel too.
type otherChannelGateway struct {
	*awayGateway
	other []HistoryMessage
	asked func() // when the second channel is asked for
}

const otherAwayChannel = "100100000000000302"

func (g *otherChannelGateway) History(ctx context.Context, channel, after string, limit int) ([]HistoryMessage, error) {
	if channel != otherAwayChannel {
		return g.awayGateway.History(ctx, channel, after, limit)
	}
	g.asked()
	var page []HistoryMessage
	for _, m := range g.other {
		if idLess(after, m.ID) {
			page = append(page, m)
		}
	}
	return page, nil
}

// The deletion of one room's memory leaves a run on another room alone.
func TestADeletedRoomDoesNotDisturbTheRunOnAnother(t *testing.T) {
	t.Parallel()
	s, g := awayService(t)
	awayConfig(t, s, func(d *config.Document) {
		d.Guilds[awayGuild].Channels[otherAwayChannel] = config.ChannelPolicy{Respond: "mention", Capture: true}
	})
	eng, err := s.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	all := said(12)
	msgs, other := all[:6], all[6:]
	g.post(msgs...)
	live(t, s, msgs[0])
	if _, err := eng.Capture(engine.LiveMessage{GuildID: awayGuild, ChannelID: otherAwayChannel, MessageID: other[0].ID, AuthorID: other[0].AuthorID, Content: other[0].Content, At: other[0].At}); err != nil {
		t.Fatal(err)
	}
	s.SetDiscord(&otherChannelGateway{awayGateway: g, other: other, asked: func() { deleteBlockOf(t, s, awayRoomKey) }})
	loseConnection(s, g)
	newSession(g)
	rep, err := s.Backfill(context.Background(), "connect", "", "")
	if err != nil || len(rep.Channels) != 2 || rep.Channels[1].Stored != len(other)-1 {
		t.Fatalf("the run says %+v err=%v", rep, err)
	}
	holds(t, s, nil)
	rooms, err := s.catchUpRooms()
	if r := rooms[engine.RoomKey(awayGuild, otherAwayChannel)]; err != nil || r.From != "" {
		t.Errorf("the other room keeps the mark %+v, %v", r, err)
	}
}

func TestNothingOfAPageIsStoredOnceCaptureIsOff(t *testing.T) {
	t.Parallel()
	off := func(d *config.Document) {
		d.Guilds[awayGuild].Channels[awayChannel] = config.ChannelPolicy{Respond: "mention"}
	}
	for _, tc := range []struct {
		name    string
		changes []func(*config.Document)
		skipped string
	}{
		{"for the channel", []func(*config.Document){off}, "capture_off"},
		{"for the whole instance", []func(*config.Document){func(d *config.Document) { d.Memory.Capture = false }}, "capture_off"},
		{"and on again", []func(*config.Document){off, nil}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, g := awayService(t)
			msgs := said(6)
			g.post(msgs...)
			live(t, s, msgs[0])
			loseConnection(s, g)
			newSession(g)
			g.before = func(request int) error {
				if request == 1 {
					for _, change := range tc.changes {
						awayConfig(t, s, change)
					}
				}
				return nil
			}
			if ch := connectRun(t, s); ch.Stored != 0 || ch.Skipped != tc.skipped {
				t.Errorf("the run says %+v", ch)
			}
			holds(t, s, msgs[:1])
			if m := marked(t, s); m != "" {
				t.Errorf("the run left the mark %s", m)
			}
			awayConfig(t, s, nil)
			after := saidNow("said with capture on again")
			g.post(after)
			connectRun(t, s)
			holds(t, s, []HistoryMessage{msgs[0], after})
		})
	}
}

// What is posted after the deletion is stored as ever, also what the bot misses because it is away just then.
func TestMessagesPostedAfterTheDeletionAreStored(t *testing.T) {
	t.Parallel()
	for _, resumed := range []bool{false, true} {
		t.Run("resumed="+strconv.FormatBool(resumed), func(t *testing.T) {
			t.Parallel()
			s, g := awayService(t)
			msgs := said(3)
			g.post(msgs...)
			live(t, s, msgs[0])
			lost := loseConnection(s, g)
			deleteBlockOf(t, s, awayRoomKey)
			missed := saidNow("said while the bot was away")
			time.Sleep(2 * time.Millisecond)
			first := saidNow("the first message after that")
			g.post(missed, first)
			if resumed { // Discord sends all of them
				since, _ := g.Session()
				g.session(since, time.Time{})
				s.DiscordResumed(context.Background(), lost)
				if m := marked(t, s); m != "" {
					t.Errorf("the resumed session left the mark %s", m)
				}
				live(t, s, missed)
			} else {
				newSession(g)
			}
			live(t, s, first)
			connectRun(t, s)
			holds(t, s, []HistoryMessage{missed, first})
			if m := marked(t, s); m != "" {
				t.Errorf("a channel that was read to its end keeps the mark %s", m)
			}
		})
	}
}

// A message the database refused waits for its next try. After the deletion of its room there is none.
func TestWaitingMessagesOfADeletedRoomDoNotComeBack(t *testing.T) {
	t.Parallel()
	s := stillService(t)
	awayConfig(t, s, nil)
	msgs := said(4)
	live(t, s, msgs[0])
	waitingCapture(t, s, msgs[1])
	ids, _, err := s.Store.EventIDs("capture")
	if err == nil && len(ids) == 1 {
		err = s.Store.SuspendEvent("capture", ids[0]) // set aside: it was tried and refused
	}
	if err != nil {
		t.Fatal(err)
	}
	waitingCapture(t, s, msgs[2])
	other := engine.LiveMessage{GuildID: awayGuild, ChannelID: otherAwayChannel, MessageID: msgs[3].ID, AuthorID: msgs[3].AuthorID, Content: msgs[3].Content, At: msgs[3].At}
	if _, err := s.Store.EnqueueEvent("capture", other); err != nil {
		t.Fatal(err)
	}
	deleteBlockOf(t, s, awayRoomKey)
	if err := s.Store.ResumeEvents(); err != nil { // as a start does
		t.Fatal(err)
	}
	replayCaptures(t, s)
	holds(t, s, nil)
	if got := copyOf(t, s, other.MessageID); got == "" || s.Store.HasPendingEvents("capture") {
		t.Errorf("the message of the other room is stored as %q", got)
	}
}

// The worker may be storing such a message at that very moment.
func TestTheDeletionWaitsForAMessageThatIsBeingStored(t *testing.T) {
	t.Parallel()
	s := stillService(t)
	awayConfig(t, s, nil)
	msgs := said(2)
	live(t, s, msgs[0])
	waitingCapture(t, s, msgs[1])
	eng, err := s.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	release := holdWriter(t, s.Store)
	replayed := make(chan error, 1)
	go func() { replayed <- eng.RetryCaptures(context.Background()) }()
	time.Sleep(20 * time.Millisecond) // it waits for the database now
	time.AfterFunc(50*time.Millisecond, release)
	deleteBlockOf(t, s, awayRoomKey)
	if err := <-replayed; err != nil {
		t.Fatal(err)
	}
	holds(t, s, nil)
}
