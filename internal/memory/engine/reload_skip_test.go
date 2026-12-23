package engine

import (
	"context"
	"slices"
	"testing"
	"time"

	"masamong/internal/memory/corpus"
	"masamong/internal/memory/leaves"
	"masamong/internal/memory/retrieval"
	"masamong/internal/memory/search"
	"masamong/internal/memory/store"
)

// longRoom stores 80 messages of one conversation two days ago (10 full leaves), indexed.
func longRoom(t *testing.T) (e *Engine, room string, now time.Time) {
	t.Helper()
	e, _ = newEngine(t, false)
	e.Settings.MessageVectors = true
	now = time.Now()
	e.Now = func() time.Time { return now }
	room = "discord:1:10"
	var batch []corpus.Observation
	for i := range 80 {
		o := obs(room, i, []string{"철수", "영희"}[i%2], "캠핑 이야기 가평 텐트 "+itoa(i), now.Add(-48*time.Hour+time.Duration(i)*time.Minute))
		o.NativeMessageID = "n" + itoa(i)
		batch = append(batch, o)
	}
	if _, err := e.Store.InsertObservations(batch, nil); err != nil {
		t.Fatal(err)
	}
	pass(t, e, room)
	if n := len(e.Index().Leaves); n != 10 {
		t.Fatalf("%d leaves to begin with", n)
	}
	return e, room, now
}

func pass(t *testing.T, e *Engine, rooms ...string) IndexReport {
	t.Helper()
	rep, err := e.IndexRooms(context.Background(), IndexOptions{Rooms: rooms, BudgetUSD: 1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func hits(t *testing.T, e *Engine, room string) int {
	t.Helper()
	res, err := e.Search(context.Background(), SearchRequest{Query: "캠핑 가평", Rooms: []string{room}, Ranking: retrieval.Hybrid, Intent: search.Intent{Kind: "other", Source: "none"}})
	if err != nil {
		t.Fatal(err)
	}
	return len(res.Hits)
}

// In a live channel the last leaf stays open and grows with every message. It is in no index, so the loaded one stays;
// when the leaf is full and embedded, the index is built again.
func TestAGrowingLastLeafDoesNotRebuildTheIndex(t *testing.T) {
	e, room, at := longRoom(t)
	now := at
	e.Now = func() time.Time { return now }
	loaded := e.Index()
	for i := range 8 {
		if ok, err := e.Capture(LiveMessage{GuildID: "1", ChannelID: "10", MessageID: "9" + itoa(i), AuthorID: "u", AuthorName: "철수",
			Content: "방금 한 이야기 " + itoa(i), At: now}); !ok || err != nil {
			t.Fatal(ok, err)
		}
		now = now.Add(time.Minute)
		rep := pass(t, e, room)
		full := i == 7
		if (e.Index() != loaded) != full || (rep.Reload != nil) != full || (rep.LeafVectors > 0) != full {
			t.Fatalf("message %d: index replaced %v, %d leaves embedded, report %+v", i+1, e.Index() != loaded, rep.LeafVectors, rep.Rooms)
		}
		if hits(t, e, room) == 0 {
			t.Fatalf("message %d: the room is not found any more", i+1)
		}
	}
	if n := len(e.Index().Leaves); n != 11 {
		t.Fatalf("%d leaves at the end", n)
	}
}

// Search hides a room from an edit on until the index knows it. When the resync after the edit failed, the next pass
// ends that, also when nothing searchable changed.
func TestAPassShowsARoomAgainWhoseResyncFailed(t *testing.T) {
	e, room, now := longRoom(t)
	if ok, err := e.Capture(LiveMessage{GuildID: "1", ChannelID: "10", MessageID: "open", AuthorID: "u", AuthorName: "철수", Content: "아직 열린 조각", At: now}); !ok || err != nil {
		t.Fatal(ok, err)
	}
	pass(t, e, room)
	if ok, err := e.Edit("open", "고친 말", now); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if n := hits(t, e, room); n != 0 {
		t.Fatalf("%d hits right after the edit: the room should be hidden until the index knows it", n)
	}
	loaded := e.Index()
	rep := pass(t, e, room)
	if rep.LeafVectors+rep.MessageVectors != 0 || rep.Rooms[0].Searchable != 0 {
		t.Fatalf("the edit touched something searchable, so this test proves nothing: %+v", rep)
	}
	if e.Index() == loaded || hits(t, e, room) == 0 {
		t.Fatalf("the room stays hidden (index replaced: %v)", e.Index() != loaded)
	}
}

// What was said in an indexed leaf and is edited or deleted leaves the index with the next pass, also when that pass has
// no money to embed anything.
func TestAPassTakesAnEditedLeafOutOfTheIndex(t *testing.T) {
	e, room, now := longRoom(t)
	indexed := func(id string) bool {
		return slices.ContainsFunc(e.Index().Leaves, func(l leaves.Leaf) bool {
			return slices.Contains(slices.Collect(e.Index().LeafObservations(l)), id)
		})
	}
	for i, change := range []func() (bool, error){
		func() (bool, error) { return e.Edit("n3", "전혀 다른 말", now) },
		func() (bool, error) { n, err := e.Delete([]string{"n40"}, now); return n > 0, err },
	} {
		id := room + "#" + []string{"3", "40"}[i]
		if !indexed(id) {
			t.Fatalf("%s is not in the index to begin with", id)
		}
		if ok, err := change(); !ok || err != nil {
			t.Fatal(i, ok, err)
		}
		if _, err := e.IndexRooms(context.Background(), IndexOptions{Rooms: []string{room}, BudgetUSD: 1e-12, Auto: &AutoLimits{SpentUSD: 1}}, nil); err != nil {
			t.Fatal(err)
		}
		if indexed(id) || len(e.Index().Leaves) == 0 {
			t.Fatalf("%s is still found, or the index is empty: %d leaves", id, len(e.Index().Leaves))
		}
	}
}

// A deletion moves the messages after it into other leaves. Those had vectors, so the index is stale even if the pass
// embeds nothing.
func TestSyncCountsTheSearchableLeavesItTouches(t *testing.T) {
	e, room, now := longRoom(t)
	sync := func() store.SyncStats {
		t.Helper()
		st, err := e.Store.SyncLeaves(room, e.Settings.Recipe, now, nil)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	if st := sync(); st.Searchable != 0 || st.New+st.Changed+st.Removed != 0 {
		t.Fatalf("nothing happened: %+v", st)
	}
	if ok, err := e.Capture(LiveMessage{GuildID: "1", ChannelID: "10", MessageID: "open", AuthorID: "u", AuthorName: "철수", Content: "열린 조각", At: now}); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if st := sync(); st.Searchable != 0 || st.New != 1 {
		t.Fatalf("a new open leaf is in no index: %+v", st)
	}
	if n, err := e.Delete([]string{"n40"}, now); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	// leaves 6 to 10 begin one message later now; the vector of the sixth went with the deletion itself
	if st := sync(); st.Searchable < 4 {
		t.Fatalf("the leaves after the deleted message are not counted: %+v", st)
	}
}
