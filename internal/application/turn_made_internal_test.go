package application

import (
	"fmt"
	"testing"
	"time"

	"masamong/internal/lang"
)

// The bot's own remarks and playful lines are told apart from the calls of members, whatever else is set.
func TestTurnTriggerSaysWhoStarted(t *testing.T) {
	t.Parallel()
	for want, in := range map[string]ChatInput{
		"call": {}, "follow": {FollowUp: true}, "chime_in": {Proactive: true}, "banter": {banter: true, FollowUp: true, NameOnly: true},
	} {
		if got := turnTrigger(in); got != want {
			t.Errorf("trigger %q, want %q", got, want)
		}
	}
	m, _ := statsLookup("turns.answer_chars")
	d, ok := m.dim("trigger")
	for _, v := range []string{"call", "follow", "chime_in", "banter", "scheduled"} {
		if !ok || d.Fold(v) != v {
			t.Errorf("the statistics know the trigger %q as %q", v, d.Fold(v))
		}
	}
}

// Every language has a hash of its own, the same each time.
func TestPackHashTellsLanguagesApart(t *testing.T) {
	t.Parallel()
	seen := map[string]string{}
	for _, tag := range []string{"ko", "en", "ja", "es", "zh-Hans"} {
		h := packHash(lang.For(tag))
		if len(h) != 8 || h != packHash(lang.For(tag)) || seen[h] != "" {
			t.Errorf("%s: hash %q, also %q", tag, h, seen[h])
		}
		seen[h] = tag
	}
}

// The daily statistics keep how long answers are after the texts are gone: apart from what made the bot speak, without
// lab turns, and without the turns from before the length was recorded.
func TestStatsKeepTheLengthOfAnswers(t *testing.T) {
	t.Parallel()
	s, _ := statsRollupService(t, "Asia/Seoul")
	at := time.Date(2026, 10, 9, 1, 30, 0, 0, statsKST)
	for i, turn := range []struct {
		body string
		lab  int
	}{{`{"answer_chars":90,"trigger":"call"}`, 0}, {`{"answer_chars":450,"trigger":"call"}`, 0}, {`{"answer_chars":30,"trigger":"scheduled"}`, 0},
		{`{"trigger":"call"}`, 0}, {`{"answer":"예전 기록"}`, 0}, {`not json`, 0}, {`{"answer_chars":7000,"trigger":"call"}`, 1}} {
		statsMust(t, s, `INSERT INTO turn_log(id, at, day, hour, guild_id, channel_id, outcome, tools, hits, cost_usd, latency_ms, lab, body)
			VALUES(?, ?, '2026-10-09', 1, 'g', 'c', 'answered', '', 0, 0, 10, ?, ?)`, fmt.Sprintf("len-%d", i), stamp(at), turn.lab, turn.body)
	}
	statsRollupNow(t, s, statsRollupInput{})
	n, vals, hist := statsRead(t, s, "2026-10-09", "turns.answer_chars", "trigger=call")
	if n != 2 || vals["chars"] != 540 || histTotal(hist) != 2 || len(vals) != 1 {
		t.Fatalf("answers to calls: n=%d vals=%v hist=%v", n, vals, hist)
	}
	if n, vals, _ := statsRead(t, s, "2026-10-09", "turns.answer_chars", "trigger=scheduled"); n != 1 || vals["chars"] != 30 {
		t.Fatalf("a task's answer is counted apart: n=%d vals=%v", n, vals)
	}
	if rows := statsCount(t, s, `SELECT COUNT(*) FROM stats_daily WHERE metric='turns.answer_chars'`); rows != 2 {
		t.Fatalf("turns without a recorded length add nothing: %d rows", rows)
	}
	if n := statsN(t, s, "2026-10-09", "turns.count", "outcome=answered"); n != 6 {
		t.Fatalf("every turn is still counted: %d", n)
	}
}
