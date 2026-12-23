package application

import (
	"context"
	"database/sql"
	"time"

	"masamong/internal/action"
	"masamong/internal/errcode"
	"masamong/internal/memory/retrieval"
	"masamong/internal/storage"
)

// What a search or a reply of the Lab costs is said before the button is pressed, from what the same thing cost here
// lately; and what the Lab starts keeps to the month's budget, like a conversation.

// monthLeft is what is left of the month's budget. limited is false where there is none, or where the spending cannot be
// read.
func (s *Service) monthLeft() (left float64, limited bool) {
	budget := parseUSD(s.Doc().Limits.MonthlyBudgetUSD, 0)
	if budget <= 0 {
		return 0, false
	}
	_, spent, ok := s.monthSpend()
	return max(0, budget-spent), ok
}

// searchBudget is what one search may cost: the budget of a turn, or what the month has left.
func (s *Service) searchBudget() float64 {
	turn := parseUSD(s.Doc().Memory.TurnBudgetUSD, 0.05)
	if left, limited := s.monthLeft(); limited {
		return min(turn, left)
	}
	return turn
}

// mayRerank reports whether a way of ranking can call the rerank model, which costs money.
func mayRerank(m retrieval.RankingMode) bool { return m == retrieval.Rerank || m == retrieval.Auto }

// budgetRefusal refuses what would cost up to usd when the month has less left than that, or nothing. It is nil when
// there is enough.
func (s *Service) budgetRefusal(req action.Request, usd float64) *action.Result {
	left, limited := s.monthLeft()
	if !limited || left > 0 && usd <= left {
		return nil
	}
	res := action.Fail(req, errcode.BudgetExceeded, "lab.over_budget", s.msg(req, "lab.over_budget"), map[string]any{"left_usd": left, "estimate_usd": usd})
	return &res
}

const (
	labPriceDays = 60 // how far back a price is taken from: a change of model shows in it soon
	labPriceFew  = 5  // fewer replies than this say nothing about the next one
)

// labPrices are the averages of the last days. A price nobody can tell yet is missing.
type labPrices struct {
	Rerank      bool     `json:"rerank"`                  // there is a rerank model to call
	SearchUSD   *float64 `json:"search_usd,omitempty"`    // a search that called it
	ReplyUSD    *float64 `json:"reply_usd,omitempty"`     // a reply without a web search
	ReplyWebUSD *float64 `json:"reply_web_usd,omitempty"` // and one with
	LeftUSD     *float64 `json:"left_usd,omitempty"`      // of the month's budget; missing where there is no budget
}

func (s *Service) labPrices(ctx context.Context, db *storage.Store) (labPrices, error) {
	p := labPrices{Rerank: s.rerankUsable(s.Doc())}
	if left, limited := s.monthLeft(); limited {
		p.LeftUSD = &left
	}
	since := s.Clock.Now().AddDate(0, 0, -labPriceDays).Format(time.DateOnly)
	var calls int
	var usd float64
	if err := db.Reader().QueryRowContext(ctx, `SELECT COALESCE(SUM(calls),0), COALESCE(SUM(usd),0) FROM memory_spend WHERE kind='rerank' AND day>=?`, since).Scan(&calls, &usd); err != nil {
		return p, err
	}
	if calls > 0 {
		each := usd / float64(calls)
		p.SearchUSD = &each
	}
	err := statsScan(ctx, db, `SELECT tools LIKE '%search.web%' AS web, COUNT(*), AVG(cost_usd) FROM turn_log WHERE outcome='answered' AND day>=? GROUP BY web`, []any{since}, func(r *sql.Rows) error {
		var web bool
		var n int
		var each float64
		if err := r.Scan(&web, &n, &each); err != nil {
			return err
		}
		switch {
		case n < labPriceFew:
		case web:
			p.ReplyWebUSD = &each
		default:
			p.ReplyUSD = &each
		}
		return nil
	})
	return p, err
}
