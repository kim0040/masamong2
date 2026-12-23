package application

import (
	"strings"
	"testing"
	"time"

	"masamong/internal/memory/engine"
)

// The record of an answer says about each piece of memory it used whether it can still be corrected, and shows what the
// operator said about it before.
func TestATurnShowsWhatCanBeDoneAboutItsMemories(t *testing.T) {
	t.Parallel()
	s := privacyService(t)
	eng, err := s.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	for _, room := range []string{"c", "d"} {
		if _, err := eng.Capture(engine.LiveMessage{GuildID: "g", ChannelID: room, MessageID: "m-" + room, AuthorID: "alice", AuthorName: "Alice", Content: "a trip to the lake, said in " + room, At: time.Now().Add(-time.Hour)}); err != nil {
			t.Fatal(err)
		}
		if _, err := eng.Store.SyncLeaves("discord:g:"+room, eng.Settings.Recipe, time.Now(), nil); err != nil {
			t.Fatal(err)
		}
	}
	piece := func(room string) (id string) {
		t.Helper()
		if err := s.Store.DB.QueryRow(`SELECT leaf_id FROM memory_leaves WHERE room=?`, "discord:g:"+room).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	plain, corrected, gone := piece("c"), piece("d"), strings.Repeat("0", 24)
	s.recordTurn(TurnRecord{ID: "t1", GuildID: "g", ChannelID: "c", Outcome: "answered", Hits: 3, Body: map[string]any{"answer": "a",
		"hits": []map[string]any{{"rank": 1, "doc_id": plain}, {"rank": 2, "doc_id": corrected}, {"rank": 3, "doc_id": gone}}}})
	if r := markCall(s, "memory.review", map[string]any{"leaf_id": corrected, "kind": "correct", "note": "It was a Sunday."}); !r.OK {
		t.Fatal(r.Error)
	}
	if r := markCall(s, "memory.review", map[string]any{"leaf_id": gone, "kind": "correct", "note": "x"}); r.OK || r.Error.MessageKey != "memory.piece_gone" {
		t.Fatalf("a correction of a piece that is not there: %+v", r.Error)
	}
	hits, _ := markCall(s, "turns.get", map[string]any{"id": "t1"}).Output["turn"].(TurnRecord).Body["hits"].([]any)
	if len(hits) != 3 {
		t.Fatalf("hits %v", hits)
	}
	first, second, third := hits[0].(map[string]any), hits[1].(map[string]any), hits[2].(map[string]any)
	if first["gone"] != nil || first["review"] != nil {
		t.Errorf("a piece nobody said anything about: %v", first)
	}
	if review, _ := second["review"].(map[string]any); review["kind"] != "correct" || review["note"] != "It was a Sunday." || second["gone"] != nil {
		t.Errorf("a corrected piece: %v", second)
	}
	if third["gone"] != true {
		t.Errorf("a piece that is not there any more: %v", third)
	}
}
