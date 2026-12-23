package application

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"masamong/internal/chat"
	"masamong/internal/storage"
)

// Which turns a list shows (turns.list) and which ones a random draw is made from (turns.sample).

// turnKinds are the kinds of answers whose quality is looked at apart: what was right among one kind says nothing about
// another. A turn can be of two kinds, or of none ("other"); one that ended without an answer is of none.
//   - search: a web search was used
//   - memory: something the memory search found was used
//   - unchecked: it states something, a number or at some length, and nothing was looked up for it. That makes it worth
//     a look, not wrong. A picture the model saw counts as looking, and so does a search that found only what the
//     room's own memory, which the answer had beside it, already said.
var turnKinds = []string{"search", "memory", "unchecked"}

const (
	turnKindOther = "other"
	// uncheckedChars is the length from which an answer without a digit is taken to state something.
	uncheckedChars = 200
	// turnFilterDays is how far back a filtered list looks when nobody says from when: a rare thing is looked for in
	// every row of that time.
	turnFilterDays = 90
)

// searchPrefixes begin the tools that search the web.
var searchPrefixes = []string{"search.", "web.", "places."}

// turnKindSQL is the condition for a turn of one of turnKinds. A room that keeps no words, and a turn whose detail is
// gone, cannot be told to be unchecked.
func turnKindSQL(db *storage.Store, kind string) string {
	switch kind {
	case "search":
		var uses []string
		for _, p := range searchPrefixes {
			uses = append(uses, "tools LIKE '"+p+"%'", "tools LIKE '%,"+p+"%'")
		}
		return "(outcome='answered' AND (" + strings.Join(uses, " OR ") + "))"
	case "memory":
		return "(outcome='answered' AND hits>0)"
	case "unchecked":
		digit := `json_extract(body,'$.answer') GLOB '*[0-9]*'`
		if !db.IsSQLite() {
			digit = `json_extract(body,'$.answer') REGEXP '[0-9]'`
		}
		return `(outcome='answered' AND tools='' AND hits=0 AND CASE WHEN json_valid(body) THEN COALESCE(json_extract(body,'$.vision.mode'),'skipped')='skipped'
			AND COALESCE(json_extract(body,'$.rag_state'),'')<>'` + chat.RagCoveredByRoomMemory + `' AND COALESCE(json_extract(body,'$.answer'),'')<>'' AND (` + digit + ` OR LENGTH(json_extract(body,'$.answer'))>=` + fmt.Sprint(uncheckedChars) + `) ELSE 0 END)`
	}
	return "1=1"
}

const (
	ratedByPeople = `f.source NOT LIKE 'implicit:%' AND f.source<>'` + operatorSource + `'`
	noMark        = `NOT EXISTS (SELECT 1 FROM turn_feedback f WHERE f.turn_id=turn_log.id AND f.source='` + operatorSource + `')`
)

func feedbackIs(condition string) string {
	return `EXISTS (SELECT 1 FROM turn_feedback f WHERE f.turn_id=turn_log.id AND ` + condition + `)`
}

// turnFilter is the condition of one filter of turns.list that needs more than a column of its own; an error names a
// value it does not know.
type turnFilter func(db *storage.Store, value string) (where string, args []any, err error)

var turnFilters = map[string]turnFilter{
	// what people did after the answer, which nobody said on purpose
	"signal": func(_ *storage.Store, v string) (string, []any, error) {
		return feedbackIs("f.source=?"), []any{implicitSource + v}, oneOf("signal", v, ImplicitKinds)
	},
	// what people said about it
	"rated": func(_ *storage.Store, v string) (string, []any, error) {
		sign := map[string]string{"good": ">", "bad": "<"}[v]
		return feedbackIs(ratedByPeople + " AND f.rating" + sign + "0"), nil, oneOf("rated", v, []string{"good", "bad"})
	},
	// what the operator said about it
	"mark": func(_ *storage.Store, v string) (string, []any, error) {
		if v == "none" {
			return noMark, nil, nil
		}
		return feedbackIs("f.source='" + operatorSource + "' AND f.rating=?"), []any{markRatings[v]}, oneOf("mark", v, []string{"right", "wrong", "stale", "none"})
	},
	"kind": func(db *storage.Store, v string) (string, []any, error) {
		return turnKindSQL(db, v), nil, oneOf("kind", v, turnKinds)
	},
	// whether the memory was searched, as the planner's judgement was carried out (chat.Assessment)
	"memory_state": func(_ *storage.Store, v string) (string, []any, error) {
		return `CASE WHEN json_valid(body) THEN json_extract(body,'$.memory_state')=? ELSE 0 END`, []any{v}, nil
	},
	// needs_look: something says that the answer went wrong, and the operator has not judged it yet. Calling again soon
	// is left out: most of that is talk that goes on.
	"preset": func(_ *storage.Store, v string) (string, []any, error) {
		return `((outcome='error' OR ` + feedbackIs(`(f.source IN ('implicit:correction','implicit:retag') OR f.rating<0 AND `+ratedByPeople+`)`) + `) AND ` + noMark + `)`,
			nil, oneOf("preset", v, []string{"needs_look"})
	},
}

func oneOf(name, value string, known []string) error {
	if slices.Contains(known, value) {
		return nil
	}
	return fmt.Errorf("%s must be one of %s", name, strings.Join(known, ", "))
}

// lastDays is where the last n days begin, today being one of them, on the instance's calendar. Every number of the
// console that says "last n days" about conversations counts from here, and so does the list it leads to.
func (s *Service) lastDays(n int) time.Time {
	zone := s.instanceZone()
	now := s.Clock.Now().In(zone)
	return time.Date(now.Year(), now.Month(), now.Day()+1-min(max(n, 1), 3660), 0, 0, 0, 0, zone)
}

// turnConditions adds the filters of turns.list that turnFilters knows, and min_ms, to where. since is set when the
// list then has a start that nobody asked for: the caller says so.
func turnConditions(db *storage.Store, in map[string]any, now time.Time) (where []string, args []any, since string, err error) {
	for _, name := range []string{"signal", "rated", "mark", "kind", "memory_state", "preset"} {
		v := strVal(in, name, "")
		if v == "" {
			continue
		}
		cond, a, err := turnFilters[name](db, v)
		if err != nil {
			return nil, nil, "", err
		}
		where, args = append(where, cond), append(args, a...)
	}
	if ms := intVal(in, "min_ms", 0); ms > 0 {
		where, args = append(where, "latency_ms>=?"), append(args, ms)
	}
	if len(where) > 0 && strVal(in, "since", "") == "" && intVal(in, "days", 0) <= 0 {
		since = now.AddDate(0, 0, -turnFilterDays).UTC().Format(time.RFC3339)
		where, args = append(where, "at>=?"), append(args, since)
	}
	return where, args, since, nil
}
