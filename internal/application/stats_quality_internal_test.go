package application

import (
	"fmt"
	"testing"
	"time"
)

// The last days beside the ones before: how long people waited, what they and the operator said about the answers.
func TestQualityComparesTwoStretchesOfDays(t *testing.T) {
	t.Parallel()
	s, _ := statsRollupService(t, "Asia/Seoul") // 11 October
	row := 0
	turn := func(day, outcome string, whole, first int, more func(id string)) {
		t.Helper()
		row++
		id := fmt.Sprintf("q%d", row)
		at, _ := time.ParseInLocation(time.DateOnly, day, statsKST)
		statsMust(t, s, `INSERT INTO turn_log(id, at, day, hour, guild_id, channel_id, outcome, latency_ms, first_ms, body) VALUES(?, ?, ?, 9, 'g', 'c', ?, ?, ?, json_object('answer', 'The tower is 330 m tall.'))`,
			id, stamp(at.Add(9*time.Hour)), day, outcome, whole, first)
		if more != nil {
			more(id)
		}
	}
	said := func(source string, rating int) func(string) {
		return func(id string) {
			statsMust(t, s, `INSERT INTO turn_feedback(turn_id, user_hash, source, rating, at) VALUES(?, ?, ?, ?, ?)`, id, "h"+source, source, rating, stamp(s.Clock.Now()))
		}
	}
	for i := 1; i <= 10; i++ {
		turn("2026-10-08", "answered", 1000*i, 500*i, nil)
	}
	turn("2026-10-09", "answered", 5000, 0, said("implicit:correction", 0)) // from a version that did not note the first message
	turn("2026-10-09", "answered", 5000, 2500, func(id string) { said("menu", -1)(id); said("reaction", -1)(id) })
	turn("2026-10-10", "answered", 5000, 2500, said(operatorSource, markRatings["wrong"]))
	turn("2026-10-10", "answered", 5000, 2500, func(id string) { statsMust(t, s, `UPDATE turn_log SET tools='search.web' WHERE id=?`, id) })
	turn("2026-10-11", "error", 60000, 0, nil)
	turn("2026-10-11", "silent", 100, 0, nil)
	turn("2026-10-04", "answered", 30000, 20000, nil) // the week before
	statsMust(t, s, `INSERT INTO turn_log(id, at, day, hour, guild_id, channel_id, outcome, lab, body) VALUES('lab', ?, '2026-10-10', 9, 'g', 'c', 'answered', 1, '{}')`, stamp(s.Clock.Now()))

	out := markCall(s, "stats.quality", map[string]any{"days": 7}).Output
	now, before := out["now"].(answerQuality), out["before"].(answerQuality)
	if now.From != "2026-10-05" || now.To != "2026-10-11" || before.From != "2026-09-28" || before.To != "2026-10-04" {
		t.Errorf("the days: %+v / %+v", now, before)
	}
	if now.Answers != 14 || now.Errors != 1 || before.Answers != 1 {
		t.Errorf("answers %d, errors %d; before %d", now.Answers, now.Errors, before.Answers)
	}
	if f := now.First; f == nil || f.N != 13 || f.P50MS != 2500 || f.P90MS != 4500 {
		t.Errorf("until the first message: %+v", now.First)
	}
	if w := now.Whole; w == nil || w.N != 14 || w.P50MS != 5000 || w.P90MS != 9000 {
		t.Errorf("until the end: %+v", now.Whole)
	}
	if now.Rated["bad"] != 1 || now.Rated["good"] != 0 || now.Marks["wrong"] != 1 || now.Signals["correction"] != 1 {
		t.Errorf("two people who disliked one answer are one answer: %v %v %v", now.Rated, now.Marks, now.Signals)
	}
	if now.Kinds["search"] != 1 || now.Kinds["unchecked"] != 13 || now.Kinds["memory"] != 0 {
		t.Errorf("what they rested on: %v", now.Kinds)
	}
	long := markCall(s, "stats.quality", map[string]any{"days": 30}).Output["before"].(answerQuality)
	if _, known := long.Kinds["unchecked"]; known || long.First != nil {
		t.Errorf("of days whose words are gone nothing is said that needs them: %+v", long)
	}
}

// A number of the last days and the list it leads to are about the same conversations: whole days of the instance's
// calendar, today being one of them, and no lab run.
func TestANumberAndItsListCountTheSameDays(t *testing.T) {
	t.Parallel()
	s, _ := statsRollupService(t, "Asia/Seoul") // 11 October, 18:00 in Seoul
	for id, at := range map[string]time.Time{
		"first":  time.Date(2026, 9, 28, 0, 5, 0, 0, statsKST),   // the first of 14 days, more than 13 days and 17 hours ago
		"before": time.Date(2026, 9, 27, 23, 55, 0, 0, statsKST), // the day before it, less than 14 times 24 hours ago
		"today":  time.Date(2026, 10, 11, 17, 0, 0, 0, statsKST),
		"lab":    time.Date(2026, 10, 11, 17, 30, 0, 0, statsKST),
	} {
		statsMust(t, s, `INSERT INTO turn_log(id, at, day, hour, guild_id, channel_id, outcome, latency_ms, lab, body) VALUES(?, ?, ?, 9, 'g', 'c', 'answered', 1000, ?, '{"message":"q","answer":"a"}')`,
			id, stamp(at), at.Format(time.DateOnly), id == "lab")
		for _, source := range []string{operatorSource, "reaction", implicitSource + "thanks"} { // given today, whenever the conversation was
			statsMust(t, s, `INSERT INTO turn_feedback(turn_id, user_hash, source, rating, at) VALUES(?, ?, ?, 1, ?)`, id, "h"+source, source, stamp(s.Clock.Now()))
		}
	}
	last := map[string]any{"days": 14}
	q := markCall(s, "stats.quality", last).Output["now"].(answerQuality)
	fb := markCall(s, "feedback.summary", last).Output
	marks := markCall(s, "turns.marks", last).Output["total"].(map[string]int)
	if q.Answers != 2 || q.Marks["right"] != 2 || q.Rated["good"] != 2 || q.Signals["thanks"] != 2 || fb["good"] != 2 || fb["implicit"].(map[string]int)["thanks"] != 2 || marks["right"] != 2 {
		t.Errorf("the numbers: %+v; %v; %v", q, fb, marks)
	}
	for _, in := range []map[string]any{{"outcome": "answered"}, {"mark": "right"}, {"rated": "good"}, {"signal": "thanks"}} {
		in["days"] = 14
		if got := markCall(s, "turns.list", in).Output["turns"].([]TurnRecord); len(got) != 2 || got[0].ID != "today" || got[1].ID != "first" {
			t.Errorf("%v lists %d conversations: %+v", in, len(got), got)
		}
	}
	if drawn := markCall(s, "turns.sample", map[string]any{"kind": "any", "days": 14, "include_marked": true}); drawn.Output["pool"] != 2 {
		t.Errorf("the draw is made from %v conversations: %+v", drawn.Output["pool"], drawn.Error)
	}
}
