package application

import (
	"testing"
	"time"

	"masamong/internal/memory/engine"
)

// An edit and a deletion look for what was built on the old words in the leaves of the message's own room. The other
// room's leaf cannot be read here: a pass over every leaf, which held the only writer for most of a second in a large
// memory, trips over it.
func TestAChangedMessageIsLookedForInItsOwnRoom(t *testing.T) {
	t.Parallel()
	s := privacyServiceEnv(t, map[string]string{"MASAMONG_OPENROUTER_KEY": "fixture-only"})
	eng := sizedMemory(t, s)
	room := engine.RoomKey("g", "c")
	leaf := func(id, room, observations string) {
		t.Helper()
		if _, err := s.Store.DB.Exec(`INSERT INTO memory_leaves(leaf_id, room, recipe, first_observation_id, observation_ids, n, body, body_hash, speakers, closed, updated_at)
			VALUES(?, ?, ?, 'o', ?, 1, 'old words', ?, '[]', 1, '')`, id, room, eng.Settings.Recipe.Version(), observations, id); err != nil {
			t.Fatal(err)
		}
	}
	ids := []string{"1300000000000000001", "1300000000000000002"}
	for _, id := range ids {
		var observation string
		if err := s.Store.DB.QueryRow(`SELECT observation_id FROM memory_observations WHERE native_message_id=?`, id).Scan(&observation); err != nil {
			t.Fatal(err)
		}
		leaf("on-"+id, room, `["`+observation+`"]`)
	}
	leaf("unreadable", engine.RoomKey("g", "other"), "no list")
	if err := s.MessageEdited("g", "c", ids[0], "new words", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.MessagesDeleted("g", "c", ids[1:]); err != nil {
		t.Fatal(err)
	}
	if err := s.DrainRedactions(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		var body string
		if err := s.Store.DB.QueryRow(`SELECT body FROM memory_leaves WHERE leaf_id=?`, "on-"+id).Scan(&body); err != nil || body != "" {
			t.Fatalf("the leaf on %s still says %q (%v)", id, body, err)
		}
	}
}
