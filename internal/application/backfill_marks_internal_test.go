package application

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"masamong/internal/action"
	"masamong/internal/config"
	"masamong/internal/errclass"
	"masamong/internal/memory/engine"
	"masamong/internal/testutil"
)

// awayGateway is a connected gateway: it serves the history of a channel and says which session delivers messages.
type awayGateway struct {
	mu          sync.Mutex
	posted      []HistoryMessage // oldest first
	from        []string         // the IDs the history was read on from
	before      func(request int) error
	since, lost time.Time
}

func (g *awayGateway) Connected() bool                          { return true }
func (g *awayGateway) BotUser() (string, string)                { return "bot", "bot" }
func (g *awayGateway) Guilds() []GuildInfo                      { return nil }
func (g *awayGateway) Channels(string) []ChannelInfo            { return nil }
func (g *awayGateway) Permissions(string, string) (int64, bool) { return 0, false }

func (g *awayGateway) Session() (time.Time, time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.since, g.lost
}

func (g *awayGateway) session(since, lost time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.since, g.lost = since, lost
}

func (g *awayGateway) History(ctx context.Context, _, after string, limit int) ([]HistoryMessage, error) {
	g.mu.Lock()
	g.from = append(g.from, after)
	n, before := len(g.from), g.before
	g.mu.Unlock()
	if before != nil {
		if err := before(n); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	var page []HistoryMessage
	for _, m := range g.posted {
		if idLess(after, m.ID) && len(page) < limit {
			page = append(page, m)
		}
	}
	slices.Reverse(page)
	return page, nil
}

// asked are the IDs the history was read on from since the last call.
func (g *awayGateway) asked() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := g.from
	g.from = nil
	return out
}

func (g *awayGateway) post(msgs ...HistoryMessage) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.posted = append(g.posted, msgs...)
}

const (
	awayGuild   = "100100000000000201"
	awayChannel = "100100000000000301"
)

var awayRoomKey = engine.RoomKey(awayGuild, awayChannel)

// awayConfig is a configuration in which the channel stores its messages, as edit leaves it.
func awayConfig(t *testing.T, s *Service, edit func(*config.Document)) {
	t.Helper()
	if r := s.mutateConfig(action.Request{}, func(d *config.Document) error {
		d.Memory.Capture, d.Discord.MessageContent = true, true
		d.Guilds = map[string]config.GuildSettings{awayGuild: {Channels: map[string]config.ChannelPolicy{awayChannel: {Respond: "mention", Capture: true}}}}
		if edit != nil {
			edit(d)
		}
		return nil
	}); !r.OK {
		t.Fatalf("%+v", r.Error)
	}
}

// awayService stores the channel's messages; retries are the pauses after a failed catch-up.
func awayService(t *testing.T, retries ...time.Duration) (*Service, *awayGateway) {
	t.Helper()
	s := hookedService(t, func(h *serviceHooks) { h.catchUpRetries = retries })
	awayConfig(t, s, nil)
	g := &awayGateway{since: time.Now().Add(-time.Hour)}
	s.SetDiscord(g)
	return s, g
}

// said are n messages, one every ten seconds, the last one just now.
func said(n int) []HistoryMessage {
	out := make([]HistoryMessage, n)
	for i := range out {
		at := time.Now().Add(-time.Duration(n-i) * 10 * time.Second)
		out[i] = HistoryMessage{ID: snowflakeAt(at), AuthorID: "100100000000000101", AuthorName: "member", Content: "line " + strconv.Itoa(i), At: at}
	}
	return out
}

// live is a message as the running session delivers it.
func live(t *testing.T, s *Service, msgs ...HistoryMessage) {
	t.Helper()
	eng, err := s.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range msgs {
		if _, err := eng.Capture(engine.LiveMessage{GuildID: awayGuild, ChannelID: awayChannel, MessageID: m.ID, AuthorID: m.AuthorID, AuthorName: m.AuthorName, Content: m.Content, At: m.At, EditedAt: m.EditedAt}); err != nil {
			t.Fatal(err)
		}
	}
}

// loseConnection is what the connector does when a connection ends; newSession is a READY after it.
func loseConnection(s *Service, g *awayGateway) time.Time {
	since, _ := g.Session()
	lost := time.Now()
	g.session(since, lost)
	s.MarkDiscordGap(context.Background(), lost)
	return lost
}

func newSession(g *awayGateway) { g.session(time.Now(), time.Time{}) }

// holds fails unless exactly the messages want are stored.
func holds(t *testing.T, s *Service, want []HistoryMessage) {
	t.Helper()
	rows, err := s.Store.Reader().Query(`SELECT content FROM memory_observations WHERE source_room=? ORDER BY parsed_time`, awayRoomKey)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got, wanted []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			t.Fatal(err)
		}
		got = append(got, c)
	}
	for _, m := range want {
		wanted = append(wanted, m.Content)
	}
	slices.Sort(got)
	slices.Sort(wanted)
	if !slices.Equal(got, wanted) {
		t.Fatalf("the room holds %d messages %q, want %d", len(got), got, len(wanted))
	}
}

func marked(t *testing.T, s *Service) string {
	t.Helper()
	rooms, err := s.catchUpRooms()
	if err != nil {
		t.Fatal(err)
	}
	return rooms[awayRoomKey].From
}

func connectRun(t *testing.T, s *Service) BackfillChannel {
	t.Helper()
	rep, err := s.Backfill(context.Background(), "connect", "", "")
	if err != nil || len(rep.Channels) != 1 {
		t.Fatalf("run: %+v err=%v", rep, err)
	}
	return rep.Channels[0]
}

// A small board without a clock of its own starts in the past. What it stored after that time counts all the same.
func TestAClockThatIsBehindAtTheStartHidesNoMessage(t *testing.T) {
	t.Parallel()
	s, g := awayService(t)
	msgs := said(30)
	g.post(msgs...)
	live(t, s, msgs[:10]...)
	start := time.Now().Add(-time.Hour)
	g.session(time.Time{}, start) // no session yet
	s.MarkDiscordGap(context.Background(), start)
	if got := marked(t, s); got != msgs[9].ID {
		t.Errorf("reading starts after %q, want the newest stored message %s", got, msgs[9].ID)
	}
	newSession(g)
	live(t, s, msgs[29])
	connectRun(t, s)
	holds(t, s, msgs)
}

// The bot was away for 30 messages. All of them are stored, whatever comes in before they are read back: a live
// message is newer than all of them, and so it cannot be where reading starts.
func TestMessagesPostedWhileAwayAreAllStored(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"clean", "live first", "live first, marked late", "a page fails, then live", "not marked, a page fails, then live"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			s, g := awayService(t)
			msgs := said(32)
			g.post(msgs...)
			live(t, s, msgs[0])
			switch mode {
			case "live first, marked late": // the database was busy when the connection was lost
				time.Sleep(2 * time.Millisecond)
				lost := time.Now()
				time.Sleep(2 * time.Millisecond)
				newSession(g)
				msgs[31].At = time.Now()
				msgs[31].ID = snowflakeAt(msgs[31].At)
				g.posted[31] = msgs[31]
				live(t, s, msgs[31])
				s.MarkDiscordGap(context.Background(), lost)
			case "not marked, a page fails, then live": // it could not be written at all
				newSession(g)
			default:
				loseConnection(s, g)
				newSession(g)
			}
			if strings.HasSuffix(mode, "a page fails, then live") {
				g.before = func(request int) error {
					if request == 1 {
						return errors.New("unknown component type")
					}
					return nil
				}
				if ch := connectRun(t, s); ch.Skipped == "" || ch.Stored != 0 {
					t.Fatalf("the failed run says %+v", ch)
				}
			}
			if strings.HasSuffix(mode, "live") || mode == "live first" {
				live(t, s, msgs[31])
			}
			if ch := connectRun(t, s); ch.Skipped != "" || ch.Truncated {
				t.Fatalf("the run says %+v", ch)
			}
			holds(t, s, msgs)
			if m := marked(t, s); m != "" {
				t.Fatalf("a channel that was read to its end keeps the mark %s", m)
			}
		})
	}
}

// memory.backfill_max_messages ends a run in the middle of a long gap. The next one goes on there, although live
// messages came in since, and reads no more than the limit either.
func TestATruncatedCatchUpGoesOnWhereItStopped(t *testing.T) {
	t.Parallel()
	for _, noted := range []bool{true, false} { // whether the lost connection could be noted
		t.Run("noted="+strconv.FormatBool(noted), func(t *testing.T) {
			t.Parallel()
			s, g := awayService(t)
			awayConfig(t, s, func(d *config.Document) { d.Memory.BackfillMaxMessages = 100 })
			msgs := said(252)
			g.post(msgs[:251]...)
			live(t, s, msgs[0])
			if noted {
				loseConnection(s, g)
			}
			newSession(g)
			for run, truncated := range []bool{true, true, false} {
				if ch := connectRun(t, s); ch.Truncated != truncated || ch.Skipped != "" {
					t.Fatalf("run %d says %+v", run, ch)
				}
				if from := g.asked(); len(from) != 1 || from[0] != msgs[run*100].ID {
					t.Fatalf("run %d read on from %v, want one page from %s", run, from, msgs[run*100].ID)
				}
				if run == 0 {
					g.post(msgs[251])
					live(t, s, msgs[251])
				}
			}
			holds(t, s, msgs)
		})
	}
}

// A stop between two pages keeps what was read, and the next start goes on from there: not from the live message
// that comes in first, and not from the beginning.
func TestARestartBetweenTwoPagesGoesOn(t *testing.T) {
	t.Parallel()
	s, g := awayService(t)
	msgs := said(152)
	g.post(msgs...)
	live(t, s, msgs[0])
	loseConnection(s, g)
	newSession(g)
	ctx, stop := context.WithCancel(context.Background())
	g.before = func(request int) error {
		if request == 2 {
			if m := marked(t, s); m != msgs[100].ID { // a kill leaves no time to write it
				t.Errorf("the mark is %q after the first page, want %s", m, msgs[100].ID)
			}
			stop()
		}
		return nil
	}
	if _, err := s.Backfill(ctx, "connect", "", ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("the stopped run returned %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := openHooked(s.DataRoot, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	g = &awayGateway{lost: time.Now()}
	g.post(msgs...)
	s.SetDiscord(g)
	s.MarkDiscordGap(context.Background(), g.lost)
	newSession(g)
	live(t, s, msgs[151])
	connectRun(t, s)
	if from := g.asked(); len(from) != 1 || from[0] != msgs[100].ID {
		t.Fatalf("the next start read on from %v, want the end of the stored page, %s", from, msgs[100].ID)
	}
	holds(t, s, msgs)
}

// A connection lost while the last page is on its way: messages posted after that page are still missing.
func TestALossDuringTheRunKeepsAMark(t *testing.T) {
	t.Parallel()
	for _, resumed := range []bool{true, false} {
		t.Run("resumed="+strconv.FormatBool(resumed), func(t *testing.T) {
			t.Parallel()
			s, g := awayService(t)
			msgs := said(12)
			g.post(msgs[:8]...)
			live(t, s, msgs[0])
			loseConnection(s, g)
			newSession(g)
			var lost time.Time
			g.before = func(request int) error {
				if request == 1 {
					lost = loseConnection(s, g)
				}
				return nil
			}
			connectRun(t, s)
			if m := marked(t, s); m != msgs[7].ID {
				t.Fatalf("the mark is %q, want the end of what was read, %s", m, msgs[7].ID)
			}
			if resumed { // Discord sends what was posted meanwhile, and that is all that was missing
				since, _ := g.Session()
				g.session(since, time.Time{})
				s.DiscordResumed(context.Background(), lost)
				if m := marked(t, s); m != "" {
					t.Fatalf("the resumed session left the mark %s", m)
				}
				return
			}
			g.post(msgs[8:]...)
			newSession(g)
			live(t, s, msgs[11])
			connectRun(t, s)
			holds(t, s, msgs)
			if m := marked(t, s); m != "" {
				t.Fatalf("a channel that was read to its end keeps the mark %s", m)
			}
		})
	}
}

// A resumed session takes back its own marks only: what an earlier loss left unread stays missing.
func TestAResumedSessionKeepsTheMarkOfAnOlderGap(t *testing.T) {
	t.Parallel()
	s, g := awayService(t)
	msgs := said(5)
	g.post(msgs...)
	live(t, s, msgs[0])
	loseConnection(s, g)
	newSession(g) // its catch-up has not run yet
	live(t, s, msgs[4])
	lost := loseConnection(s, g)
	other := engine.RoomKey(awayGuild, "100100000000000302") // a channel with nothing unread before this loss
	if err := s.changeCatchUp(func(rooms map[string]catchUpRoom) {
		rooms[other] = catchUpRoom{From: msgs[4].ID, Lost: lost.UnixNano()}
	}); err != nil {
		t.Fatal(err)
	}
	since, _ := g.Session()
	g.session(since, time.Time{})
	s.DiscordResumed(context.Background(), lost)
	if m := marked(t, s); m != msgs[0].ID {
		t.Fatalf("the mark is %q, want the older gap's, %s", m, msgs[0].ID)
	}
	if rooms, _ := s.catchUpRooms(); rooms[other].From != "" {
		t.Fatal("the resumed session left its own mark")
	}
	connectRun(t, s)
	holds(t, s, msgs)
}

// The mark of a loss is set by a goroutine of its own. When the session was resumed before that, nothing is missing.
func TestALossThatWasResumedMeanwhileLeavesNoMark(t *testing.T) {
	t.Parallel()
	s, g := awayService(t)
	live(t, s, said(1)...)
	s.DiscordResumed(context.Background(), time.Now())
	s.MarkDiscordGap(context.Background(), time.Now()) // the session has run for an hour and is up
	if m := marked(t, s); m != "" {
		t.Fatalf("a session that goes on has the mark %s", m)
	}
	loseConnection(s, g)
	if marked(t, s) == "" {
		t.Fatal("a lost connection has no mark")
	}
}

// A record another release wrote in a way this one cannot read does not end catching up for good.
func TestAnUnreadableCatchUpRecordStartsOver(t *testing.T) {
	t.Parallel()
	s, g := awayService(t)
	msgs := said(3)
	g.post(msgs...)
	live(t, s, msgs[0])
	if err := s.kvSet(catchUpKey, []string{"not a map"}); err != nil {
		t.Fatal(err)
	}
	loseConnection(s, g)
	newSession(g)
	live(t, s, msgs[2])
	connectRun(t, s)
	holds(t, s, msgs)
}

// Two runs may overlap (one from the console, one after a connect). One that started later in the channel says nothing
// about what an older mark stands for.
func TestARunDoesNotMoveAMarkOlderThanItsStart(t *testing.T) {
	t.Parallel()
	s, g := awayService(t)
	msgs := said(4)
	live(t, s, msgs[0])
	loseConnection(s, g)
	newSession(g)
	s.moveGap(awayRoomKey, msgs[1].ID, msgs[2].ID)
	s.closeGap(awayRoomKey, msgs[1].ID, msgs[2].ID, time.Now())
	if m := marked(t, s); m != msgs[0].ID {
		t.Fatalf("the mark is %q, want it where the older gap begins, %s", m, msgs[0].ID)
	}
	s.moveGap(awayRoomKey, msgs[0].ID, msgs[2].ID)
	s.closeGap(awayRoomKey, msgs[0].ID, msgs[1].ID, time.Now())
	if m := marked(t, s); m != "" {
		t.Fatalf("the run that started at the mark and read to the end leaves it at %s", m)
	}
}

// What was posted while a channel's capture was off is never read back, and what is missed after it was switched on
// is, although no message was stored in between.
func TestNothingIsReadBackFromATimeWithCaptureOff(t *testing.T) {
	t.Parallel()
	bySetting := func(edit func(*config.Document)) func(*testing.T, *Service) {
		return func(t *testing.T, s *Service) { awayConfig(t, s, edit) }
	}
	// the file was edited while the bot was stopped: the start is the first to see it
	inFile := func(on bool) func(*testing.T, *Service) {
		return func(t *testing.T, s *Service) {
			doc := s.Doc()
			doc.Guilds = map[string]config.GuildSettings{awayGuild: {Channels: map[string]config.ChannelPolicy{awayChannel: {Respond: "mention", Capture: on}}}}
			file, err := config.Marshal(doc)
			if err == nil {
				doc, err = config.Parse(file)
			}
			if err != nil {
				t.Fatal(err)
			}
			s.setDoc(doc, s.Revision())
			s.MarkDiscordGap(context.Background(), time.Now())
		}
	}
	for _, tc := range []struct {
		name    string
		off, on func(*testing.T, *Service)
	}{
		{"by a setting", bySetting(func(d *config.Document) {
			d.Guilds[awayGuild].Channels[awayChannel] = config.ChannelPolicy{Respond: "mention"}
		}), bySetting(nil)},
		{"for the whole instance", bySetting(func(d *config.Document) { d.Memory.Capture = false }), bySetting(nil)},
		{"in the file", inFile(false), inFile(true)},
		{"by a release that did not note it", func(t *testing.T, s *Service) {
			awayConfig(t, s, func(d *config.Document) {
				d.Guilds[awayGuild].Channels[awayChannel] = config.ChannelPolicy{Respond: "mention"}
			})
			if err := s.kvDelete(catchUpKey); err != nil {
				t.Fatal(err)
			}
		}, bySetting(nil)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, g := awayService(t)
			old := said(1)
			live(t, s, old...)
			g.post(old...)
			loseConnection(s, g) // a gap nobody has read yet
			newSession(g)
			tc.off(t, s)
			if m := marked(t, s); m != "" {
				t.Fatalf("a channel whose capture went off keeps the mark %s", m)
			}
			for i := range 3 {
				at := time.Now()
				g.post(HistoryMessage{ID: snowflakeAt(at), AuthorID: old[0].AuthorID, AuthorName: "member", Content: "said while capture was off " + strconv.Itoa(i), At: at})
				time.Sleep(2 * time.Millisecond) // an ID counts milliseconds
			}
			tc.on(t, s)
			connectRun(t, s)
			holds(t, s, old)
			loseConnection(s, g)
			at := time.Now().Add(time.Second)
			missed := HistoryMessage{ID: snowflakeAt(at), AuthorID: old[0].AuthorID, AuthorName: "member", Content: "missed later", At: at}
			g.post(missed)
			newSession(g)
			connectRun(t, s)
			holds(t, s, append(old, missed))
		})
	}
}

// A channel whose capture is switched on while the bot is away misses what is posted from then on until the bot is back.
// What comes in live first does not hide that, and what was posted before the switch-on stays unread.
func TestAChannelSwitchedOnWhileAwayIsReadFromThatMoment(t *testing.T) {
	t.Parallel()
	setCapture := func(t *testing.T, s *Service, on bool) {
		t.Helper()
		awayConfig(t, s, func(d *config.Document) {
			d.Guilds[awayGuild].Channels[awayChannel] = config.ChannelPolicy{Respond: "mention", Capture: on}
		})
	}
	post := func(g *awayGateway, content string) HistoryMessage {
		time.Sleep(2 * time.Millisecond) // an ID counts milliseconds
		at := time.Now()
		m := HistoryMessage{ID: snowflakeAt(at), AuthorID: "100100000000000101", AuthorName: "member", Content: content, At: at}
		g.post(m)
		time.Sleep(2 * time.Millisecond)
		return m
	}
	for _, tc := range []struct {
		name   string
		stored int // what the channel holds from before it was switched off
		leave  func(*Service, *awayGateway) (lost time.Time)
	}{
		{"nothing stored yet", 0, loseConnection},
		{"with older messages", 2, loseConnection},
		{"before the first session", 2, func(s *Service, g *awayGateway) time.Time {
			start := time.Now()
			g.session(time.Time{}, start)
			s.MarkDiscordGap(context.Background(), start)
			return start
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, g := awayService(t)
			want := said(tc.stored)
			g.post(want...)
			live(t, s, want...)
			setCapture(t, s, false)
			lost := tc.leave(s, g)
			post(g, "said while capture was off")
			setCapture(t, s, true)
			from := marked(t, s)
			want = append(want, post(g, "missed 1"), post(g, "missed 2"))
			if since, _ := g.Session(); !since.IsZero() { // a session that goes on sends all of it, so nothing is missing
				back, _ := s.catchUpRooms()
				s.DiscordResumed(context.Background(), lost)
				if m := marked(t, s); m != "" {
					t.Errorf("the resumed session leaves the mark %s", m)
				}
				if err := s.changeCatchUp(func(rooms map[string]catchUpRoom) { maps.Copy(rooms, back) }); err != nil {
					t.Fatal(err)
				}
			}
			newSession(g)
			first := post(g, "the first live one")
			live(t, s, first)
			connectRun(t, s)
			holds(t, s, append(want, first))
			if from == "" || !idLess(from, want[len(want)-2].ID) {
				t.Errorf("the mark was %q, want the moment capture was switched on", from)
			}
			if m := marked(t, s); m != "" {
				t.Errorf("the channel was read to its end and keeps the mark %s", m)
			}
			setCapture(t, s, false)
			setCapture(t, s, true)
			if m := marked(t, s); m != "" {
				t.Errorf("a channel that is switched on while the bot is there has the mark %s", m)
			}
		})
	}
}

// A session that goes on after a lost connection brings everything that was posted in between. What was posted before the
// memory of a room was switched on, or deleted, stays out of it all the same.
func TestNothingFromBeforeTheMemoryWasOnComesWithAResumedSession(t *testing.T) {
	t.Parallel()
	const (
		bare   = "100100000000000302" // a channel without settings
		thread = "100100000000000303"
		other  = "100100000000000304" // it always captures
		hidden = "100100000000000305" // a private thread, and Discord did not answer the question what it is
	)
	set := func(t *testing.T, s *Service, all, own bool) {
		t.Helper()
		awayConfig(t, s, func(d *config.Document) {
			d.Memory.Capture = all
			d.Guilds[awayGuild].Channels[awayChannel] = config.ChannelPolicy{Respond: "mention", Capture: own}
			d.Guilds[awayGuild].Channels[other] = config.ChannelPolicy{Respond: "mention", Capture: true}
		})
	}
	id := func() string {
		time.Sleep(2 * time.Millisecond) // an ID counts milliseconds
		defer time.Sleep(2 * time.Millisecond)
		return snowflakeAt(time.Now())
	}
	for _, tc := range []struct {
		name     string
		off, on  func(t *testing.T, s *Service)
		away     bool
		captured []string // the channels that keep what was posted before
	}{
		{"one channel", func(t *testing.T, s *Service) { set(t, s, true, false) }, func(t *testing.T, s *Service) { set(t, s, true, true) }, true, []string{bare, other}},
		{"every channel", func(t *testing.T, s *Service) { set(t, s, false, true) }, func(t *testing.T, s *Service) { set(t, s, true, true) }, true, nil},
		{"a deleted memory", func(t *testing.T, s *Service) {}, func(t *testing.T, s *Service) {
			if r := s.Execute(context.Background(), action.Request{Action: "memory.blocks.delete", Input: testutil.MustJSON(t, map[string]any{"source_room": awayRoomKey, "confirm": awayRoomKey})}); !r.OK {
				t.Fatalf("%+v", r.Error)
			}
		}, true, []string{bare, other}},
		// Discord's clock and this computer's need not agree: with the bot there, each message counts as posted just now.
		{"with the bot there", func(t *testing.T, s *Service) { set(t, s, true, false) }, func(t *testing.T, s *Service) { set(t, s, true, true) }, false, []string{awayChannel, bare, thread, other, hidden}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, g := awayService(t)
			set(t, s, true, true)
			live(t, s, said(1)...)
			if err := s.NoteThreadParent(context.Background(), awayGuild, hidden, awayChannel); err != nil {
				t.Fatal(err)
			}
			tc.off(t, s)
			if tc.away {
				loseConnection(s, g)
			}
			before := id()
			tc.on(t, s)
			after := id()
			all := []string{awayChannel, bare, thread, other, hidden}
			keeps := func(messageID string, by []string) {
				t.Helper()
				for _, c := range all {
					place := ChannelPlace{Known: c != hidden}
					if c == thread {
						place.Parent = awayChannel
					}
					if got, want := s.CapturesMessage(awayGuild, c, messageID, place), slices.Contains(by, c); got != want {
						t.Errorf("channel …%s keeps the message: %v, want %v", c[len(c)-3:], got, want)
					}
				}
			}
			keeps(before, tc.captured)
			keeps(after, all)
			// Discord has delivered everything by then. Had the clock been ahead at the switch, this ends it.
			newSession(g)
			s.BackfillAfterConnect(context.Background())
			keeps(before, all)
		})
	}
}

// Deleting a channel's stored messages also forgets what it missed: the next catch-up does not bring back what was
// said before the deletion.
func TestADeletedRoomIsNotReadBack(t *testing.T) {
	t.Parallel()
	s, g := awayService(t)
	msgs := said(6)
	g.post(msgs...)
	live(t, s, msgs[0])
	loseConnection(s, g)
	newSession(g)
	live(t, s, msgs[5])
	if r := s.Execute(context.Background(), action.Request{Action: "memory.blocks.delete", Input: testutil.MustJSON(t, map[string]any{"source_room": awayRoomKey, "confirm": awayRoomKey})}); !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	connectRun(t, s)
	holds(t, s, nil)
}

// A channel Discord no longer has is not waited for.
func TestTheMarkOfADeletedChannelGoes(t *testing.T) {
	t.Parallel()
	s, g := awayService(t)
	live(t, s, said(1)...)
	loseConnection(s, g)
	newSession(g)
	g.before = func(int) error { return ErrChannelGone }
	s.BackfillAfterConnect(context.Background())
	if m := marked(t, s); m != "" {
		t.Fatalf("a deleted channel keeps the mark %s", m)
	}
	if n := len(g.asked()); n != 1 {
		t.Fatalf("a deleted channel was asked for %d times", n)
	}
}

type classedError struct{ error }

func (classedError) ErrClass() errclass.Class { return errclass.Permission }

// A channel that cannot be read is tried again without a new connection, and the log names it once, by the end of its
// ID and the kind of error: never the error's text or a message.
func TestAFailedCatchUpIsTriedAgainAndLoggedOnce(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	s, err := openService(t.TempDir(), nil, false, false, slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn})),
		func(h *serviceHooks) {
			h.catchUpRetries = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
		})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if r := s.Execute(context.Background(), action.Request{Action: "setup.resume", Input: []byte(`{"instance":"away"}`)}); !r.OK {
		t.Fatal(r.Error)
	}
	awayConfig(t, s, nil)
	msgs := said(120)
	g := &awayGateway{since: time.Now().Add(-time.Hour)}
	s.SetDiscord(g)
	g.post(msgs...)
	live(t, s, msgs[0])
	loseConnection(s, g)
	newSession(g)
	live(t, s, msgs[119])
	g.before = func(request int) error { // the second page fails twice
		if request == 2 || request == 3 {
			return classedError{errors.New("Discord says: line 7 is secret")}
		}
		return nil
	}
	s.BackfillAfterConnect(context.Background())
	testutil.WaitFor(t, 10*time.Second, "the mark to go", func() bool { return marked(t, s) == "" })
	holds(t, s, msgs)
	if from := g.asked(); len(from) != 4 || from[1] != msgs[100].ID || from[3] != msgs[100].ID {
		t.Errorf("read on from %v, want the failed page again", from)
	}
	testutil.WaitFor(t, 10*time.Second, "the report of the last attempt", func() bool {
		var last BackfillReport
		_, _ = s.kvGet("backfill:last", &last)
		return last.Stored == 118 && len(last.Channels) == 1 && last.Channels[0].Stored == 118 && last.Channels[0].Skipped == ""
	})
	_ = s.Close() // no more log lines
	log := logs.String()
	if n := strings.Count(log, "missed messages could not all be read back"); n != 1 {
		t.Errorf("the unread gap is logged %d times:\n%s", n, log)
	}
	if !strings.Contains(log, "…0301") || !strings.Contains(log, "class=permission") {
		t.Errorf("the log names neither the channel nor the kind of error:\n%s", log)
	}
	for _, private := range []string{awayChannel, "secret", "line 7", "member"} {
		if strings.Contains(log, private) {
			t.Errorf("the log has %q:\n%s", private, log)
		}
	}
}

// However often a gap is tried again, it costs no more requests than one run may make, and nothing is asked for
// after the last pause.
func TestRetriesStayWithinOneRunsPages(t *testing.T) {
	t.Parallel()
	s, g := awayService(t, time.Millisecond, time.Millisecond, time.Millisecond)
	awayConfig(t, s, func(d *config.Document) { d.Memory.BackfillMaxMessages = 200 })
	msgs := said(5)
	g.post(msgs...)
	live(t, s, msgs[0])
	loseConnection(s, g)
	newSession(g)
	g.before = func(int) error { return errors.New("unavailable") }
	rep, failed, err := s.catchUpOn(context.Background(), "connect", s.catchUpTargets())
	if err != nil || len(failed) != 1 {
		t.Fatalf("%+v err=%v", rep, err)
	}
	s.retryCatchUp(context.Background(), rep, failed)
	if n := len(g.asked()); n != 2 {
		t.Fatalf("%d requests, want the 2 pages of one run", n)
	}
	if m := marked(t, s); m != msgs[0].ID {
		t.Fatalf("the mark is %q, want it to stay at %s", m, msgs[0].ID)
	}
}

// Someone who withdrew and agreed again agreed to what they say from then on.
func TestCatchUpLeavesOutWhatWasSaidBeforeConsentCameBack(t *testing.T) {
	t.Parallel()
	s, g := awayService(t)
	msgs := said(4)
	for i := range msgs[1:] {
		msgs[i+1].AuthorID = "100100000000000102"
	}
	live(t, s, msgs[0])
	loseConnection(s, g)
	for _, decision := range []string{"withdraw", "grant"} {
		if r := s.Execute(context.Background(), action.Request{Action: "privacy.consent",
			Invoker: &action.Invoker{Via: "command", GuildID: awayGuild, ChannelID: awayChannel, UserID: "100100000000000102"},
			Input:   testutil.MustJSON(t, map[string]any{"scope": "memory", "decision": decision, "confirmed": true})}); !r.OK {
			t.Fatalf("%s: %+v", decision, r.Error)
		}
	}
	if err := s.DrainRedactions(context.Background()); err != nil {
		t.Fatal(err)
	}
	// retention has forgotten the deletion since, which is what refuses the person's older messages at first
	if _, err := s.Store.DB.Exec(`DELETE FROM privacy_tombstones`); err != nil {
		t.Fatal(err)
	}
	after := HistoryMessage{ID: snowflakeAt(time.Now().Add(2 * time.Second)), AuthorID: "100100000000000102", AuthorName: "member", Content: "said after agreeing again", At: time.Now().Add(2 * time.Second)}
	g.post(append(msgs, after)...)
	newSession(g)
	connectRun(t, s)
	holds(t, s, []HistoryMessage{msgs[0], after})
}
