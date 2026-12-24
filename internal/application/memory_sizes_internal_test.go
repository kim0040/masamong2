package application

import (
	"database/sql"
	"testing"
	"time"

	"masamong/internal/config"
	"masamong/internal/memory/engine"
)

// sizedMemory stores two messages of a room and one leaf with a vector in the space search reads.
func sizedMemory(t *testing.T, s *Service) *engine.Engine {
	t.Helper()
	eng, err := s.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"1300000000000000001", "1300000000000000002"} {
		if _, err := eng.Capture(engine.LiveMessage{GuildID: "g", ChannelID: "c", MessageID: id, AuthorID: "alice", AuthorName: "Alice", Content: "message " + id, At: time.Now().Add(-48 * time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Store.WithWriter(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO memory_leaves(leaf_id, room, recipe, first_observation_id, observation_ids, n, body, body_hash, speakers, closed, embed_space, leaf_vec, updated_at)
			VALUES('l1', ?, ?, 'o1', '["o1"]', 1, 'body', 'h', '[]', 1, ?, x'0102', '')`, engine.RoomKey("g", "c"), eng.Settings.Recipe.Version(), eng.EmbedSpace()); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE memory_rooms SET active_recipe=?`, eng.Settings.Recipe.Version())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return eng
}

// The kept count is never older than what a person can have changed: a stored, edited or deleted message, a removed
// room and another embedding model show at once.
func TestMemorySizesFollowEveryChange(t *testing.T) {
	t.Parallel()
	s := privacyServiceEnv(t, map[string]string{"MASAMONG_OPENROUTER_KEY": "fixture-only"})
	eng := sizedMemory(t, s)
	look := func(what string, observations, embedded, inSpace int, counted bool) {
		t.Helper()
		before := s.memSizes.at.Add(-time.Second)
		s.memSizes.at = before // the clock of Windows can show the same time twice
		got, err := s.memorySizes(eng)
		if err != nil {
			t.Fatal(err)
		}
		if got.counts["observations"] != observations || got.counts["leaves_embedded"] != embedded || got.inSpace != inSpace {
			t.Fatalf("%s: %+v, want %d messages, %d leaves with a vector, %d in the space", what, got, observations, embedded, inSpace)
		}
		if again := !s.memSizes.at.Equal(before); again != counted {
			t.Fatalf("%s: counted again = %v, want %v", what, again, counted)
		}
	}
	speakers := func(what string, want int) {
		t.Helper()
		spans, err := s.roomSpans(eng)
		if err != nil || spans[engine.RoomKey("g", "c")].Speakers != want {
			t.Fatalf("%s: %+v %v, want %d speakers", what, spans, err, want)
		}
		if names := s.speakers(); len(names) != want { // the page that lists them
			t.Fatalf("%s: %+v, want %d names", what, names, want)
		}
	}
	look("first", 2, 1, 1, true)
	look("nothing changed", 2, 1, 1, false)
	speakers("first", 1)
	read, counted := s.spans.at, s.speakerList.at
	if speakers("nothing changed", 1); !s.spans.at.Equal(read) || !s.speakerList.at.Equal(counted) {
		t.Fatal("the rooms' spans or the names were read again though nothing changed")
	}
	if _, err := eng.Capture(engine.LiveMessage{GuildID: "g", ChannelID: "c", MessageID: "1300000000000000003", AuthorID: "bob", AuthorName: "Bob", Content: "third", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	look("a new message", 3, 1, 1, true)
	speakers("a new message", 2)
	s.MessagesDeleted("g", "c", []string{"1300000000000000003"})
	look("a deleted message", 2, 1, 1, true)
	speakers("a deleted message", 1)
	got, _ := s.memorySizes(eng)
	got.counts["observations"] = 99
	look("a caller changed its copy", 2, 1, 1, false)

	// another embedding model: nothing is searchable until the leaves are embedded again, and it is looked at anew each time
	awayConfig(t, s, func(d *config.Document) {
		m := d.Models["embed"]
		m.Model = "example/other-model"
		d.Models["embed"] = m
	})
	var err error
	if eng, err = s.MemoryEngine(); err != nil {
		t.Fatal(err)
	}
	look("another model", 2, 1, 0, true)
	look("another model, asked again", 2, 1, 0, true)
	if status, why := s.memoryDoctor(); status != "pending_index" || why != "embed_model_changed" {
		t.Fatalf("doctor: %s %s", status, why)
	}
	if list := bothAttention(t, s); !hasAttention(list, "embed_model_changed", "warn") {
		t.Fatalf("attention: %v", list)
	}
	if _, err := s.Store.DB.Exec(`UPDATE memory_leaves SET embed_space=?`, eng.EmbedSpace()); err != nil {
		t.Fatal(err)
	}
	look("embedded again", 2, 1, 1, true)
	if _, err := eng.Store.DeleteRoom(engine.RoomKey("g", "c")); err != nil {
		t.Fatal(err)
	}
	look("a removed room", 0, 0, 0, true)
}

// A block list reads the rooms once, however many channels have blocks attached: what it shows about them comes from
// that one read (the leaves are gone when the list is built).
func TestBlockListReadsTheRoomsOnce(t *testing.T) {
	t.Parallel()
	s := privacyServiceEnv(t, map[string]string{"MASAMONG_OPENROUTER_KEY": "fixture-only"})
	eng := sizedMemory(t, s)
	room := engine.RoomKey("g", "c")
	id := s.dbBlocks()[0].ID
	awayConfig(t, s, func(d *config.Document) {
		for _, c := range []string{"100100000000000401", "100100000000000402"} {
			d.Guilds[awayGuild].Channels[c] = config.ChannelPolicy{Respond: "mention", RAGView: config.MemoryView{Blocks: []string{id}}}
		}
	})
	src := s.readBlocks()
	if _, err := eng.Store.DB.DB.Exec(`DROP TABLE memory_leaves`); err != nil {
		t.Fatal(err)
	}
	var shown map[string]any
	for _, b := range s.mergedBlocks(src) {
		if b["source_room"] == room {
			shown = b
		}
	}
	if shown == nil || shown["message_count"] != 2 || shown["embedded"] != 1 || len(shown["channels"].([]map[string]any)) != 2 {
		t.Fatalf("block: %v", shown)
	}
	attached := 0
	for _, c := range s.channelDirectory(src) {
		for _, a := range c["attached"].([]map[string]any) {
			if a["stale"] != false || a["source_room"] != room {
				t.Fatalf("channel: %v", c)
			}
			attached++
		}
	}
	if attached != 2 {
		t.Fatalf("%d channels show the attached block", attached)
	}
}
