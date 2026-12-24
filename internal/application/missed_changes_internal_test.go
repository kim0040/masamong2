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
	"testing"
	"time"

	"masamong/internal/action"
	"masamong/internal/config"
)

// pastGateway is an awayGateway whose history can also be read backwards.
type pastGateway struct {
	*awayGateway
	back   []string                                         // the IDs the history was read back from
	answer func([]HistoryMessage) ([]HistoryMessage, error) // changes what comes back (nil = as Discord has it)
	looked func()                                           // runs once, right after the next look at the session
}

func (g *pastGateway) Session() (since, lost time.Time) {
	since, lost = g.awayGateway.Session()
	if then := g.looked; then != nil {
		g.looked = nil
		then()
	}
	return since, lost
}

func (g *pastGateway) HistoryBefore(_ context.Context, _, before string, limit int) ([]HistoryMessage, error) {
	g.back = append(g.back, before)
	g.mu.Lock()
	var page []HistoryMessage
	for _, m := range slices.Backward(g.posted) {
		if idLess(m.ID, before) && len(page) < limit {
			page = append(page, m)
		}
	}
	g.mu.Unlock()
	if g.answer != nil {
		return g.answer(page)
	}
	return page, nil
}

// remove is what happens to a message somebody deletes, edit to one that is edited.
func (g *pastGateway) remove(msgs ...HistoryMessage) {
	g.posted = slices.DeleteFunc(g.posted, func(p HistoryMessage) bool {
		return slices.ContainsFunc(msgs, func(m HistoryMessage) bool { return m.ID == p.ID })
	})
}

func (g *pastGateway) edit(m HistoryMessage, content string) {
	for i := range g.posted {
		if g.posted[i].ID == m.ID {
			g.posted[i].Content, g.posted[i].EditedAt = content, time.Now()
		}
	}
}

// pastRoom is a room that stores what is said in it, with n messages.
func pastRoom(t *testing.T, n int) (*Service, *pastGateway, []HistoryMessage) {
	t.Helper()
	s, away := awayService(t)
	g := &pastGateway{awayGateway: away}
	s.SetDiscord(g)
	msgs := said(n)
	g.post(msgs...)
	return s, g, msgs
}

// keeps fails unless the room holds these messages with these words and nothing else.
func keeps(t *testing.T, s *Service, want ...HistoryMessage) {
	t.Helper()
	rows, err := s.Store.Reader().Query(`SELECT COALESCE(native_message_id,''),content FROM memory_observations WHERE room=? AND deleted_at=''`, awayRoomKey)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got, wanted := map[string]string{}, map[string]string{}
	for rows.Next() {
		var id, content string
		if err := rows.Scan(&id, &content); err != nil {
			t.Fatal(err)
		}
		got[id] = content
	}
	for _, m := range want {
		wanted[m.ID] = m.Content
	}
	if !maps.Equal(got, wanted) {
		for id, content := range got {
			if wanted[id] != content {
				t.Errorf("the room holds %q, want %q", content, wanted[id])
			}
		}
		t.Fatalf("the room holds %d messages, want %d", len(got), len(wanted))
	}
}

// Discord does not say afterwards what was edited or deleted while the bot was away, so the bot looks once when it is
// back. The newest message it has is looked at too: nothing else would ever ask for it.
func TestEditsAndDeletionsMadeWhileAwayAreApplied(t *testing.T) {
	t.Parallel()
	s, g, msgs := pastRoom(t, 12)
	live(t, s, msgs[:10]...)
	loseConnection(s, g.awayGateway)
	g.remove(msgs[2], msgs[9])
	g.edit(msgs[4], "said better")
	newSession(g.awayGateway)
	connectRun(t, s)
	kept := slices.Concat(msgs[:2], msgs[3:9], msgs[10:])
	kept[3].Content = "said better"
	keeps(t, s, kept...)
	if len(g.back) != 1 || idLess(g.back[0], msgs[9].ID) || !idLess(g.back[0], msgs[10].ID) {
		t.Fatalf("the history was read back from %v, want once, from the last message before the gap (%s)", g.back, msgs[9].ID)
	}

	// a run without a new gap does not ask again, and neither does one after a session that was resumed
	connectRun(t, s)
	lost := loseConnection(s, g.awayGateway)
	since, _ := g.Session()
	g.session(since, time.Time{})
	s.DiscordResumed(context.Background(), lost)
	connectRun(t, s)
	if len(g.back) != 1 {
		t.Fatalf("the history was read back %d times for one gap", len(g.back))
	}

	// the next gap is looked at again
	loseConnection(s, g.awayGateway)
	g.remove(kept[5])
	newSession(g.awayGateway)
	connectRun(t, s)
	keeps(t, s, slices.Delete(kept, 5, 6)...)
	if len(g.back) != 2 {
		t.Fatalf("the history was read back %d times for two gaps", len(g.back))
	}
}

// In a busy room the newest page is all from the gap, and says nothing about what was stored before it.
func TestABusyRoomIsComparedBeforeItsGap(t *testing.T) {
	t.Parallel()
	s, g, msgs := pastRoom(t, 260)
	live(t, s, msgs[:10]...)
	loseConnection(s, g.awayGateway)
	g.remove(msgs[3])
	newSession(g.awayGateway)
	connectRun(t, s)
	keeps(t, s, append(slices.Clone(msgs[:3]), msgs[4:]...)...)
	if len(g.back) != 1 {
		t.Fatalf("the history was read back %d times", len(g.back))
	}
}

// The first messages of a small room can be gone for long. Nothing is said about them, but what came after them is compared.
func TestAShortHistoryIsComparedAsFarAsItGoes(t *testing.T) {
	t.Parallel()
	s, g, msgs := pastRoom(t, 10)
	live(t, s, msgs...)
	loseConnection(s, g.awayGateway)
	g.remove(msgs[0], msgs[5])
	g.edit(msgs[7], "said better")
	newSession(g.awayGateway)
	connectRun(t, s)
	kept := slices.Concat(msgs[:5], msgs[6:])
	kept[6].Content = "said better"
	keeps(t, s, kept...)
}

// What is not certain changes nothing: a wrong comparison would delete what people said for good.
func TestNothingIsTakenFromADoubtfulHistory(t *testing.T) {
	t.Parallel()
	refused := errors.New("missing access")
	for _, tc := range []struct {
		name   string
		stored int // of 150 messages
		gone   int // how many of the newest stored ones are not in the history any more
		answer func(*testing.T, *Service, *pastGateway, []HistoryMessage) ([]HistoryMessage, error)
	}{
		{"no permission", 10, 1, func(*testing.T, *Service, *pastGateway, []HistoryMessage) ([]HistoryMessage, error) {
			return nil, refused
		}},
		{"an empty page", 10, 1, func(*testing.T, *Service, *pastGateway, []HistoryMessage) ([]HistoryMessage, error) { return nil, nil }},
		{"a message that cannot be read", 10, 1, func(_ *testing.T, _ *Service, _ *pastGateway, page []HistoryMessage) ([]HistoryMessage, error) {
			page[4] = HistoryMessage{ID: page[4].ID, Unreadable: true}
			return page, nil
		}},
		{"a message without an ID", 10, 1, func(_ *testing.T, _ *Service, _ *pastGateway, page []HistoryMessage) ([]HistoryMessage, error) {
			page[4] = HistoryMessage{Unreadable: true}
			return page, nil
		}},
		{"most of the messages are gone", 11, 6, nil},
		{"away again", 10, 1, func(_ *testing.T, s *Service, g *pastGateway, page []HistoryMessage) ([]HistoryMessage, error) {
			loseConnection(s, g.awayGateway)
			return page, nil
		}},
		{"away and back in a new session", 10, 1, func(_ *testing.T, s *Service, g *pastGateway, page []HistoryMessage) ([]HistoryMessage, error) {
			loseConnection(s, g.awayGateway)
			newSession(g.awayGateway)
			return page, nil
		}},
		{"switched off meanwhile", 10, 1, func(t *testing.T, s *Service, _ *pastGateway, page []HistoryMessage) ([]HistoryMessage, error) {
			awayConfig(t, s, func(d *config.Document) {
				d.Guilds[awayGuild].Channels[awayChannel] = config.ChannelPolicy{Respond: "mention"}
			})
			return page, nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, g, msgs := pastRoom(t, 150)
			stored := msgs[:tc.stored]
			g.posted = slices.Clone(stored)
			live(t, s, stored...)
			loseConnection(s, g.awayGateway)
			g.remove(stored[tc.stored-tc.gone:]...)
			g.edit(stored[1], "edited")
			newSession(g.awayGateway)
			if tc.answer != nil {
				g.answer = func(page []HistoryMessage) ([]HistoryMessage, error) { return tc.answer(t, s, g, page) }
			}
			if _, err := s.Backfill(context.Background(), "connect", "", ""); err != nil {
				t.Fatal(err)
			}
			keeps(t, s, stored...)
			if len(g.back) != 1 {
				t.Fatalf("the history was read back %d times", len(g.back))
			}
			if strings.HasPrefix(tc.name, "away") || tc.name == "switched off meanwhile" {
				return
			}
			connectRun(t, s)
			keeps(t, s, stored...)
			want := 1 // an answer that was no use is one, and the same gap does not ask for another
			if tc.name == "no permission" {
				want = 2 // that was none, so the next run asks once more
			}
			if n := len(g.back); n != want {
				t.Fatalf("the history was read back %d times for one gap, want %d", n, want)
			}
		})
	}
}

// A comparison that was cut short is made by the next run that gets to it. The loss in between does not take its place: both
// what people did before it and what they did after it is found, with one request for each gap.
func TestAComparisonThatWasCutShortIsMadeLater(t *testing.T) {
	t.Parallel()
	noAnswer := errors.New("no answer")
	for _, tc := range []struct {
		name  string
		cut   func(t *testing.T, s *Service, g *pastGateway) // the run after the first gap; the bot is away again when it returns
		later int                                            // a message stored before that, which is deleted before the bot is back
		asked int                                            // how often the history was read back in the end
	}{
		{"a page of the catch-up fails", func(t *testing.T, s *Service, g *pastGateway) {
			g.before = func(request int) error {
				if request == 2 {
					return noAnswer
				}
				return nil
			}
			if ch := connectRun(t, s); ch.Skipped == "" {
				t.Fatalf("the failed run says %+v", ch)
			}
			loseConnection(s, g.awayGateway)
		}, 100, 2},
		{"away again before its turn", func(t *testing.T, s *Service, g *pastGateway) {
			g.before = func(request int) error {
				if request == 3 {
					loseConnection(s, g.awayGateway)
				}
				return nil
			}
			connectRun(t, s)
		}, 205, 2},
		{"away again, then a page fails", func(t *testing.T, s *Service, g *pastGateway) {
			g.before = func(request int) error {
				switch request {
				case 2:
					loseConnection(s, g.awayGateway)
				case 3:
					return noAnswer
				}
				return nil
			}
			connectRun(t, s)
		}, 105, 2},
		{"away again while it is asked for", func(t *testing.T, s *Service, g *pastGateway) {
			g.answer = func(page []HistoryMessage) ([]HistoryMessage, error) {
				loseConnection(s, g.awayGateway)
				return page, nil
			}
			connectRun(t, s)
		}, 255, 3},
		{"no answer", func(t *testing.T, s *Service, g *pastGateway) {
			g.answer = func([]HistoryMessage) ([]HistoryMessage, error) { return nil, noAnswer }
			connectRun(t, s)
			loseConnection(s, g.awayGateway)
		}, 255, 3},
		{"the bot stops", func(t *testing.T, s *Service, g *pastGateway) {
			ctx, stop := context.WithCancel(context.Background())
			g.answer = func(page []HistoryMessage) ([]HistoryMessage, error) { stop(); return page, nil }
			if _, err := s.Backfill(ctx, "connect", "", ""); !errors.Is(err, context.Canceled) {
				t.Fatalf("the stopped run returned %v", err)
			}
			loseConnection(s, g.awayGateway)
		}, 255, 3},
		{"the deletion is not stored", func(t *testing.T, s *Service, g *pastGateway) {
			exec := func(q string) {
				if _, err := s.Store.DB.Exec(q); err != nil {
					t.Fatal(err)
				}
			}
			exec(`CREATE TRIGGER refuse BEFORE INSERT ON redaction_jobs BEGIN SELECT RAISE(ABORT,'refused by the test'); END`)
			connectRun(t, s)
			exec(`DROP TRIGGER refuse`)
			loseConnection(s, g.awayGateway)
		}, 255, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, g, msgs := pastRoom(t, 260)
			live(t, s, msgs[:10]...)
			loseConnection(s, g.awayGateway)
			g.remove(msgs[6])
			newSession(g.awayGateway)
			tc.cut(t, s, g)
			g.remove(msgs[tc.later])
			g.before, g.answer = nil, nil
			newSession(g.awayGateway)
			for range 2 { // the second run finds nothing left to do
				connectRun(t, s)
				keeps(t, s, slices.Concat(msgs[:6], msgs[7:tc.later], msgs[tc.later+1:])...)
				if n := len(g.back); n != tc.asked {
					t.Fatalf("the history was read back %d times, want %d", n, tc.asked)
				}
			}
		})
	}
}

// A connection that is lost while an answer is being used finds the comparison on the list and adds none for itself. So it
// stays there, for what happens in the new gap.
func TestALossWhileAnAnswerIsUsedKeepsTheComparison(t *testing.T) {
	t.Parallel()
	s, g, msgs := pastRoom(t, 10)
	live(t, s, msgs...)
	loseConnection(s, g.awayGateway)
	g.remove(msgs[6])
	newSession(g.awayGateway)
	g.answer = func(page []HistoryMessage) ([]HistoryMessage, error) {
		g.looked = func() { loseConnection(s, g.awayGateway) }
		return page, nil
	}
	connectRun(t, s)
	g.answer = nil
	keeps(t, s, slices.Concat(msgs[:6], msgs[7:])...)
	g.remove(msgs[7])
	newSession(g.awayGateway)
	connectRun(t, s)
	keeps(t, s, slices.Concat(msgs[:6], msgs[8:])...)
}

// Discord sends a resumed session everything since the loss. That says nothing about an older gap, whose comparison was cut
// short by this loss.
func TestAResumedSessionKeepsTheComparisonOfAnOlderGap(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		stored int // of 30 messages, before the first gap
	}{{"messages were missed in it", 10}, {"nothing was posted in it", 30}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, g, msgs := pastRoom(t, 30)
			live(t, s, msgs[:tc.stored]...)
			loseConnection(s, g.awayGateway)
			g.remove(msgs[6])
			newSession(g.awayGateway)
			var lost time.Time
			g.answer = func(page []HistoryMessage) ([]HistoryMessage, error) {
				lost = loseConnection(s, g.awayGateway)
				return page, nil
			}
			connectRun(t, s)
			g.answer = nil
			awayConfig(t, s, func(d *config.Document) { // a channel that misses nothing
				d.Guilds[awayGuild].Channels["100100000000000309"] = config.ChannelPolicy{Respond: "mention", Capture: true}
			})
			since, _ := g.Session()
			g.session(since, time.Time{})
			s.DiscordResumed(context.Background(), lost)
			for _, requests := range []int{1, 0} {
				g.asked()
				s.BackfillAfterResume(context.Background())
				keeps(t, s, slices.Concat(msgs[:6], msgs[7:])...)
				if n := len(g.back); n != 2 {
					t.Fatalf("the history was read back %d times, want once more for the older gap only", n)
				}
				if from := g.asked(); len(from) != requests {
					t.Errorf("the resumed session reads the channels after %q, want %d requests", from, requests)
				}
			}
		})
	}
}

// Whoever switches the reading back off means the run that is under way as well: what Discord answers from then on changes
// nothing.
func TestCatchUpThatIsSwitchedOffChangesNothingMore(t *testing.T) {
	t.Parallel()
	off := func(t *testing.T, s *Service) {
		awayConfig(t, s, func(d *config.Document) { d.Memory.BackfillDays = -1 })
	}
	t.Run("a comparison", func(t *testing.T) {
		t.Parallel()
		s, g, msgs := pastRoom(t, 10)
		live(t, s, msgs...)
		loseConnection(s, g.awayGateway)
		g.remove(msgs[6])
		newSession(g.awayGateway)
		g.answer = func(page []HistoryMessage) ([]HistoryMessage, error) { off(t, s); return page, nil }
		connectRun(t, s)
		if len(g.back) != 1 {
			t.Fatalf("the history was read back %d times", len(g.back))
		}
		keeps(t, s, msgs...)
	})
	t.Run("a page", func(t *testing.T) {
		t.Parallel()
		s, g, msgs := pastRoom(t, 30)
		live(t, s, msgs[:10]...)
		loseConnection(s, g.awayGateway)
		newSession(g.awayGateway)
		g.before = func(int) error { off(t, s); return nil }
		if ch := connectRun(t, s); ch.Stored != 0 {
			t.Errorf("the run stored %d messages", ch.Stored)
		}
		keeps(t, s, msgs[:10]...)
	})
}

// A connection that keeps coming and going can owe a comparison for each loss. A few of them are kept: the one from before
// all of them, and the newest ones.
func TestAFlappingConnectionOwesAFewComparisons(t *testing.T) {
	t.Parallel()
	s, g, msgs := pastRoom(t, 20)
	live(t, s, msgs[:5]...)
	for _, m := range msgs[5:] {
		loseConnection(s, g.awayGateway) // before any run got to the channel
		newSession(g.awayGateway)
		live(t, s, m)
	}
	loseConnection(s, g.awayGateway)
	g.remove(msgs[2], msgs[19])
	newSession(g.awayGateway)
	connectRun(t, s)
	keeps(t, s, slices.Concat(msgs[:2], msgs[3:19])...)
	var want []string
	for _, i := range []int{4, 16, 17, 18, 19} {
		id, _ := strconv.ParseUint(msgs[i].ID, 10, 64)
		want = append(want, strconv.FormatUint(id+1, 10))
	}
	if !slices.Equal(g.back, want) {
		t.Errorf("the history was read back from %v, want %v: the oldest gap and the newest ones", g.back, want)
	}
}

// Two runs overlap when a session is short: the second one starts while the first still reads. What one of them asks for is
// enough.
func TestTwoRunsAskOnceForOneGap(t *testing.T) {
	t.Parallel()
	s, g, msgs := pastRoom(t, 12)
	live(t, s, msgs[:10]...)
	loseConnection(s, g.awayGateway)
	g.remove(msgs[6])
	newSession(g.awayGateway)
	asked, answer := make(chan struct{}, 2), make(chan struct{})
	g.answer = func(page []HistoryMessage) ([]HistoryMessage, error) {
		asked <- struct{}{}
		<-answer
		return page, nil
	}
	ended := make(chan error, 2)
	run := func() { _, err := s.Backfill(context.Background(), "connect", "", ""); ended <- err }
	go run()
	<-asked
	go run()
	select {
	case <-asked:
		t.Error("the second run asks for the same page")
	case <-time.After(300 * time.Millisecond):
	}
	close(answer)
	for range 2 {
		if err := <-ended; err != nil {
			t.Fatal(err)
		}
	}
	keeps(t, s, slices.Concat(msgs[:6], msgs[7:])...)
	if n := len(g.back); n != 1 {
		t.Errorf("the history was read back %d times for one gap", n)
	}
}

// As many as five messages, or up to half of them, can be gone: people do tidy up.
func TestAFewDeletionsAreNoDoubt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ stored, gone int }{{6, 5}, {12, 6}} {
		t.Run(strconv.Itoa(tc.gone)+" of "+strconv.Itoa(tc.stored), func(t *testing.T) {
			t.Parallel()
			s, g, msgs := pastRoom(t, tc.stored)
			live(t, s, msgs...)
			loseConnection(s, g.awayGateway)
			g.remove(msgs[tc.stored-tc.gone:]...)
			newSession(g.awayGateway)
			connectRun(t, s)
			keeps(t, s, msgs[:tc.stored-tc.gone]...)
		})
	}
}

// An edit is one when it is newer than the words that are stored, and says something else. A message that came from
// elsewhere, without an ID of Discord, is not in Discord's history and stays.
func TestWhatIsNoEditOrDeletionStays(t *testing.T) {
	t.Parallel()
	s, g, msgs := pastRoom(t, 6)
	msgs[1].EditedAt = msgs[1].At.Add(time.Second) // read back with these words by an earlier catch-up
	g.posted[1].EditedAt = msgs[1].EditedAt
	live(t, s, msgs...)
	eng, err := s.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	newest := time.Now()
	if _, err := eng.Edit(msgs[2].ID, "edited live", newest); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.DB.Exec(`UPDATE memory_observations SET native_message_id=NULL WHERE native_message_id=?`, msgs[3].ID); err != nil {
		t.Fatal(err)
	}
	for i := range g.posted {
		switch g.posted[i].ID {
		case msgs[0].ID: // the same words, as after a picture was taken off the message
			g.posted[i].EditedAt = newest
		case msgs[1].ID: // another text for the edit it was stored with
			g.posted[i].Content = "not newer"
		case msgs[2].ID: // the history is behind the edit that came live
			g.posted[i].Content, g.posted[i].EditedAt = "edited before", newest.Add(-time.Second)
		case msgs[4].ID:
			g.posted[i].Content, g.posted[i].EditedAt, g.posted[i].Bot = "a bot's edit", newest, true
		}
	}
	g.remove(msgs[3])
	loseConnection(s, g.awayGateway)
	newSession(g.awayGateway)
	events, stop := s.Subscribe()
	connectRun(t, s)
	stop()
	msgs[2].Content = "edited live"
	msgs[3].ID = ""
	keeps(t, s, msgs...)
	for range len(events) {
		if e := <-events; e.Kind == "memory" {
			t.Errorf("the memory was changed: %s %v", e.Ref, e.Data)
		}
	}
	if len(g.back) != 1 {
		t.Fatalf("the history was read back %d times", len(g.back))
	}
}

// The log says how many messages were compared, never which or what they say.
func TestTheLogOfMissedChangesHasCountsOnly(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	s, err := openService(t.TempDir(), nil, false, false, slog.New(slog.NewTextHandler(&logs, nil)), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if r := s.Execute(context.Background(), action.Request{Action: "setup.resume", Input: []byte(`{"instance":"away"}`)}); !r.OK {
		t.Fatal(r.Error)
	}
	awayConfig(t, s, nil)
	g := &pastGateway{awayGateway: &awayGateway{since: time.Now().Add(-time.Hour)}}
	s.SetDiscord(g)
	msgs := said(20)
	g.post(msgs...)
	live(t, s, msgs...)
	gap := func(change func()) {
		loseConnection(s, g.awayGateway)
		change()
		newSession(g.awayGateway)
		connectRun(t, s)
	}
	gap(func() { g.remove(msgs[1], msgs[2]); g.edit(msgs[3], "edited secretly") })
	gap(func() { g.remove(msgs[8:]...) })
	_ = s.Close() // no more log lines
	log := logs.String()
	for _, want := range []string{"deleted=2", "edited=1", "missing=12", "compared=18", "…0301"} {
		if !strings.Contains(log, want) {
			t.Errorf("the log does not say %s:\n%s", want, log)
		}
	}
	for _, private := range []string{awayChannel, "secretly", "line 1", "member", msgs[1].ID, msgs[3].ID} {
		if strings.Contains(log, private) {
			t.Errorf("the log has %q", private)
		}
	}
}
