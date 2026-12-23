package application

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"masamong/internal/action"
	"masamong/internal/storage"
	"masamong/internal/testutil"
)

// Wednesday, 23 December 2026: the running week began on the 21st, the first of the twelve on 5 October.
var weeklyNow = time.Date(2026, 12, 23, 23, 50, 0, 0, time.UTC)

func weeklyStore(t *testing.T) *storage.Store {
	t.Helper()
	st := bareStore(t)
	if err := migrateAdmin(st); err != nil {
		t.Fatal(err)
	}
	return st
}

var weeklyRow int

func weeklyTurn(t *testing.T, st *storage.Store, day, channel, person, outcome, trigger string, chars int) {
	t.Helper()
	weeklyRow++
	guild, lab := "g", 0
	switch channel {
	case "dm":
		guild = ""
	case "lab":
		lab = 1
	}
	if _, err := st.DB.Exec(`INSERT INTO turn_log(id, at, day, hour, guild_id, channel_id, outcome, lab, body, speaker_ref, trigger_kind, answer_chars) VALUES(?, ?, ?, 9, ?, ?, ?, ?, '{}', ?, ?, ?)`,
		fmt.Sprintf("w%d", weeklyRow), day+"T00:00:00Z", day, guild, channel, outcome, lab, person, trigger, chars); err != nil {
		t.Fatal(err)
	}
}

func weeklyMessages(t *testing.T, st *storage.Store, day, channel, person string, n int) {
	t.Helper()
	if _, err := st.DB.Exec(`INSERT INTO activity_counts(day, guild_id, channel_id, user_id, n, last_at) VALUES(?, 'g', ?, ?, ?, ?)`, day, channel, person, n, day); err != nil {
		t.Fatal(err)
	}
}

func readWeekly(t *testing.T, st *storage.Store, guild, channel string) *weeklyUse {
	t.Helper()
	u := newWeeklyUse(weeklyNow)
	if err := u.read(context.Background(), st, guild, channel); err != nil {
		t.Fatal(err)
	}
	return u
}

func TestWeeksOfUse(t *testing.T) {
	t.Parallel()
	st := weeklyStore(t)
	// records begin on Thursday, 3 December; the older turn is outside the twelve weeks
	weeklyTurn(t, st, "2026-09-01", "c", "p1", "answered", "", 50)
	weeklyMessages(t, st, "2026-12-03", "c", "p1", 10)
	weeklyTurn(t, st, "2026-12-03", "c", "p1", "answered", "", 100)
	// a whole week, its first and its last day
	weeklyMessages(t, st, "2026-12-07", "c", "p1", 150)
	weeklyMessages(t, st, "2026-12-13", "d", "p2", 50)
	weeklyTurn(t, st, "2026-12-07", "c", "p1", "answered", "call", 100)
	weeklyTurn(t, st, "2026-12-07", "c", "p1", "answered", "follow", 200)
	weeklyTurn(t, st, "2026-12-13", "d", "p2", "error", "call", 0)
	weeklyTurn(t, st, "2026-12-13", "d", "", "answered", "call", 900) // somebody whose reference is not known
	// none of these is a member's call in a room
	weeklyTurn(t, st, "2026-12-08", "c", "p3", "not_addressed", "call", 0)
	weeklyTurn(t, st, "2026-12-08", "c", "p3", "reacted", "", 0)
	weeklyTurn(t, st, "2026-12-08", "c", "p3", "answered", "banter", 5000)
	weeklyTurn(t, st, "2026-12-08", "c", "p3", "answered", "chime_in", 5000)
	weeklyTurn(t, st, "2026-12-08", "c", "p3", "answered", "scheduled", 5000)
	weeklyTurn(t, st, "2026-12-08", "dm", "p3", "answered", "call", 5000)
	weeklyTurn(t, st, "2026-12-08", "lab", "p3", "answered", "call", 5000)
	// the running week: calls, and nobody wrote where messages are counted
	weeklyTurn(t, st, "2026-12-23", "c", "p1", "limited", "call", 0)

	got := readWeekly(t, st, "", "").list()
	want := []usageWeek{
		{From: "2026-11-30", Calls: 1, Callers: 1, Messages: 10, AnswerChars: 100, Partial: true},
		{From: "2026-12-07", Calls: 4, Callers: 2, Messages: 200, AnswerChars: 200},
		{From: "2026-12-14"},
		{From: "2026-12-21", Calls: 1, Callers: 1, Partial: true},
	}
	ratios := []float64{10, 2, -1, -1}
	if len(got) != len(want) {
		t.Fatalf("weeks %+v", got)
	}
	for i, w := range got {
		ratio := -1.0
		if w.Per100 != nil {
			ratio = *w.Per100
		}
		w.Per100 = nil
		if w != want[i] || math.Abs(ratio-ratios[i]) > 0.001 {
			t.Errorf("week %d: %+v with %v calls for 100 messages, want %+v with %v", i, w, ratio, want[i], ratios[i])
		}
	}
	if one := readWeekly(t, st, "g", "d").list(); len(one) != 3 || one[0].From != "2026-12-07" || one[0].Calls != 2 || one[0].Messages != 50 || !one[0].Partial || one[1].Partial {
		t.Errorf("one room, where the first thing happened on a Sunday: %+v", one)
	}
	if none := readWeekly(t, st, "g", "nobody").list(); none == nil || len(none) != 0 {
		t.Errorf("a room nothing happened in: %+v", none)
	}
	if _, err := st.DB.Exec(`INSERT INTO channel_threads(thread_id, guild_id, parent_id, created_at, last_at) VALUES('d', 'g', 'c', '', '')`); err != nil {
		t.Fatal(err)
	}
	if room := readWeekly(t, st, "g", "c").list(); room[1].Calls != 4 || room[1].Messages != 200 {
		t.Errorf("a room has its threads with it: %+v", room[1])
	}
}

// Who used to call and stopped is told as a count, and only where it says nothing about one person.
func TestPeopleWhoStoppedCalling(t *testing.T) {
	t.Parallel()
	st := weeklyStore(t)
	call := func(person string, days ...string) {
		for _, day := range days {
			weeklyTurn(t, st, day, "c", person, "answered", "call", 10)
		}
	}
	// the last 14 days begin on 10 December, the four weeks before them on 12 November
	call("goes-on", "2026-11-12", "2026-12-01", "2026-12-23")
	call("back-on-the-first-day", "2026-11-20", "2026-12-09", "2026-12-10")
	call("stopped", "2026-11-12", "2026-12-09")
	call("once", "2026-12-03", "2026-12-09") // two days of one of the four weeks
	unknown := func() {
		t.Helper()
		if regular, stopped, ok := readWeekly(t, st, "", "").stopped(); ok {
			t.Fatalf("told for too few people or days: %d of %d", stopped, regular)
		}
	}
	unknown()
	call("fourth", "2026-11-13", "2026-11-25", "2026-12-20")
	call("once-too", "2026-11-13")
	unknown() // six people, and only four of them used to call
	call("fifth", "2026-11-13", "2026-11-25", "2026-12-20")
	regular, stopped, ok := readWeekly(t, st, "", "").stopped()
	if !ok || regular != 5 || stopped != 1 {
		t.Fatalf("%d of %d regular callers stopped (known: %v), want 1 of 5", stopped, regular, ok)
	}
	if _, _, ok := readWeekly(t, st, "g", "c").stopped(); !ok {
		t.Fatal("the room they called in")
	}
	// a room that the bot came to in the middle of those weeks: too new to say who stopped
	for _, person := range []string{"n1", "n2", "n3", "n4", "n5"} {
		for _, day := range []string{"2026-11-30", "2026-12-08"} {
			weeklyTurn(t, st, day, "new", person, "answered", "call", 10)
		}
	}
	if regular, stopped, ok := readWeekly(t, st, "g", "new").stopped(); ok {
		t.Fatalf("a new room: %d of %d", stopped, regular)
	}
	if _, err := st.DB.Exec(`DELETE FROM turn_log WHERE day='2026-11-12'`); err != nil { // kept for 41 days only
		t.Fatal(err)
	}
	unknown()
}

// A room nobody has called the bot in was recorded all the same: its weeks are whole ones from its first message on.
func TestAQuietRoomsWeeksAreWhole(t *testing.T) {
	t.Parallel()
	st := weeklyStore(t)
	weeklyTurn(t, st, "2026-10-01", "c", "p1", "answered", "call", 10)
	weeklyMessages(t, st, "2026-10-01", "c", "p1", 1)
	weeklyMessages(t, st, "2026-11-30", "quiet", "p2", 5)
	weeklyMessages(t, st, "2026-12-09", "quiet", "p2", 5)
	weeklyTurn(t, st, "2026-12-16", "quiet", "p2", "answered", "call", 10)
	weeks := readWeekly(t, st, "g", "quiet").list()
	if len(weeks) != 4 || weeks[0].From != "2026-11-30" || weeks[0].Partial || weeks[1].Partial || weeks[2].Partial || !weeks[3].Partial {
		t.Fatalf("%+v", weeks)
	}
}

func TestStatsWeeklyAnswers(t *testing.T) {
	t.Parallel()
	s := stillService(t)
	res := s.Execute(context.Background(), action.Request{Action: "stats.weekly", Input: testutil.MustJSON(t, map[string]any{"guild_id": "g", "channel_id": "c"})})
	if !res.OK || res.Output["timezone"] == "" || res.Output["quiet_days"] != usageQuietDays || res.Output["weeks"] == nil {
		t.Fatalf("%+v %+v", res.Output, res.Error)
	}
	if _, told := res.Output["stopped"]; told {
		t.Fatalf("nobody called: %+v", res.Output)
	}
}

// Every decision the console has a name for is counted under a name of its own, or its group's, in the daily statistics:
// one that nobody listed there is lost among "other".
func TestConversationDecisionsAreCountedByName(t *testing.T) {
	t.Parallel()
	var texts map[string]string
	testutil.LoadJSON(t, filepath.Join(testutil.RepoRoot(t), "locales", "ui", "en.json"), &texts)
	seen := 0
	for key := range texts {
		if rest, ok := strings.CutPrefix(key, "conv.d."); ok {
			_, decision, _ := strings.Cut(rest, ".")
			seen++
			if foldConvDecision(decision) == statsOther {
				t.Errorf("%s is counted as %q", key, statsOther)
			}
		}
	}
	if seen < 20 {
		t.Fatalf("only %d decisions have a name", seen)
	}
}
