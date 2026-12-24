package search

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"masamong/internal/memory/retrieval"
)

// readerModel scores a piece by the words in it and notes what it was given to read. fail makes that call fail.
type readerModel struct {
	score map[string]float64 // by a word of the piece; 0.2 for every other
	looks [][]string
	fail  int
}

func (m *readerModel) Available(float64) bool { return true }

func (m *readerModel) Rerank(_ context.Context, _ string, docs []string, _ int) (RerankResult, error) {
	m.looks = append(m.looks, docs)
	if len(m.looks) == m.fail {
		return RerankResult{}, errors.New("no answer")
	}
	res := RerankResult{Model: "reader", CostUSD: 0.001 * float64(len(docs)), Latency: time.Millisecond}
	of := func(i int) float64 {
		for w, s := range m.score {
			if strings.Contains(docs[i], w) {
				return s
			}
		}
		return 0.2
	}
	for i := range docs {
		res.Indices = append(res.Indices, i)
	}
	slices.SortStableFunc(res.Indices, func(a, b int) int {
		if of(a) > of(b) {
			return -1
		} else if of(a) < of(b) {
			return 1
		}
		return 0
	})
	for _, i := range res.Indices {
		res.Scores = append(res.Scores, of(i))
	}
	return res, nil
}

// The rerank model first reads the likeliest pieces. It reads the rest when none of them is clearly about a question
// that needs the memory, and only then: a piece far down is found, and an ordinary question costs a third.
func TestTheRerankModelReadsTheRestOnlyWhenItMust(t *testing.T) {
	const pieces, first = 24, 6
	var leafVecs, msgVecs [][]float32 // piece i is the i-th likeliest: its vector turns away from the question's
	for i := range pieces {
		a := float64(i) * math.Pi / 2 / pieces
		leafVecs = append(leafVecs, uv(float32(math.Cos(a)), float32(math.Sin(a))))
		msgVecs = append(msgVecs, nil, nil)
	}
	ix := tinyIndex(t, "r", leafVecs, msgVecs)
	near, far := "zz02", fmt.Sprintf("zz%02d", 2*20) // the second piece, and the 21st
	cases := []struct {
		name     string
		first    int
		score    map[string]float64
		optional bool
		fail     int
		looks    []int // pieces read in each look
		best     string
	}{
		{"as the sandbox does it", 0, map[string]float64{far: .9}, false, 0, []int{pieces}, far},
		{"found at the first look", first, map[string]float64{near: .8, far: .9}, false, 0, []int{first}, near},
		{"found at the second look", first, map[string]float64{near: .6, far: .9}, false, 0, []int{first, pieces - first}, far},
		{"the first look was the better one after all", first, map[string]float64{near: .6, far: .55}, false, 0, []int{first, pieces - first}, near},
		{"the question can do without the memory", first, map[string]float64{near: .6, far: .9}, true, 0, []int{first}, near},
		{"the second look fails", first, map[string]float64{near: .6, far: .9}, false, 2, []int{first, pieces - first}, near},
		{"nothing is about the question", first, nil, false, 0, []int{first, pieces - first}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ix.Cfg.RerankFirst, ix.Cfg.RerankEnough = c.first, .7
			m := &readerModel{score: c.score, fail: c.fail}
			res, err := ix.Retrieve(context.Background(), Request{Query: "unrelated words", QueryVector: []float32{1, 0}, Ranking: retrieval.Rerank,
				Intent: Intent{Kind: "other", Source: "planner", Optional: c.optional}, Scope: Scope{Rooms: []string{"r"}}, RemainingUSD: 1}, nil, m)
			if err != nil {
				t.Fatal(err)
			}
			var looks []int
			read := map[string]int{}
			for _, l := range m.looks {
				looks = append(looks, len(l))
				for _, d := range l {
					read[d]++
				}
			}
			if !slices.Equal(looks, c.looks) {
				t.Fatalf("pieces read %v, want %v", looks, c.looks)
			}
			for d, n := range read {
				if n > 1 {
					t.Errorf("%q was read %d times", d, n)
				}
			}
			if c.best == "" {
				if len(res.Hits) != 0 || res.State != retrieval.StateInsufficientScored {
					t.Fatalf("%d hits, state %s", len(res.Hits), res.State)
				}
				return
			}
			if len(res.Hits) == 0 || !strings.Contains(res.Hits[0].Excerpt, c.best) {
				t.Fatalf("the best hit is not %s: %+v", c.best, res.Hits)
			}
			answered := looks
			if c.fail > 0 {
				answered = looks[:c.fail-1]
				if res.Trace["rerank_second_error"] != "rerank_error" {
					t.Errorf("the trace does not say that the second look failed: %v", res.Trace["rerank_second_error"])
				}
			}
			n := 0
			for _, l := range answered {
				n += l
			}
			if got := res.Trace["rerank_cost_usd"].(float64); math.Abs(got-.001*float64(n)) > 1e-9 || res.Trace["rerank_read"] != n || len(res.Trace["rerank_order"].([]string)) != n {
				t.Errorf("cost %v, read %v, order of %d; %d pieces were read", got, res.Trace["rerank_read"], len(res.Trace["rerank_order"].([]string)), n)
			}
			if sc := res.Trace["rerank_scores"].([]float64); !slices.IsSortedFunc(sc, func(a, b float64) int {
				if a > b {
					return -1
				} else if a < b {
					return 1
				}
				return 0
			}) {
				t.Errorf("the scores of both looks are not in one order: %v", sc)
			}
		})
	}
}

// What a search must have left to ask the rerank model is the product's own number when it has one.
func TestTheProductsMinimumForTheRerankModel(t *testing.T) {
	ix := synthIndex(t)
	for _, c := range []struct {
		min, left float64
		ranking   retrieval.RankingMode
	}{{0, .0185, retrieval.Hybrid}, {0, .02, retrieval.Rerank}, {retrieval.RerankMinUSD, .0185, retrieval.Rerank}, {retrieval.RerankMinUSD, .004, retrieval.Hybrid}} {
		ix.Cfg.RerankMinUSD = c.min
		m := &readerModel{score: map[string]float64{"캠핑": .9}}
		res, err := ix.Retrieve(context.Background(), Request{Query: "캠핑 가평", QueryVector: []float32{1, 0, 0.5, 0.1}, Ranking: retrieval.Auto,
			Scope: Scope{Rooms: []string{"discord:1:1"}}, RemainingUSD: c.left}, nil, m)
		if err != nil {
			t.Fatal(err)
		}
		if got := res.Trace["applied"]; got != string(c.ranking) || (len(m.looks) > 0) != (c.ranking == retrieval.Rerank) {
			t.Errorf("minimum %v, %v left: %v after %d calls, want %s (%v)", c.min, c.left, got, len(m.looks), c.ranking, res.Trace["ranking_auto_reason"])
		}
	}
}
