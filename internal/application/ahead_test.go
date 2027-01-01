package application_test

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"masamong/internal/application"
	"masamong/internal/config"
	"masamong/internal/lang"
	"masamong/internal/memory/engine"
	"masamong/internal/testutil"
	"masamong/internal/tools"
)

// aheadHost is the models of a turn, each call with its kind: "refer" (which of the room's lines the call needs),
// "plan", "loop" (the tool loop's first round), "loop2" (a later one) and "answer". It keeps the order the calls came
// in, and before may hold one up.
type aheadHost struct {
	refer  string // what "refer" picks
	loop   []map[string]any
	before func(ctx context.Context, kind string, nth int) // on the host's goroutine, before the call is answered
	refuse map[string]int                                  // how many calls of a kind get an error first

	mu    sync.Mutex
	order []string
	body  map[string][]string
	seen  map[string]chan struct{} // closed when the first call of a kind has come
}

const aheadCallUSD = 0.0001

func (h *aheadHost) came(kind string) chan struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.cameLocked(kind)
}

func (h *aheadHost) cameLocked(kind string) chan struct{} {
	if h.seen == nil {
		h.seen = map[string]chan struct{}{}
	}
	if h.seen[kind] == nil {
		h.seen[kind] = make(chan struct{})
	}
	return h.seen[kind]
}

func (h *aheadHost) calls(kind string) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.body[kind])
}

func (h *aheadHost) came1st() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.order)
}

func (h *aheadHost) start(t *testing.T) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			http.NotFound(w, r)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var in struct {
			Tools json.RawMessage `json:"tools"`
		}
		_ = json.Unmarshal(raw, &in)
		body, kind := string(raw), "answer"
		switch {
		case len(in.Tools) > 0 && strings.Contains(body, `"role":"tool"`):
			kind = "loop2"
		case len(in.Tools) > 0:
			kind = "loop"
		case strings.Contains(body, "refers_to"):
			kind = "refer"
		case strings.Contains(body, "tool_plan"):
			kind = "plan"
		}
		h.mu.Lock()
		h.order = append(h.order, kind)
		if h.body == nil {
			h.body = map[string][]string{}
		}
		h.body[kind] = append(h.body[kind], body)
		nth := len(h.body[kind])
		if seen := h.cameLocked(kind); nth == 1 {
			close(seen)
		}
		msg := map[string]any{"role": "assistant", "content": "알겠어"}
		switch kind {
		case "refer":
			msg["content"] = `{"refers_to": [` + h.refer + `]}`
		case "plan":
			msg["content"] = `{"memory_requirement":"none","tool_plan":[]}`
		case "loop", "loop2":
			msg["content"] = "-"
			if len(h.loop) > 0 {
				msg, h.loop = h.loop[0], h.loop[1:]
			}
		}
		refused := h.refuse[kind] >= nth
		h.mu.Unlock()
		if h.before != nil {
			h.before(r.Context(), kind, nth)
		}
		if refused {
			http.Error(w, `{"error":{"message":"no such model","type":"invalid_request_error"}}`, http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": msg, "finish_reason": "stop"}},
			"usage": map[string]any{"prompt_tokens": 100, "completion_tokens": 10, "cost": aheadCallUSD}})
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// aheadSvc is a room where Alex has said something nobody answered, and Chris calls the bot: the classifier has a line
// to look at.
func aheadSvc(t *testing.T, h *aheadHost, change func(*config.Document)) (*application.Service, application.ChatInput) {
	t.Helper()
	svc := setupSvc(t)
	svc.CallAheadToOwnServersForTest()
	svc.SetEnvForTest(t, "FAKE_AHEAD_KEY", "k")
	url := h.start(t)
	applyDoc(t, svc, func(d *config.Document) {
		d.Providers["openrouter"] = config.Provider{Kind: config.KindOpenAI, BaseURL: url, CredentialRef: "env:FAKE_AHEAD_KEY"}
		d.Providers["openmeteo"] = config.Provider{Kind: config.KindOpenMeteo, Disabled: true}
		d.Models["planner"] = config.Model{Provider: "openrouter", Model: "fake/planner"}
		d.Models["response"] = config.Model{Provider: "openrouter", Model: "fake/response", PriceInPerMTok: 1, PriceOutPerMTok: 2}
		d.Memory.Retrieve = "off"
		d.Tools = map[string]tools.Settings{"search.web": {Chat: boolp(false)}}
		d.Chat.ToolMode = "loop"
		if change != nil {
			change(d)
		}
	})
	now := time.Now()
	svc.Observe(application.ObservedMessage{GuildID: "g", ChannelID: "c", MessageID: "1", AuthorID: "ua", AuthorName: "Alex", Content: "이번 주말 제주도 갈까", At: now.Add(-30 * time.Second)})
	svc.Observe(application.ObservedMessage{GuildID: "g", ChannelID: "c", MessageID: "2", AuthorID: "uc", AuthorName: "Chris", Content: "@마사몽 저거 어때?", At: now, Mentions: []string{"bot"}})
	return svc, application.ChatInput{GuildID: "g", ChannelID: "c", MessageID: "2", Message: "@마사몽 저거 어때?", Speaker: "Chris", SpeakerID: "uc"}
}

// madeAhead is the turn's record of its calls made ahead.
func madeAhead(t *testing.T, svc *application.Service, turn string) (made, used, lost float64) {
	t.Helper()
	a, _ := turnBody(t, svc, turn)["ahead"].(map[string]any)
	return num(a["calls"]), num(a["used"]), num(a["lost_usd"])
}

func inTime(t *testing.T, what string, c <-chan struct{}) {
	t.Helper()
	select {
	case <-c:
	case <-time.After(5 * time.Second):
		t.Errorf("%s did not come", what)
	}
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

// While a small model looks which earlier lines the call needs, the planner and the tool loop are asked already. It
// needed none, so what they were asked is what the turn would have asked: they are not asked again.
func TestTheFirstCallsGoOutBesideTheLookAtEarlierLines(t *testing.T) {
	t.Parallel()
	h := &aheadHost{}
	h.before = func(_ context.Context, kind string, _ int) {
		if kind == "refer" { // it takes until the other two are there
			inTime(t, "the planner's call", h.came("plan"))
			inTime(t, "the loop's call", h.came("loop"))
		}
	}
	svc, in := aheadSvc(t, h, nil)
	res, err := svc.ChatTurn(context.Background(), in)
	if err != nil || res.Answer != "알겠어" {
		t.Fatalf("%+v %v", res, err)
	}
	if got := h.came1st(); len(got) != 4 || got[3] != "answer" {
		t.Fatalf("calls: %v", got)
	}
	if made, used, lost := madeAhead(t, svc, res.TurnID); made != 2 || used != 2 || lost != 0 {
		t.Fatalf("made %v, used %v, lost %v", made, used, lost)
	}
	turnCostsItsCalls(t, svc, res, 4)
}

// turnCostsItsCalls: what a turn costs is what its calls cost, each with the turn's id on the books.
func turnCostsItsCalls(t *testing.T, svc *application.Service, res application.ChatResultForTest, calls int) {
	t.Helper()
	turn, ledger := turnLedger(t, svc, res.TurnID, calls, 0)
	sum := 0.0
	for _, r := range rows(ledger["llm_calls"]) {
		sum += num(r["cost_usd"])
	}
	if want := float64(calls) * aheadCallUSD; !near(sum, want) || !near(res.CostUSD, want) || !near(num(turn["cost_usd"]), want) {
		t.Fatalf("%d calls cost %v: the ledger has %v, the result %v, the record %v", calls, want, sum, res.CostUSD, turn["cost_usd"])
	}
}

// It needed one: the turn asks with that line, and what was asked without it is not used. It has been paid for.
func TestCallsMadeForAnotherConversationAreNotTaken(t *testing.T) {
	t.Parallel()
	h := &aheadHost{refer: `"m1"`}
	h.before = func(_ context.Context, kind string, _ int) {
		if kind == "refer" {
			inTime(t, "the planner's call", h.came("plan"))
			inTime(t, "the loop's call", h.came("loop"))
			time.Sleep(50 * time.Millisecond) // both are answered
		}
	}
	svc, in := aheadSvc(t, h, nil)
	res, err := svc.ChatTurn(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"plan", "loop"} {
		got := h.calls(kind)
		if len(got) != 2 || strings.Contains(got[0], "제주도") || !strings.Contains(got[1], "제주도") {
			t.Fatalf("%s was asked %d times:\n%s", kind, len(got), strings.Join(got, "\n"))
		}
	}
	if got := h.calls("answer"); len(got) != 1 || !strings.Contains(got[0], "제주도") {
		t.Fatalf("the answer was asked for with:\n%s", strings.Join(got, "\n"))
	}
	if made, used, lost := madeAhead(t, svc, res.TurnID); made != 2 || used != 0 || !near(lost, 2*aheadCallUSD) {
		t.Fatalf("made %v, used %v, lost %v", made, used, lost)
	}
	turnCostsItsCalls(t, svc, res, 6)
}

// Where nobody waits for the turn, where a call more is counted, or where the operator turned it off, the turn asks one
// after the other as it always did.
func TestNothingIsAskedAheadWhereItIsNotWanted(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		doc func(*config.Document)
		in  func(*application.ChatInput)
	}{
		"turned off": {doc: func(d *config.Document) { d.Chat.PrepareAhead = "off" }},
		"a counted provider": {doc: func(d *config.Document) {
			p := d.Providers["openrouter"]
			p.DailyLimit = 100
			d.Providers["openrouter"] = p
		}},
		"a counted provider that stands in": {doc: func(d *config.Document) {
			p := d.Providers["openrouter"]
			p.DailyLimit = 100
			d.Providers["counted"] = p
			m := d.Models["planner"]
			m.Fallbacks = []config.ModelFallback{{Provider: "counted", Model: "fake/other"}}
			d.Models["planner"] = m
		}},
		"a counted provider for the answers": {doc: func(d *config.Document) {
			p := d.Providers["openrouter"]
			p.DailyLimit = 100
			d.Providers["counted"] = p
			d.Models["response"] = config.Model{Provider: "counted", Model: "fake/response"}
		}},
		"a remark of its own": {in: func(in *application.ChatInput) { in.Proactive = true }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := &aheadHost{}
			h.before = func(_ context.Context, kind string, _ int) {
				if kind == "refer" {
					time.Sleep(100 * time.Millisecond)
				}
			}
			svc, in := aheadSvc(t, h, c.doc)
			if c.in != nil {
				c.in(&in)
			}
			res, err := svc.ChatTurn(context.Background(), in)
			if err != nil {
				t.Fatal(err)
			}
			if got := h.came1st(); len(got) != 4 || got[0] != "refer" || got[3] != "answer" {
				t.Fatalf("calls: %v", got)
			}
			if turnBody(t, svc, res.TurnID)["ahead"] != nil {
				t.Fatal("the record speaks of calls made ahead")
			}
		})
	}
}

// Without a line to look at there is no classifier, and nothing to be ahead of.
func TestNothingIsAskedAheadOfNothing(t *testing.T) {
	t.Parallel()
	h := &aheadHost{}
	svc, in := aheadSvc(t, h, nil)
	in.ChannelID, in.MessageID = "c2", ""
	res, err := svc.ChatTurn(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if got := h.came1st(); len(got) != 3 || turnBody(t, svc, res.TurnID)["ahead"] != nil {
		t.Fatalf("calls: %v", got)
	}
}

// A call made ahead that fails is the call the turn would have made: the turn goes on without a plan as it does when
// the planner fails, and does not ask for one again.
func TestACallMadeAheadThatFailsIsNotRepeated(t *testing.T) {
	t.Parallel()
	h := &aheadHost{refuse: map[string]int{"plan": 100}}
	svc, in := aheadSvc(t, h, nil)
	res, err := svc.ChatTurn(context.Background(), in)
	if err != nil || res.Answer != "알겠어" {
		t.Fatalf("%+v %v", res, err)
	}
	asked := len(h.calls("plan"))
	off := &aheadHost{refuse: map[string]int{"plan": 100}}
	svc2, in2 := aheadSvc(t, off, func(d *config.Document) { d.Chat.PrepareAhead = "off" })
	if _, err := svc2.ChatTurn(context.Background(), in2); err != nil {
		t.Fatal(err)
	}
	if as := len(off.calls("plan")); asked != as {
		t.Fatalf("the planner's models were asked %d times, one after the other %d times", asked, as)
	}
	if made, used, _ := madeAhead(t, svc, res.TurnID); made != 2 || used != 2 {
		t.Fatalf("made %v, used %v", made, used)
	}
}

// The person says stop while the turn is still looking at the conversation. The calls made ahead end by themselves, and
// what they cost is on the books.
func TestCallsMadeAheadOfAStoppedTurnAreOnTheBooks(t *testing.T) {
	t.Parallel()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	h, stopped := &aheadHost{}, make(chan struct{})
	h.before = func(call context.Context, kind string, _ int) {
		switch kind {
		case "refer":
			inTime(t, "the planner's call", h.came("plan"))
			inTime(t, "the loop's call", h.came("loop"))
			stop()
			<-call.Done()
		case "plan", "loop":
			<-stopped
		}
	}
	svc, in := aheadSvc(t, h, nil)
	res, err := svc.ChatTurn(ctx, in)
	if err == nil {
		t.Fatalf("answered: %+v", res)
	}
	close(stopped)
	testutil.WaitFor(t, 5*time.Second, "both calls on the books", func() bool {
		_, ledger := turnLedger(t, svc, res.TurnID, 1, 0)
		paid := 0.0
		for _, r := range rows(ledger["llm_calls"]) {
			if r["class"] == "" {
				paid += num(r["cost_usd"])
			}
		}
		return near(paid, 2*aheadCallUSD)
	})
}

// The answer is asked for while the loop asks whether more is needed. It needs more, so that answer is given up. The
// host may bill it whole and never says so: the turn counts what it would cost.
func TestAnAnswerGivenUpIsBookedAtWhatItMayHaveCost(t *testing.T) {
	t.Parallel()
	h := &aheadHost{loop: []map[string]any{
		toolCallMsg([2]string{"weather__query", `{"region":"부산"}`}),
		toolCallMsg([2]string{"weather__query", `{"region":"서울"}`}),
	}}
	gone := make(chan struct{})
	h.before = func(call context.Context, kind string, nth int) {
		switch {
		case kind == "answer" && nth == 1:
			<-call.Done()
			close(gone)
		case kind == "loop2" && nth == 1:
			inTime(t, "the answer asked for ahead", h.came("answer"))
		}
	}
	svc, in := aheadSvc(t, h, nil)
	res, err := svc.ChatTurn(context.Background(), in)
	if err != nil || res.Answer != "알겠어" {
		t.Fatalf("%+v %v", res, err)
	}
	inTime(t, "the end of the answer given up", gone)
	calls := len(h.came1st())
	_, ledger := turnLedger(t, svc, res.TurnID, calls, 2)
	lost, sum := 0.0, 0.0
	for _, r := range rows(ledger["llm_calls"]) {
		sum += num(r["cost_usd"])
		if r["role"] == "response" && r["class"] != "" {
			lost += num(r["cost_usd"])
		}
	}
	// at 2 dollars a million: 700 tokens of an answer, and the prompt at 1 dollar a million
	if lost < 700*2e-6 || lost > 700*2e-6+0.02 {
		t.Fatalf("the answer given up is booked at %v: %+v", lost, ledger["llm_calls"])
	}
	if !near(sum, res.CostUSD) {
		t.Fatalf("the turn cost %v, its calls %v", res.CostUSD, sum)
	}
	ahead, _ := turnBody(t, svc, res.TurnID)["ahead"].(map[string]any)
	answer, _ := ahead["answer"].(map[string]any)
	if answer == nil || num(answer["started"]) != 2 || answer["used"] != true || !near(num(answer["lost_usd"]), lost) {
		t.Fatalf("the record: %v", ahead)
	}
}

func TestOwnServer(t *testing.T) {
	t.Parallel()
	for url, want := range map[string]bool{
		"http://127.0.0.1:11434/v1": true, "http://localhost:1234/v1": true, "http://[::1]:8080": true, "http://192.168.0.7:8000/v1": true, "http://10.1.2.3": true,
		"http://ollama:11434/v1": true, "http://box.local:8080/v1": true, "http://model.lan/v1": true, "http://100.101.102.103:8000/v1": true, "http://gpu.tail1234.ts.net:8000/v1": true, "http://host.docker.internal:11434/v1": true, "http://0.0.0.0:9": true,
		"https://openrouter.ai/api/v1": false, "https://api.anthropic.com": false, "https://8.8.8.8/v1": false, "https://100.128.0.1/v1": false, "": false, "::": false,
	} {
		if got := application.OwnServerForTest(url); got != want {
			t.Errorf("%q: %v", url, got)
		}
	}
}

// roomGateway is a Discord where the room takes part in the memory of its people.
type roomGateway struct{ application.DiscordInfo }

func (roomGateway) BotUser() (string, string) { return "bot", "bot" }
func (roomGateway) PersonMemoryChannels(string) map[string]bool {
	return map[string]bool{"c": true}
}

// Somebody of the room is named in the line the call is about, not in the call: the loop is told so once it is asked
// with that line, and the request made ahead of it, without the line, has no such name.
func TestTheLoopIsToldWhomTheLineBeforeNames(t *testing.T) {
	t.Parallel()
	h := &aheadHost{refer: `"m1"`}
	svc, in := aheadSvc(t, h, nil)
	svc.SetDiscord(roomGateway{})
	e, err := svc.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if ok, err := e.Capture(engine.LiveMessage{GuildID: "g", ChannelID: "c", AuthorID: "ub", AuthorName: "제주도", MessageID: "90", At: now.Add(-time.Hour), Content: "안녕"}); err != nil || !ok {
		t.Fatalf("seed: %v %v", ok, err)
	}
	if _, err := svc.ChatTurn(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	line := lang.Fill(lang.For("ko").Chat.ToolMembers, "names", "제주도")
	got := h.calls("loop")
	if len(got) != 2 || strings.Contains(got[0], line) || !strings.Contains(got[1], line) {
		for _, body := range got {
			_, asked, _ := strings.Cut(body, `"role":"user"`)
			t.Errorf("asked with: %.900s", asked)
		}
	}
}
