package application

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"masamong/internal/action"
	"masamong/internal/config"
	"masamong/internal/errcode"
	"masamong/internal/memory/blocks"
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

// stillService is a service whose worker does not move before the end of the test.
func stillService(t *testing.T) *Service {
	t.Helper()
	hold := make(chan struct{})
	s := hookedService(t, func(h *serviceHooks) { h.pendingStep = func() { <-hold } })
	t.Cleanup(func() { close(hold) })
	return s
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

func TestARefusedChangeIsAppliedOnceTheCauseIsGone(t *testing.T) {
	t.Parallel()
	s := hookedService(t, quickRetries(50*time.Millisecond))
	storeLine(t, s, "secret", "the old words")
	notices := func() (keys []string) {
		for _, a := range bothAttention(t, s) {
			if strings.HasPrefix(a.Key, "changes_waiting") {
				keys = append(keys, a.Severity+" "+a.Key)
			}
		}
		if features := s.Execute(context.Background(), action.Request{Action: "runtime.doctor"}).Output["features"].(map[string]any); features["waiting_changes"] != nil {
			keys = append(keys, "doctor")
		}
		return keys
	}
	if got := notices(); got != nil {
		t.Fatalf("nothing waits, but the operator is told %v", got)
	}
	allow := refuseJobs(t, s)
	if err := s.MessagesDeleted("g", "c", []string{"secret"}); err == nil {
		t.Fatal("the database was to refuse the deletion")
	}
	time.Sleep(300 * time.Millisecond) // several tries, each refused
	if n := waitingCount(t, s, "source-change"); n != 1 {
		t.Fatalf("%d events wait after the tries, want the one", n)
	}
	// while it is tried again, which here is most of the time, a change this young is no news
	testutil.WaitFor(t, 20*time.Second, "the operator to be told", func() bool {
		return slices.Equal(notices(), []string{"danger changes_waiting", "doctor"})
	})
	allow()
	applied(t, s)
	if got := storedLine(t, s, "secret"); got != "" {
		t.Errorf("the deleted message still says %q", got)
	}
	if got := notices(); got != nil {
		t.Errorf("the change is applied, but the operator still sees %v", got)
	}
}

func TestEachRefusalMakesTheNextPauseLonger(t *testing.T) {
	t.Parallel()
	s := stillService(t) // the test is the clock
	st := s.Store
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

// An edit that was refused is tried again after other changes of the same message have been applied. Those stand, and so
// does a reply made of the words they left.
func TestALateEditDoesNotUndoWhatCameAfterIt(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		after func(s *Service, edited time.Time) error
		want  string
	}{
		{"a newer edit", func(s *Service, edited time.Time) error {
			return s.MessageEdited("g", "c", "m", "the newest words", edited.Add(time.Second))
		}, "the newest words"},
		{"a deletion", func(s *Service, _ time.Time) error { return s.MessagesDeleted("g", "c", []string{"m"}) }, ""},
		{"an edit back to the first words", func(s *Service, edited time.Time) error {
			_, err := s.MessageKeptItsWords("g", "c", "m", "the first words", edited.Add(time.Second))
			if err != nil {
				return err
			}
			return s.MessageEdited("g", "c", "m", "the first words", edited.Add(time.Second))
		}, "the first words"},
	} {
		// Discord's clock dates an edit, this machine's a deletion: the edit can look like the later one
		for _, ahead := range []time.Duration{0, time.Hour} {
			t.Run(c.name+" "+ahead.String(), func(t *testing.T) {
				t.Parallel()
				s := hookedService(t, quickRetries(time.Hour))
				storeLine(t, s, "m", "the first words")
				edited := time.Now().Add(ahead)
				allow := refuseJobs(t, s)
				if err := s.MessageEdited("g", "c", "m", "the refused words", edited); err == nil {
					t.Fatal("the database was to refuse the edit")
				}
				allow()
				if err := c.after(s, edited); err != nil {
					t.Fatal(err)
				}
				s.DrainRedactions(t.Context())
				replies := 0
				if c.want != "" {
					replies = 1
					replyOn(t, s, "m")
				}
				if n := waitingCount(t, s, "source-change"); n != 1 {
					t.Fatalf("%d events wait, want the refused edit", n)
				}
				if r := s.Execute(context.Background(), action.Request{Action: "memory.changes.retry"}); !r.OK || r.Output["applied"] != 1 {
					t.Fatalf("the retry: %+v %+v", r.Output, r.Error)
				}
				applied(t, s)
				if got := storedLine(t, s, "m"); got != c.want {
					t.Errorf("the message says %q, want %q", got, c.want)
				}
				if n := repliesKept(t, s, "c"); n != replies {
					t.Errorf("%d replies are kept, want %d", n, replies)
				}
			})
		}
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

// Messages that cannot be stored neither stop each other nor an erasure.
func TestADamagedCaptureStopsNothingElse(t *testing.T) {
	t.Parallel()
	s := hookedService(t, quickRetries(time.Hour))
	storeLine(t, s, "secret", "the old words")
	if _, err := s.Store.DB.Exec(`CREATE TRIGGER refuse_one BEFORE INSERT ON memory_observations WHEN NEW.native_message_id='refused' BEGIN SELECT RAISE(ABORT,'refused by the test'); END`); err != nil {
		t.Fatal(err)
	}
	line := func(id string) engine.LiveMessage {
		return engine.LiveMessage{GuildID: "g", ChannelID: "c", MessageID: id, AuthorID: "alice", Content: "words of " + id, At: time.Now()}
	}
	for _, payload := range []any{"not a message", line("refused"), line("kept")} {
		if _, err := s.Store.EnqueueEvent("capture", payload); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Store.EnqueueEvent("source-change", redactionJob{Guild: "g", Channel: "c", Messages: []string{"secret"}, Operation: "delete", At: time.Now().UTC().Format(time.RFC3339Nano)}); err != nil {
		t.Fatal(err)
	}
	applied(t, s)
	if got := storedLine(t, s, "secret"); got != "" {
		t.Errorf("the deleted message still says %q", got)
	}
	testutil.WaitFor(t, 5*time.Second, "the message behind them", func() bool {
		var n int
		return s.Store.Reader().QueryRow(`SELECT COUNT(*) FROM memory_observations WHERE native_message_id='kept'`).Scan(&n) == nil && n == 1
	})
	if _, aside, err := s.Store.EventIDs("capture"); err != nil || len(aside) != 2 {
		t.Errorf("set aside: %v, %v; want the damaged one and the refused one", aside, err)
	}
	if _, err := s.Store.DB.Exec(`DROP TRIGGER refuse_one`); err != nil {
		t.Fatal(err)
	}
	if r := s.Execute(context.Background(), action.Request{Action: "memory.changes.retry"}); !r.OK || r.Output["applied"] != 1 || r.Output["waiting"] != 1 {
		t.Errorf("the retry: %+v %+v", r.Output, r.Error)
	}
	if got := storedLine(t, s, "refused"); got != "words of refused" {
		t.Errorf("the message the database refused says %q", got)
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

func TestTheOperatorCanTryAgainAtOnce(t *testing.T) {
	t.Parallel()
	s := hookedService(t, quickRetries(time.Hour))
	storeLine(t, s, "secret", "the old words")
	retry := func(applied, waiting int) {
		t.Helper()
		r := s.Execute(context.Background(), action.Request{Action: "memory.changes.retry", Locale: "en"})
		if !r.OK || r.Output["applied"] != applied || r.Output["waiting"] != waiting || r.Output["message"] == "" {
			t.Errorf("got %+v %+v, want %d applied and %d waiting", r.Output, r.Error, applied, waiting)
		}
	}
	retry(0, 0)
	allow := refuseJobs(t, s)
	if err := s.MessagesDeleted("g", "c", []string{"secret"}); err == nil {
		t.Fatal("the database was to refuse the deletion")
	}
	retry(0, 1)
	allow()
	time.Sleep(200 * time.Millisecond)
	if !s.Store.HasPendingEvents("source-change") {
		t.Fatal("applied before its pause was over: the retry below proves nothing")
	}
	if r := s.changesRetry(context.Background(), action.Request{Action: "memory.changes.retry", Invoker: &action.Invoker{Via: "command", GuildID: "g", ChannelID: "c", UserID: "alice"}}); r.OK || r.Error.Code != errcode.PermissionDenied {
		t.Errorf("someone in Discord may start the retry: %+v", r)
	}
	retry(1, 0)
	if s.Store.HasPendingEvents("source-change") {
		t.Error("the change still waits")
	}
}

// What the operator is told: how many, since when, in how many rooms, and when no room is spared. An ordinary change on
// its way is no news.
func TestTheOperatorsNoticeCountsWhatIsStuck(t *testing.T) {
	t.Parallel()
	s := stillService(t)
	st := s.Store
	change := func(channel string) string {
		t.Helper()
		id, err := st.EnqueueEvent("source-change", redactionJob{Guild: "g", Channel: channel, Messages: []string{"m"}, Operation: "delete"})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	first := change("a")
	if got := s.stuckChanges(); got.n != 0 {
		t.Errorf("a change on its way is reported: %+v", got)
	}
	for _, id := range []string{first, change("a"), change("b")} {
		if err := st.SuspendEvent("source-change", id); err != nil {
			t.Fatal(err)
		}
	}
	change("d")
	if got := s.stuckChanges(); got.n != 3 || got.rooms != 2 || got.code() != "changes_waiting" || !got.since.Equal(storage.PendingEvent{ID: first}.QueuedAt()) {
		t.Errorf("got %+v, want 3 changes in 2 rooms since the first one", got)
	}
	// a database that is locked refuses nothing, and is news all the same once it takes too long
	since := time.Now().Add(-2 * stuckAfter)
	payload, _ := json.Marshal(redactionJob{Guild: "g", Channel: "e", Messages: []string{"m"}, Operation: "delete"})
	if err := os.WriteFile(filepath.Join(filepath.Dir(st.Path()), "pending-events", "source-change", fmt.Sprintf("%020d-slow.json", since.UnixNano())), payload, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := s.stuckChanges(); got.n != 4 || got.rooms != 3 || !got.since.Equal(since.Truncate(0)) {
		t.Errorf("with one that waits for two minutes: %+v", got)
	}
	id, err := st.EnqueueEvent("source-change", "damaged")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SuspendEvent("source-change", id); err != nil {
		t.Fatal(err)
	}
	if got := s.stuckChanges(); got.n != 5 || got.rooms != 3 || got.code() != "changes_waiting_everywhere" {
		t.Errorf("with one that says nothing: %+v", got)
	}
	args := map[string]any{"n": 3, "rooms": 2, "since": "2026-01-02 03:04"}
	for _, key := range []string{"changes_waiting", "changes_waiting_everywhere"} {
		for _, locale := range []string{"ko", "en", "ja", "es", "zh-Hans"} {
			if text := alertText(locale, key, args); !strings.Contains(text, "3") || !strings.Contains(text, "2026-01-02 03:04") || strings.Contains(text, "{") {
				t.Errorf("%s %s: %q", locale, key, text)
			}
		}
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
	s := stillService(t) // nothing applies the change
	if _, err := s.Store.EnqueueEvent("source-change", redactionJob{Guild: "g", Channel: "c", Messages: []string{"m"}, Operation: "delete", At: time.Now().UTC().Format(time.RFC3339Nano)}); err != nil {
		t.Fatal(err)
	}
	left := 200 * time.Millisecond
	for i := range 3 {
		if err := s.awaitTurnChanges(context.Background(), ChatInput{GuildID: "g", ChannelID: "c"}, &left); !errors.Is(err, errTurnHeldBack) || left != 0 {
			t.Fatalf("look %d: %v with %v left, want a refusal and no time left", i, err, left)
		}
	}
	if err := s.awaitTurnChanges(context.Background(), ChatInput{GuildID: "g", ChannelID: "b"}, &left); err != nil {
		t.Errorf("another channel: %v", err)
	}
}

// While a change waits, each look of a turn asks which rooms the turn reads. The rooms of its attached blocks are the ones
// lookupBlock finds, whatever kind of block it is, and nothing in them is counted: that takes a second on a large memory.
func TestALookFindsTheRoomsOfBlocksWithoutCounting(t *testing.T) {
	t.Parallel()
	const reader, quiet = "100100000000000302", "100100000000000303"
	s := stillService(t)
	msgs := said(3)
	attach := func(ids ...string) {
		awayConfig(t, s, func(d *config.Document) {
			d.Guilds[awayGuild].Channels[reader] = config.ChannelPolicy{Respond: "mention", RAGView: config.MemoryView{Blocks: ids}}
			d.Guilds[awayGuild].Channels[quiet] = config.ChannelPolicy{Respond: "mention"}
		})
	}
	attach()
	live(t, s, msgs...)
	var ids []string
	for _, dims := range []int{4096, 1024} { // the blocks keep their rooms under the IDs of the width before
		widthConfig(t, s, "qwen/qwen3-embedding-8b", dims)
		stored := s.dbBlocks()[0]
		ids = append(ids, stored.ID)
		for _, b := range s.declaredDiscordBlocks() {
			if b.SourceRoom == engine.RoomKey(awayGuild, quiet) { // nothing is stored of it
				ids = append(ids, b.ID)
			}
		}
		// prepared under a width that no ID is kept for: one of the stored room, one of a room that is not stored
		for _, room := range []string{stored.SourceRoom, "discord:prepared:" + strconv.Itoa(dims)} {
			b := stored
			b.SourceRoom, b.EmbeddingSpace = room, "qwen/qwen3-embedding-8b:"+strconv.Itoa(dims-1)+":l2"
			b.ID = blocks.BlockID(b.Collection, b.SourceRoom, b.SegmentationVersion, b.EmbeddingSpace)
			if err := s.savePreparedBlock(b); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, b.ID)
		}
	}
	want := []string{engine.RoomKey(awayGuild, reader)}
	for _, id := range ids {
		b, ok := s.lookupBlock(id)
		if !ok {
			t.Fatalf("no block %s", id)
		}
		want = append(want, b.SourceRoom)
	}
	attach(append(ids, "0123456789abcdef", "no ID")...)
	if _, err := s.Store.EnqueueEvent("source-change", redactionJob{Guild: awayGuild, Channel: awayChannel, Messages: []string{msgs[0].ID}, Operation: "delete", At: time.Now().UTC().Format(time.RFC3339Nano)}); err != nil {
		t.Fatal(err)
	}
	waiting := store.AffectedNow(context.Background(), s.Store)
	rename := func(tables string) {
		if _, err := s.Store.DB.Exec(tables); err != nil {
			t.Fatal(err)
		}
	}
	rename(`ALTER TABLE memory_leaves RENAME TO leaves_away; ALTER TABLE memory_observations RENAME TO observations_away`) // whoever counts fails
	if got := s.channelRooms(awayGuild, reader); !slices.Equal(got, want) {
		t.Errorf("the turn reads %q, want %q", got, want)
	}
	if !s.turnReads(awayGuild, reader)(waiting) {
		t.Error("the look does not see that the turn reads the room of the change")
	}
	rename(`ALTER TABLE leaves_away RENAME TO memory_leaves; ALTER TABLE observations_away RENAME TO memory_observations`)
}
