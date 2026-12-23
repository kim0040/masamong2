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

// rerankMinUSD must be left of the month for a search that calls the rerank model. With less, the automatic ranking does
// without the model, and a search that asks for it by name is refused: it would call it whatever is left.
var rerankMinUSD = retrieval.DefaultAutoPolicy.MinRemainingBudgetUSD

// budgetRefusal refuses searches with the rerank model that cost up to usd together (0: nobody knows) when the month has
// too little left for them. It is nil when there is enough.
func (s *Service) budgetRefusal(req action.Request, usd float64) *action.Result {
	left, limited := s.monthLeft()
	if !limited || left >= max(usd, rerankMinUSD) {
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
	MinUSD      float64  `json:"min_usd"`                 // what must be left for a search that calls the rerank model
}

// mayRerank reports whether a search ranked this way can call the rerank model now, which costs money.
func (p labPrices) mayRerank(m retrieval.RankingMode) bool {
	switch m {
	case retrieval.Rerank:
		return p.Rerank
	case retrieval.Auto:
		return p.Rerank && (p.LeftUSD == nil || *p.LeftUSD >= p.MinUSD)
	}
	return false
}

func (s *Service) labPrices(ctx context.Context, db *storage.Store) (labPrices, error) {
	p := labPrices{Rerank: s.rerankUsable(s.Doc()), MinUSD: rerankMinUSD}
	if left, limited := s.monthLeft(); limited {
		p.LeftUSD = &left
	}
	var calls int
	var usd float64
	// the days of the spending are UTC, those of the conversations the instance's
	if err := db.Reader().QueryRowContext(ctx, `SELECT COALESCE(SUM(calls),0), COALESCE(SUM(usd),0) FROM memory_spend WHERE kind='rerank' AND day>=?`,
		s.Clock.Now().UTC().AddDate(0, 0, 1-labPriceDays).Format(time.DateOnly)).Scan(&calls, &usd); err != nil {
		return p, err
	}
	if calls > 0 {
		each := usd / float64(calls)
		p.SearchUSD = &each
	}
	err := statsScan(ctx, db, `SELECT `+turnKindSQL(db, "search")+` AS web, COUNT(*), AVG(cost_usd) FROM turn_log WHERE outcome='answered' AND day>=? GROUP BY web`, []any{s.lastDays(labPriceDays).Format(time.DateOnly)}, func(r *sql.Rows) error {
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
