package store

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"masamong/internal/memory/corpus"
)

const (
	changedGuild   = "100100000000000001"
	changedChannel = "100100000000000101"
	otherChannel   = "100100000000000102"
	threadChannel  = "100100000000000103"
	quietChannel   = "100100000000000104"
	changedMessage = "100100000000001001"
)

func roomKey(channel string) string { return "discord:" + changedGuild + ":" + channel }

func queueChange(t *testing.T, st *Store, payload any) string {
	t.Helper()
	id, err := st.DB.EnqueueEvent("source-change", payload)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func deletion(channel string, messages ...string) map[string]any {
	return map[string]any{"guild": changedGuild, "channel": channel, "messages": messages, "operation": "delete", "at": "2026-01-02T03:04:05Z"}
}

// storeMessage keeps one Discord message in room and returns its observation ID.
func storeMessage(t *testing.T, st *Store, room, native string, merge map[string]string) string {
	t.Helper()
	id := corpus.DiscordLiveObservationID(room, native)
	if _, err := st.InsertObservations([]corpus.Observation{{ObservationID: id, Platform: "discord", Collection: "discord", SourceRoom: room, NativeMessageID: native,
		ActorLabel: "A", ActorAccount: "100100000000000201", Content: "the old words", ParsedTime: "2026-01-02T03:00:00Z", RecordKind: corpus.HumanText}}, merge); err != nil {
		t.Fatal(err)
	}
	return id
}

func affectedIn(t *testing.T, st *Store) Affected {
	t.Helper()
	return affectedNow(context.Background(), st.DB, WaitingChanges(st.DB))
}

func TestWaitingChangesSayWhatTheyAreAbout(t *testing.T) {
	st := openStore(t)
	first := queueChange(t, st, deletion(changedChannel, changedMessage, "100100000000001002"))
	if err := st.DB.SuspendEvent("source-change", first); err != nil {
		t.Fatal(err)
	}
	for _, payload := range []any{"not a job", map[string]any{}, map[string]any{"channel": changedChannel}, map[string]any{"messages": []string{changedMessage}},
		map[string]any{"channel": changedChannel, "messages": "one"}} {
		queueChange(t, st, payload)
	}
	changes := WaitingChanges(st.DB)
	if len(changes) != 6 {
		t.Fatalf("%d changes", len(changes))
	}
	c := changes[0]
	if c.ID != first || !c.Failed || !c.Known() || c.Guild != changedGuild || c.Channel != changedChannel || len(c.Messages) != 2 || time.Since(c.At) > time.Minute {
		t.Errorf("the first change reads as %+v", c)
	}
	for _, c := range changes[1:] {
		if c.Known() || c.Failed {
			t.Errorf("a change that does not say which messages it is about counts as known: %+v", c)
		}
	}
}

// The messages' own channel, the room an import put them in, and every conversation that quotes them or read them; a
// channel with none of that is left alone.
func TestAffectedIsWhereTheWordsCanBeRead(t *testing.T) {
	st := openStore(t)
	observation := storeMessage(t, st, roomKey(changedChannel), changedMessage, nil)
	storeMessage(t, st, roomKey(quietChannel), "100100000000001005", nil)
	turns := func(channel string, list ...ChatTurn) {
		t.Helper()
		if err := st.AppendChatTurns(roomKey(channel), list, 40); err != nil {
			t.Fatal(err)
		}
	}
	turns(otherChannel, ChatTurn{Role: "user", Content: "what did A say?", NativeID: "100100000000001003", SpeakerID: "100100000000000202"},
		ChatTurn{Role: "assistant", Content: "the old words", NativeID: "100100000000001003", SourceIDs: []string{observation}})
	turns(quietChannel, ChatTurn{Role: "user", Content: "hi", NativeID: "100100000000001004"}, ChatTurn{Role: "assistant", Content: "hello", NativeID: "100100000000001004"})
	copied, err := st.ChatTurnsToCopy(roomKey(otherChannel), 40)
	if err != nil || len(copied) != 2 {
		t.Fatalf("%d turns to copy, %v", len(copied), err)
	}
	for i := range copied {
		copied[i].Copied = true
	}
	turns(threadChannel, copied...)

	queueChange(t, st, deletion(changedChannel, changedMessage))
	a := affectedIn(t, st)
	for _, c := range []struct {
		channel     string
		room, turns bool
	}{{changedChannel, true, true}, {otherChannel, false, true}, {threadChannel, false, true}, {quietChannel, false, false}} {
		if got := a.Rooms(roomKey(c.channel)); got != c.room {
			t.Errorf("messages of %s: affected=%v", c.channel, got)
		}
		if got := a.Turns(roomKey(c.channel)); got != c.turns {
			t.Errorf("conversation of %s: affected=%v", c.channel, got)
		}
	}
	if !a.Rooms(roomKey(quietChannel), roomKey(changedChannel)) {
		t.Error("a search over several rooms misses the changed one")
	}
	if !a.Rooms() || !a.Anywhere() {
		t.Error("a reader that names no room reads any of them")
	}
	if !a.Guild(changedGuild) || a.Guild("100100000000000002") {
		t.Error("the server is affected, another is not")
	}
	if ids, known := a.Sources(); !known || len(ids) != 2 {
		t.Errorf("sources %v, known=%v", ids, known)
	}
}

// An import can keep a channel's messages in a room of another name: that room holds the words.
func TestAffectedFindsTheRoomAnImportChose(t *testing.T) {
	st := openStore(t)
	storeMessage(t, st, roomKey(changedChannel), changedMessage, map[string]string{roomKey(changedChannel): "archive"})
	queueChange(t, st, deletion(changedChannel, changedMessage))
	a := affectedIn(t, st)
	if !a.Rooms("archive") || !a.Rooms(roomKey(changedChannel)) || a.Rooms("another archive") {
		t.Errorf("affected rooms: %+v", a)
	}
	if !a.Guild("100100000000000002") {
		t.Error("a room that names no server may be read from any")
	}
}

func TestADirectMessageAffectsNoServer(t *testing.T) {
	st := openStore(t)
	storeMessage(t, st, "discord:0:"+changedChannel, changedMessage, nil)
	queueChange(t, st, map[string]any{"channel": changedChannel, "messages": []string{changedMessage}})
	a := affectedIn(t, st)
	if !a.Turns("discord::"+changedChannel) || !a.Rooms("discord:0:"+changedChannel) || a.Guild(changedGuild) {
		t.Errorf("affected: %+v", a)
	}
}

// A turn from before replies recorded what they read may hold the words, and nothing says so.
func TestATurnThatDoesNotSayWhatItReadIsAffected(t *testing.T) {
	st := openStore(t)
	if _, err := st.DB.DB.Exec(`INSERT INTO chat_turns(channel_key,role,content,created_at) VALUES(?,'assistant','older words','2026-01-01T00:00:00Z')`, roomKey(otherChannel)); err != nil {
		t.Fatal(err)
	}
	queueChange(t, st, deletion(changedChannel, changedMessage))
	if a := affectedIn(t, st); !a.Turns(roomKey(otherChannel)) || a.Turns(roomKey(quietChannel)) {
		t.Errorf("affected: %+v", a)
	}
}

// A deletion takes the rows of the message by its ID, in every conversation and whatever was recorded of them.
func TestTheMessagesOwnRowIsAffectedWhereverItIs(t *testing.T) {
	st := openStore(t)
	if _, err := st.DB.DB.Exec(`INSERT INTO chat_turns(channel_key,role,content,created_at,native_id,evidence_state) VALUES(?,'user','the old words','2026-01-01T00:00:00Z',?,1)`, roomKey(otherChannel), changedMessage); err != nil {
		t.Fatal(err)
	}
	queueChange(t, st, deletion(changedChannel, changedMessage))
	if a := affectedIn(t, st); !a.Turns(roomKey(otherChannel)) || a.Turns(roomKey(quietChannel)) {
		t.Errorf("affected: %+v", a)
	}
}

// An answer names the stored copy it read. It is found as well when the memory of the room, and the copy with it, was deleted.
func TestAffectedFindsWhatWasReadFromDeletedMemory(t *testing.T) {
	st := openStore(t)
	observation := storeMessage(t, st, roomKey(changedChannel), changedMessage, nil)
	if err := st.AppendChatTurns(roomKey(otherChannel), []ChatTurn{{Role: "assistant", Content: "the old words", NativeID: "100100000000001003", SourceIDs: []string{observation}}}, 40); err != nil {
		t.Fatal(err)
	}
	if n, err := st.DeleteRoom(roomKey(changedChannel)); err != nil || n != 1 {
		t.Fatalf("%d messages deleted, %v", n, err)
	}
	queueChange(t, st, deletion(changedChannel, changedMessage))
	a := affectedIn(t, st)
	if !a.Turns(roomKey(otherChannel)) || a.Turns(roomKey(quietChannel)) {
		t.Errorf("affected: %+v", a)
	}
	if ids, known := a.Sources(); !known || !slices.Contains(ids, observation) {
		t.Errorf("sources %v, known=%v", ids, known)
	}
	if turns, err := st.RecentChatTurns(roomKey(otherChannel), 40); err != nil || len(turns) != 0 {
		t.Errorf("%d turns are read, %v", len(turns), err)
	}
}

// While a change that touches a conversation waits, that conversation is not read; the others are.
func TestAConversationIsNotReadWhileItsChangeWaits(t *testing.T) {
	st := openStore(t)
	for _, channel := range []string{changedChannel, quietChannel} {
		if err := st.AppendChatTurns(roomKey(channel), []ChatTurn{{Role: "user", Content: "said in " + channel, NativeID: "said-" + channel}}, 40); err != nil {
			t.Fatal(err)
		}
	}
	check := func(when string, want map[string]int) {
		t.Helper()
		for channel, n := range want {
			if turns, err := st.RecentChatTurns(roomKey(channel), 40); err != nil || len(turns) != n {
				t.Errorf("%s: %d turns of %s, %v; want %d", when, len(turns), channel, err, n)
			}
		}
	}
	check("before", map[string]int{changedChannel: 1, quietChannel: 1})
	id := queueChange(t, st, deletion(changedChannel, changedMessage))
	check("applying", map[string]int{changedChannel: 0, quietChannel: 1})
	if err := st.DB.SuspendEvent("source-change", id); err != nil {
		t.Fatal(err)
	}
	check("refused", map[string]int{changedChannel: 0, quietChannel: 1})
	if err := st.DB.ResumeEvent("source-change", id); err != nil {
		t.Fatal(err)
	}
	if err := st.DB.AcknowledgeEvent("source-change", id); err != nil {
		t.Fatal(err)
	}
	check("settled", map[string]int{changedChannel: 1, quietChannel: 1})
}

// What cannot be found out holds everything back: a change that does not say what it is about, a directory or a
// database that does not answer.
func TestWhatIsNotKnownAffectsEverything(t *testing.T) {
	everywhere := func(t *testing.T, a Affected) {
		t.Helper()
		if _, known := a.Sources(); known || !a.Anywhere() || !a.Rooms(roomKey(quietChannel)) || !a.Turns(roomKey(quietChannel)) || !a.Guild("100100000000000002") {
			t.Errorf("affected: %+v", a)
		}
	}
	t.Run("payload", func(t *testing.T) {
		st := openStore(t)
		queueChange(t, st, deletion(changedChannel, changedMessage))
		queueChange(t, st, map[string]any{})
		everywhere(t, affectedIn(t, st))
	})
	t.Run("file system", func(t *testing.T) {
		st := openStore(t)
		dir := filepath.Join(filepath.Dir(st.DB.Path()), "pending-events")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "source-change"), []byte("not a directory"), 0o600); err != nil {
			t.Fatal(err)
		}
		everywhere(t, affectedIn(t, st))
	})
	t.Run("database", func(t *testing.T) {
		st := openStore(t)
		queueChange(t, st, deletion(changedChannel, changedMessage))
		if _, err := st.DB.DB.Exec(`ALTER TABLE chat_turns RENAME TO chat_turns_gone`); err != nil {
			t.Fatal(err)
		}
		everywhere(t, affectedIn(t, st))
		if AwaitChanges(context.Background(), st.DB, 0, func(a Affected) bool { return a.Rooms(roomKey(quietChannel)) }) {
			t.Error("a reader went on although the database could not say what is affected")
		}
	})
}

func TestAwaitChanges(t *testing.T) {
	const long = 20 * time.Second
	changed := func(a Affected) bool { return a.Rooms(roomKey(changedChannel)) }
	quiet := func(a Affected) bool { return a.Rooms(roomKey(quietChannel)) }
	timed := func(t *testing.T, want bool, within time.Duration, run func() bool) {
		t.Helper()
		started := time.Now()
		if got := run(); got != want {
			t.Errorf("may go on = %v, want %v", got, want)
		}
		if took := time.Since(started); took > within {
			t.Errorf("took %v, want at most %v", took, within)
		}
	}
	setup := func(t *testing.T) (*Store, string) {
		st := openStore(t)
		return st, queueChange(t, st, deletion(changedChannel, changedMessage))
	}
	await := func(st *Store, limit time.Duration, touches func(Affected) bool) bool {
		return AwaitChanges(context.Background(), st.DB, limit, touches)
	}

	t.Run("nothing waits", func(t *testing.T) {
		if !AwaitChanges(context.Background(), openStore(t).DB, long, func(Affected) bool { t.Error("asked although nothing waits"); return true }) {
			t.Error("held back")
		}
	})
	t.Run("another room", func(t *testing.T) {
		st, _ := setup(t)
		timed(t, true, long/4, func() bool { return await(st, long, quiet) })
	})
	t.Run("applied meanwhile", func(t *testing.T) {
		st, id := setup(t)
		time.AfterFunc(50*time.Millisecond, func() { _ = st.DB.AcknowledgeEvent("source-change", id) })
		timed(t, true, long/4, func() bool { return await(st, long, changed) })
	})
	t.Run("refused by the database meanwhile", func(t *testing.T) {
		st, id := setup(t)
		time.AfterFunc(50*time.Millisecond, func() { _ = st.DB.SuspendEvent("source-change", id) })
		timed(t, false, long/4, func() bool { return await(st, long, changed) })
	})
	t.Run("refused before", func(t *testing.T) {
		st, id := setup(t)
		if err := st.DB.SuspendEvent("source-change", id); err != nil {
			t.Fatal(err)
		}
		timed(t, false, long/4, func() bool { return await(st, long, changed) })
		timed(t, true, long/4, func() bool { return await(st, long, quiet) })
	})
	t.Run("not settled in time", func(t *testing.T) {
		st, _ := setup(t)
		timed(t, false, long/4, func() bool { return await(st, 50*time.Millisecond, changed) })
		timed(t, false, long/4, func() bool { return await(st, 0, changed) })
	})
	t.Run("a first look that takes long", func(t *testing.T) {
		st, _ := setup(t)
		timed(t, false, 1900*time.Millisecond, func() bool {
			return await(st, 1200*time.Millisecond, func(a Affected) bool { time.Sleep(time.Second); return changed(a) })
		})
	})
	t.Run("others are settled all the time", func(t *testing.T) {
		st, _ := setup(t)
		done := make(chan struct{})
		ended := make(chan struct{})
		go func() {
			defer close(ended)
			for {
				select {
				case <-done:
					return
				case <-time.After(20 * time.Millisecond):
					if id, err := st.DB.EnqueueEvent("capture", "another"); err == nil {
						_ = st.DB.AcknowledgeEvent("capture", id)
					}
				}
			}
		}()
		answered := make(chan bool, 1)
		go func() { answered <- await(st, 200*time.Millisecond, changed) }()
		select {
		case ok := <-answered:
			if ok {
				t.Error("may go on although its change still waits")
			}
		case <-time.After(long / 4):
			t.Error("every settled event starts the wait anew")
		}
		close(done)
		<-ended
	})
	t.Run("the reader gives up", func(t *testing.T) {
		st, _ := setup(t)
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(50*time.Millisecond, cancel)
		timed(t, false, long/4, func() bool { return AwaitChanges(ctx, st.DB, long, changed) })
	})
}

// A caller with a snapshot of its own asks on that one.
func TestAffectedByReadsTheCallersSnapshot(t *testing.T) {
	st := openStore(t)
	storeMessage(t, st, roomKey(changedChannel), changedMessage, map[string]string{roomKey(changedChannel): "archive"})
	tx, err := st.DB.Reader().BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if a := AffectedBy(tx, []WaitingChange{{Channel: changedChannel, Messages: []string{changedMessage}}}); !a.Rooms("archive") {
		t.Errorf("affected: %+v", a)
	}
	if a := AffectedBy(tx, nil); a.Anywhere() || a.Rooms() || a.Turns(roomKey(changedChannel)) || a.Guild(changedGuild) {
		t.Errorf("nothing waits, yet: %+v", a)
	}
}
