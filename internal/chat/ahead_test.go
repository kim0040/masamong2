package chat

import (
	"context"
	"errors"
	"math"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"masamong/internal/errclass"
)

// aheadLLM is latencyLLM with an answer model that notes what it was asked and when, and what became of it.
type aheadLLM struct {
	latencyLLM
	started time.Time
	loops   [][]LoopMsg
	tools   [][]ToolSpec
	planned [][]Msg
	price   float64 // of an answer (AnswerCost)

	amu     sync.Mutex
	answers []answerAsked
	reply   func(ctx context.Context, n int, sink TextSink) (Completion, error)
}

type answerAsked struct {
	msgs    []Msg
	at, end time.Duration
	err     error
}

func (f *aheadLLM) Chat(ctx context.Context, model string, msgs []Msg, max int, temp float64) (string, float64, error) {
	if model == "planner" {
		f.amu.Lock()
		f.planned = append(f.planned, msgs)
		f.amu.Unlock()
	}
	return f.latencyLLM.Chat(ctx, model, msgs, max, temp)
}

func (f *aheadLLM) ChatTools(ctx context.Context, role string, msgs []LoopMsg, tools []ToolSpec, max int) (LoopReply, error) {
	f.amu.Lock()
	f.loops, f.tools = append(f.loops, append([]LoopMsg(nil), msgs...)), append(f.tools, tools)
	f.amu.Unlock()
	return f.latencyLLM.ChatTools(ctx, role, msgs, tools, max)
}

func (f *aheadLLM) AnswerCost(string, []Msg, int) float64 { return f.price }

func (f *aheadLLM) ChatDetailed(ctx context.Context, model string, msgs []Msg, max int, temp float64) (Completion, error) {
	return f.ChatHeard(ctx, model, msgs, max, temp, nil)
}

func (f *aheadLLM) ChatHeard(ctx context.Context, _ string, msgs []Msg, _ int, _ float64, sink TextSink) (Completion, error) {
	end := GuardFrom(ctx).Begin() // as the application's adapter does; an answer asked ahead has no guard yet
	f.amu.Lock()
	n := len(f.answers)
	f.answers = append(f.answers, answerAsked{msgs: msgs, at: time.Since(f.started)})
	f.amu.Unlock()
	out, err := Completion{Text: "ok", CostUSD: 0.002}, error(nil)
	if f.reply != nil {
		out, err = f.reply(ctx, n, sink)
	} else if err = sleepCtx(ctx, fakeAnswer); err != nil {
		out = Completion{CostUSD: 0.001} // a call given up is billed for something
	}
	end(out.CostUSD)
	f.amu.Lock()
	f.answers[n].end, f.answers[n].err = time.Since(f.started), context.Cause(ctx)
	f.amu.Unlock()
	return out, err
}

func aheadRequest() Request {
	req := latencyRequest()
	req.AnswerAhead = true
	return req
}

// two rounds of tools, the second because of the first's result, and then nothing more
func twoRounds() []LoopReply {
	return []LoopReply{{Calls: []LoopCall{call("a", "search__web", `{"query":"x"}`)}}, {Calls: []LoopCall{call("b", "weather__query", `{"region":"Busan"}`)}}, {Text: "-"}}
}

// A turn with a web search: its loop asks once more whether anything is missing, and the answer is written meanwhile.
//
//	before: planner 0-3.4 (round 1 0-1.9, search 3.4-5.05, round 2 5.05-9.05), answer 9.05-11.35
//	after:  the same, with the answer 5.05-7.35: the turn ends with the loop
func TestAnswerIsWrittenWhileTheLoopAsksOnceMore(t *testing.T) {
	for _, ahead := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			llm := &aheadLLM{latencyLLM: latencyLLM{plans: []string{planNoMemory}, rounds: searchRound(), roundTime: []time.Duration{fakeRound1, fakeRound2}}, started: time.Now()}
			req := aheadRequest()
			req.AnswerAhead = ahead
			res, err := (&Runtime{LLM: llm, Tools: latencyTools}).Answer(context.Background(), req)
			if err != nil || res.Answer != "ok" || len(res.Tools) != 1 || res.ToolLoop.Stop != "answered" {
				t.Fatalf("answer %q, tools %+v, loop %+v, err %v", res.Answer, res.Tools, res.ToolLoop, err)
			}
			want := fakePlanner + fakeSearch + fakeRound2
			if !ahead {
				want += fakeAnswer
			}
			if got := time.Since(llm.started); got != want || len(llm.answers) != 1 {
				t.Fatalf("ahead %v: the turn took %v, want %v; %d answers", ahead, got, want, len(llm.answers))
			}
			if calls, spent, _ := req.Guard.Totals(); calls != 5 || math.Abs(spent-0.002) > 1e-9 { // planner, two rounds, the search, the answer
				t.Fatalf("the guard has %d calls and %v spent", calls, spent)
			}
			if !ahead {
				if res.Ahead != nil {
					t.Fatalf("noted %+v", res.Ahead)
				}
				return
			}
			if res.Ahead == nil || *res.Ahead != (AheadTrace{Started: 1, Used: true, SavedMS: int(fakeAnswer.Milliseconds())}) {
				t.Fatalf("noted %+v", res.Ahead)
			}
			if got := time.Duration(res.Timing["answer"]) * time.Millisecond; got != fakeRound2 {
				t.Fatalf("the answer's time is %v", got)
			}
		})
	}
}

// An answer that takes longer than the loop's last question is taken over as it runs.
func TestAnswerAheadIsJoinedWhileItRuns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		llm := &aheadLLM{latencyLLM: latencyLLM{plans: []string{planNoMemory}, rounds: searchRound(), roundTime: []time.Duration{fakeRound1, time.Second}}, started: time.Now()}
		res, err := (&Runtime{LLM: llm, Tools: latencyTools}).Answer(context.Background(), aheadRequest())
		if err != nil || res.Answer != "ok" {
			t.Fatal(res.Answer, err)
		}
		if got, want := time.Since(llm.started), fakePlanner+fakeSearch+fakeAnswer; got != want || len(llm.answers) != 1 || res.Ahead.SavedMS != 1000 {
			t.Fatalf("the turn took %v, want %v; %d answers, %+v", got, want, len(llm.answers), res.Ahead)
		}
	})
}

// The answer is asked for with what memory found, so not before the search has ended.
func TestAnswerAheadWaitsForTheMemorySearch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := &latencyMemory{started: time.Now(), cost: 0.001}
		llm := &aheadLLM{latencyLLM: latencyLLM{plans: []string{planMemory}, rounds: searchRound(), roundTime: []time.Duration{fakeRound1, fakeRound2}}, started: time.Now()}
		req := aheadRequest()
		res, err := (&Runtime{LLM: llm, Memory: plainMemory{m}, Tools: latencyTools}).Answer(context.Background(), req)
		if err != nil || len(res.Hits) != 1 || res.RagState != "candidates" {
			t.Fatalf("hits %d, state %s, err %v", len(res.Hits), res.RagState, err)
		}
		if at, want := llm.answers[0].at, fakePlanner+fakeEmbed+fakeRetrieve; len(llm.answers) != 1 || at != want {
			t.Fatalf("%d answers, the first asked for at %v, want %v", len(llm.answers), at, want)
		}
		if got, want := time.Since(llm.started), fakePlanner+fakeEmbed+fakeRetrieve+fakeAnswer; got != want {
			t.Fatalf("the turn took %v, want %v", got, want)
		}
		if !strings.Contains(llm.answers[0].msgs[len(llm.answers[0].msgs)-1].Content, "2026-09-01") {
			t.Fatal("the answer was asked for without what memory found")
		}
		// the search is one of the turn's calls once, although the prompt was made twice
		if calls, spent, _ := req.Guard.Totals(); calls != 6 || math.Abs(spent-0.003) > 1e-9 || math.Abs(res.CostUSD-0.003) > 1e-9 {
			t.Fatalf("the guard has %d calls and %v spent, the turn cost %v", calls, spent, res.CostUSD)
		}
	})
}

// When the loop calls another tool, the answer asked for without its result is given up before that tool is let in,
// its cost counts for the turn's limits and the turn's cost, and what goes out is made of every result.
func TestAnswerAheadIsGivenUpWhenTheLoopGoesOn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		llm := &aheadLLM{latencyLLM: latencyLLM{plans: []string{planNoMemory}, rounds: twoRounds(), roundTime: []time.Duration{fakeRound1, time.Second, 3 * time.Second}}, started: time.Now()}
		req := aheadRequest()
		var spentAtWeather float64
		tools := func(ctx context.Context, tool string, params map[string]any) ToolResult {
			if tool == "weather.query" {
				_, spentAtWeather, _ = req.Guard.Totals()
				if a := llm.answers[0]; a.end == 0 || !errors.Is(a.err, ErrGivenUp) {
					t.Errorf("the tool ran while the first answer was still being written: %+v", a)
				}
			}
			return latencyTools(ctx, tool, params)
		}
		res, err := (&Runtime{LLM: llm, Tools: tools}).Answer(context.Background(), req)
		if err != nil || res.Answer != "ok" || len(res.Tools) != 2 {
			t.Fatalf("answer %q, tools %+v, err %v", res.Answer, res.Tools, err)
		}
		if spentAtWeather != 0.001 {
			t.Fatalf("the second tool was let in with %v spent", spentAtWeather)
		}
		if len(llm.answers) != 2 || strings.Contains(joined(llm.answers[0].msgs), "Busan\"") && !strings.Contains(joined(llm.answers[1].msgs), "weather.query") {
			t.Fatalf("%d answers asked for", len(llm.answers))
		}
		if last := joined(llm.answers[1].msgs); !strings.Contains(last, "weather.query") || strings.Contains(joined(llm.answers[0].msgs), "weather.query") {
			t.Fatalf("the answer was asked for with %s", last)
		}
		if *res.Ahead != (AheadTrace{Started: 2, Used: true, SavedMS: int(fakeAnswer.Milliseconds()), LostUSD: 0.001}) || math.Abs(res.CostUSD-0.003) > 1e-9 {
			t.Fatalf("noted %+v, cost %v", res.Ahead, res.CostUSD)
		}
		// the answer given up takes none of the turn's calls: planner, three rounds, two tools, the answer
		if calls, spent, _ := req.Guard.Totals(); calls != 7 || math.Abs(spent-0.003) > 1e-9 {
			t.Fatalf("the guard has %d calls and %v spent", calls, spent)
		}
	})
}

func joined(msgs []Msg) string {
	var b strings.Builder
	for _, m := range msgs {
		b.WriteString(m.Content + "\n")
	}
	return b.String()
}

// It counts only when the turn asks for the same to the last byte: here the people the turn knows of changed meanwhile.
func TestAnswerAheadCountsOnlyForTheSameRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		llm := &aheadLLM{latencyLLM: latencyLLM{plans: []string{planNoMemory}, rounds: searchRound(), roundTime: []time.Duration{fakeRound1, time.Second}}, started: time.Now()}
		req := aheadRequest()
		reads := 0
		req.People = func([]string) *RoomMemory {
			reads++
			return &RoomMemory{Cards: []RoomCard{{Name: "Ann", Facts: []string{"fact number " + itoa(reads)}, Caller: true}}}
		}
		res, err := (&Runtime{LLM: llm, Tools: latencyTools}).Answer(context.Background(), req)
		if err != nil || len(llm.answers) != 2 || reads != 2 {
			t.Fatalf("%d answers, %d reads, err %v", len(llm.answers), reads, err)
		}
		if !strings.Contains(joined(llm.answers[1].msgs), "fact number 2") || res.Ahead.Used || res.Ahead.LostUSD != 0.001 || math.Abs(res.CostUSD-0.003) > 1e-9 {
			t.Fatalf("asked with %s, noted %+v, cost %v", joined(llm.answers[1].msgs), res.Ahead, res.CostUSD)
		}
		if got, want := time.Since(llm.started), fakePlanner+fakeSearch+time.Second+fakeAnswer; got != want {
			t.Fatalf("the turn took %v, want %v", got, want)
		}
	})
}

// Nothing of an answer that may still be given up goes out: the first part is handed over once the answer is the
// turn's, and never of the one given up.
func TestFirstPartWaitsUntilTheAnswerIsTheTurns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		llm := &aheadLLM{latencyLLM: latencyLLM{plans: []string{planNoMemory}, rounds: twoRounds(), roundTime: []time.Duration{fakeRound1, time.Second, time.Second}}, started: time.Now()}
		llm.reply = func(ctx context.Context, n int, sink TextSink) (Completion, error) {
			text := []string{"Without the weather.", "With the weather."}[n]
			if err := sleepCtx(ctx, 200*time.Millisecond); err != nil {
				return Completion{}, err
			}
			sink.Text(text + "\n\nAnd")
			if err := sleepCtx(ctx, fakeAnswer); err != nil {
				return Completion{}, err
			}
			sink.Text(" more.")
			return Completion{Text: text + "\n\nAnd more."}, nil
		}
		var sent []string
		var sentAt time.Duration
		req := aheadRequest()
		req.First = &FirstPart{Send: func(r Result) { sent, sentAt = append(sent, r.Answer), time.Since(llm.started) }}
		res, err := (&Runtime{LLM: llm, Tools: latencyTools}).Answer(context.Background(), req)
		if err != nil || res.Answer != "With the weather.\n\nAnd more." {
			t.Fatalf("answer %q, err %v", res.Answer, err)
		}
		loopEnd := fakePlanner + fakeSearch + time.Second + fakeSearch + time.Second
		if len(sent) != 1 || sent[0] != "With the weather." || sentAt != loopEnd {
			t.Fatalf("handed over %q at %v, want one part at %v", sent, sentAt, loopEnd)
		}
	})
}

// An answer that is there already goes out whole.
func TestFirstPartOfAFinishedAnswerDoesNotGoAhead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		llm := &aheadLLM{latencyLLM: latencyLLM{plans: []string{planNoMemory}, rounds: searchRound(), roundTime: []time.Duration{fakeRound1, fakeRound2}}, started: time.Now()}
		llm.reply = func(ctx context.Context, _ int, sink TextSink) (Completion, error) {
			sink.Text("One.\n\nTwo.")
			return Completion{Text: "One.\n\nTwo."}, sleepCtx(ctx, time.Second)
		}
		req := aheadRequest()
		req.First = &FirstPart{Send: func(r Result) { t.Errorf("handed over %q", r.Answer) }}
		if res, err := (&Runtime{LLM: llm, Tools: latencyTools}).Answer(context.Background(), req); err != nil || res.Answer != "One.\n\nTwo." {
			t.Fatal(res.Answer, err)
		}
	})
}

// A failed answer is the turn's as it was: a prompt too long is asked again with less, any other error ends the turn. It
// is the call the turn would have made, so it is not simply made again.
func TestAnswerAheadThatFails(t *testing.T) {
	long := error(classed{errclass.ContextLength})
	for name, c := range map[string]struct {
		err     error
		answers int
		retry   string
	}{
		"too long":  {long, 2, string(errclass.ContextLength)},
		"any other": {errors.New("host is down"), 1, ""},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				llm := &aheadLLM{latencyLLM: latencyLLM{plans: []string{planNoMemory}, rounds: searchRound(), roundTime: []time.Duration{fakeRound1, fakeRound2}}, started: time.Now()}
				llm.reply = func(ctx context.Context, n int, _ TextSink) (Completion, error) {
					if n == 0 {
						return Completion{CostUSD: 0.001}, c.err
					}
					return Completion{Text: "shorter", CostUSD: 0.001}, nil
				}
				res, err := (&Runtime{LLM: llm, Tools: latencyTools}).Answer(context.Background(), aheadRequest())
				if len(llm.answers) != c.answers || res.AnswerRetry != c.retry || (err == nil) != (c.answers == 2) || err != nil && !errors.Is(err, c.err) {
					t.Fatalf("%d answers, retry %q, err %v", len(llm.answers), res.AnswerRetry, err)
				}
				if want := 0.001 * float64(c.answers); math.Abs(res.CostUSD-want) > 1e-9 {
					t.Fatalf("cost %v, want %v", res.CostUSD, want)
				}
			})
		})
	}
}

// A panic in the call is the turn's error, not the program's.
func TestAnswerAheadThatPanics(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		llm := &aheadLLM{latencyLLM: latencyLLM{plans: []string{planNoMemory}, rounds: searchRound(), roundTime: []time.Duration{fakeRound1, fakeRound2}}, started: time.Now()}
		llm.reply = func(context.Context, int, TextSink) (Completion, error) { panic("answer model") }
		if res, err := (&Runtime{LLM: llm, Tools: latencyTools}).Answer(context.Background(), aheadRequest()); err == nil {
			t.Fatalf("answered %q", res.Answer)
		}
	})
}

// It is not asked for when more than a quarter of the turn's money would be gone with it, when the member sent pictures,
// or when the loop has no further question.
func TestAnswerAheadIsNotAskedForEverywhere(t *testing.T) {
	for name, change := range map[string]func(*Request, *aheadLLM){
		"money":    func(r *Request, _ *aheadLLM) { r.Guard.Spend(r.Guard.MaxUSD/4 + 0.0001) },
		"price":    func(r *Request, l *aheadLLM) { l.price = r.Guard.MaxUSD/4 + 0.0001 },
		"pictures": func(r *Request, _ *aheadLLM) { r.Images = []Image{{MIME: "image/png"}} },
		"shadow":   func(r *Request, _ *aheadLLM) { r.ToolMode = ToolModeShadow },
		"final": func(r *Request, l *aheadLLM) {
			r.Message, r.LoopFinal = "Busan weather?", ""
			for i, ti := range r.Tools.Enabled {
				r.Tools.Enabled[i].Final = ti.ID == "weather.query"
			}
			l.rounds = []LoopReply{{Calls: []LoopCall{call("a", "weather__query", `{"region":"Busan"}`)}}}
		},
		"last round": func(_ *Request, l *aheadLLM) {
			l.rounds = append(twoRounds()[:2], LoopReply{Calls: []LoopCall{call("c", "finance__quote", `{"symbol":"AAPL"}`)}})
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				llm := &aheadLLM{latencyLLM: latencyLLM{plans: []string{planNoMemory}, rounds: searchRound(), roundTime: []time.Duration{fakeRound1, time.Second, time.Second}}, started: time.Now()}
				req := aheadRequest()
				change(&req, llm)
				res, err := (&Runtime{LLM: llm, Tools: latencyTools}).Answer(context.Background(), req)
				if err != nil || res.Answer != "ok" {
					t.Fatal(res.Answer, err)
				}
				started := 0
				if name == "last round" {
					started = 2 // after the first and the second round, not after the third
				}
				if got := len(llm.answers); got != started+1 || (res.Ahead != nil) != (started > 0) {
					t.Fatalf("%d answers asked for, noted %+v", got, res.Ahead)
				}
			})
		})
	}
}

// The money of a turn is for what it needs: at most a quarter of it goes to what it may not need.
func TestGuardCanLose(t *testing.T) {
	g := &Guard{MaxUSD: 0.04}
	g.Spend(0.004)
	for usd, want := range map[float64]bool{0: true, 0.005: true, 0.0061: false} {
		if g.canLose(usd) != want {
			t.Errorf("%v more of %v: %v", usd, g.MaxUSD, !want)
		}
	}
	if !(*Guard)(nil).canLose(1) || !(&Guard{}).canLose(1) {
		t.Error("a turn without a limit may not lose anything")
	}
}

// A turn that is stopped ends at once and leaves nothing running (synctest fails a goroutine left behind).
func TestAnswerAheadEndsWithTheTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		llm := &aheadLLM{latencyLLM: latencyLLM{plans: []string{planNoMemory}, rounds: searchRound(), roundTime: []time.Duration{fakeRound1, fakeRound2}}, started: time.Now()}
		ctx, cancel := context.WithTimeout(context.Background(), fakePlanner+fakeSearch+time.Second)
		defer cancel()
		_, err := (&Runtime{LLM: llm, Tools: latencyTools}).Answer(ctx, aheadRequest())
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(llm.started) != fakePlanner+fakeSearch+time.Second {
			t.Fatalf("ended after %v with %v", time.Since(llm.started), err)
		}
	})
}

// A loop that fails after the answer was asked for leaves the tools to the planner: that answer is not the turn's.
func TestAnswerAheadIsGivenUpWhenTheLoopFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		llm := &panickyLoop{aheadLLM: aheadLLM{latencyLLM: latencyLLM{plans: []string{planNoMemory, `{"memory_requirement":"none","tool_plan":[{"tool_name":"weather.query","parameters":{"region":"Busan"}}]}`},
			rounds: searchRound(), roundTime: []time.Duration{fakeRound1}}, started: time.Now()}}
		res, err := (&Runtime{LLM: llm, Tools: latencyTools}).Answer(context.Background(), aheadRequest())
		if err != nil || len(res.Tools) != 2 || len(llm.answers) != 2 || res.Ahead.Used || !strings.Contains(joined(llm.answers[1].msgs), "weather.query") {
			t.Fatalf("tools %+v, %d answers, noted %+v, err %v", res.Tools, len(llm.answers), res.Ahead, err)
		}
	})
}

type panickyLoop struct{ aheadLLM }

func (p *panickyLoop) ChatTools(ctx context.Context, role string, msgs []LoopMsg, tools []ToolSpec, max int) (LoopReply, error) {
	if len(msgs) > 2 {
		time.Sleep(time.Second)
		panic("loop model")
	}
	return p.aheadLLM.ChatTools(ctx, role, msgs, tools, max)
}

// FirstCalls is what Answer begins with, to the last byte, in every mode.
func TestFirstCallsAreTheOnesAnswerMakes(t *testing.T) {
	now := time.Date(2026, 12, 25, 4, 0, 0, 0, time.UTC)
	for name, change := range map[string]func(*Request){
		"loop":         func(*Request) {},
		"memory off":   func(r *Request) { r.MemoryOn = false },
		"planner":      func(r *Request) { r.ToolMode = "planner" },
		"shadow":       func(r *Request) { r.ToolMode = ToolModeShadow },
		"own model":    func(r *Request) { r.LoopModel = "response" },
		"no words":     func(r *Request) { r.Message = "👍" },
		"no tools":     func(r *Request) { r.Tools = Toolset{Known: map[string]bool{}} },
		"after a tool": func(r *Request) { r.Earlier = []ToolResult{{Tool: "weather.query"}} },
		"spaces":       func(r *Request) { r.Message = "  hello there \n" },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				llm := &aheadLLM{latencyLLM: latencyLLM{plans: []string{planNoMemory}}, started: time.Now()}
				req := latencyRequest()
				req.Now = now
				change(&req)
				rt := &Runtime{LLM: llm, Tools: latencyTools}
				first := rt.FirstCalls(req)
				if _, err := rt.Answer(context.Background(), req); err != nil {
					t.Fatal(err)
				}
				if first.Planner != "planner" || !reflect.DeepEqual(first.PlannerMsgs, llm.planned[0]) {
					t.Fatalf("planner asked %+v, told %+v", llm.planned[0], first.PlannerMsgs)
				}
				if (first.Loop != "") != (len(llm.loops) > 0) {
					t.Fatalf("loop %q, %d rounds", first.Loop, len(llm.loops))
				}
				if first.Loop != "" && (!reflect.DeepEqual(first.LoopMsgs, llm.loops[0]) || !reflect.DeepEqual(first.LoopTools, llm.tools[0])) {
					t.Fatalf("loop asked %+v with %+v, told %+v with %+v", llm.loops[0], llm.tools[0], first.LoopMsgs, first.LoopTools)
				}
			})
		})
	}
}
