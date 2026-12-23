package application

import (
	"context"
	"database/sql"
	"sync"
	"testing"
	"time"

	"masamong/internal/memory/store"
)

// A person can edit a message the bot has not stored yet: one posted while it was away and not read back so far, or one
// that waits because the database was busy. It is stored with the new words then, never with the old ones.

// edits is an edit as the running session delivers it; it returns the message as Discord has it from then on.
func edits(t *testing.T, s *Service, m HistoryMessage, words string, at time.Time) HistoryMessage {
	t.Helper()
	if err := s.MessageEdited(awayGuild, awayChannel, m.ID, words, at); err != nil {
		t.Fatal(err)
	}
	m.Content, m.EditedAt = words, at
	return m
}

func TestAMessageEditedBeforeItIsReadBackHasItsNewWords(t *testing.T) {
	t.Parallel()
	s, g := awayService(t)
	msgs := said(3)
	live(t, s, msgs[0])
	loseConnection(s, g)
	newSession(g)
	msgs[1] = edits(t, s, msgs[1], "what they meant to say", msgs[1].At.Add(5*time.Second))
	g.post(msgs...)
	if ch := connectRun(t, s); ch.Stored != 2 || ch.Skipped != "" {
		t.Fatalf("the run says %+v", ch)
	}
	holds(t, s, msgs)
	erasuresDone(t, s)
	mark := s.SettledMark()
	if err := s.Store.WithWriter(func(tx *sql.Tx) error {
		var id string
		if err := tx.QueryRow(`SELECT observation_id FROM memory_observations WHERE native_message_id=?`, msgs[1].ID).Scan(&id); err != nil {
			return err
		}
		if current, err := store.ObservationCurrent(tx, id); err != nil || !current {
			t.Errorf("nothing is built on the message: it does not count as up to date (%v)", err)
		}
		if blocked, err := store.SourcesBlockedAsOf(tx, []string{msgs[1].ID, id}, mark); err != nil || blocked {
			t.Errorf("a reply that reads the new words is not kept (%v)", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	msgs[1] = edits(t, s, msgs[1], "and what they settled on", msgs[1].EditedAt.Add(time.Second))
	holds(t, s, msgs)
}

// pageAndEdit hands over pages that Discord put together before what then does.
type pageAndEdit struct {
	*awayGateway
	then func()
}

func (g pageAndEdit) History(ctx context.Context, channelID, after string, limit int) ([]HistoryMessage, error) {
	page, err := g.awayGateway.History(ctx, channelID, after, limit)
	g.then()
	return page, err
}

// An edit can come in after the page with the message was put together. The rest of the page is read once more then, and
// not again and again when Discord goes on answering with the old words: those are left out, and the run goes on.
func TestAPageFromBeforeAnEditIsReadOnceMore(t *testing.T) {
	t.Parallel()
	for name, stubborn := range map[string]bool{"the next page has the new words": false, "Discord goes on with the old words": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, g := awayService(t)
			msgs := said(4)
			live(t, s, msgs[0])
			loseConnection(s, g)
			newSession(g)
			g.post(msgs...)
			var once sync.Once
			s.SetDiscord(pageAndEdit{g, func() {
				once.Do(func() {
					msgs[2] = edits(t, s, msgs[2], "what they meant to say", msgs[2].At.Add(time.Second))
					if !stubborn {
						g.posted[2] = msgs[2]
					}
				})
			}})
			if ch := connectRun(t, s); ch.Skipped != "" || ch.Truncated || ch.Read != 3 {
				t.Fatalf("the run says %+v", ch)
			}
			if from := g.asked(); len(from) != 2 || from[1] != msgs[1].ID {
				t.Fatalf("read on from %v, want twice, the second time from the message before the edited one", from)
			}
			if stubborn {
				msgs = append(msgs[:2], msgs[3])
			}
			holds(t, s, msgs)
			if m := marked(t, s); m != "" {
				t.Fatalf("a channel that was read to its end keeps the mark %s", m)
			}
		})
	}
}

// A deletion is final: no copy brings the message back, however new the edit it knows of, and whatever the clocks say.
func TestAMessageDeletedBeforeItIsStoredStaysOut(t *testing.T) {
	t.Parallel()
	s, _ := awayService(t)
	m := said(1)[0]
	m = edits(t, s, m, "what they meant to say", m.At.Add(time.Second))
	if err := s.MessagesDeleted(awayGuild, awayChannel, []string{m.ID}); err != nil {
		t.Fatal(err)
	}
	m.EditedAt = time.Now().Add(time.Hour)
	live(t, s, m)
	holds(t, s, nil)
}

// The message waits in a file with the words it had when the database refused it. The words of an edit reach it there,
// for the next try of this run, for one after a pause, and for one after a crash.
func TestAWaitingMessageGetsTheWordsOfItsEdit(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"the next try", "set aside", "after a crash", "edited to nothing"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			hold := make(chan struct{}) // the worker would store it at once
			release := sync.OnceFunc(func() { close(hold) })
			s := hookedService(t, func(h *serviceHooks) { h.pendingStep = func() { <-hold } })
			t.Cleanup(release)
			awayConfig(t, s, nil)
			m := said(1)[0]
			waitingCapture(t, s, m)
			if mode == "set aside" {
				events, err := s.Store.PendingEvents("capture")
				if err != nil || len(events) != 1 {
					t.Fatalf("%d events wait, err=%v", len(events), err)
				}
				if err := s.Store.SuspendEvent("capture", events[0].ID); err != nil {
					t.Fatal(err)
				}
			}
			m = edits(t, s, m, "what they meant to say", m.At.Add(time.Second))
			m = edits(t, s, m, "and what they settled on", m.EditedAt.Add(time.Second))
			want := []HistoryMessage{m}
			switch mode {
			case "edited to nothing":
				edits(t, s, m, "", m.EditedAt.Add(time.Second))
				want = nil
			case "after a crash":
				s.lifeCancel() // nothing is applied any more
				release()
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
				again, err := openHooked(s.DataRoot, nil)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = again.Close() })
				s = again
			}
			replayCaptures(t, s)
			if err := s.Store.ResumeEvents(); err != nil { // the pause is over
				t.Fatal(err)
			}
			replayCaptures(t, s)
			holds(t, s, want)
			if s.Store.HasPendingEvents("capture") {
				t.Fatal("something still waits to be stored")
			}
		})
	}
}
