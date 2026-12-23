package engine

import (
	"errors"
	"slices"
	"testing"
	"time"

	"masamong/internal/memory/corpus"
	"masamong/internal/memory/store"
)

func exec(t *testing.T, e *Engine, stmts ...string) {
	t.Helper()
	for _, q := range stmts {
		if _, err := e.Store.DB.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
}

// Somebody speaks in the room at the moment its leaves are cut. The sync starts again by itself; the caller, and so the
// log, never hears of it.
func TestResyncStartsAgainWhenSomebodySpeaks(t *testing.T) {
	e, room, now := longRoom(t)
	// as long as there is something to count, a message arrives right after a sync began
	exec(t, e, `CREATE TABLE speaks(n INTEGER)`, `INSERT INTO speaks VALUES(0)`,
		`CREATE TRIGGER speak AFTER UPDATE OF valid ON memory_leaf_sync WHEN NEW.valid=0 AND (SELECT n FROM speaks)>0
		 BEGIN UPDATE speaks SET n=n-1; UPDATE memory_rooms SET revision=revision+1 WHERE room=NEW.room; END`)
	if ok, err := e.Edit("n3", "전혀 다른 말", now); !ok || err != nil {
		t.Fatal(ok, err)
	}
	exec(t, e, `UPDATE speaks SET n=3`)
	if _, err := e.Store.SyncLeaves(room, e.Settings.Recipe, now, nil); !errors.Is(err, store.ErrSourceChanged) {
		t.Fatalf("the conflict does not happen, so this test proves nothing: %v", err)
	}
	var left int
	if err := e.Store.DB.DB.QueryRow(`SELECT n FROM speaks`).Scan(&left); err != nil || left != 2 {
		t.Fatalf("%d conflicts left for the resync, want 2; %v", left, err)
	}
	if err := e.Resync([]string{room}); err != nil {
		t.Fatal(err)
	}
	if err := e.Store.DB.DB.QueryRow(`SELECT n FROM speaks`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("%d conflicts left, %v", left, err)
	}
	if hits(t, e, room) == 0 {
		t.Fatal("the room is hidden after its resync")
	}
}

// One room that cannot be cut neither holds back the others nor stays hidden itself. Only the leaf with the edited
// message is missing, and the room waits for the next pass.
func TestResyncOfABrokenRoomLeavesTheOthersAlone(t *testing.T) {
	e, broken, now := longRoom(t)
	const fine = "discord:1:20"
	var batch []corpus.Observation
	for i := range 80 {
		o := obs(fine, i, "민수", "캠핑 가평 다른 방 "+itoa(i), now.Add(-48*time.Hour+time.Duration(i)*time.Minute))
		o.NativeMessageID = "m" + itoa(i)
		batch = append(batch, o)
	}
	if _, err := e.Store.InsertObservations(batch, nil); err != nil {
		t.Fatal(err)
	}
	pass(t, e, broken, fine)
	exec(t, e, `CREATE TRIGGER broken BEFORE UPDATE ON memory_leaves WHEN NEW.room='`+broken+`' AND NEW.body<>'' BEGIN SELECT RAISE(ABORT, 'broken row'); END`)
	for _, id := range []string{"n3", "m3"} {
		if ok, err := e.Edit(id, "전혀 다른 말", now); !ok || err != nil {
			t.Fatal(id, ok, err)
		}
	}
	if hits(t, e, broken)+hits(t, e, fine) != 0 {
		t.Fatal("both rooms should be hidden until the resync")
	}
	_ = e.DirtyRooms()
	var failed *ResyncError
	if err := e.Resync([]string{broken, fine}); !errors.As(err, &failed) || !slices.Equal(failed.Rooms, []string{broken}) {
		t.Fatalf("want an error that names the broken room only: %v", err)
	}
	if hits(t, e, broken) == 0 || hits(t, e, fine) == 0 {
		t.Fatalf("hits: %d in the broken room, %d in the other", hits(t, e, broken), hits(t, e, fine))
	}
	for _, l := range e.Index().Leaves {
		if ids := slices.Collect(e.Index().LeafObservations(l)); slices.Contains(ids, broken+"#3") || slices.Contains(ids, fine+"#3") {
			t.Fatal("the leaf with the edited message is still searched")
		}
	}
	if q := e.QueuedRooms(); !slices.Equal(q, []string{broken}) {
		t.Fatalf("queued for the next pass: %v", q)
	}
	// tried again with nothing new: the index is current, so it is not built again
	loaded := e.Index()
	if err := e.Resync([]string{broken}); !errors.As(err, &failed) || e.Index() != loaded {
		t.Fatalf("a try that changed nothing built the index again (%v)", err)
	}
	exec(t, e, `DROP TRIGGER broken`)
	if err := e.Resync([]string{broken}); err != nil {
		t.Fatal(err)
	}
	if rep := pass(t, e, broken, fine); rep.LeafVectors != 2 || len(e.Index().Leaves) != 20 {
		t.Fatalf("%d leaves embedded again, %d searchable", rep.LeafVectors, len(e.Index().Leaves))
	}
}
