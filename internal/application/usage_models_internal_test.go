package application

import (
	"testing"
	"time"
)

// What each model cost in each of its jobs, over finished days (from the statistics, also when the calls themselves are
// gone) and the running one.
func TestModelsAreComparedByWhatTheyDid(t *testing.T) {
	t.Parallel()
	s, clk := statsRollupService(t, "Asia/Seoul") // 11 October, 18:00
	const answers, small = "claude-haiku-5-5", "gpt-6-luna"
	yesterday, today := time.Date(2026, 10, 10, 12, 0, 0, 0, statsKST), time.Date(2026, 10, 11, 12, 0, 0, 0, statsKST)
	statsLLM(t, s, yesterday.AddDate(0, 0, -40), "response", answers, 1, 9000, 9000, 900, 9, "", "stop", "") // before the days asked for
	for range 9 {
		statsLLM(t, s, yesterday, "response", answers, 1, 1000, 100, 3000, .01, "", "stop", "")
	}
	statsMust(t, s, `UPDATE llm_calls SET cached_tokens=500 WHERE cost_usd=.01`)
	statsLLM(t, s, yesterday, "response", answers, 1, 1000, 2000, 40000, .02, "", "length", "")
	statsLLM(t, s, yesterday, "planner", small, 1, 300, 20, 700, .001, "timeout", "", "")
	statsLLM(t, s, yesterday, "memory_summary", answers, 12, 6000, 600, 60000, .004, "", "stop", "job-1") // a job's calls in one row: not timed one by one
	statsRollupNow(t, s, statsRollupInput{})
	statsMust(t, s, `DELETE FROM llm_calls`)
	statsLLM(t, s, today, "response", answers, 1, 1000, 100, 3000, .01, "", "stop", "")
	statsMust(t, s, `UPDATE llm_calls SET fallback=1`)
	statsLLM(t, s, today, "planner", small, 1, 300, 20, 700, .0001, "", "max_tokens", "") // cut short, in another provider's words

	out := markCall(s, "usage.models", map[string]any{"period": "7d"}).Output
	models := out["models"].([]*usageModel)
	if len(models) != 3 {
		for _, m := range models {
			t.Logf("%+v", *m)
		}
		t.Fatal("three models in three roles")
	}
	a := models[0] // the dearest first
	if a.Role != "response" || a.Model != answers || a.Calls != 11 || a.PromptTokens != 11000 || a.CachedTokens != 4500 || a.Fallback != 1 || a.Failed != 0 || a.CostUSD < .1199 || a.CostUSD > .1201 {
		t.Errorf("the answers: %+v", *a)
	}
	if a.P50MS < 2000 || a.P50MS > 4000 || a.P90MS < 2000 || a.P90MS > 4000 {
		t.Errorf("ten of eleven answers took 3 s: half of them %d ms, nine in ten %d ms", a.P50MS, a.P90MS)
	}
	if j := models[1]; j.Role != "memory_summary" || j.Calls != 12 || j.P50MS != 0 {
		t.Errorf("a job's calls are counted and not timed: %+v", *j)
	}
	if p := models[2]; p.Role != "planner" || p.Failed != 1 || p.Calls != 2 {
		t.Errorf("a failed call: %+v", *p)
	}
	if cut := out["cut"].(map[string]int64); cut["response"] != 1 || cut["planner"] != 1 || len(cut) != 2 {
		t.Errorf("answers cut short: %v", cut)
	}
	if out["since"] != "2026-10-10" || out["from"] != "2026-10-05" || out["to"] != "2026-10-11" {
		t.Errorf("the days: %v", out)
	}
	calls := func(period string) (n int64) {
		t.Helper()
		for _, m := range markCall(s, "usage.models", map[string]any{"period": period}).Output["models"].([]*usageModel) {
			n += m.Calls
		}
		return n
	}
	if today, before := calls("today"), calls("yesterday"); today != 2 || before != 23 {
		t.Errorf("today %d calls, yesterday %d", today, before)
	}
	clk.t = clk.t.Add(24 * time.Hour) // the night has not been counted up yet
	if today, before := calls("today"), calls("yesterday"); today != 0 || before != 2 {
		t.Errorf("a day later: today %d calls, yesterday %d", today, before)
	}
	if res := markCall(s, "usage.models", map[string]any{"period": "90d"}); res.OK {
		t.Error("a period the page does not have")
	}
}

func TestATimeOutOfTheHistogramIsAbout(t *testing.T) {
	t.Parallel()
	var h []int64
	for range 10 {
		h = statsHistAdd(h, 3000) // the step from 2 s to 4 s
	}
	if got := statsHistAbout(h, .5); got != 3000 {
		t.Errorf("the middle of ten calls between 2 s and 4 s: %d", got)
	}
	if got := statsHistAbout(statsHistAdd(nil, 500_000), .5); got != 120_000 {
		t.Errorf("past the last step: %d", got)
	}
	if got := statsHistAbout(nil, .5); got != 0 {
		t.Errorf("nothing: %d", got)
	}
}
