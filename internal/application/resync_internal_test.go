package application

import (
	"bytes"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"masamong/internal/memory/engine"
)

// sharedLog collects what several goroutines log.
type sharedLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *sharedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *sharedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// A room that cannot be cut is tried again after longer and longer waits and then left to the index pass. The operator
// reads one warning, not one every two seconds.
func TestAFailingResyncIsLeftToTheIndexPass(t *testing.T) {
	t.Parallel()
	s := privacyService(t)
	logs := &sharedLog{}
	s.Log = slog.New(slog.NewTextHandler(logs, nil))
	s.resync.waits = []time.Duration{time.Millisecond, 20 * time.Millisecond, 20 * time.Millisecond}
	eng, err := s.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	for _, ch := range []string{"broken", "fine"} {
		if ok, err := eng.Capture(engine.LiveMessage{GuildID: "g", ChannelID: ch, MessageID: "m-" + ch, AuthorID: "u", AuthorName: "철수", Content: "처음 한 말", At: time.Now()}); !ok || err != nil {
			t.Fatal(ok, err)
		}
	}
	broken, fine := engine.RoomKey("g", "broken"), engine.RoomKey("g", "fine")
	if err := eng.Resync([]string{broken, fine}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.DB.Exec(`CREATE TRIGGER broken BEFORE UPDATE ON memory_leaves WHEN NEW.room='` + broken + `' AND NEW.body<>'' BEGIN SELECT RAISE(ABORT, 'broken row'); END`); err != nil {
		t.Fatal(err)
	}
	for _, ch := range []string{"broken", "fine"} {
		if err := s.MessageEdited("g", ch, "m-"+ch, "고친 말", time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	for end := time.Now().Add(20 * time.Second); !strings.Contains(logs.String(), "level=WARN"); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("the last try did not come:\n%s", logs)
		}
	}
	time.Sleep(100 * time.Millisecond) // nothing may follow
	if warn, again := strings.Count(logs.String(), "level=WARN"), strings.Count(logs.String(), "is tried again"); warn != 1 || again != 2 {
		t.Fatalf("%d warnings and %d tries announced for three waits:\n%s", warn, again, logs)
	}
	s.resync.mu.Lock()
	left := len(s.resync.rooms)
	s.resync.mu.Unlock()
	if q := eng.QueuedRooms(); left != 0 || !slices.Contains(q, broken) {
		t.Fatalf("%d rooms still wait for a resync; the index pass has %v", left, q)
	}
	var body string
	if err := s.Store.DB.QueryRow(`SELECT body FROM memory_leaves WHERE room=?`, fine).Scan(&body); err != nil || !strings.Contains(body, "고친 말") {
		t.Fatalf("the other room was not cut: %q, %v", body, err)
	}
}

// A change made while a room waits for its next try starts anew: two seconds, not five minutes.
func TestANewEditDoesNotWaitForAFailedOnesTurn(t *testing.T) {
	t.Parallel()
	s := privacyService(t)
	s.resync.waits = []time.Duration{time.Hour, 5 * time.Hour}
	due := func() resyncRoom {
		s.resync.mu.Lock()
		defer s.resync.mu.Unlock()
		return s.resync.rooms["r"]
	}
	s.queueResync(map[string]int{"r": 1})
	if d := due(); d.failed != 1 || time.Until(d.due) < 4*time.Hour {
		t.Fatalf("%+v", d)
	}
	s.scheduleResync([]string{"r"})
	first := due()
	if first.failed != 0 || time.Until(first.due) > time.Hour {
		t.Fatalf("the new edit waits for the old one's turn: %+v", first)
	}
	s.scheduleResync([]string{"r"}) // the rest of a burst joins the first
	s.queueResync(map[string]int{"r": 1})
	if d := due(); d != first {
		t.Fatalf("the room's turn moved: %+v, was %+v", d, first)
	}
}

// The background pass makes up for a moment's failure by itself. When it fails for an hour, the operator is told,
// because new conversation cannot be found.
func TestTheOperatorHearsOfAnIndexPassThatKeepsFailing(t *testing.T) {
	t.Parallel()
	s := privacyService(t)
	at := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
	failing := func() (hours any) {
		for _, a := range s.indexAttention(true) {
			if a.Key == "memory_index_failing" {
				return a.Args.(map[string]any)["hours"]
			}
		}
		return nil
	}
	note := func(after time.Duration, ok bool) {
		t.Helper()
		s.keepIndexState(scheduleState{LastRun: at.Add(after).Format(time.RFC3339), OK: ok, Error: "x"})
	}
	note(0, false)
	note(50*time.Minute, false)
	if h := failing(); h != nil {
		t.Fatalf("told after 50 minutes: %v", h)
	}
	note(2*time.Hour+10*time.Minute, false)
	if h := failing(); h != 2 {
		t.Fatalf("hours %v, want 2", h)
	}
	note(3*time.Hour, true)
	if h := failing(); h != nil {
		t.Fatalf("a pass that worked ends it: %v", h)
	}
	note(4*time.Hour, false)
	if h := failing(); h != nil {
		t.Fatalf("a new failure starts anew: %v", h)
	}
}

// A pass that looked at no room says how it ended. That the stored vectors have two widths is known from the last pass
// that looked, and still holds. One with nothing to do is recorded only when it ends a failure.
func TestAPassThatLookedAtNoRoomKeepsWhatIsKnown(t *testing.T) {
	t.Parallel()
	s := privacyService(t)
	at := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
	state := func() (st scheduleState) {
		t.Helper()
		if _, err := s.kvGet("schedule:index", &st); err != nil {
			t.Fatal(err)
		}
		return st
	}
	if s.keepEmptyPass(at, nil); state().LastRun != "" {
		t.Fatal("a pass with nothing to do is recorded before any other")
	}
	s.keepIndexState(scheduleState{LastRun: at.Format(time.RFC3339), OK: true, Detail: map[string]any{"rooms": 3, "width_mixed": true, "stopped_by": "budget"}})
	if s.keepEmptyPass(at.Add(time.Hour), nil); state().LastRun != at.Format(time.RFC3339) {
		t.Fatal("a pass with nothing to do replaces the last one that worked")
	}
	for i, err := range []error{errors.New("x"), nil} {
		s.keepEmptyPass(at.Add(time.Duration(i+2)*time.Hour), err)
		st := state()
		if st.OK != (err == nil) || (st.Error == "") != (err == nil) || (st.FailingSince == "") != (err == nil) || st.Detail["width_mixed"] != true || st.Detail["stopped_by"] != nil {
			t.Fatalf("after %v: %+v", err, st)
		}
	}
}
