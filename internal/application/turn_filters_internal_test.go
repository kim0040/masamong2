package application

import (
	"slices"
	"strings"
	"testing"
)

// filteredTurns is a history in which every turn went differently.
func filteredTurns(t *testing.T) *Service {
	t.Helper()
	s := privacyService(t)
	turn := func(id, outcome string, hits, ms int, tools string, body map[string]any) {
		body["message"], body["message_id"] = "q "+id, "m-"+id
		rec := TurnRecord{ID: id, GuildID: "g", ChannelID: "c", SpeakerID: "alice", Outcome: outcome, Hits: hits, LatencyMS: ms, Body: body}
		if tools != "" {
			rec.Tools = strings.Split(tools, ",")
		}
		s.recordTurn(rec)
	}
	turn("searched", "answered", 0, 9000, "weather.now,search.web", map[string]any{"answer": "18 degrees"})
	turn("remembered", "answered", 3, 4000, "", map[string]any{"answer": "On 24 December.", "memory_state": "search"})
	turn("both", "answered", 1, 21000, "web.read", map[string]any{"answer": "Yes, 3 of them.", "memory_state": "search"})
	turn("number", "answered", 0, 2000, "", map[string]any{"answer": "It has 7 floors.", "memory_state": "skip"})
	turn("nothing-found", "answered", 0, 2000, "", map[string]any{"answer": "It has 8 floors.", "memory_state": "search"})
	turn("long", "answered", 0, 2000, "", map[string]any{"answer": strings.Repeat("가", 200)})
	turn("chat", "answered", 0, 2000, "", map[string]any{"answer": strings.Repeat("가", 199)})
	turn("picture", "answered", 0, 2000, "", map[string]any{"answer": "I see 4 cats.", "vision": map[string]any{"mode": "native"}})
	turn("not-looked", "answered", 0, 2000, "", map[string]any{"answer": "There are 5 cats.", "vision": map[string]any{"mode": "skipped", "skipped": []any{"off"}}})
	turn("known", "answered", 0, 2000, "", map[string]any{"answer": "At 6, as ever.", "memory_state": "search", "rag_state": "room_memory"}) // found, and in the room's own memory already
	turn("no-words", "answered", 0, 2000, "", map[string]any{"body_free": "metadata", "answer": ""})
	turn("other-tool", "answered", 0, 2000, "research.notes", map[string]any{"answer": "9 notes"})    // not a web search
	turn("failed", "error", 2, 30000, "search.web", map[string]any{"answer": "", "error": "timeout"}) // it searched, and never answered
	turn("late", "limited", 0, 10, "", map[string]any{"answer": ""})
	return s
}

func listedTurns(t *testing.T, s *Service, input map[string]any) []string {
	t.Helper()
	r := markCall(s, "turns.list", input)
	if !r.OK {
		t.Fatalf("%v: %+v", input, r.Error)
	}
	var ids []string
	for _, tr := range r.Output["turns"].([]TurnRecord) {
		ids = append(ids, tr.ID)
	}
	slices.Sort(ids)
	return ids
}

// The filters find the turns behind the counts of the page: by what happened after the answer, what was said about it,
// what the operator said, and what the answer rested on.
func TestTurnsAreFoundByWhatWentWrong(t *testing.T) {
	t.Parallel()
	s := filteredTurns(t)
	for _, f := range []struct {
		turn, user, source string
		rating             int
	}{{"number", "u1", "implicit:correction", 0}, {"chat", "u1", "implicit:recall", 0}, {"long", "u2", "implicit:retag", 0}, {"both", "u1", "implicit:laugh", 0},
		{"searched", "u1", "menu", -1}, {"searched", "u2", "reaction:👍", 1}, {"remembered", "u2", "menu", 1}} {
		s.putFeedback(f.turn, f.user, f.source, f.rating, "")
	}
	mark := func(id, verdict string) {
		t.Helper()
		if r := markCall(s, "turns.mark", map[string]any{"id": id, "verdict": verdict}); !r.OK {
			t.Fatalf("%s: %+v", id, r.Error)
		}
	}
	mark("long", "right")
	mark("both", "wrong")
	mark("remembered", "stale")

	for _, c := range []struct {
		filter map[string]any
		want   string
	}{
		{map[string]any{"signal": "correction"}, "number"},
		{map[string]any{"signal": "recall"}, "chat"},
		{map[string]any{"signal": "thanks"}, ""},
		{map[string]any{"rated": "bad"}, "searched"}, // the operator's 'wrong' is not a person's rating
		{map[string]any{"rated": "good"}, "remembered searched"},
		{map[string]any{"mark": "wrong"}, "both"},
		{map[string]any{"mark": "stale"}, "remembered"},
		{map[string]any{"mark": "none", "kind": "search"}, "searched"},
		{map[string]any{"kind": "search"}, "both searched"},
		{map[string]any{"kind": "memory"}, "both remembered"},
		{map[string]any{"kind": "unchecked"}, "long not-looked nothing-found number"},
		{map[string]any{"kind": "unchecked", "memory_state": "search"}, "nothing-found"},
		{map[string]any{"memory_state": "search"}, "both known nothing-found remembered"},
		{map[string]any{"min_ms": 9000}, "both failed searched"},
		{map[string]any{"preset": "needs_look"}, "failed number searched"}, // 'long' was tagged again, and judged since
		{map[string]any{"preset": "needs_look", "outcome": "answered", "channel_id": "c"}, "number searched"},
		{map[string]any{"kind": "memory", "since": "2999-01-01T00:00:00Z"}, ""},
	} {
		if got := strings.Join(listedTurns(t, s, c.filter), " "); got != c.want {
			t.Errorf("%v: %q, want %q", c.filter, got, c.want)
		}
	}
	for _, bad := range []map[string]any{{"signal": "anger"}, {"rated": "so-so"}, {"mark": "maybe"}, {"kind": "other"}, {"preset": "all"}} {
		if r := markCall(s, "turns.list", bad); r.OK {
			t.Errorf("%v was accepted", bad)
		}
	}
}

// A rare thing is looked for in every row, so a filtered list has a start, and says so when nobody asked for it.
func TestAFilteredListSaysHowFarBackItGoes(t *testing.T) {
	t.Parallel()
	s := filteredTurns(t)
	if _, err := s.Store.DB.Exec(`UPDATE turn_log SET at='2020-01-01T00:00:00Z' WHERE id='both'`); err != nil {
		t.Fatal(err)
	}
	r := markCall(s, "turns.list", map[string]any{"kind": "memory"})
	if since, _ := r.Output["since"].(string); since == "" || len(r.Output["turns"].([]TurnRecord)) != 1 {
		t.Fatalf("since %q, %d turns", since, len(r.Output["turns"].([]TurnRecord)))
	}
	if got := listedTurns(t, s, map[string]any{"kind": "memory", "since": "2019-01-01T00:00:00Z"}); len(got) != 2 {
		t.Fatalf("a start that was asked for: %v", got)
	}
	if r := markCall(s, "turns.list", map[string]any{"outcome": "answered"}); r.Output["since"] != nil || len(r.Output["turns"].([]TurnRecord)) != 12 {
		t.Fatalf("a plain list has no start: %v", r.Output["since"])
	}
}

// The draw can be made from each kind of answer, and the marks are counted by kind: from what the turn was when it was
// marked, since its detail goes sooner than the mark.
func TestMarksAreCountedByTheKindOfAnswer(t *testing.T) {
	t.Parallel()
	s := filteredTurns(t)
	for kind, want := range map[string]string{"": "both searched", "search": "both searched", "memory": "both remembered", "unchecked": "long not-looked nothing-found number",
		"any": "both chat known long not-looked nothing-found number other-tool picture remembered searched"} {
		in := map[string]any{"n": 50}
		if kind != "" {
			in["kind"] = kind
		}
		r := markCall(s, "turns.sample", in)
		if !r.OK {
			t.Fatalf("%q: %+v", kind, r.Error)
		}
		var ids []string
		for _, tr := range r.Output["turns"].([]TurnRecord) {
			ids = append(ids, tr.ID)
		}
		slices.Sort(ids)
		if got := strings.Join(ids, " "); got != want {
			t.Errorf("draw of %q: %q, want %q", kind, got, want)
		}
	}
	if r := markCall(s, "turns.sample", map[string]any{"kind": "guesses"}); r.OK {
		t.Error("an unknown kind was accepted")
	}
	for id, verdict := range map[string]string{"both": "right", "searched": "wrong", "number": "wrong", "picture": "right", "long": "stale"} {
		if r := markCall(s, "turns.mark", map[string]any{"id": id, "verdict": verdict}); !r.OK {
			t.Fatalf("%s: %+v", id, r.Error)
		}
	}
	want := []map[string]any{{"kind": "search", "right": 1, "wrong": 1, "stale": 0}, {"kind": "memory", "right": 1, "wrong": 0, "stale": 0},
		{"kind": "unchecked", "right": 0, "wrong": 1, "stale": 1}, {"kind": "other", "right": 1, "wrong": 0, "stale": 0}}
	check := func(when string) {
		t.Helper()
		got := markCall(s, "turns.marks", nil).Output["kinds"].([]map[string]any)
		if len(got) != len(want) {
			t.Fatalf("%s: %v", when, got)
		}
		for i := range want {
			for k, v := range want[i] {
				if got[i][k] != v {
					t.Errorf("%s: %v, want %v", when, got[i], want[i])
					break
				}
			}
		}
	}
	check("fresh")
	if _, err := s.Store.DB.Exec(`UPDATE turn_log SET body='{}'`); err != nil {
		t.Fatal(err)
	}
	check("after the details are gone")
	// marks from before the kinds were kept are told from the turn, as far as it still says
	if _, err := s.Store.DB.Exec(`UPDATE turn_feedback SET reason='' WHERE source='operator' AND turn_id IN ('both','searched')`); err != nil {
		t.Fatal(err)
	}
	check("an older mark")
}
