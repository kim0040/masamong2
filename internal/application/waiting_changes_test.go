package application_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"masamong/internal/action"
	"masamong/internal/application"
	"masamong/internal/chat"
	"masamong/internal/config"
	"masamong/internal/errcode"
	"masamong/internal/memory/blocks"
	"masamong/internal/memory/corpus"
	"masamong/internal/memory/engine"
	"masamong/internal/memory/store"
	"masamong/internal/testutil"
)

// An edit or a deletion that is not in the database yet holds back what can show the old words of its message, for as
// long as that takes, and nothing else.

// refuseChanges makes the database refuse every change of a message; the returned function ends that.
func refuseChanges(t *testing.T, svc *application.Service) (allow func()) {
	t.Helper()
	if _, err := svc.Store.DB.Exec(`CREATE TRIGGER refuse_change BEFORE INSERT ON redaction_jobs BEGIN SELECT RAISE(ABORT,'refused by the test'); END`); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if _, err := svc.Store.DB.Exec(`DROP TRIGGER refuse_change`); err != nil {
			t.Fatal(err)
		}
	}
}

// failDeletion deletes a message of server g while the database refuses it.
func failDeletion(t *testing.T, svc *application.Service, channel, message string) (allow func()) {
	t.Helper()
	allow = refuseChanges(t, svc)
	if err := svc.MessagesDeleted("g", channel, []string{message}); err == nil {
		t.Fatal("the database was to refuse the deletion")
	}
	return allow
}

// postLine captures a line in a channel of server g without asking the bot anything.
func postLine(t *testing.T, svc *application.Service, channel, id, words string) {
	t.Helper()
	eng, err := svc.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Capture(engine.LiveMessage{GuildID: "g", ChannelID: channel, MessageID: id, AuthorID: "alice", AuthorName: "alice", Content: words, At: time.Now().Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
}

// ask calls the bot in a channel of server g; the message has its ID in its words.
func ask(svc *application.Service, channel, id string) error {
	_, err := svc.ChatTurn(context.Background(), application.ChatInput{GuildID: "g", ChannelID: channel, MessageID: id, Message: "question " + id, Speaker: "bob", SpeakerID: "bob"})
	return err
}

func wantTurns(t *testing.T, svc *application.Service, answered map[string]bool) {
	t.Helper()
	for channel, want := range answered {
		switch err := ask(svc, channel, "q-"+channel); {
		case want && err != nil:
			t.Errorf("a turn in %q, which shows nothing of the message: %v", channel, err)
		case !want && !errors.Is(err, application.ErrChatBusy):
			t.Errorf("a turn in %q, which can show the message: %v", channel, err)
		}
	}
}

// wantHeldBack waits for the record of the one turn asked for in a channel, which a change held back: it says that, and
// has no words.
func wantHeldBack(t *testing.T, svc *application.Service, channel string) {
	t.Helper()
	var outcome, body string
	testutil.WaitFor(t, 5*time.Second, "the turn's record", func() bool {
		return svc.Store.Reader().QueryRow(`SELECT outcome, body FROM turn_log WHERE channel_id=?`, channel).Scan(&outcome, &body) == nil
	})
	if outcome != "limited" || !strings.Contains(body, `"held_back":true`) || strings.Contains(body, `"message":`) {
		t.Errorf("recorded as %q: %s", outcome, body)
	}
}

func TestAChangeThatFailedHoldsBackItsRoomOnly(t *testing.T) {
	t.Parallel()
	svc, p := editSvc(t)
	postLine(t, svc, "c", "secret", "the old words")
	allow := failDeletion(t, svc, "c", "secret")
	calls := p.calls()
	wantTurns(t, svc, map[string]bool{"c": false, "b": true})
	if p.sawSince(calls, "the old words") {
		t.Error("the deleted words reached a model")
	}
	wantHeldBack(t, svc, "c")
	allow()
	if err := svc.MessagesDeleted("g", "c", []string{"secret"}); err != nil {
		t.Fatal(err)
	}
	wantTurns(t, svc, map[string]bool{"c": true, "b": true})
}

// The person hears at once that there is no answer: the record waits for a busy database by itself.
func TestAHeldBackTurnDoesNotWaitForItsRecord(t *testing.T) {
	t.Parallel()
	svc, _ := editSvc(t)
	postLine(t, svc, "c", "secret", "the old words")
	failDeletion(t, svc, "c", "secret")
	release := holdWriter(t, svc)
	if err := ask(svc, "c", "q"); !errors.Is(err, application.ErrChatBusy) {
		t.Fatal(err)
	}
	release()
	wantHeldBack(t, svc, "c")
}

// Direct messages are rooms like any other: spared by a change elsewhere, and closed by one of their own.
func TestAFailedChangeAndDirectMessages(t *testing.T) {
	t.Parallel()
	svc := dmService(t) // both of the people are operators, who may always write to the bot
	call := func(user string) error {
		_, err := svc.ChatTurn(context.Background(), dmInput(user))
		return err
	}
	allow := refuseChanges(t, svc)
	if err := svc.MessagesDeleted("g", "c", []string{"secret"}); err == nil {
		t.Fatal("the database was to refuse the deletion")
	}
	if err := call("11111"); err != nil {
		t.Errorf("a direct message while a room waits: %v", err)
	}
	if err := svc.MessagesDeleted("", "dm-11111", []string{"dm-message"}); err == nil {
		t.Fatal("the database was to refuse the deletion")
	}
	if err := call("11111"); !errors.Is(err, application.ErrChatBusy) {
		t.Errorf("a direct message with a change of its own: %v", err)
	}
	if err := call("22222"); err != nil {
		t.Errorf("someone else's direct message: %v", err)
	}
	allow()
	if err := svc.MessagesDeleted("", "dm-11111", []string{"dm-message"}); err != nil {
		t.Fatal(err)
	}
	if err := call("11111"); err != nil {
		t.Errorf("a direct message after the change: %v", err)
	}
}

// The old words are shown wherever the channel's memory is read: in its threads and its parent, in a channel its
// memory is attached to, and where the bot already answered with them.
func TestAFailedChangeHoldsBackWhereverItsWordsAreRead(t *testing.T) {
	t.Parallel()
	threads := func(svc *application.Service) {
		svc.NoteThread("g", "t1", "c", false)
		svc.NoteThread("g", "t2", "c", false)
	}
	for _, c := range []struct {
		name    string
		channel string // where the message was posted
		prepare func(t *testing.T, svc *application.Service)
		want    map[string]bool
	}{
		{"in the parent of threads", "c", func(_ *testing.T, svc *application.Service) { threads(svc) }, map[string]bool{"c": false, "t1": false, "t2": false, "b": true}},
		{"in a thread", "t1", func(_ *testing.T, svc *application.Service) { threads(svc) }, map[string]bool{"c": false, "t1": false, "t2": false, "b": true}},
		{"in a room whose memory another channel uses", "c", func(t *testing.T, svc *application.Service) {
			eng, err := svc.MemoryEngine()
			if err != nil {
				t.Fatal(err)
			}
			id := blocks.BlockID("discord", engine.RoomKey("g", "c"), eng.Settings.Recipe.Version(), eng.EmbedSpace())
			applyDoc(t, svc, func(d *config.Document) {
				g := d.Guilds["g"]
				g.Channels["linked"] = config.ChannelPolicy{Respond: "mention", RAGView: config.MemoryView{Blocks: []string{id}}}
				g.Channels["off"] = config.ChannelPolicy{Respond: "mention", MemoryUse: "off", RAGView: config.MemoryView{Blocks: []string{id}}}
			})
			if rooms := svc.ChannelRoomsForTest("g", "linked"); len(rooms) != 2 {
				t.Fatalf("the block is not attached: %v", rooms)
			}
		}, map[string]bool{"c": false, "linked": false, "off": true, "b": true}},
		{"in a room the bot quoted elsewhere", "c", func(t *testing.T, svc *application.Service) {
			eng, err := svc.MemoryEngine()
			if err != nil {
				t.Fatal(err)
			}
			if err := eng.Store.AppendChatTurns("discord:g:quoting", []store.ChatTurn{{Role: "user", Content: "what did alice say?", NativeID: "asked", SpeakerID: "bob"},
				{Role: "assistant", Content: "the old words", NativeID: "asked", SpeakerID: "bob", SourceIDs: []string{corpus.DiscordLiveObservationID("discord:g:c", "secret")}}}, 40); err != nil {
				t.Fatal(err)
			}
		}, map[string]bool{"c": false, "quoting": false, "b": true}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			svc, p := editSvc(t)
			postLine(t, svc, c.channel, "secret", "the old words")
			c.prepare(t, svc)
			failDeletion(t, svc, c.channel, "secret")
			calls := p.calls()
			wantTurns(t, svc, c.want)
			if p.sawSince(calls, "the old words") {
				t.Error("the deleted words reached a model")
			}
		})
	}
}

// holdWriter keeps the database's one writer busy until the returned function is called.
func holdWriter(t *testing.T, svc *application.Service) (release func()) {
	t.Helper()
	held, done, ended := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		_ = svc.Store.WithWriter(func(*sql.Tx) error { close(held); <-done; return nil })
	}()
	<-held
	released := false
	release = func() {
		if !released {
			released = true
			close(done)
			<-ended
		}
	}
	t.Cleanup(release)
	return release
}

// An ordinary edit takes a moment to apply. A call to the bot in that moment waits for it and is answered.
func TestATurnWaitsForAnEditThatIsBeingApplied(t *testing.T) {
	t.Parallel()
	svc, p := editSvc(t)
	postLine(t, svc, "c", "typo", "the old words")
	asked := time.Now()
	if err := ask(svc, "d", "q"); err != nil {
		t.Fatal(err)
	}
	usual := time.Since(asked) // what a turn without an edit takes on this computer
	release := holdWriter(t, svc)
	edited := make(chan error, 1)
	go func() { edited <- svc.MessageEdited("g", "c", "typo", "the new words", time.Now()) }()
	testutil.WaitFor(t, 5*time.Second, "the edit's event", func() bool { return svc.Store.HasPendingEvents("source-change") })
	answered := make(chan error, 1)
	go func() { answered <- ask(svc, "c", "q") }()
	select {
	case err := <-answered:
		t.Fatalf("the turn did not wait for the edit: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	started := time.Now()
	release()
	if err := <-edited; err != nil {
		t.Fatal(err)
	}
	if err := <-answered; err != nil {
		t.Fatalf("the turn after the edit: %v", err)
	}
	if took := time.Since(started); took > 2*usual+2500*time.Millisecond {
		t.Errorf("answered %v after the edit was applied: the turn waited out its time", took)
	}
	if p.sawSince(0, "the old words") {
		t.Error("the words before the edit reached a model")
	}
}

// applying keeps a change of a message in this channel in the state of one that is just being applied, until the
// returned function is called. The database is free meanwhile.
func applying(t *testing.T, svc *application.Service, channel string) (finish func()) {
	t.Helper()
	done := make(chan struct{})
	finish = sync.OnceFunc(func() { close(done) })
	t.Cleanup(finish)
	for {
		id, err := svc.Store.EnqueueEvent("source-change", map[string]any{"guild": "g", "channel": channel, "messages": []string{"typo"}, "operation": "delete", "at": time.Now().UTC().Format(time.RFC3339Nano)})
		if err != nil {
			t.Fatal(err)
		}
		held, ended := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(ended)
			_ = svc.Store.ApplyEvent(context.Background(), "source-change", id, func() error { close(held); <-done; return nil })
		}()
		select {
		case <-held:
			return finish
		case <-ended: // the worker was first
		}
	}
}

// A person does not wait longer than three seconds for a change. The turn that gave up asked no model.
func TestATurnWaitsThreeSecondsAtMost(t *testing.T) {
	t.Parallel()
	svc, p := editSvc(t)
	finish := applying(t, svc, "c")
	started := time.Now()
	answered := make(chan error, 1)
	go func() { answered <- ask(svc, "c", "q") }()
	select {
	case err := <-answered:
		if took := time.Since(started); !errors.Is(err, application.ErrChatBusy) || took < store.ChangeWait-100*time.Millisecond {
			t.Errorf("%v after %v, want a refusal after %v", err, took, store.ChangeWait)
		}
	case <-time.After(store.ChangeWait + 7*time.Second):
		t.Fatal("the turn waits on")
	}
	if n := p.calls(); n != 0 {
		t.Errorf("the refused turn asked a model %d times", n)
	}
	wantHeldBack(t, svc, "c")
	finish()
	testutil.WaitFor(t, 5*time.Second, "the change to be applied", func() bool { return !svc.Store.HasPendingEvents("source-change") })
	if err := ask(svc, "c", "again"); err != nil {
		t.Errorf("a turn after the change: %v", err)
	}
}

// Two people who ask during the same edit are answered in the order they asked.
func TestTurnsThatWaitForAChangeKeepTheirOrder(t *testing.T) {
	t.Parallel()
	svc, p := editSvc(t)
	postLine(t, svc, "c", "typo", "the old words")
	release := holdWriter(t, svc)
	edited := make(chan error, 1)
	go func() { edited <- svc.MessageEdited("g", "c", "typo", "the new words", time.Now()) }()
	testutil.WaitFor(t, 5*time.Second, "the edit's event", func() bool { return svc.Store.HasPendingEvents("source-change") })
	answered := make(chan error, 2)
	for _, id := range []string{"one", "two"} {
		go func() { answered <- ask(svc, "c", id) }()
		time.Sleep(150 * time.Millisecond) // the one before is waiting
	}
	release()
	if err := errors.Join(<-edited, <-answered, <-answered); err != nil {
		t.Fatal(err)
	}
	prompts := p.promptsSince(0)
	second := slices.IndexFunc(prompts, func(prompt string) bool { return strings.Contains(prompt, "question two") })
	if second < 0 || !strings.Contains(prompts[second], "question one") {
		t.Errorf("the second question was read without the first one before it: %q", prompts)
	}
}

// A turn can wait minutes for its place behind another. What changed meanwhile counts for it too.
func TestAChangeWhileTheTurnWaitsForItsPlaceIsSeen(t *testing.T) {
	t.Parallel()
	svc, p := editSvc(t)
	postLine(t, svc, "c", "secret", "the old words")
	running, finish := make(chan struct{}), make(chan struct{})
	p.whileRunning(func() { close(running); <-finish })
	first, second := make(chan error, 1), make(chan error, 1)
	go func() { first <- ask(svc, "c", "q1") }()
	<-running
	calls := p.calls()
	go func() { second <- ask(svc, "c", "q2") }()
	time.Sleep(200 * time.Millisecond) // the second turn is in the queue behind the first
	failDeletion(t, svc, "c", "secret")
	third := make(chan error, 1)
	go func() { third <- ask(svc, "c", "q3") }()
	select {
	case err := <-third:
		if !errors.Is(err, application.ErrChatBusy) {
			t.Errorf("a turn after the failed change: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("a turn waits for its place, though what holds the room back does not pass with the turns before it")
	}
	close(finish)
	<-first
	if err := <-second; !errors.Is(err, application.ErrChatBusy) {
		t.Errorf("the turn that waited: %v", err)
	}
	if p.sawSince(calls, "question q2") {
		t.Error("the turn that was refused asked a model")
	}
	if err := ask(svc, "b", "q4"); err != nil {
		t.Errorf("a turn in another room: %v", err)
	}
}

// Between a turn's admission and the moment it reads the conversation lies a model call when only the bot's name was
// said. A change that arrives during that call counts.
func TestAChangeWhileANameCallIsJudgedIsSeen(t *testing.T) {
	t.Parallel()
	var svc *application.Service
	var after []string
	judged := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			http.NotFound(w, r)
			return
		}
		var body json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&body)
		reply := `{"memory_requirement":"none","tool_plan":[]}`
		if judged {
			after = append(after, string(body))
		} else {
			judged, reply = true, `{"to":"bot","tone":"neutral"}`
			failDeletion(t, svc, "c", "secret")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": reply}, "finish_reason": "stop"}},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "cost": 0.00001}})
	}))
	t.Cleanup(srv.Close)
	svc = routedSvc(t, srv.URL, srv.URL)
	applyDoc(t, svc, func(d *config.Document) {
		d.Guilds = map[string]config.GuildSettings{"g": {Channels: map[string]config.ChannelPolicy{"c": {Respond: "mention", NameCall: "addressed", Attribution: "off"}}}}
	})
	postLine(t, svc, "c", "secret", "the old words")
	_, err := svc.ChatTurn(context.Background(), application.ChatInput{GuildID: "g", ChannelID: "c", MessageID: "q", Message: "masamong, are you there?", Speaker: "bob", SpeakerID: "bob", NameOnly: true})
	if !judged {
		t.Fatal("the name call was not judged: this proves nothing")
	}
	if !errors.Is(err, application.ErrChatBusy) || len(after) != 0 {
		t.Errorf("the turn went on reading: %v, %d more model calls", err, len(after))
	}
	wantHeldBack(t, svc, "c")
}

// While the conversation is read, a model may be asked what a call refers to. After a change that arrives during that
// call, the turn goes on without what the room's memory says.
func TestAChangeWhileTheConversationIsReadKeepsRoomMemoryOut(t *testing.T) {
	t.Parallel()
	for name, changed := range map[string]bool{"nothing changes": false, "a deletion is refused": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, m, eng := memorySvc(t)
			m.extract = hikeOnly
			sayIn(eng, time.Now().Add(-2*time.Hour), hike...)
			if rep := s.RunRoomMemory(context.Background()); rep.Episodes != 1 {
				t.Fatalf("extraction: %+v", rep)
			}
			filler(eng)
			captureLine(t, s, "secret", "carol", "a line for somebody else")
			asked := 0
			m.seen = func(prompt string) {
				if strings.Contains(prompt, "refers_to") {
					if asked++; changed && asked == 1 {
						failDeletion(t, s, "c", "secret")
					}
				}
			}
			turn(t, s, "u1", "철수", "우리 등산 몇 시에 보기로 했지?", live("q"))
			if asked != 1 {
				t.Fatalf("the model was asked %d times what the call refers to: this proves nothing", asked)
			}
			if shown := strings.Contains(block(m.last("answer"), episodesOpen, episodesClose), "토요일 등산"); shown == changed {
				t.Errorf("room memory in the prompt: %v\n%s", shown, m.last("answer"))
			}
		})
	}
}

// One damaged event file is no reason to leave every later deletion undone.
func TestAnUnreadableEventDoesNotHoldUpTheOthers(t *testing.T) {
	t.Parallel()
	svc, _ := editSvc(t)
	postLine(t, svc, "c", "secret", "the old words")
	if _, err := svc.Store.EnqueueEvent("source-change", "not a change"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Store.EnqueueEvent("source-change", map[string]any{"guild": "g", "channel": "c", "messages": []string{"secret"}, "operation": "delete", "at": time.Now().UTC().Format(time.RFC3339Nano)}); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, 15*time.Second, "the deletion behind the damaged file", func() bool {
		var content string
		return svc.Store.Reader().QueryRow(`SELECT content FROM memory_observations WHERE native_message_id='secret'`).Scan(&content) == nil && content == ""
	})
	// which message the damaged one was about is not known: every room stays closed, and the file is kept
	wantTurns(t, svc, map[string]bool{"c": false, "b": false})
	if !svc.Store.HasPendingEvents("source-change") {
		t.Error("the damaged event was dropped")
	}
}

// The list of every room's turns and the home page's latest ones leave out the turns of a room with a changed message,
// and only for as long as the change waits.
func TestTurnsOfAnAffectedRoomStayOutOfTheList(t *testing.T) {
	t.Parallel()
	svc, _ := editSvc(t)
	for _, channel := range []string{"c", "b"} {
		postLine(t, svc, channel, "said-"+channel, "the old words in "+channel)
		if err := ask(svc, channel, "before-"+channel); err != nil {
			t.Fatal(err)
		}
	}
	shown := func(list any) string {
		var channels []string
		for _, turn := range list.([]application.TurnRecord) {
			channels = append(channels, turn.ChannelID)
		}
		return strings.Join(channels, " ")
	}
	check := func(want string, held bool) {
		t.Helper()
		r := exec(svc, "turns.list", nil)
		if !r.OK {
			t.Fatalf("turns.list: %+v", r.Error)
		}
		if got := shown(r.Output["turns"]); got != want || (r.Output["held_back"] == true) != held {
			t.Errorf("the turn list shows %q (held back: %v), want %q (%v)", got, r.Output["held_back"], want, held)
		}
		if got := shown(exec(svc, "dashboard.overview", nil).Output["recent"]); got != want {
			t.Errorf("the home page shows %q, want %q", got, want)
		}
	}
	check("b c", false)
	allow := failDeletion(t, svc, "c", "said-c")
	check("b", true)
	allow()
	if err := svc.MessagesDeleted("g", "c", []string{"said-c"}); err != nil {
		t.Fatal(err)
	}
	check("b c", false)
}

// The console shows the other rooms as ever, and says why it does not show this one.
func TestTheConsoleShowsTheRoomsNoChangeTouches(t *testing.T) {
	t.Parallel()
	svc, _ := editSvc(t)
	for _, channel := range []string{"c", "b"} {
		postLine(t, svc, channel, "said-"+channel, "the old words in "+channel)
		if err := ask(svc, channel, "before-"+channel); err != nil {
			t.Fatal(err)
		}
	}
	turn := func(channel string) string {
		var id string
		if err := svc.Store.DB.QueryRow(`SELECT id FROM turn_log WHERE channel_id=? ORDER BY at DESC LIMIT 1`, channel).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	turns := map[string]string{"c": turn("c"), "b": turn("b")}
	failDeletion(t, svc, "c", "said-c")
	of := func(channel string) map[string]any { return map[string]any{"guild_id": "g", "channel_id": channel} }
	with := func(in map[string]any, key string, v any) map[string]any { in[key] = v; return in }
	for _, c := range []struct {
		action string
		in     map[string]any
		want   bool
	}{
		{"turns.list", of("b"), true},
		{"turns.list", of("c"), false},
		{"turns.list", nil, true}, // without this room's turns: see below
		{"turns.get", map[string]any{"id": turns["b"]}, true},
		{"turns.get", map[string]any{"id": turns["c"]}, false},
		{"turns.marks", nil, true},
		{"messages.search", with(of("b"), "query", "words"), true},
		{"messages.search", with(of("c"), "query", "words"), false},
		{"events.timeline", of("b"), true},
		{"events.timeline", of("c"), false},
		{"summaries.channel", with(of("b"), "saved", true), true},
		{"summaries.channel", with(of("c"), "saved", true), false},
		{"memory.state.show", of("b"), true},
		{"memory.state.show", of("c"), false},
		{"memory.episodes.list", of("b"), true},
		{"memory.episodes.list", of("c"), false},
		{"memory.episodes.list", nil, false},
		{"memory.reviews", nil, false},
		{"memory.mine.show", map[string]any{"guild_id": "g", "user_id": "alice"}, false},
		{"memory.mine.show", map[string]any{"guild_id": "elsewhere", "user_id": "alice"}, true},
		{"memory.mine.forget", map[string]any{"guild_id": "g", "user_id": "alice"}, true},
		{"memory.blocks.list", nil, true},
		{"memory.backfill", map[string]any{"status": true}, true},
		{"backup.list", nil, true},
		{"backup.create", nil, false},
	} {
		r := exec(svc, c.action, c.in)
		if r.OK != c.want {
			t.Errorf("%s %v: ok=%v, want %v (%+v)", c.action, c.in, r.OK, c.want, r.Error)
		}
		if !r.OK && !c.want && (!r.Error.Retryable || r.Error.MessageKey == "generic.error" || !strings.Contains(strings.ToLower(r.Error.Message), "an edit or a deletion")) {
			t.Errorf("%s: the refusal does not say what is going on: %+v", c.action, r.Error)
		}
	}
	// a person's own view, in Discord
	if r := as(svc, "memory.mine.show", nil, &action.Invoker{Via: "command", GuildID: "elsewhere", ChannelID: "x", UserID: "alice"}); !r.OK {
		t.Errorf("another server: %+v", r.Error)
	}
	if r := asUser(svc, "alice", "memory.mine.show", nil); r.OK {
		t.Error("a person's memory of the server shows what a deleted message said")
	}
}

// How a room talks is worked out from what people wrote in it, and a version of that quotes them. While a message of the
// room waits for its change, none is made, shown, tried out or approved; the other rooms' go on.
func TestTheStyleOfARoomWithAWaitingChange(t *testing.T) {
	t.Parallel()
	var model recordingServer
	shown := regexp.MustCompile(`\[(m\d+)\] (words of \w)`)
	url := model.start(t, func(prompt string) string { // quotes the line it is shown
		if line := shown.FindStringSubmatch(prompt); line != nil {
			return fmt.Sprintf(`{"items":[{"kind":"nickname","text":%q,"evidence":[%q]}]}`, line[2], line[1])
		}
		return `{"items":[]}`
	})
	svc := routedSvc(t, url, url)
	applyDoc(t, svc, func(d *config.Document) { d.Models["summary"] = d.Models["planner"] })
	style := func(name, channel string, more map[string]any) action.Result {
		in := map[string]any{"guild_id": "g", "channel_id": channel}
		maps.Copy(in, more)
		return exec(svc, "room.style."+name, in)
	}
	for _, channel := range []string{"c", "b"} {
		for i := range 50 {
			postLine(t, svc, channel, fmt.Sprintf("%s-%d", channel, i), "an ordinary line")
		}
		postLine(t, svc, channel, "said-"+channel, "words of "+channel)
		if r := style("build", channel, nil); !r.OK || !strings.Contains(fmt.Sprint(r.Output["note"]), "words of "+channel) {
			t.Fatalf("the first version of %q does not quote the room: this proves nothing (%+v %+v)", channel, r.Output, r.Error)
		}
	}
	// what an operator does with it, in this order: the build makes version 2
	check := func(channel string, want bool) {
		t.Helper()
		second := map[string]any{"version": 2, "message": "hello", "decision": "approve"}
		for _, step := range []struct {
			name string
			more map[string]any
		}{{"show", nil}, {"build", map[string]any{"dry_run": true}}, {"build", nil}, {"preview", second}, {"decide", second}} {
			r := style(step.name, channel, step.more)
			if r.OK != want || !want && r.Error.Code != errcode.ChangePending {
				t.Errorf("room.style.%s %v in %q: ok=%v, want %v (%+v)", step.name, step.more, channel, r.OK, want, r.Error)
			}
		}
	}
	allow := failDeletion(t, svc, "c", "said-c")
	calls := len(model.all())
	check("c", false)
	check("b", true)
	if r := exec(svc, "room.booking", nil); r.OK || r.Error.Code != errcode.ActionUnknown {
		t.Errorf("a name an operator may give a tool is held back with them: %+v", r)
	}
	allow()
	if err := svc.MessagesDeleted("g", "c", []string{"said-c"}); err != nil {
		t.Fatal(err)
	}
	drain(t, svc)
	check("c", true)
	for _, prompt := range model.all()[calls:] {
		if strings.Contains(prompt, "words of c") {
			t.Errorf("the deleted words reached a model:\n%s", prompt)
		}
	}
}

// What people said elsewhere on the server is remembered here too. While a message of that other room waits for its
// change, what is remembered from there stays out, and the turn goes on without it.
func TestWhatIsRememberedFromAnAffectedRoomStaysOutElsewhere(t *testing.T) {
	t.Parallel()
	s, m, e := memorySvc(t)
	applyDoc(t, s, func(d *config.Document) { d.Guilds["g"].Channels["other"] = config.ChannelPolicy{Capture: true} })
	f := reviewPerson{s, m, e, time.Now().UTC().Add(-3 * time.Hour)}
	for id, room := range map[string]string{"said-here": "c", "said-elsewhere": "other"} {
		f.fact(t, "g", room, id, "101", "101", f.source(t, "g", room, id, "101", "Minsu", f.at))
	}
	f.source(t, "g", "other", "secret", "202", "Yuna", f.at.Add(time.Minute))
	check := func(elsewhere bool) {
		t.Helper()
		card := block(f.ask(t, "<@101> 어떤 사람이야?"), cardOpen, cardClose)
		if !strings.Contains(card, "said-here") || strings.Contains(card, "said-elsewhere") != elsewhere {
			t.Errorf("what a turn is told of the person (elsewhere: %v):\n%s", elsewhere, card)
		}
		asked := m.calls("explicit")
		turn(t, s, "101", "Minsu", "아까 그거 잊어줘", live(""))
		if m.calls("explicit") != asked+1 {
			t.Fatal("the request to forget was not read")
		}
		if items := m.last("explicit"); !strings.Contains(items, "said-here") || strings.Contains(items, "said-elsewhere") != elsewhere {
			t.Errorf("what a request to forget may mean (elsewhere: %v):\n%s", elsewhere, items)
		}
	}
	check(true)
	allow := failDeletion(t, s, "other", "secret")
	check(false)
	allow()
	if err := s.MessagesDeleted("g", "other", []string{"secret"}); err != nil {
		t.Fatal(err)
	}
	check(true)
}

// posted reports whether the bot posted a message that holds the words.
func (g *postGateway) posted(words string) bool {
	g.pmu.Lock()
	defer g.pmu.Unlock()
	return slices.ContainsFunc(g.posts, func(post string) bool { return strings.Contains(post, words) })
}

// threadWithAPlan has a thread of the bot under channel c in which two people-and-bot exchanges settled a plan.
func threadWithAPlan(t *testing.T) (*application.Service, *postGateway) {
	t.Helper()
	var plan, resp recordingServer
	svc := routedSvc(t, plan.start(t, func(p string) string {
		if strings.Contains(p, "has_plan") {
			return `{"summary": "we meet at noon", "has_plan": true}`
		}
		return `{"memory_requirement":"none","tool_plan":[]}`
	}), resp.start(t, func(string) string { return "noon it is" }))
	gw := &postGateway{}
	svc.SetDiscord(gw)
	svc.ThreadOpened(context.Background(), "g", "c", "th", "uc", "")
	for _, id := range []string{"t1", "t2"} {
		if _, err := svc.ChatTurn(context.Background(), application.ChatInput{GuildID: "g", ChannelID: "th", MessageID: id,
			Message: "shall we meet at noon?", Speaker: "Chris", SpeakerID: "uc", Deliver: func(_ context.Context, r chat.Result) string { return r.Answer }}); err != nil {
			t.Fatal(err)
		}
	}
	return svc, gw
}

// The recap a thread leaves in its channel repeats what was said in it.
func TestNoRecapOfAThreadWithAWaitingChange(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, channel string // where a deletion failed
		recap         bool
	}{{"in the thread", "th", false}, {"in its parent", "c", false}, {"in another room", "b", true}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			svc, gw := threadWithAPlan(t)
			failDeletion(t, svc, c.channel, "secret")
			if err := svc.CloseThread(context.Background(), "th", "stop"); err != nil {
				t.Fatal(err)
			}
			if recap := gw.posted("we meet at noon"); recap != c.recap {
				t.Errorf("recap posted: %v, want %v (%v)", recap, c.recap, gw.posts)
			}
			if v, _ := svc.ThreadFor("th", "uc"); v.Open {
				t.Error("the thread is still open")
			}
		})
	}
}

// An ordinary edit in the thread is worth the short wait: the recap is posted after it.
func TestTheRecapWaitsForAnEditInTheThread(t *testing.T) {
	t.Parallel()
	svc, gw := threadWithAPlan(t)
	finish := applying(t, svc, "th")
	closed := make(chan error, 1)
	go func() { closed <- svc.CloseThread(context.Background(), "th", "stop") }()
	select {
	case err := <-closed:
		t.Fatalf("the thread was closed without waiting for the edit: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	finish()
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	if !gw.posted("we meet at noon") {
		t.Errorf("no recap was posted: %v", gw.posts)
	}
}
