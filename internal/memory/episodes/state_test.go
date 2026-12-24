package episodes

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParseStateValidatesAndCarries(t *testing.T) {
	p := tripPrompt(t)
	// a state stored by an older version also has questions and notes: they load and are not shown to the model
	var prev State
	if err := json.Unmarshal([]byte(`{"threads":[{"label":"{@ref-은비} 이사","who":["ref-은비"],"status":"active","last":"old1","last_at":"2026-10-09T11:00:00Z","ev":["old1"]}],
		"open_questions":[{"q":"누가 차 가져와?","who":["ref-민수"],"last_at":"2026-10-09T11:00:00Z","ev":["old2"]}],"mood":{"text":"신남","last_at":"2026-10-09T11:00:00Z","ev":["old3"]}}`), &prev); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(prev.Evidence(), []string{"old1", "old2", "old3"}) || !slices.Equal(prev.Refs(), []string{"ref-은비", "ref-민수"}) {
		t.Fatalf("a deletion still finds what an older state cites: %v %v", prev.Evidence(), prev.Refs())
	}
	rendered := p.Previous(prev)
	if rendered != "[t1] {p4} 이사 (p4; active)" {
		t.Fatalf("previous: %q", rendered)
	}
	if rest := p.Previous(State{OpenQuestions: prev.OpenQuestions}); rest != "-" {
		t.Fatalf("a state without topics: %q", rest)
	}
	p.Previous(prev)
	st, problems, err := p.ParseState(`{"threads":[
		{"from":null,"label":"가평 캠핑","gist":"{p1}와 {p2}가 27일로 정함","who":["p1","p2"],"status":"active","ev":["m2","m4"]},
		{"from":"t1","label":"{p4} 이사","who":[],"status":"cooling","ev":[]},
		{"label":"봇 칭찬","who":[],"ev":["m3"]},
		{"label":"근거 없음","ev":[]}],
		"open_questions":[{"from":"q1","q":"누가 차 가져와?","who":["p1"],"ev":[]}],
		"mood":{"text":"신남","ev":[]},"banter":"서로 놀림"}`, false)
	if err != nil || len(problems) != 2 {
		t.Fatalf("%v %v", err, problems)
	}
	if len(st.Threads) != 2 || st.Threads[0].Gist != "{@ref-민수}와 {@ref-지영}가 27일로 정함" || st.Threads[0].Last != "t4" || !slices.Equal(st.Threads[0].Who, []string{"ref-민수", "ref-지영"}) {
		t.Fatalf("thread 1: %+v", st.Threads)
	}
	if c := st.Threads[1]; c.Status != "cooling" || !slices.Equal(c.Ev, []string{"old1"}) || c.LastAt != "2026-10-09T11:00:00Z" || !slices.Equal(c.Who, []string{"ref-은비"}) {
		t.Fatalf("carried thread: %+v", c)
	}
	if st.OpenQuestions != nil || st.Mood != nil || st.Banter != nil {
		t.Fatalf("only topics are read from an answer: %+v", st)
	}
	if !slices.Equal(st.Evidence(), []string{"t2", "t4", "old1"}) {
		t.Fatalf("evidence: %v", st.Evidence())
	}
	if !slices.Equal(st.Refs(), []string{"ref-민수", "ref-지영", "ref-은비"}) {
		t.Fatalf("refs: %v", st.Refs())
	}
	// at most four topics, labels fit
	var many []string
	for i := 0; i < 6; i++ {
		many = append(many, `{"label":"화제","ev":["m1"]}`)
	}
	st, problems, _ = p.ParseState(`{"threads":[`+strings.Join(many, ",")+`]}`, false)
	if len(st.Threads) != MaxThreads || len(problems) != 2 {
		t.Fatalf("cap: %d %v", len(st.Threads), problems)
	}
	if _, _, err := p.ParseState(`{"mood":"x"}`, true); err != ErrParse {
		t.Fatal("threads key is required")
	}
	if _, problems, _ := p.ParseState(`{"threads":[{"label":"`+strings.Repeat("가", 41)+`","ev":["m1"]}]}`, false); len(problems) != 1 {
		t.Fatal("long label")
	}
}

// An answer that was cut off at its length gives the topics it has in full; a broken one that was not cut gives none.
func TestParseStateReadsTheCompleteTopicsOfACutAnswer(t *testing.T) {
	p := tripPrompt(t)
	const trip = `{"label":"가평 캠핑","gist":"{p1}와 {p2}가 27일로 정함","who":["p1","p2"],"status":"active","ev":["m2","m4"]}`
	const car = `{"label":"차편","gist":"","who":["p1"],"status":"active","ev":["m4"]}`
	for _, c := range []struct {
		name, answer string
		topics       []string
		problems     int
	}{
		{"in the second topic", `{"threads":[` + trip + `,{"label":"차편","gist":"{p1}가 차를`, []string{"가평 캠핑"}, 1},
		{"between two topics", `{"threads":[` + trip + `,`, []string{"가평 캠핑"}, 1},
		{"after the list", `{"threads":[` + trip + `,` + car + `]`, []string{"가평 캠핑", "차편"}, 1},
		{"in a fenced block", "```json\n" + `{"threads":[` + trip + `,{"label"`, []string{"가평 캠핑"}, 1},
		{"after another member", `{"note":{"a":[1,2]},"threads":[` + trip + `,{`, []string{"가평 캠핑"}, 1},
		{"a complete topic without evidence", `{"threads":[{"label":"근거 없음","ev":[]},` + trip + `,{"la`, []string{"가평 캠핑"}, 2},
		{"after everything", `{"threads":[` + trip + `]}` + "\n설명: ", []string{"가평 캠핑"}, 0},
	} {
		st, problems, err := p.ParseState(c.answer, true)
		var got []string
		for _, th := range st.Threads {
			got = append(got, th.Label)
		}
		if err != nil || !slices.Equal(got, c.topics) || len(problems) != c.problems {
			t.Errorf("cut %s: topics %v problems %v err %v", c.name, got, problems, err)
		}
		if _, _, err := p.ParseState(c.answer, false); (err == nil) != (c.problems == 0) {
			t.Errorf("%s, not cut: %v", c.name, err)
		}
	}
	// an earlier topic the answer did not come to is still what it was; one it continues is not there twice
	p.Previous(State{Threads: []Thread{{Label: "이사", Who: []string{"ref-은비"}, Status: "active", Last: "old1", LastAt: "2026-10-09T11:00:00Z", Ev: []string{"old1"}},
		{Label: "여행 얘기", Status: "active", Last: "old2", LastAt: "2026-10-09T11:00:00Z", Ev: []string{"old2"}}}})
	goesOn := strings.Replace(trip, `{"label"`, `{"from":"t2","label"`, 1)
	for _, c := range []struct {
		name, answer string
		topics       []string
	}{
		{"cut after one that continues the second", `{"threads":[` + goesOn + `,{"label":"차`, []string{"가평 캠핑", "이사"}},
		{"complete: what it leaves out has ended", `{"threads":[` + goesOn + `]}`, []string{"가평 캠핑"}},
		{"complete and empty", `{"threads":[]}`, nil},
	} {
		st, _, err := p.ParseState(c.answer, true)
		var got []string
		for _, th := range st.Threads {
			got = append(got, th.Label)
		}
		if err != nil || !slices.Equal(got, c.topics) {
			t.Errorf("%s: topics %v, want %v (%v)", c.name, got, c.topics, err)
		}
	}
	for _, none := range []string{"", "{", `{"thr`, `{"threads"`, `{"threads":`, `{"threads":[`, `{"threads":[{"label":"가평 캠핑","gist":"{p1}와`, `{"threads":null`, `{"mood":{"text":"신`, "생각해 보면 이 방은"} {
		if st, _, err := p.ParseState(none, true); err != ErrParse {
			t.Errorf("nothing complete in %q: %+v %v", none, st, err)
		}
	}
}

// What used to cost a whole topic: a gist a little too long, a line of the bot's among the evidence. Neither is a
// problem now, so the model is not asked a second time either.
func TestParseStateKeepsATopicWithSmallFaults(t *testing.T) {
	p := tripPrompt(t)
	long := "{p1}가 가평 캠핑을 제안하고 27일로 정했다. " + strings.Repeat("그 뒤로 준비물 얘기가 길게 이어졌다 ", 7) + "{p2}도 온다"
	for _, c := range []struct {
		name, thread, gist string
		ev                 []string
		problem            string
	}{
		{"a gist a little over what was asked for", `"gist":"` + strings.Repeat("가", 150) + `","ev":["m1"]`, strings.Repeat("가", 150), []string{"t1"}, ""},
		{"the bot's line among the evidence", `"gist":"{p1}가 제안","ev":["m1","m3","m2"]`, "{@ref-민수}가 제안", []string{"t1", "t2"}, ""},
		{"nothing but the bot's line", `"gist":"봇이 응원함","ev":["m3"]`, "", nil, "thread 1: evidence is the bot's line"},
		{"a line that is not there", `"gist":"x","ev":["m1","m77"]`, "", nil, "thread 1: evidence not in the input"},
	} {
		st, problems, err := p.ParseState(`{"threads":[{"label":"가평 캠핑",`+c.thread+`}]}`, false)
		if err != nil || strings.Join(problems, "|") != c.problem {
			t.Errorf("%s: problems %q, %v", c.name, problems, err)
			continue
		}
		if c.problem == "" && (len(st.Threads) != 1 || st.Threads[0].Gist != c.gist || !slices.Equal(st.Threads[0].Ev, c.ev)) {
			t.Errorf("%s: %+v", c.name, st.Threads)
		}
	}
	st, problems, err := p.ParseState(`{"threads":[{"label":"가평 캠핑","gist":"`+long+`","ev":["m1"]}]}`, false)
	if err != nil || len(problems) != 0 || len(st.Threads) != 1 {
		t.Fatalf("a long gist: %+v %v %v", st, problems, err)
	}
	if g := st.Threads[0].Gist; !strings.HasPrefix(g, "{@ref-민수}가 가평 캠핑을 제안하고 27일로 정했다. 그 뒤로") || !strings.HasSuffix(g, " 그 뒤로…") || strings.Contains(g, "{p") {
		t.Errorf("a long gist became %q", g)
	}
	// the number of a person written without braces is not cut to somebody else's
	p = tripPrompt(t)
	for n := range 40 {
		gist := strings.Repeat("가", 120+n) + " p2가 27일, p1.5판"
		st, _, err := p.ParseState(`{"threads":[{"label":"가평 캠핑","gist":"`+gist+`","ev":["m1"]}]}`, false)
		if err != nil || len(st.Threads) != 1 || strings.Contains(st.Threads[0].Gist, "{@ref-민수}") {
			t.Fatalf("%d letters before: %+v %v", 120+n, st, err)
		}
	}
	for text, want := range map[string]string{
		"짧은 말": "짧은 말",
		strings.Repeat("가", 12) + ". " + strings.Repeat("나", 30): strings.Repeat("가", 12) + ".",
		strings.Repeat("가", 30):                                  strings.Repeat("가", 19) + "…",
		"가나다라마바사 아자차카타 {p12}가 했다고 함":                             "가나다라마바사 아자차카타…",
		"가나다라마바사아자차카타파 v2.p1.5판 이야기":                             "가나다라마바사아자차카타파…",
	} {
		if got := shortened(text, 20); got != want {
			t.Errorf("shortened %q = %q, want %q", text, got, want)
		}
	}
}

// A topic nobody mentioned again keeps what it said: the model wrote "not mentioned" over it. One that goes on is
// rewritten.
func TestParseStateKeepsWhatAnUnmentionedTopicSaid(t *testing.T) {
	p := tripPrompt(t)
	was := Thread{Label: "{@ref-은비} 이사", Gist: "{@ref-은비}가 다음 달에 이사함", Who: []string{"ref-은비"}, Status: "active", Last: "old1", LastAt: "2026-10-09T11:00:00Z", Ev: []string{"old1"}}
	p.Previous(State{Threads: []Thread{was, {Label: "여행", Gist: "어디로 갈지", Status: "active", Last: "old2", LastAt: "2026-10-09T11:00:00Z", Ev: []string{"old2"}}}})
	st, problems, err := p.ParseState(`{"threads":[
		{"from":"t2","label":"가평 캠핑","gist":"27일로 정함","who":["p1"],"status":"active","ev":["m4"]},
		{"from":"t1","label":"{p4} 이사","gist":"새 대화에서 언급 없음","who":["p4"],"status":"cooling","ev":[]},
		{"from":"t1","label":"이사 얘기","gist":"봇이 답함","status":"active","ev":["m3"]}]}`, false)
	if err != nil || len(problems) != 0 || len(st.Threads) != 2 {
		t.Fatalf("%+v %v %v", st, problems, err)
	}
	if got := st.Threads[0]; got.Label != "가평 캠핑" || got.Gist != "27일로 정함" || got.Status != "active" || !slices.Equal(got.Ev, []string{"t4", "old2"}) {
		t.Errorf("the topic that goes on: %+v", got)
	}
	was.Status = "cooling"
	if got := st.Threads[1]; got.Gist != was.Gist || got.Label != was.Label || got.Status != "cooling" || got.LastAt != was.LastAt || !slices.Equal(got.Ev, was.Ev) || !slices.Equal(got.Who, was.Who) {
		t.Errorf("the topic nobody mentioned: %+v", got)
	}
}

func TestStateAges(t *testing.T) {
	now := time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) string { return now.Add(-d).Format(time.RFC3339) }
	st := State{Threads: []Thread{{Label: "a", Status: "active", LastAt: at(5 * time.Minute)}, {Label: "b", Status: "active", LastAt: at(40 * time.Minute)}, {Label: "c", Status: "active", LastAt: at(4 * time.Hour)}},
		OpenQuestions: []Question{{Q: "q", LastAt: at(4 * time.Hour)}}, Mood: &Note{Text: "m", LastAt: at(time.Hour)}, Banter: &Note{Text: "b", LastAt: at(5 * time.Hour)}}
	st.Age(now)
	if len(st.Threads) != 2 || st.Threads[0].Status != "active" || st.Threads[1].Status != "cooling" || len(st.OpenQuestions) != 0 || st.Mood == nil || st.Banter != nil {
		t.Fatalf("%+v", st)
	}
}

func TestScheduleDebounces(t *testing.T) {
	var s Schedule
	now := time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)
	if s.Due(4, now.Add(-time.Hour), now) || !s.Due(5, now.Add(-3*time.Minute), now) || s.Due(10, now.Add(-time.Minute), now) || !s.Due(40, now, now) {
		t.Fatal("debounce")
	}
	if !s.Full(0) || s.Full(1) || !s.Full(6) {
		t.Fatal("full every 6 updates")
	}
}
