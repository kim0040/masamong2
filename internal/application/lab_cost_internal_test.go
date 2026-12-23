package application

import (
	"fmt"
	"math"
	"testing"
	"time"

	"masamong/internal/action"
	"masamong/internal/errcode"
)

// labCostService has a rerank model that can be called, two judged questions, and what searches and replies cost before.
func labCostService(t *testing.T) *Service {
	t.Helper()
	s := privacyServiceEnv(t, map[string]string{"MASAMONG_OPENROUTER_KEY": "fixture-only"})
	if !s.rerankUsable(s.Doc()) {
		t.Fatal("the service has no rerank model")
	}
	for i := range 2 {
		if r := markCall(s, "lab.review", map[string]any{"question": fmt.Sprintf("question %d", i), "answer": "a", "verdict": "good", "meta": map[string]any{"doc_ids": []any{"leaf-1"}, "rooms": []any{"discord:g:c"}}}); !r.OK {
			t.Fatal(r.Error)
		}
	}
	spend := func(daysAgo int, kind string, usd float64, calls int) {
		statsMust(t, s, `INSERT INTO memory_spend(day, kind, usd, calls) VALUES(?, ?, ?, ?)`, s.Clock.Now().UTC().AddDate(0, 0, -daysAgo).Format(time.DateOnly), kind, usd, calls)
	}
	spend(70, "rerank", 9, 3) // another model, long ago
	spend(40, "rerank", .006, 3)
	spend(39, "rerank", .002, 1)
	reply := func(n int, tools string, usd float64) {
		for range n {
			statsTurn(t, s, s.Clock.Now().Add(-48*time.Hour), "answered", 0, 5000, 0, usd)
		}
		statsMust(t, s, `UPDATE turn_log SET tools=? WHERE tools='' AND cost_usd=?`, tools, usd)
	}
	reply(6, "", .002)
	reply(5, "weather.now,search.web", .01)
	return s
}

func TestTheLabSaysWhatAPressCosts(t *testing.T) {
	t.Parallel()
	s := labCostService(t)
	plan := func(modes ...any) (float64, bool, labPrices) {
		t.Helper()
		r := markCall(s, "eval.run", map[string]any{"dry_run": true, "modes": modes})
		if !r.OK || r.Output["cases"] != 2 {
			t.Fatalf("%v %v", r.Output, r.Error)
		}
		return r.Output["estimate_usd"].(float64), r.Output["may_cost"].(bool), r.Output["prices"].(labPrices)
	}
	is := func(got *float64, want float64) bool { return got != nil && math.Abs(*got-want) < 1e-9 }
	cost, may, prices := plan("auto", "rerank", "hybrid")
	if !may || math.Abs(cost-.008) > 1e-9 {
		t.Errorf("two questions, each with two ways of ranking that may call the rerank model at $0.002: %v %v", cost, may)
	}
	if !prices.Rerank || !is(prices.SearchUSD, .002) || !is(prices.ReplyUSD, .002) || !is(prices.ReplyWebUSD, .01) || prices.LeftUSD == nil {
		t.Errorf("the prices: %+v", prices)
	}
	if cost, may, _ = plan("hybrid"); cost != 0 || may {
		t.Errorf("a search without the rerank model: %v %v", cost, may)
	}

	empty := privacyService(t)
	if p := markCall(empty, "eval.run", map[string]any{"dry_run": true, "modes": []any{"rerank"}}).Output["prices"].(labPrices); p.Rerank || p.SearchUSD != nil || p.ReplyUSD != nil || p.ReplyWebUSD != nil {
		t.Errorf("a new installation knows no price: %+v", p)
	}
}

// The Lab starts nothing the month's budget has no money for; what needs no rerank model goes on.
func TestTheLabKeepsToTheMonthsBudget(t *testing.T) {
	t.Parallel()
	s := labCostService(t)
	eng, err := s.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	budget := parseUSD(s.Doc().Limits.MonthlyBudgetUSD, 0)
	if budget <= 0 {
		t.Fatal("no budget by default")
	}
	_, spent, _ := s.monthSpend()
	refused := func(r action.Result) bool { return !r.OK && r.Error.Code == string(errcode.BudgetExceeded) }
	search := func(ranking string) action.Result {
		return markCall(s, "memory.search", map[string]any{"query": "tent", "rooms": []any{"discord:g:c"}, "ranking": ranking})
	}
	compare := func(modes ...any) action.Result { return markCall(s, "eval.run", map[string]any{"modes": modes}) }

	if err := eng.Store.AddSpend("chat", budget-spent-.005, 1); err != nil { // less than the comparison may cost
		t.Fatal(err)
	}
	if r := compare("auto", "rerank"); !refused(r) {
		t.Errorf("a comparison of up to $0.008 with $0.005 left: %v %v", r.Output, r.Error)
	}
	if err := eng.Store.AddSpend("chat", 1, 1); err != nil {
		t.Fatal(err)
	}
	if got := s.searchBudget(); got != 0 {
		t.Errorf("a search may cost $%v when nothing is left", got)
	}
	if r := search("rerank"); !refused(r) {
		t.Errorf("a search that asks for the rerank model: %v %v", r.Output, r.Error)
	}
	if r := compare("rerank"); !refused(r) {
		t.Errorf("a comparison: %v %v", r.Output, r.Error)
	}
	if r := search("heuristic"); refused(r) {
		t.Errorf("a search without the rerank model: %v", r.Error)
	}
}
