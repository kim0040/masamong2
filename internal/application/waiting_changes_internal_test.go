package application

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"masamong/internal/action"
	"masamong/internal/memory/corpus"
	"masamong/internal/memory/engine"
	"masamong/internal/memory/search"
	"masamong/internal/memory/store"
	"masamong/internal/storage"
	"masamong/internal/testutil"
)

// A change the database refused is tried again until it is applied, and the operator sees it for that long.

// quickRetries makes a service's worker look often and try a refused event again after pause.
func quickRetries(pause time.Duration) func(*serviceHooks) {
	return func(h *serviceHooks) {
		h.pendingPollMin, h.pendingPollMax = 10*time.Millisecond, 40*time.Millisecond
		h.eventRetryPauses = []time.Duration{pause}
	}
}

// refuseJobs makes the database refuse every change of a message; the returned function ends that.
func refuseJobs(t *testing.T, s *Service) (allow func()) {
	t.Helper()
	if _, err := s.Store.DB.Exec(`CREATE TRIGGER refuse_change BEFORE INSERT ON redaction_jobs BEGIN SELECT RAISE(ABORT,'refused by the test'); END`); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if _, err := s.Store.DB.Exec(`DROP TRIGGER refuse_change`); err != nil {
			t.Fatal(err)
		}
	}
}

// storeLine captures one message of channel c, without a turn.
func storeLine(t *testing.T, s *Service, id, words string) {
	t.Helper()
	e, err := s.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Capture(engine.LiveMessage{GuildID: "g", ChannelID: "c", MessageID: id, AuthorID: "alice", Content: words, At: time.Now().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
}

func storedLine(t *testing.T, s *Service, id string) string {
	t.Helper()
	var content string
	if err := s.Store.Reader().QueryRow(`SELECT content FROM memory_observations WHERE native_message_id=?`, id).Scan(&content); err != nil {
		t.Fatal(err)
	}
	return content
}

// replyOn puts a reply made of the message's present words into the conversation of channel c.
func replyOn(t *testing.T, s *Service, id string) {
	t.Helper()
	e, err := s.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Store.AppendChatTurns("discord:g:c", []store.ChatTurn{{Role: "assistant", Content: "a reply", NativeID: "q", SpeakerID: "bob",
		SourceIDs: []string{id}, ReadAsOf: store.SettledMark(s.Store)}}, 40); err != nil {
		t.Fatal(err)
	}
	if n := repliesKept(t, s, "c"); n != 1 {
		t.Fatalf("%d replies in the conversation, want the one just made", n)
	}
}

func waitingCount(t *testing.T, s *Service, kind string) int {
	t.Helper()
	toApply, aside, err := s.Store.EventIDs(kind)
	if err != nil {
		t.Fatal(err)
	}
	return len(toApply) + len(aside)
}

func applied(t *testing.T, s *Service) {
	t.Helper()
	testutil.WaitFor(t, 10*time.Second, "the waiting changes to be applied", func() bool { return !s.Store.HasPendingEvents("source-change") })
	s.DrainRedactions(t.Context())
}

func TestEachRefusalMakesTheNextPauseLonger(t *testing.T) {
	t.Parallel()
	st, err := storage.Open(t.TempDir() + "/events.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := &Service{Store: st, Log: slog.Default()} // no worker of its own: the test is the clock
	id, err := st.EnqueueEvent("source-change", redactionJob{Guild: "g", Channel: "c", Messages: []string{"m"}, Operation: "delete"})
	if err != nil {
		t.Fatal(err)
	}
	refuse := func() {
		t.Helper()
		if err := st.SuspendEvent("source-change", id); err != nil {
			t.Fatal(err)
		}
	}
	resumedAt := func(now time.Time) bool {
		t.Helper()
		if err := s.resumeDueEvents(now); err != nil {
			t.Fatal(err)
		}
		toApply, _, err := st.EventIDs("source-change")
		if err != nil {
			t.Fatal(err)
		}
		return len(toApply) == 1
	}
	now := time.Now()
	refuse()
	if resumedAt(now) {
		t.Fatal("tried again without a pause")
	}
	for i, pause := range []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, time.Hour, time.Hour, time.Hour} {
		if resumedAt(now.Add(pause - time.Second)) {
			t.Fatalf("try %d came before its pause of %v was over", i+1, pause)
		}
		if now = now.Add(pause); !resumedAt(now) {
			t.Fatalf("try %d did not come after %v", i+1, pause)
		}
		refuse()
	}
	// applied, and a later event starts with the short pause again
	if err := st.ResumeEvent("source-change", id); err != nil {
		t.Fatal(err)
	}
	if err := st.AcknowledgeEvent("source-change", id); err != nil {
		t.Fatal(err)
	}
	if resumedAt(now) || len(s.eventRetries.next) != 0 {
		t.Errorf("an applied event is still remembered: %v", s.eventRetries.next)
	}
}

// An edit is committed, and the machine goes down before its event is marked done. The next start applies nothing twice.
func TestAnEditAppliedBeforeACrashIsNotAppliedAgain(t *testing.T) {
	t.Parallel()
	s := hookedService(t, quickRetries(time.Hour))
	storeLine(t, s, "m", "the first words")
	edited := time.Now()
	if err := s.MessageEdited("g", "c", "m", "the new words", edited); err != nil {
		t.Fatal(err)
	}
	s.DrainRedactions(t.Context())
	replyOn(t, s, "m")
	if _, err := s.Store.EnqueueEvent("source-change", redactionJob{Guild: "g", Channel: "c", Messages: []string{"m"}, Operation: "edit",
		Content: "the new words", At: edited.UTC().Format(time.RFC3339Nano)}); err != nil {
		t.Fatal(err)
	}
	s.startEventWorker()
	applied(t, s)
	if got := storedLine(t, s, "m"); got != "the new words" {
		t.Errorf("the message says %q", got)
	}
	if n := repliesKept(t, s, "c"); n != 1 {
		t.Errorf("%d replies on the new words are kept, want 1", n)
	}
}

// Discord's connector delivers a change that failed again and again. It stays one event.
func TestADeliveryRepeatedStaysOneEvent(t *testing.T) {
	t.Parallel()
	s := hookedService(t, quickRetries(time.Hour))
	storeLine(t, s, "a", "the old words")
	storeLine(t, s, "b", "the old words")
	allow := refuseJobs(t, s)
	at := time.Now()
	deliver := func(wantErr bool) {
		t.Helper()
		for i, err := range []error{
			s.MessagesDeleted("g", "c", []string{"a"}),
			s.MessageEdited("g", "c", "b", "the new words", at),
			s.MessageEdited("g", "c", "b", "the newest words", at.Add(time.Second)),
		} {
			if (err != nil) != wantErr {
				t.Fatalf("change %d: %v", i, err)
			}
		}
	}
	for range 3 {
		deliver(true)
	}
	if n := waitingCount(t, s, "source-change"); n != 3 {
		t.Fatalf("%d events for 3 changes", n)
	}
	allow()
	deliver(false)
	if n := waitingCount(t, s, "source-change"); n != 0 {
		t.Errorf("%d events are left after all were applied", n)
	}
	s.DrainRedactions(t.Context())
	if a, b := storedLine(t, s, "a"), storedLine(t, s, "b"); a != "" || b != "the newest words" {
		t.Errorf("the messages say %q and %q", a, b)
	}
}

// Messages that cannot even be listed do not stop an erasure either.
func TestCapturesThatCannotBeReadStopNoChange(t *testing.T) {
	t.Parallel()
	s := hookedService(t, quickRetries(time.Hour))
	storeLine(t, s, "secret", "the old words")
	dir := filepath.Join(filepath.Dir(s.Store.Path()), "pending-events")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "capture"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.EnqueueEvent("source-change", redactionJob{Guild: "g", Channel: "c", Messages: []string{"secret"}, Operation: "delete", At: time.Now().UTC().Format(time.RFC3339Nano)}); err != nil {
		t.Fatal(err)
	}
	s.startEventWorker()
	applied(t, s)
	if got := storedLine(t, s, "secret"); got != "" {
		t.Errorf("the deleted message still says %q", got)
	}
}

func TestARestartTriesWhatWasSetAside(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	open := func() *Service {
		t.Helper()
		s, err := openHooked(dir, quickRetries(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	s := open()
	if r := s.Execute(context.Background(), action.Request{Action: "setup.resume", Input: []byte(`{"instance":"restarted"}`)}); !r.OK {
		t.Fatal(r.Error)
	}
	storeLine(t, s, "secret", "the old words")
	allow := refuseJobs(t, s)
	if err := s.MessagesDeleted("g", "c", []string{"secret"}); err == nil {
		t.Fatal("the database was to refuse the deletion")
	}
	allow()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	again := open()
	applied(t, again)
	if got := storedLine(t, again, "secret"); got != "" {
		t.Errorf("the deleted message still says %q", got)
	}
}

// The console's turn history keeps words of a message in the turn that answered it and in every turn that found it,
// wherever that was. A turn that does not say what it read may hold them too.
func TestTheTurnHistoryHidesWhateverQuotesAChangedMessage(t *testing.T) {
	t.Parallel()
	s := hookedService(t, quickRetries(time.Hour))
	storeLine(t, s, "secret", "the old words")
	found := corpus.DiscordLiveObservationID("discord:g:c", "secret")
	for channel, body := range map[string]map[string]any{
		"found":    {"message": "a question", "hits": hitBrief([]search.Hit{{Rank: 1, DocID: "leaf", Excerpt: "the old words", ObservationIDs: []string{found}, VisibleObservationIDs: []string{found}}})},
		"answered": {"message": "the old words", "message_id": "secret"},
		"unsaid":   {"message": "a question"},
		"clean":    {"message": "a question"},
	} {
		s.recordTurn(TurnRecord{ID: "turn-" + channel, GuildID: "g", ChannelID: channel, SpeakerID: "bob", Body: body})
	}
	if _, err := s.Store.DB.Exec(`UPDATE turn_log SET evidence_state=? WHERE id='turn-unsaid'`, evidenceLegacyText); err != nil {
		t.Fatal(err)
	}
	check := func(want map[string]bool) {
		t.Helper()
		r := s.Execute(context.Background(), action.Request{Action: "turns.list"})
		if !r.OK {
			t.Fatal(r.Error)
		}
		listed := map[string]bool{}
		for _, turn := range r.Output["turns"].([]TurnRecord) {
			listed[turn.ChannelID] = true
		}
		for channel, shown := range want {
			one := s.Execute(context.Background(), action.Request{Action: "turns.get", Input: []byte(`{"id":"turn-` + channel + `"}`)})
			of := s.Execute(context.Background(), action.Request{Action: "turns.list", Input: []byte(`{"channel_id":"` + channel + `"}`)})
			if listed[channel] != shown || one.OK != shown || of.OK != shown {
				t.Errorf("the turn in %q is listed: %v, opened: %v, listed for its channel: %v; want %v", channel, listed[channel], one.OK, of.OK, shown)
			}
		}
	}
	check(map[string]bool{"found": true, "answered": true, "unsaid": true, "clean": true})
	refuseJobs(t, s)
	if err := s.MessagesDeleted("g", "c", []string{"secret"}); err == nil {
		t.Fatal("the database was to refuse the deletion")
	}
	check(map[string]bool{"found": false, "answered": false, "unsaid": false, "clean": true})
}

// A turn looks at the waiting changes more than once. What it waited is counted, so that a person never waits longer
// than for one look.
func TestTheWaitForChangesIsOneForTheWholeTurn(t *testing.T) {
	t.Parallel()
	hold := make(chan struct{})
	s := hookedService(t, func(h *serviceHooks) { h.pendingStep = func() { <-hold } }) // nothing applies the change
	t.Cleanup(func() { close(hold) })
	if _, err := s.Store.EnqueueEvent("source-change", redactionJob{Guild: "g", Channel: "c", Messages: []string{"m"}, Operation: "delete", At: time.Now().UTC().Format(time.RFC3339Nano)}); err != nil {
		t.Fatal(err)
	}
	left := 200 * time.Millisecond
	for i := range 3 {
		if err := s.awaitTurnChanges(context.Background(), ChatInput{GuildID: "g", ChannelID: "c"}, &left); !errors.Is(err, ErrChatBusy) || left != 0 {
			t.Fatalf("look %d: %v with %v left, want a refusal and no time left", i, err, left)
		}
	}
	if err := s.awaitTurnChanges(context.Background(), ChatInput{GuildID: "g", ChannelID: "b"}, &left); err != nil {
		t.Errorf("another channel: %v", err)
	}
}
