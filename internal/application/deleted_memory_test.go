package application_test

import (
	"context"
	"testing"

	"masamong/internal/application"
	"masamong/internal/config"
	"masamong/internal/memory/engine"
	"masamong/internal/memory/store"
)

// The memory of a room can be deleted while answers in other rooms were made with it. Such an answer names the stored copy it
// read, and that copy is gone. A change of the message in Discord finds the answer all the same.

// deleteMemoryOf deletes what is stored of a channel of server g, as an operator does.
func deleteMemoryOf(t *testing.T, svc *application.Service, channel string) {
	t.Helper()
	room := engine.RoomKey("g", channel)
	if r := exec(svc, "memory.blocks.delete", map[string]any{"source_room": room, "confirm": room}); !r.OK {
		t.Fatalf("the memory of %s could not be deleted: %+v", channel, r.Error)
	}
}

// answerWith puts an answer into the conversation of channel b that says the words of a stored message of another channel.
func answerWith(t *testing.T, svc *application.Service, message, words string) {
	t.Helper()
	applyDoc(t, svc, func(d *config.Document) {
		d.Guilds["g"].Channels["b"] = config.ChannelPolicy{Respond: "mention", Attribution: "off"}
	})
	eng, err := svc.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	var copied string
	if err := svc.Store.Reader().QueryRow(`SELECT observation_id FROM memory_observations WHERE native_message_id=?`, message).Scan(&copied); err != nil {
		t.Fatal(err)
	}
	if err := eng.Store.AppendChatTurns("discord:g:b", []store.ChatTurn{{Role: "user", Content: "what did alice say?", NativeID: "asked", SpeakerID: "bob"},
		{Role: "assistant", Content: words, NativeID: "asked", SpeakerID: "bob", SourceIDs: []string{copied}}}, 40); err != nil {
		t.Fatal(err)
	}
}

func TestAWaitingDeletionFindsAnswersMadeWithDeletedMemory(t *testing.T) {
	t.Parallel()
	for name, channel := range map[string]string{"in a channel": "c", "in a thread": "t1"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, p := editSvc(t)
			svc.NoteThread("g", "t1", "c", false)
			postLine(t, svc, channel, "secret", "the old words")
			answerWith(t, svc, "secret", "the old words")
			allow := failDeletion(t, svc, channel, "secret")
			deleteMemoryOf(t, svc, channel)
			calls := p.calls()
			wantTurns(t, svc, map[string]bool{"b": false, channel: false, "elsewhere": true})
			allow()
			if r := exec(svc, "memory.changes.retry", nil); !r.OK || r.Output["applied"] != 1 {
				t.Fatalf("the retry: %+v %+v", r.Output, r.Error)
			}
			if err := svc.DrainRedactions(context.Background()); err != nil {
				t.Fatal(err)
			}
			wantTurns(t, svc, map[string]bool{"b": true, channel: true})
			if p.sawSince(calls, "the old words") {
				t.Error("the deleted words reached a model through the answer in the other room")
			}
		})
	}
}

func TestAChangeFindsAnswersMadeWithDeletedMemory(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"delete", "edit", "blank"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			svc, p := editSvc(t)
			postLine(t, svc, "c", "secret", "the old words")
			answerWith(t, svc, "secret", "the old words")
			deleteMemoryOf(t, svc, "c")
			wantTurns(t, svc, map[string]bool{"b": true})
			if !p.sawSince(0, "the old words") {
				t.Fatal("a turn in the other room does not read the answer before the change: this proves nothing")
			}
			changeSource(t, svc, change, "secret", "alice")
			calls := p.calls()
			if err := ask(svc, "b", "later"); err != nil {
				t.Fatal(err)
			}
			if p.sawSince(calls, "the old words") {
				t.Error("the words from before the change reached a model through the answer in the other room")
			}
		})
	}
}
