package engine

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"masamong/internal/memory/corpus"
	"masamong/internal/memory/retrieval"
	"masamong/internal/memory/search"
	"masamong/internal/providers/openai"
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
// its rebuild was, after one more build and not two, and the index in use stays open.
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
			var builds atomic.Int32
			owner := make(chan error, 1) // the build that the owner starts when it is told to
			hook := func(h *Engine, at string) {
				if h == next && at == "start" {
					builds.Add(1)
				}
				if h == e && at == stage && !replaced {
					replaced = true
					if !next.Replace(e) {
						t.Error("the index that goes along does not hold what the pass stored, and nobody is told")
					}
					go func() { _, err := next.Refresh(); owner <- err }()
				}
			}
			reloadStageHook.Store(&hook)
			defer reloadStageHook.Store(nil)
			rep, err := e.IndexRooms(context.Background(), IndexOptions{BudgetUSD: 1}, nil)
			if err != nil || rep.LeafVectors == 0 {
				t.Fatalf("%+v %v", rep, err)
			}
			if stage == "after" {
				if next.Replace(e) {
					t.Fatal("the pass built its index, and the next engine has to build it again")
				}
			} else if err := <-owner; !replaced || err != nil || builds.Load() != 1 {
				t.Fatalf("replaced at %s: %v, then %d builds, %v", stage, replaced, builds.Load(), err)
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

// The owner of the engines records a queued room under a lock of its own, and holds that lock while it asks the engine
// for its queue. So an engine that is being replaced must not keep its queue closed while it calls the owner.
func TestAReplacementDoesNotHoldTheQueueWhileItCallsTheOwner(t *testing.T) {
	old, _ := newEngine(t, false)
	seed(t, old)
	if _, err := old.IndexRooms(context.Background(), IndexOptions{BudgetUSD: 1}, nil); err != nil {
		t.Fatal(err)
	}
	s := old.Settings
	s.Recipe.GapMinutes++
	next := New(old.Store, old.LLM, old.Models, s)
	var recorded []string
	next.OnDirty = func(room string) {
		if !slices.Contains(old.QueuedRooms(), room) {
			t.Errorf("%s is recorded and not queued", room)
		}
		recorded = append(recorded, room)
	}
	done := make(chan bool, 1)
	go func() { done <- next.Replace(old) }()
	select {
	case rebuild := <-done:
		if want := []string{"discord:1:10", "discord:1:99"}; !rebuild || !slices.Equal(recorded, want) {
			t.Fatalf("rebuild %v, recorded %v, want %v", rebuild, recorded, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the replacement waits for the owner, who waits for the replacement")
	}
}

// An answer of the old embedding model that arrives after the change is thrown away: the leaf has the vector of the new
// model by then, and a leaf holds one.
func TestALateAnswerDoesNotReplaceTheNewModelsVectors(t *testing.T) {
	const room = "discord:1:10"
	for _, late := range []string{"leaf", "summary", "message"} {
		t.Run(late, func(t *testing.T) {
			old, fp := newEngine(t, late == "summary")
			old.Settings.MessageVectors = late == "message"
			seedLeaves(t, old, room, 0, 1, 24*time.Hour)
			asked, answer := make(chan struct{}), make(chan struct{})
			var once atomic.Bool
			hook := func(model string, texts []string) {
				is := map[string]bool{"leaf": len(texts) == 1 && len([]rune(texts[0])) > 60, "summary": texts[0] == "요약: 약속 잡은 대화", "message": len(texts) > 1}
				if model == "fake-embed" && is[late] && once.CompareAndSwap(false, true) {
					close(asked)
					<-answer
				}
			}
			fp.embedHook.Store(&hook)
			ended := make(chan IndexReport, 1)
			go func() {
				rep, err := old.IndexRooms(context.Background(), IndexOptions{Rooms: []string{room}}, nil)
				if err != nil {
					t.Error(err)
				}
				ended <- rep
			}()
			<-asked
			m := old.Models
			m.Embed = "new-embed"
			next := New(old.Store, old.LLM, m, old.Settings)
			next.Replace(old)
			if rep, err := next.IndexRooms(context.Background(), IndexOptions{Rooms: []string{room}}, nil); err != nil || rep.LeafVectors != 1 || rep.StoppedBy != "" {
				t.Fatalf("%+v %v", rep, err)
			}
			want := next.Index()
			if len(want.Leaves) != 1 || late == "summary" && want.SummaryVecs.Rows() != 1 || late == "message" && want.MsgVecs.Rows() == 0 {
				t.Fatal("the new model's index is not whole to begin with")
			}
			close(answer)
			if rep := <-ended; rep.StoppedBy != "cancelled" {
				t.Fatalf("the old pass goes on paying: %+v", rep)
			}
			if _, err := next.Reload(); err != nil {
				t.Fatal(err)
			}
			got := next.Index()
			if len(got.Leaves) != 1 || got.SummaryVecs.Rows() != want.SummaryVecs.Rows() || got.MsgVecs.Rows() != want.MsgVecs.Rows() {
				t.Fatalf("%d pieces, %d summaries and %d messages are left of %d, %d and %d", len(got.Leaves), got.SummaryVecs.Rows(), got.MsgVecs.Rows(),
					len(want.Leaves), want.SummaryVecs.Rows(), want.MsgVecs.Rows())
			}
		})
	}
}

// A run that goes on after the embedding model was changed, or message vectors were switched off, sends no more requests
// for vectors that nobody will use.
func TestVectorsOfNoUseAreNotPaidFor(t *testing.T) {
	const summary = "요약: 약속 잡은 대화"
	for _, kind := range []string{"leaf", "summary", "message"} {
		t.Run(kind, func(t *testing.T) {
			old, fp := newEngine(t, kind == "summary")
			old.Settings.MessageVectors, old.Settings.Workers = kind == "message", 1
			if kind == "leaf" {
				old.Settings.EmbedBatch = 1
			}
			seedLeaves(t, old, "discord:1:10", 0, 12, 24*time.Hour) // 96 messages, three requests
			m, s := old.Models, old.Settings
			if kind == "message" {
				s.MessageVectors = false
			} else {
				m.Embed = "new-embed"
			}
			next := New(old.Store, old.LLM, m, s)
			of := func(texts []string) string {
				switch {
				case texts[0] == summary:
					return "summary"
				case len([]rune(texts[0])) > 60:
					return "leaf"
				}
				return "message"
			}
			requests := 0
			hook := func(_ string, texts []string) {
				if of(texts) != kind {
					return
				}
				if requests++; requests == 1 {
					next.Replace(old)
				}
			}
			fp.embedHook.Store(&hook)
			rep, err := old.IndexRooms(context.Background(), IndexOptions{}, nil)
			if err != nil || rep.StoppedBy != "cancelled" || requests != 1 || fp.chatCalls.Load() > 1 {
				t.Fatalf("%d requests and %d summaries, %+v %v", requests, fp.chatCalls.Load(), rep, err)
			}
			if kind == "message" && (rep.LeafVectors != 12 || len(next.Index().Leaves) != 12) {
				t.Fatalf("the pieces of the same run are not found: %+v", rep)
			}
		})
	}
}

// A count (a dry run) gives a leaf the vector that another leaf of the same text has, and builds no index.
func TestWhatACountStoredIsFoundWithTheNextBuild(t *testing.T) {
	const room = "discord:1:10"
	e, _ := newEngine(t, false)
	start := time.Now().Add(-48 * time.Hour)
	var twice []corpus.Observation
	for i := range 16 {
		twice = append(twice, obs(room, i, []string{"철수", "영희"}[i%2], []string{"가평 캠핑", "고기는 내가", "텐트 챙겨", "비 오면 취소"}[i%4], start.Add(time.Duration(i)*time.Minute)))
	}
	if _, err := e.Store.InsertObservations(twice, nil); err != nil {
		t.Fatal(err)
	}
	if rep, err := e.IndexRooms(context.Background(), IndexOptions{Limit: 1}, nil); err != nil || rep.LeafVectors != 1 || len(e.Index().Leaves) != 1 {
		t.Fatalf("%+v %v", rep, err)
	}
	if rep, err := e.IndexRooms(context.Background(), IndexOptions{DryRun: true}, nil); err != nil || rep.FromCache != 1 {
		t.Fatalf("%+v %v", rep, err)
	}
	for _, builds := range []bool{true, false} {
		info, err := e.Refresh()
		if err != nil || (info != nil) != builds || len(e.Index().Leaves) != 2 {
			t.Fatalf("built: %v, want %v; %d pieces, %v", info != nil, builds, len(e.Index().Leaves), err)
		}
	}
}

// The results of a batch are applied group by group, and the plan ends with a build. One that does not get there (the
// live rest failed) is made up for by the next build as well.
func TestAppliedBatchResultsAreFoundWithTheNextBuild(t *testing.T) {
	fastBatch(t)
	e, _ := newEngine(t, false)
	seed(t, e)
	if _, err := e.IndexRooms(context.Background(), IndexOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	before := len(e.Index().Leaves)
	seedBatchRoom(t, e, batchRoom, 16, 0) // two pieces
	fb := newFakeBatch(openai.BatchEmbed)
	e.EmbedBatcher = fb
	plan, _, err := e.PrepareBatch(context.Background(), batchRoom, BatchOptions{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Refresh(); err != nil { // the room was cut for the first time
		t.Fatal(err)
	}
	fb.set(openai.BatchDone)
	if err := e.WaitBatch(context.Background(), &plan, nil); err != nil {
		t.Fatal(err)
	}
	if info, err := e.Refresh(); info != nil || err != nil {
		t.Fatalf("built with nothing applied: %v %v", info, err)
	}
	if a, err := e.ApplyBatch(context.Background(), &plan); err != nil || a.Saved != 2 {
		t.Fatalf("%+v %v", a, err)
	}
	if info, err := e.Refresh(); info == nil || err != nil || len(e.Index().Leaves) != before+2 {
		t.Fatalf("%d pieces, want %d (%v)", len(e.Index().Leaves), before+2, err)
	}
}

// repeatedPiece stores a piece of eight messages, always with the same text.
func repeatedPiece(t *testing.T, e *Engine, room string, first int, at time.Time) {
	t.Helper()
	var said []corpus.Observation
	for i := range 8 {
		said = append(said, obs(room, first+i, "철수", "캠핑 가자는 말을 또 했다", at))
	}
	if _, err := e.Store.InsertObservations(said, nil); err != nil {
		t.Fatal(err)
	}
}

// A batch preparation stores what it takes from another piece with the same text before it sends anything. When nothing is
// left to send, the live pass after it finds no work, and the index has to be built all the same.
func TestWhatABatchPreparationReusedIsSearched(t *testing.T) {
	const room = "discord:1:10"
	fastBatch(t)
	e, _ := newEngine(t, false)
	at := time.Now().Add(-48 * time.Hour)
	repeatedPiece(t, e, room, 10, at)
	if _, err := e.IndexRooms(context.Background(), IndexOptions{}, nil); err != nil || len(e.Index().Leaves) != 1 {
		t.Fatal(err, len(e.Index().Leaves))
	}
	repeatedPiece(t, e, room, 20, at)
	e.EmbedBatcher = newFakeBatch(openai.BatchEmbed)
	plan, rep, err := e.PrepareBatch(context.Background(), room, BatchOptions{}, nil)
	if err != nil || rep.FromCache != 1 || len(plan.Groups) != 0 {
		t.Fatalf("%+v %+v %v", rep, plan, err)
	}
	if live, err := e.RunUnbatched(context.Background(), room, BatchOptions{}, plan, nil); err != nil || live.Reload == nil || len(e.Index().Leaves) != 2 {
		t.Fatalf("%d pieces are searched, want 2 (%+v %v)", len(e.Index().Leaves), live, err)
	}
	if _, rep, err = e.PrepareBatch(context.Background(), room, BatchOptions{}, nil); err != nil || rep.FromCache != 0 || !e.current() {
		t.Fatalf("a preparation that stored nothing asks for a build: %+v %v", rep, err)
	}
}

// A pass that takes over another piece's vector and then fails to store its summary has changed the piece as well.
func TestAReuseThatFailsHalfwayIsFoundWithTheNextBuild(t *testing.T) {
	const room = "discord:1:10"
	e, _ := newEngine(t, true)
	at := time.Now().Add(-48 * time.Hour)
	repeatedPiece(t, e, room, 10, at)
	if _, err := e.IndexRooms(context.Background(), IndexOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	repeatedPiece(t, e, room, 20, at)
	if _, err := e.Store.DB.DB.Exec(`CREATE TRIGGER disk_full BEFORE UPDATE OF summary ON memory_leaves BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.IndexRooms(context.Background(), IndexOptions{}, nil); err == nil {
		t.Fatal("the pass went through")
	}
	if info, err := e.Refresh(); info == nil || err != nil || len(e.Index().Leaves) != 2 {
		t.Fatalf("%d pieces are searched, want 2 (%v)", len(e.Index().Leaves), err)
	}
}

// The piece a pass selected may get its vector from the new model before the pass takes one from the cache, where the old
// model's vector is by then.
func TestAReusedVectorIsNotStoredOverTheNewModels(t *testing.T) {
	const room = "discord:1:10"
	old, _ := newEngine(t, false)
	seedLeaves(t, old, room, 0, 1, 24*time.Hour)
	if _, err := old.IndexRooms(context.Background(), IndexOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	m := old.Models
	m.Embed = "new-embed"
	next := New(old.Store, old.LLM, m, old.Settings)
	next.Replace(old)
	if rep, err := next.IndexRooms(context.Background(), IndexOptions{}, nil); err != nil || rep.LeafVectors != 1 {
		t.Fatalf("%+v %v", rep, err)
	}
	pending, err := old.Store.PendingAtWidth([]string{room}, old.EmbedSpace(), false, 0, 0, old.Settings.Recipe.Version())
	if err != nil || len(pending) != 1 {
		t.Fatal(pending, err)
	}
	var rep IndexReport
	if need, err := old.reuseLeaves(pending, old.EmbedSpace(), 0, &rep); !errors.Is(err, errRetired) || len(need) > 0 || rep.FromCache > 0 {
		t.Fatalf("%v %+v %v", need, rep, err)
	}
	if _, err := next.Reload(); err != nil || len(next.Index().Leaves) != 1 {
		t.Fatalf("%d pieces are searched, want 1 (%v)", len(next.Index().Leaves), err)
	}
}

// A batch's results are written in one go. When the engine is replaced while they wait for the database, the next one applies
// them: it knows which of them are still of use.
func TestABatchIsNotAppliedByAReplacedEngine(t *testing.T) {
	fastBatch(t)
	e, _ := newEngine(t, false)
	seedBatchRoom(t, e, batchRoom, 16, 0) // two pieces
	fb := newFakeBatch(openai.BatchEmbed)
	e.EmbedBatcher = fb
	plan, _, err := e.PrepareBatch(context.Background(), batchRoom, BatchOptions{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	fb.set(openai.BatchDone)
	if err := e.WaitBatch(context.Background(), &plan, nil); err != nil {
		t.Fatal(err)
	}
	next := New(e.Store, e.LLM, e.Models, e.Settings)
	next.EmbedBatcher = fb
	beforeApplyCommit = func() error { next.Replace(e); return nil }
	t.Cleanup(func() { beforeApplyCommit = nil })
	if a, err := e.ApplyBatch(context.Background(), &plan); !errors.Is(err, errRetired) || a.Saved != 0 {
		t.Fatalf("%+v %v", a, err)
	}
	beforeApplyCommit = nil
	if n := countLeaves(t, e, `leaf_vec IS NOT NULL`); n != 0 {
		t.Fatalf("%d pieces have a vector", n)
	}
	again, ok, err := next.LoadBatchPlan(batchRoom)
	if err != nil || !ok || again.SpentUSD != 0 {
		t.Fatalf("%+v %v %v", again, ok, err)
	}
	if err := next.WaitBatch(context.Background(), &again, nil); err != nil {
		t.Fatal(err)
	}
	if a, err := next.ApplyBatch(context.Background(), &again); err != nil || a.Saved != 2 {
		t.Fatalf("%+v %v", a, err)
	}
}

// A build that failed is made up for although nothing new is stored after it.
func TestAFailedBuildIsMadeUpFor(t *testing.T) {
	e, _ := newEngine(t, false)
	seedLeaves(t, e, "discord:1:10", 0, 1, 48*time.Hour)
	if _, err := e.IndexRooms(context.Background(), IndexOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	seedLeaves(t, e, "discord:1:10", 1, 1, 24*time.Hour)
	broken := true
	hook := func(_ *Engine, at string) {
		if at == "messages" && broken {
			broken = false
			breakLeaves(t, e, true)
		}
	}
	reloadStageHook.Store(&hook)
	defer reloadStageHook.Store(nil)
	rep, err := e.IndexRooms(context.Background(), IndexOptions{}, nil)
	breakLeaves(t, e, false)
	if err == nil || rep.LeafVectors != 1 || len(e.Index().Leaves) != 1 {
		t.Fatalf("the build did not fail: %+v %v", rep, err)
	}
	if rep, err := e.IndexRooms(context.Background(), IndexOptions{}, nil); err != nil || rep.LeafVectors != 0 || rep.Reload["leaves"] != 2 {
		t.Fatalf("%+v %v", rep, err)
	}
}

// What is stored while a build is under way may have come too late for it, so another one follows.
func TestWhatIsStoredDuringABuildIsLookedForAgain(t *testing.T) {
	e, _ := newEngine(t, false)
	seed(t, e)
	if _, err := e.IndexRooms(context.Background(), IndexOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	builds := 0
	hook := func(e *Engine, at string) {
		switch at {
		case "start":
			builds++
		case "read":
			if builds == 1 {
				e.noteStored()
			}
		}
	}
	reloadStageHook.Store(&hook)
	defer reloadStageHook.Store(nil)
	if _, err := e.Reload(); err != nil || builds != 1 {
		t.Fatal(builds, err)
	}
	for range 2 {
		if _, err := e.Refresh(); err != nil || builds != 2 {
			t.Fatalf("%d builds, want 2 (%v)", builds, err)
		}
	}
}

// breakLeaves takes the table of the leaves away, and gives it back.
func breakLeaves(t *testing.T, e *Engine, away bool) {
	t.Helper()
	from, to := "memory_leaves", "memory_leaves_away"
	if !away {
		from, to = to, from
	}
	if _, err := e.Store.DB.DB.Exec(`ALTER TABLE ` + from + ` RENAME TO ` + to); err != nil {
		t.Error(err)
	}
}
