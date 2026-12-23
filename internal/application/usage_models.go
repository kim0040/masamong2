package application

import (
	"cmp"
	"context"
	"database/sql"
	"slices"
	"time"

	"masamong/internal/action"
	"masamong/internal/errcode"
)

// What the models cost and how they did, by the job they have (usage.models): which one costs the most, which is slow or
// fails, whether the prompt cache works, whose answers are cut short. Days the rollup has finished come from the daily
// statistics (stats_daily), the others from the calls themselves: the running day, and every day where statistics are off.

// usageModel is what one model did in one role.
type usageModel struct {
	Role         string  `json:"role"`
	Model        string  `json:"model"`
	Calls        int64   `json:"calls"`
	CostUSD      float64 `json:"cost_usd"`
	PromptTokens int64   `json:"prompt_tokens"`
	CachedTokens int64   `json:"cached_tokens"`
	OutputTokens int64   `json:"completion_tokens"`
	Failed       int64   `json:"failed"`   // for the calls of one background job together: at least one of them failed
	Fallback     int64   `json:"fallback"` // calls another model than the role's own answered
	// P50MS and P90MS are about: the statistics keep how many calls took how long, in steps. None where only whole jobs
	// were timed.
	P50MS int64 `json:"p50_ms,omitempty"`
	P90MS int64 `json:"p90_ms,omitempty"`

	hist []int64
}

// usageModels answers usage.models {period}: the periods of usage.period.
func (s *Service) usageModels(ctx context.Context, req action.Request) action.Result {
	period := strVal(inputMap(req), "period", "today")
	w, ok := usagePeriods[period]
	if !ok {
		return action.Fail(req, errcode.InvalidInput, "generic.error", "period must be today, yesterday, 7d or 30d", nil)
	}
	db, err := s.adminDB()
	if err != nil {
		return s.adminDBFail(req, err)
	}
	loc := s.instanceZone()
	today := s.Clock.Now().In(loc)
	from, to := today.AddDate(0, 0, -w.from).Format(time.DateOnly), today.AddDate(0, 0, -w.to).Format(time.DateOnly)
	models := map[[2]string]*usageModel{}
	cut := map[string]int64{} // by role: the statistics do not have it by model
	since := ""
	add := func(day, metric string, dims map[string]string, n int64, vals map[string]float64, hist []int64) {
		if since == "" || day < since {
			since = day
		}
		if metric == "llm.finish" {
			if statsFinish(dims["finish"]) == "length" { // the running day still has the providers' own words
				cut[dims["role"]] += n
			}
			return
		}
		k := [2]string{dims["role"], dims["model"]}
		m := models[k]
		if m == nil {
			m = &usageModel{Role: k[0], Model: k[1]}
			models[k] = m
		}
		m.Calls += n
		m.CostUSD += vals["cost_usd"]
		m.PromptTokens += int64(vals["prompt_tokens"])
		m.CachedTokens += int64(vals["cached_tokens"])
		m.OutputTokens += int64(vals["completion_tokens"])
		m.Failed += int64(vals["errors"])
		m.Fallback += int64(vals["fallback"])
		m.hist = statsHistMerge(m.hist, hist)
	}
	finished, err := s.statsFinishedDays(ctx, statsGroupLLM, from, to)
	if err == nil {
		err = statsScan(ctx, db, `SELECT day, metric, dims, n, vals FROM stats_daily WHERE metric IN ('llm.calls','llm.finish') AND day>=? AND day<=?`, []any{from, to}, func(r *sql.Rows) error {
			var day, metric, dims, raw string
			var n int64
			if err := r.Scan(&day, &metric, &dims, &n, &raw); err != nil {
				return err
			}
			if vals, hist, err := statsDecodeVals(raw); err == nil { // a damaged cell is left out rather than guessed
				add(day, metric, statsDecodeDims(dims), n, vals, hist)
			}
			return nil
		})
	}
	for day := from; day <= to && err == nil; day = statsDayAdd(day, 1) {
		if slices.Contains(finished, day) {
			continue
		}
		var calls []statsRow
		calls, err = s.statsCollect(ctx, db, s.Doc(), statsGroupLLM, statsSpan{day: day, lo: statsDayStart(day, loc), hi: statsDayStart(statsDayAdd(day, 1), loc), loc: loc})
		for _, c := range calls {
			if c.Metric == "llm.calls" || c.Metric == "llm.finish" {
				add(c.Day, c.Metric, c.Dims, c.N, c.Vals, c.Hist)
			}
		}
	}
	if err != nil {
		return s.failErr(req, errcode.IO, "error.storage", err, nil)
	}
	list := make([]*usageModel, 0, len(models))
	for _, m := range models {
		m.P50MS, m.P90MS = statsHistAbout(m.hist, .5), statsHistAbout(m.hist, .9)
		list = append(list, m)
	}
	slices.SortFunc(list, func(a, b *usageModel) int {
		return cmp.Or(cmp.Compare(b.CostUSD, a.CostUSD), cmp.Compare(b.Calls, a.Calls), cmp.Compare(a.Role, b.Role), cmp.Compare(a.Model, b.Model))
	})
	return action.OK(req, map[string]any{"period": period, "from": from, "to": to, "since": since, "timezone": loc.String(), "models": list, "cut": cut})
}

// statsHistAbout is quantile q (0..1) of a histogram in milliseconds, as if the calls of a step were spread evenly over
// it; past the last step its beginning. 0 for an empty histogram.
func statsHistAbout(h []int64, q float64) int64 {
	var total int64
	for _, c := range h {
		total += c
	}
	if total == 0 || len(h) != statsHistLen {
		return 0
	}
	want, seen := q*float64(total), 0.0
	low := int64(0)
	for i, c := range h {
		if i == len(statsHistBounds) {
			return low
		}
		if seen+float64(c) >= want && c > 0 {
			return low + int64(float64(statsHistBounds[i]-low)*(want-seen)/float64(c))
		}
		seen += float64(c)
		low = statsHistBounds[i]
	}
	return low
}
