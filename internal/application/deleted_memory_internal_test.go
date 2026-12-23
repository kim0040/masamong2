package application

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"masamong/internal/action"
	"masamong/internal/memory/engine"
	"masamong/internal/memory/search"
	"masamong/internal/memory/store"
	"masamong/internal/testutil"
)

// A change names the stored copy of its message whether it is there or not: the copy can be gone with the memory of its room,
// and something made with it is not.

// copyOf is the name of the stored copy of a message.
func copyOf(t *testing.T, s *Service, message string) string {
	t.Helper()
	var id string
	if err := s.Store.Reader().QueryRow(`SELECT observation_id FROM memory_observations WHERE native_message_id=?`, message).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func deleteBlockOf(t *testing.T, s *Service, room string) {
	t.Helper()
	r := s.Execute(context.Background(), action.Request{Action: "memory.blocks.delete", Input: testutil.MustJSON(t, map[string]any{"source_room": room, "confirm": room})})
	if !r.OK {
		t.Fatalf("the memory of %s could not be deleted: %+v", room, r.Error)
	}
}

// The capture and a change use one rule for the name: in a channel, in a thread (a room of its own) and in a direct message.
func TestAChangeNamesTheCopyTheCaptureMade(t *testing.T) {
	t.Parallel()
	s := hookedService(t, nil)
	e, err := s.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	for i, room := range []struct{ guild, channel string }{{"100100000000000201", "100100000000000301"}, {"100100000000000201", "100100000000000302"}, {"", "100100000000000303"}} {
		message := fmt.Sprint("10010000000000040", i)
		if ok, err := e.Capture(engine.LiveMessage{GuildID: room.guild, ChannelID: room.channel, MessageID: message, AuthorID: "alice", Content: "words", At: time.Now()}); err != nil || !ok {
			t.Fatalf("not stored: %v", err)
		}
		if got, want := store.LiveCopies(room.guild, room.channel, []string{message}), []string{copyOf(t, s, message)}; !slices.Equal(got, want) {
			t.Errorf("a change in %+v looks for %v, the copy is %v", room, got, want)
		}
	}
}

// The console's turn history notes the message beside its copy (copySources), and goes on being found by it.
func TestTheTurnHistoryLosesWordsOfDeletedMemory(t *testing.T) {
	t.Parallel()
	s := hookedService(t, quickRetries(time.Hour))
	storeLine(t, s, "secret", "the old words")
	found := copyOf(t, s, "secret")
	s.recordTurn(TurnRecord{ID: "turn-found", GuildID: "g", ChannelID: "b", SpeakerID: "bob", Body: map[string]any{"message": "a question", "answer": "the old words",
		"hits": hitBrief([]search.Hit{{Rank: 1, DocID: "leaf", Excerpt: "the old words", ObservationIDs: []string{found}, VisibleObservationIDs: []string{found}}})}})
	history := func() (shown bool, text string) {
		r := s.Execute(context.Background(), action.Request{Action: "turns.get", Input: []byte(`{"id":"turn-found"}`)})
		return r.OK, fmt.Sprint(r.Output)
	}
	allow := refuseJobs(t, s)
	deleteBlockOf(t, s, "discord:g:c")
	if shown, text := history(); !shown || !strings.Contains(text, "the old words") {
		t.Fatalf("the turn before the change: %v %s", shown, text)
	}
	if err := s.MessagesDeleted("g", "c", []string{"secret"}); err == nil {
		t.Fatal("the database was to refuse the deletion")
	}
	if shown, _ := history(); shown {
		t.Error("the turn that found the message is shown while its deletion waits")
	}
	allow()
	if r := s.Execute(context.Background(), action.Request{Action: "memory.changes.retry"}); !r.OK || r.Output["applied"] != 1 {
		t.Fatalf("the retry: %+v %+v", r.Output, r.Error)
	}
	applied(t, s)
	if shown, text := history(); !shown || strings.Contains(text, "the old words") {
		t.Errorf("the turn after the deletion: %v %s", shown, text)
	}
}

// Most messages people delete were never stored: a bot's, or in a channel without capture. Nothing that is kept changes for them.
func TestAChangeOfAMessageThatWasNeverStoredChangesNothing(t *testing.T) {
	t.Parallel()
	s := hookedService(t, nil)
	e, err := s.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	for i := range 12 {
		storeLine(t, s, fmt.Sprint("line-", i), fmt.Sprintf("a line with words of its own, number %d", i))
	}
	if err := e.Resync([]string{"discord:g:c"}); err != nil {
		t.Fatal(err)
	}
	read := copyOf(t, s, "line-3")
	if err := e.Store.AppendChatTurns("discord:g:b", []store.ChatTurn{{Role: "assistant", Content: "a reply", NativeID: "asked", SpeakerID: "bob", SourceIDs: []string{read}}}, 40); err != nil {
		t.Fatal(err)
	}
	s.recordTurn(TurnRecord{ID: "turn-b", GuildID: "g", ChannelID: "b", SpeakerID: "bob", Body: map[string]any{"message": "a question", "answer": "a reply",
		"hits": hitBrief([]search.Hit{{Rank: 1, DocID: "leaf", Excerpt: "a line", ObservationIDs: []string{read}, VisibleObservationIDs: []string{read}}})}})
	kept := func() []string {
		t.Helper()
		var out []string
		for _, q := range []string{`SELECT 'message',observation_id,content||deleted_at||edited_at FROM memory_observations`, `SELECT 'leaf',leaf_id,body||observation_ids FROM memory_leaves`,
			`SELECT 'chat',id,content FROM chat_turns`, `SELECT 'turn',id,body FROM turn_log`, `SELECT 'reference',source_id,holder_kind||holder_id FROM evidence_refs`} {
			rows, err := s.Store.Reader().Query(q + ` ORDER BY 2,3`)
			if err != nil {
				t.Fatal(err)
			}
			for rows.Next() {
				var kind, id, rest string
				if err := rows.Scan(&kind, &id, &rest); err != nil {
					t.Fatal(err)
				}
				out = append(out, kind+" "+id+" "+rest)
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			rows.Close()
		}
		return out
	}
	before := kept()
	if !slices.ContainsFunc(before, func(row string) bool { return strings.HasPrefix(row, "leaf ") }) {
		t.Fatal("the room has no leaves: this proves less than it says")
	}
	if err := s.MessagesDeleted("g", "c", []string{"never", "never-either"}); err != nil {
		t.Fatal(err)
	}
	if err := s.MessagesDeleted("g", "without-capture", []string{"never-there"}); err != nil {
		t.Fatal(err)
	}
	if err := s.MessageEdited("g", "c", "never-edited", "other words", time.Now()); err != nil {
		t.Fatal(err)
	}
	applied(t, s)
	if after := kept(); !slices.Equal(before, after) {
		t.Errorf("before:\n%s\nafter:\n%s", strings.Join(before, "\n"), strings.Join(after, "\n"))
	}
}
