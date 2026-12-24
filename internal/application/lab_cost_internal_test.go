package application

import (
	"context"
	"fmt"
	"math"
	"testing"
	"time"

	"masamong/internal/action"
	"masamong/internal/errcode"
	"masamong/internal/memory/retrieval"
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
	reply(4, "weather.now,search.web", .01)
	reply(1, "web.read", .010001) // reading a page is a web search of its own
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
	is := func(got *float64, want float64) bool { return got != nil && math.Abs(*got-want) < 1e-6 }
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

	spend := func(usd float64) {
		t.Helper()
		if err := eng.Store.AddSpend("chat", usd, 1); err != nil {
			t.Fatal(err)
		}
	}
	statsMust(t, s, `UPDATE memory_spend SET usd=usd*100 WHERE kind='rerank'`) // a dear one: two questions cost $0.40
	spend(budget - spent - .3)
	if r := compare("rerank"); !refused(r) {
		t.Errorf("a comparison of up to $0.40 with $0.30 left: %v %v", r.Output, r.Error)
	}
	if r := compare("auto"); !refused(r) {
		t.Errorf("one that chooses by itself can cost as much: %v %v", r.Output, r.Error)
	}
	statsMust(t, s, `DELETE FROM memory_spend WHERE kind='rerank'`) // nobody knows what a call costs
	if r := search("rerank"); refused(r) {
		t.Errorf("a search with $0.30 left: %v", r.Error)
	}
	spend(.299)
	for _, left := range []string{"a tenth of a cent", "nothing"} {
		if r := search("rerank"); !refused(r) {
			t.Errorf("a search that asks for the rerank model, with %s left: %v %v", left, r.Output, r.Error)
		}
		if r := compare("rerank", "hybrid"); !refused(r) {
			t.Errorf("a comparison, with %s left: %v %v", left, r.Output, r.Error)
		}
		// neither calls the rerank model now, so neither is refused
		if r := search("heuristic"); refused(r) {
			t.Errorf("a search without the rerank model, with %s left: %v", left, r.Error)
		}
		if r := compare("auto", "hybrid"); refused(r) {
			t.Errorf("a comparison that does without the rerank model, with %s left: %v", left, r.Error)
		}
		if may := markCall(s, "eval.run", map[string]any{"dry_run": true, "modes": []any{"auto"}}).Output["may_cost"]; may != false {
			t.Errorf("with %s left it may cost something: %v", left, may)
		}
		spend(1)
	}
	if got := s.searchBudget(); got != 0 {
		t.Errorf("a search may cost $%v when nothing is left", got)
	}
	// and a comparison that was under way when the money ran out calls the rerank model no more
	one := s.evalOne(context.Background(), action.Request{Action: "eval.run"}, eng, evalCase{Question: "tent", Rooms: []string{"discord:g:c"}, Docs: []string{"leaf-1"}}, retrieval.Rerank, 5)
	if one.Error != s.msg(action.Request{}, "lab.over_budget") {
		t.Errorf("a question of a comparison with nothing left: %+v", one)
	}
}

// Where no rerank model is set up nothing can cost anything, whatever is left of the budget.
func TestTheLabRefusesNothingThatIsFree(t *testing.T) {
	t.Parallel()
	s := privacyService(t)
	if s.rerankUsable(s.Doc()) {
		t.Fatal("the service has a rerank model")
	}
	eng, err := s.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.Store.AddSpend("chat", 1000, 1); err != nil {
		t.Fatal(err)
	}
	for action, input := range map[string]map[string]any{"memory.search": {"query": "tent", "rooms": []any{"discord:g:c"}, "ranking": "rerank"}, "eval.run": {"modes": []any{"rerank", "auto"}}} {
		if r := markCall(s, action, input); !r.OK && r.Error.Code == string(errcode.BudgetExceeded) {
			t.Errorf("%s: %v", action, r.Error)
		}
	}
}
