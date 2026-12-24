package engine

import (
	"context"
	"errors"
	"math"
	"sync"
	"testing"
	"time"

	"masamong/internal/errclass"
	"masamong/internal/memory/retrieval"
	"masamong/internal/memory/search"
)

const (
	hang  = 1500 * time.Millisecond // how long the test's provider takes when it "hangs"
	limit = 200 * time.Millisecond
)

// classesOf records the classes of an engine's calls of one role.
func classesOf(e *Engine, role string) func() []errclass.Class {
	var mu sync.Mutex
	var got []errclass.Class
	e.OnCall = func(_ context.Context, c CallInfo) {
		if c.Role == role {
			mu.Lock()
			got = append(got, c.Class)
			mu.Unlock()
		}
	}
	return func() []errclass.Class {
		mu.Lock()
		defer mu.Unlock()
		return append([]errclass.Class(nil), got...)
	}
}

// A search for a reply does not wait for an embedding service that hangs: it fails within its limit, and
// the ledger says that the call ran out of time (not that somebody gave it up).
func TestSearchGivesUpOnAnEmbeddingThatHangs(t *testing.T) {
	e, fp := indexed(t)
	classes := classesOf(e, "embed")
	fp.embedDelay.Store(int64(hang))
	started := time.Now()
	_, err := e.Search(context.Background(), SearchRequest{Query: "처음 보는 질문", Rooms: []string{"discord:1:10"}, Limits: Limits{Embed: limit}})
	if took := time.Since(started); took >= hang {
		t.Fatalf("the search waited %v for a service that hangs", took)
	}
	if errclass.Of(err) != errclass.Timeout {
		t.Fatalf("error %v (class %q)", err, errclass.Of(err))
	}
	if got := classes(); len(got) != 1 || got[0] != errclass.Timeout {
		t.Fatalf("classes on the ledger: %v", got)
	}
}

// The limit is the search's own: an embedding somebody else started goes on, and its vector is there for
// the next search.
func TestASearchThatGivesUpLeavesASharedEmbeddingAlone(t *testing.T) {
	e, fp := indexed(t)
	fp.embedDelay.Store(int64(600 * time.Millisecond))
	const q = "먼저 준비한 질문"
	warmed, before := make(chan struct{}), fp.embedCalls.Load()
	go func() { defer close(warmed); e.WarmQuery(context.Background(), q) }()
	for fp.embedCalls.Load() == before || !flying(e, q) {
		time.Sleep(time.Millisecond)
	}
	req := SearchRequest{Query: q, Rooms: []string{"discord:1:10"}, Limits: Limits{Embed: 100 * time.Millisecond}}
	if _, err := e.Search(context.Background(), req); errclass.Of(err) != errclass.Timeout {
		t.Fatalf("error %v", err)
	}
	<-warmed
	res, err := e.Search(context.Background(), req)
	if err != nil || len(res.Hits) == 0 {
		t.Fatalf("the finished vector was not kept: %d hits, %v", len(res.Hits), err)
	}
	if got := fp.embedCalls.Load(); got != before+1 {
		t.Fatalf("%d embedding calls for one question", got-before)
	}
}

func flying(e *Engine, text string) bool {
	e.queries.mu.Lock()
	defer e.queries.mu.Unlock()
	return e.queries.flights[e.queryKey(text)] != nil
}

// The queries of one search share its time: when the second one runs out of it, the search answers with
// what the first one found.
func TestASecondQueryThatHangsDoesNotCostTheSearch(t *testing.T) {
	e, fp := indexed(t)
	const q = "캠핑 어디로 가"
	if _, err := e.EmbedQuery(context.Background(), q); err != nil {
		t.Fatal(err)
	}
	fp.embedDelay.Store(int64(hang))
	started := time.Now()
	res, err := e.Search(context.Background(), SearchRequest{Query: q, Intent: search.Intent{Kind: "other", Source: "planner", SemanticQuery: "주말 여행 장소"},
		Rooms: []string{"discord:1:10"}, Limits: Limits{Embed: limit}})
	if err != nil || len(res.Hits) == 0 {
		t.Fatalf("%d hits, %v", len(res.Hits), err)
	}
	if took := time.Since(started); took >= hang {
		t.Fatalf("the search waited %v", took)
	}
	if res.Trace["multi_query_error"] != "embed" {
		t.Fatalf("trace %v", res.Trace["multi_query_error"])
	}
}

// A reranker that hangs costs its limit and no more: the hits keep the fusion order, it is asked once, and
// the trace says why.
func TestARerankerThatHangsLeavesTheFusionOrder(t *testing.T) {
	e, fp := indexed(t)
	ctx := context.Background()
	req := SearchRequest{Query: "캠핑 어디로 가", Rooms: []string{"discord:1:10"}, Ranking: retrieval.Rerank, RemainingUSD: 1, Limits: Limits{Rerank: limit}}
	if _, err := e.EmbedQuery(ctx, req.Query); err != nil {
		t.Fatal(err)
	}
	classes := classesOf(e, "rerank")
	fp.rerankDelay.Store(int64(hang))
	started := time.Now()
	res, err := e.Search(ctx, req)
	if err != nil || len(res.Hits) == 0 {
		t.Fatalf("%d hits, %v", len(res.Hits), err)
	}
	if took := time.Since(started); took >= hang {
		t.Fatalf("the search waited %v", took)
	}
	if res.Trace["rerank_error"] != "timeout" || res.Trace["applied"] != string(retrieval.Hybrid)+"_fallback" {
		t.Fatalf("trace: rerank_error %v, applied %v", res.Trace["rerank_error"], res.Trace["applied"])
	}
	if got := classes(); fp.rerankCalls.Load() != 1 || len(got) != 1 || got[0] != errclass.Timeout {
		t.Fatalf("%d calls, classes %v", fp.rerankCalls.Load(), got)
	}
}

// The looks of one search share the reranker's time: a second look that hangs costs what is left of it.
func TestTheLooksOfASearchShareTheRerankersTime(t *testing.T) {
	e, fp := indexed(t)
	r := &reranker{e: e, within: time.Minute}
	ask := func(docs ...string) error { _, err := r.Rerank(context.Background(), "q", docs, len(docs)); return err }
	if err := ask("a", "b"); err != nil {
		t.Fatal(err)
	}
	until := r.until
	if err := ask("c", "d"); err != nil || until.IsZero() || !r.until.Equal(until) {
		t.Fatalf("%v; the search's time ends at %v and then at %v", err, until, r.until)
	}
	r.until = time.Now().Add(limit) // the first look took the rest
	fp.rerankDelay.Store(int64(hang))
	started := time.Now()
	if err := ask("e", "f"); errclass.Of(err) != errclass.Timeout {
		t.Fatalf("error %v", err)
	}
	if took := time.Since(started); took >= hang {
		t.Fatalf("the second look waited %v", took)
	}
	// and one search is what the month counts, with what both looks cost
	var calls int
	var usd float64
	if err := e.Store.DB.DB.QueryRow(`SELECT calls, usd FROM memory_spend WHERE kind='rerank'`).Scan(&calls, &usd); err != nil || calls != 1 || math.Abs(usd-.0002) > 1e-9 {
		t.Fatalf("the month counts %d searches for $%v (%v)", calls, usd, err)
	}
}

// restarted is an engine on the same store that has not loaded its index yet, as after a start.
func restarted(t *testing.T) *Engine {
	t.Helper()
	e, _ := indexed(t)
	next := New(e.Store, e.LLM, e.Models, e.Settings)
	t.Cleanup(next.Close)
	if next.Index() != nil {
		t.Fatal("a new engine has an index")
	}
	return next
}

// Right after a start a search waits for the index that is being loaded, as long as its limit allows.
func TestSearchWaitsForTheFirstIndex(t *testing.T) {
	e := restarted(t)
	req := SearchRequest{Query: "캠핑 어디로 가", Rooms: []string{"discord:1:10"}}
	if _, err := e.Search(context.Background(), req); !errors.Is(err, ErrNotReady) {
		t.Fatalf("a search without a limit for the index: %v", err)
	}
	req.Limits.Index = 50 * time.Millisecond
	started := time.Now()
	if _, err := e.Search(context.Background(), req); !errors.Is(err, ErrNotReady) || time.Since(started) < req.Limits.Index {
		t.Fatalf("no index within the limit: %v after %v", err, time.Since(started))
	}
	req.Limits.Index = time.Minute
	type found struct {
		n   int
		err error
	}
	done := make(chan found, 1)
	go func() {
		res, err := e.Search(context.Background(), req)
		done <- found{len(res.Hits), err}
	}()
	select {
	case f := <-done:
		t.Fatalf("the search did not wait: %+v", f)
	case <-time.After(50 * time.Millisecond):
	}
	if err := e.EnsureLoaded(); err != nil {
		t.Fatal(err)
	}
	if f := <-done; f.err != nil || f.n == 0 {
		t.Fatalf("%+v", f)
	}
}

// A reply that is stopped does not go on waiting for the index.
func TestStoppingAReplyEndsTheWaitForTheIndex(t *testing.T) {
	e := restarted(t)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	started := time.Now()
	_, err := e.Search(ctx, SearchRequest{Query: "캠핑 어디로 가", Rooms: []string{"discord:1:10"}, Limits: Limits{Index: time.Minute}})
	if !errors.Is(err, context.Canceled) || time.Since(started) > 10*time.Second {
		t.Fatalf("%v after %v", err, time.Since(started))
	}
}

// An engine that takes over its predecessor's index (a changed setting) does not make a search wait.
func TestAnInheritedIndexIsThereAtOnce(t *testing.T) {
	old, _ := indexed(t)
	next := New(old.Store, old.LLM, old.Models, old.Settings)
	next.Replace(old)
	if next.Index() == nil {
		t.Fatal("the index was not taken over")
	}
	select {
	case <-next.loaded:
	default:
		t.Fatal("the engine does not know that it has an index")
	}
}
