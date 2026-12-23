package engine

import (
	"context"
	"reflect"
	"slices"
	"testing"
	"time"

	"masamong/internal/memory/retrieval"
	"masamong/internal/memory/search"
)

// anotherValue changes a field to any other value of its kind.
func anotherValue(t *testing.T, name string, v reflect.Value) {
	t.Helper()
	switch x := v.Addr().Interface().(type) {
	case *string:
		*x += "x"
	case *int:
		*x++
	case *bool:
		*x = !*x
	case *time.Duration:
		*x += time.Second
	case *[]string:
		*x = append(slices.Clone(*x), "x")
	case **time.Location:
		*x = time.FixedZone("x", 3600)
	default:
		for i := range v.NumField() {
			if v.Field(i).Kind() == reflect.Int {
				v.Field(i).SetInt(v.Field(i).Int() + 1)
				return
			}
		}
		t.Fatalf("the test cannot change %s", name)
	}
}

// Another answer model keeps the loaded index. Every setting a rebuild reads leads to one, and those that are listed as
// not read make the same index.
func TestOnlyWhatAnIndexIsBuiltFromBuildsItAgain(t *testing.T) {
	e, _ := newEngine(t, true)
	e.Settings.MessageVectors = true
	seed(t, e)
	if _, err := e.IndexRooms(context.Background(), IndexOptions{BudgetUSD: 1}, nil); err != nil {
		t.Fatal(err)
	}
	if ix := e.Index(); len(ix.Leaves) == 0 || ix.SummaryVecs.Rows() == 0 || ix.MsgVecs.Rows() == 0 {
		t.Fatal("the index has not every part")
	}
	free, seen := 0, 0
	for _, part := range []any{Models{}, Settings{}} {
		typ := reflect.TypeOf(part)
		for i := range typ.NumField() {
			name := typ.Field(i).Name
			old := New(e.Store, e.LLM, e.Models, e.Settings)
			if _, err := old.Reload(); err != nil {
				t.Fatal(err)
			}
			in := inputs{old.Models, old.Settings}
			anotherValue(t, name, reflect.ValueOf(&in).Elem().FieldByName(typ.Name()).Field(i))
			next := New(e.Store, e.LLM, in.Models, in.Settings)
			rebuild := next.Replace(old)
			seen++
			if !slices.Contains(notBuiltFrom, name) {
				if !rebuild {
					t.Errorf("%s changed, and the index stays as it was", name)
				}
				continue
			}
			free++
			was := old.Index()
			if rebuild || next.Index() != was {
				t.Errorf("%s changed, and the index is built again (%v) or gone (%v)", name, rebuild, next.Index() == nil)
				continue
			}
			if _, err := next.Reload(); err != nil {
				t.Fatal(err)
			}
			a, b := reflect.ValueOf(was).Elem(), reflect.ValueOf(next.Index()).Elem()
			for i := range a.NumField() {
				if f := a.Type().Field(i); f.IsExported() && !reflect.DeepEqual(a.Field(i).Interface(), b.Field(i).Interface()) {
					t.Errorf("a rebuild with another %s makes another index: %s differs", name, f.Name)
				}
			}
		}
	}
	if free != len(notBuiltFrom) {
		t.Fatalf("%d of the %d listed fields exist (of %d)", free, len(notBuiltFrom), seen)
	}
}

// A pass still runs on the engine that a config change replaces. What it stored is found with the new engine, wherever
// its rebuild was, and the index in use stays open.
func TestAPassOfAReplacedEngineIsFound(t *testing.T) {
	defer func(d time.Duration) { closeDelay = d }(closeDelay)
	closeDelay = 10 * time.Millisecond
	const room = "discord:1:10"
	for _, stage := range []string{"start", "messages", "vectors", "read", "build", "after"} {
		t.Run(stage, func(t *testing.T) {
			e, _ := newEngine(t, false)
			seed(t, e)
			if _, err := e.IndexRooms(context.Background(), IndexOptions{BudgetUSD: 1}, nil); err != nil {
				t.Fatal(err)
			}
			seedLeaves(t, e, room, 100, 2, 24*time.Hour)
			next := New(e.Store, e.LLM, e.Models, e.Settings)
			replaced := false
			hook := func(h *Engine, at string) {
				if h == e && at == stage && !replaced {
					replaced = true
					if next.Replace(e) {
						t.Error("nothing changed, and the index is built again")
					}
				}
			}
			reloadStageHook.Store(&hook)
			defer reloadStageHook.Store(nil)
			rep, err := e.IndexRooms(context.Background(), IndexOptions{BudgetUSD: 1}, nil)
			if err != nil || rep.LeafVectors == 0 || rep.Reload == nil {
				t.Fatalf("%+v %v", rep, err)
			}
			if stage == "after" {
				next.Replace(e)
			} else if !replaced {
				t.Fatalf("no stage %s", stage)
			}
			time.Sleep(5 * closeDelay)
			res, err := next.Search(context.Background(), SearchRequest{Query: "807번째 캠핑 이야기", Rooms: []string{room}, Ranking: retrieval.Hybrid, Intent: search.Intent{Kind: "other", Source: "none"}})
			if err != nil || !slices.ContainsFunc(res.Hits, func(h search.Hit) bool { return h.DocID == leafOf(t, next, "807번째") }) {
				t.Fatalf("what the pass stored is not found: %v %+v", err, res.Hits)
			}
		})
	}
}

func leafOf(t *testing.T, e *Engine, text string) string {
	t.Helper()
	var id string
	if err := e.Store.DB.DB.QueryRow(`SELECT leaf_id FROM memory_leaves WHERE instr(body,?)>0`, text).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// Whoever still holds the old engine tells the new one: a message to index, a message that was deleted, a room to cut.
func TestAReplacedEnginePassesOnWhatItLearns(t *testing.T) {
	const room = "discord:1:10"
	old, _ := newEngine(t, false)
	seed(t, old)
	if _, err := old.IndexRooms(context.Background(), IndexOptions{BudgetUSD: 1}, nil); err != nil {
		t.Fatal(err)
	}
	var queued []string
	next := New(old.Store, old.LLM, old.Models, old.Settings)
	for _, e := range []*Engine{old, next} {
		e.OnDirty = func(room string) { queued = append(queued, room) }
	}
	old.MarkDirty("before")
	next.Replace(old)
	for _, id := range []string{"new1", "new2"} {
		if ok, err := old.Capture(LiveMessage{GuildID: "1", ChannelID: "77", MessageID: id, AuthorID: "u", AuthorName: "철수", Content: "새 말", At: time.Now()}); !ok || err != nil {
			t.Fatal(ok, err)
		}
	}
	old.MarkDirty("after")
	if got, want := next.QueuedRooms(), []string{"after", "before", "discord:1:77"}; !slices.Equal(got, want) || !slices.Equal(old.QueuedRooms(), want) {
		t.Fatalf("the engine in use has %v, the old one says %v; want %v", got, old.QueuedRooms(), want)
	}
	if !slices.Equal(queued, []string{"discord:1:77"}) {
		t.Fatalf("recorded %v", queued)
	}

	find := func(e *Engine) int {
		t.Helper()
		res, err := e.Search(context.Background(), SearchRequest{Query: "캠핑 어디로 가", Rooms: []string{room}, Ranking: retrieval.Hybrid, Intent: search.Intent{Kind: "other", Source: "none"}})
		if err != nil {
			t.Fatal(err)
		}
		return len(res.Hits)
	}
	if find(old) == 0 || find(next) == 0 {
		t.Fatal("nothing is found to begin with")
	}
	if n, err := old.DeleteObservations(context.Background(), []string{room + "#0"}, time.Now()); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	if find(old) != 0 || find(next) != 0 {
		t.Fatal("a room with a deleted message is searched before it is cut again")
	}
	if len(next.dropRevised([]search.Hit{{Room: room}})) != 0 {
		t.Fatal("a search that was under way in the new engine still shows it")
	}
	was := next.Index()
	if err := old.Resync([]string{room}); err != nil {
		t.Fatal(err)
	}
	if next.Index() == was || next.Index().RoomRevisions[room] <= was.RoomRevisions[room] {
		t.Fatal("the room was not cut for the engine in use")
	}
}

// The first index is still being built when the settings change: the engine in use gets it, once.
func TestAReplacedEngineLoadsForTheNext(t *testing.T) {
	old := restarted(t)
	next := New(old.Store, old.LLM, old.Models, old.Settings)
	builds := 0
	hook := func(h *Engine, at string) {
		if h == old && at == "build" && next.Replace(old) {
			t.Error("there was no index to build again")
		}
		if h == next && at == "start" {
			builds++
		}
	}
	reloadStageHook.Store(&hook)
	defer reloadStageHook.Store(nil)
	if err := old.EnsureLoaded(); err != nil {
		t.Fatal(err)
	}
	if next.Index() == nil || builds != 1 {
		t.Fatalf("the engine in use has an index: %v, after %d builds", next.Index() != nil, builds)
	}
}

// An index whose rebuild after a changed setting failed is built by the next pass, although nothing new was said.
func TestAnIndexWithOldSettingsIsBuiltByTheNextPass(t *testing.T) {
	old, _ := newEngine(t, false)
	seed(t, old)
	if _, err := old.IndexRooms(context.Background(), IndexOptions{BudgetUSD: 1}, nil); err != nil {
		t.Fatal(err)
	}
	s := old.Settings
	s.Search.TopK++
	next := New(old.Store, old.LLM, old.Models, s)
	if !next.Replace(old) || next.Index() != old.Index() {
		t.Fatal("the old index does not serve until the new one is built")
	}
	third := New(old.Store, old.LLM, Models{Embed: old.Models.Embed, Rerank: "another"}, s)
	if !third.Replace(next) {
		t.Fatal("the third engine takes the index for one of its own settings")
	}
	for _, want := range []bool{true, false} {
		rep, err := third.IndexRooms(context.Background(), IndexOptions{BudgetUSD: 1}, nil)
		if err != nil || (rep.Reload != nil) != want {
			t.Fatalf("rebuilt: %v, want %v (%v)", rep.Reload != nil, want, err)
		}
	}
	if third.Index().Cfg.TopK != s.Search.TopK {
		t.Fatal("the index still has the old settings")
	}
}
