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
		trigger    string
		chars, lab int
	}{{"call", 90, 0}, {"call", 450, 0}, {"scheduled", 30, 0}, {"call", 0, 0}, {"", 0, 0}, {"call", 7000, 1}} {
		statsMust(t, s, `INSERT INTO turn_log(id, at, day, hour, guild_id, channel_id, outcome, tools, hits, cost_usd, latency_ms, lab, body, trigger_kind, answer_chars)
			VALUES(?, ?, '2026-10-09', 1, 'g', 'c', 'answered', '', 0, 0, 10, ?, '{}', ?, ?)`, fmt.Sprintf("len-%d", i), stamp(at), turn.lab, turn.trigger, turn.chars)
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
	if n := statsN(t, s, "2026-10-09", "turns.count", "outcome=answered"); n != 5 {
		t.Fatalf("every turn is still counted: %d", n)
	}
}

// The turns from before the columns get what their details still tell, once, when the columns are added; everything
// else about them stays as it was.
func TestAddedTurnColumnsAreFilledFromTheDetails(t *testing.T) {
	t.Parallel()
	st := bareStore(t)
	if err := migrateAdmin(st); err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := st.DB.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`ALTER TABLE turn_log DROP COLUMN trigger_kind`)
	exec(`ALTER TABLE turn_log DROP COLUMN answer_chars`)
	exec(`ALTER TABLE turn_log DROP COLUMN first_ms`)
	rows := map[string]struct {
		outcome, body, trigger string
		chars, first           int
	}{
		"answered":  {"answered", `{"message":"안녕","answer":"내일은 맑아요","timing_ms":{"answer":4000,"first_send":8200}}`, "", 7, 8200},
		"scheduled": {"answered", `{"scheduled":{"reminder_id":"r1"},"answer":"정리했어요","timing_ms":{"answer":4000}}`, "scheduled", 5, 0},
		"failed":    {"error", `{"answer":"","error":"timeout"}`, "", 0, 0},
		"no-words":  {"answered", `{"body_free":"off","timing_ms":{"first_send":3000}}`, "", 0, 3000}, // a room that keeps none
		"blanked":   {"answered", `{}`, "", 0, 0},                                                     // older than the details are kept
		"broken":    {"answered", `not json`, "", 0, 0},
	}
	for id, r := range rows {
		exec(`INSERT INTO turn_log(id, at, day, hour, guild_id, channel_id, outcome, body) VALUES(?, '2026-12-01T00:00:00Z', '2026-12-01', 9, 'g', 'c', ?, ?)`, id, r.outcome, r.body)
	}
	check := func(when string) {
		t.Helper()
		for id, want := range rows {
			var trigger, body string
			var chars, first int
			if err := st.DB.QueryRow(`SELECT trigger_kind, answer_chars, first_ms, body FROM turn_log WHERE id=?`, id).Scan(&trigger, &chars, &first, &body); err != nil {
				t.Fatal(err)
			}
			if trigger != want.trigger || chars != want.chars || first != want.first || body != want.body {
				t.Errorf("%s, %s: trigger %q, %d characters, first message %d ms, detail %q; want %+v", when, id, trigger, chars, first, body, want)
			}
		}
	}
	if err := migrateAdmin(st); err != nil {
		t.Fatal(err)
	}
	check("after the upgrade")
	exec(`INSERT INTO turn_log(id, at, day, hour, guild_id, channel_id, outcome, body) VALUES('later', '2026-12-02T00:00:00Z', '2026-12-02', 9, 'g', 'c', 'answered', '{"answer":"긴 답"}')`)
	if err := migrateAdmin(st); err != nil { // every later start
		t.Fatal(err)
	}
	check("after another start")
	var chars int
	if err := st.DB.QueryRow(`SELECT answer_chars FROM turn_log WHERE id='later'`).Scan(&chars); err != nil || chars != 0 {
		t.Fatalf("the details are read once, not at every start: %d, %v", chars, err)
	}
}

// Any text of a language can reach a prompt, the room's memory and the rules of a remark among them.
func TestPackHashCoversEveryText(t *testing.T) {
	t.Parallel()
	pack := lang.For("ko")
	before := packHash(pack)
	for name, change := range map[string]func(*lang.Pack){
		"answer": func(p *lang.Pack) { p.Chat.AnswerTemplate += "." }, "room memory": func(p *lang.Pack) { p.Memory.StateBlock += "." },
		"remark": func(p *lang.Pack) { p.Features.ProactiveRules += "." }, "pictures": func(p *lang.Pack) { p.Vision.Attached += "." },
	} {
		other := *pack
		change(&other)
		if packHash(&other) == before {
			t.Errorf("another text for the %s, the same hash", name)
		}
	}
	if same := *pack; packHash(&same) != before {
		t.Error("the same texts, another hash")
	}
}
