package application

import (
	"context"
	"database/sql"
	"slices"
	"time"

	"masamong/internal/action"
	"masamong/internal/errcode"
	"masamong/internal/storage"
)

// How good the answers were, as far as the records can tell (stats.quality): a stretch of days beside the one before it,
// so that a change of model or setting shows. Numbers of conversations, never what was said.

// answerQuality is one stretch of days. Ratings, marks and signals are numbers of conversations, as the list of
// conversations finds them (turn_filters.go).
type answerQuality struct {
	From    string         `json:"from"`
	To      string         `json:"to"`
	Answers int            `json:"answers"`
	Errors  int            `json:"errors"`
	First   *timeSpread    `json:"first,omitempty"` // until the first message; none where no record knows it
	Whole   *timeSpread    `json:"whole,omitempty"` // until all of the answer was sent
	Rated   map[string]int `json:"rated"`           // good, bad
	Marks   map[string]int `json:"marks"`           // right, wrong, stale
	Signals map[string]int `json:"signals"`         // by ImplicitKinds
	Kinds   map[string]int `json:"kinds"`           // by turnKinds; unchecked only where the records still have their words
}

// timeSpread is the middle of a number of times, and the time nine in ten stayed under.
type timeSpread struct {
	N     int `json:"n"`
	P50MS int `json:"p50_ms"`
	P90MS int `json:"p90_ms"`
}

func spreadOf(times []int) *timeSpread {
	if len(times) == 0 {
		return nil
	}
	slices.Sort(times)
	at := func(tenths int) int { return times[(len(times)*tenths+9)/10-1] }
	return &timeSpread{N: len(times), P50MS: at(5), P90MS: at(9)}
}

// statsQuality answers stats.quality {days}.
func (s *Service) statsQuality(ctx context.Context, req action.Request) action.Result {
	db, err := s.adminDB()
	if err != nil {
		return s.adminDBFail(req, err)
	}
	days := min(max(intVal(inputMap(req), "days", 30), 1), 366)
	today := s.lastDays(1)
	kept := s.Doc().Retention.Days()["turn_detail"]
	out := map[string]any{"days": days, "timezone": today.Location().String()}
	for name, last := range map[string]time.Time{"now": today, "before": today.AddDate(0, 0, -days)} {
		first := last.AddDate(0, 0, 1-days)
		words := kept < 0 || !first.Before(today.AddDate(0, 0, -kept)) // below zero: kept for good
		q, err := readQuality(ctx, db, first, last, words)
		if err != nil {
			return s.failErr(req, errcode.IO, "error.storage", err, nil)
		}
		out[name] = q
	}
	return action.OK(req, out)
}

// readQuality reads the days from first to last; words says that their records still have what was said.
func readQuality(ctx context.Context, db *storage.Store, first, last time.Time, words bool) (answerQuality, error) {
	q := answerQuality{From: first.Format(time.DateOnly), To: last.Format(time.DateOnly), Rated: map[string]int{"good": 0, "bad": 0},
		Marks: map[string]int{"right": 0, "wrong": 0, "stale": 0}, Signals: map[string]int{}, Kinds: map[string]int{}}
	const those = ` FROM turn_log WHERE lab=0 AND day>=? AND day<=?`
	args := []any{q.From, q.To}
	var firsts, wholes []int
	if err := statsScan(ctx, db, `SELECT outcome, latency_ms, first_ms`+those+` AND outcome IN ('answered','error')`, args, func(r *sql.Rows) error {
		var outcome string
		var whole, first int
		if err := r.Scan(&outcome, &whole, &first); err != nil {
			return err
		}
		if outcome == "error" {
			q.Errors++
			return nil
		}
		q.Answers++
		wholes = append(wholes, whole)
		if first > 0 {
			firsts = append(firsts, first)
		}
		return nil
	}); err != nil {
		return q, err
	}
	q.First, q.Whole = spreadOf(firsts), spreadOf(wholes)
	count := func(into map[string]int, name, where string, more ...any) error {
		var n int
		err := db.Reader().QueryRowContext(ctx, `SELECT COUNT(*)`+those+` AND `+where, append(slices.Clone(args), more...)...).Scan(&n)
		into[name] = n
		return err
	}
	for _, by := range []struct {
		into   map[string]int
		filter string
		values []string
	}{
		{q.Rated, "rated", []string{"good", "bad"}},
		{q.Marks, "mark", []string{"right", "wrong", "stale"}},
		{q.Signals, "signal", ImplicitKinds},
		{q.Kinds, "kind", turnKinds},
	} {
		for _, v := range by.values {
			if v == "unchecked" && !words {
				continue
			}
			where, more, err := turnFilters[by.filter](db, v)
			if err == nil {
				err = count(by.into, v, where, more...)
			}
			if err != nil {
				return q, err
			}
		}
	}
	return q, nil
}
