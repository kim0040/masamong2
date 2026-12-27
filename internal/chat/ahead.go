package chat

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"masamong/internal/crash"
)

// Work ahead (config chat.prepare_ahead). A turn makes several model calls one after another, and what the next one is
// asked is often known before the last one has ended. A call made ahead is no guess at an answer: it is the call the
// turn would make, made sooner, and it counts only when the turn, once it gets there, asks for the same to the last
// byte. Otherwise it is given up, the turn asks as it always did, and only what the call cost is lost.

// FirstCalls are the model calls a turn begins with: the planner's and, beside it, the tool loop's first round. Both
// are known as soon as the conversation is, so a caller can have them made while it is still settling that
// (application/ahead.go).
type FirstCalls struct {
	Planner     string // the role asked
	PlannerMsgs []Msg
	Loop        string // the role asked; "" when the turn has no tool loop
	LoopMsgs    []LoopMsg
	LoopTools   []ToolSpec
}

// FirstCalls gives the requests Answer begins with, made by the code Answer makes them with. Request.Now must be the
// one Answer will be given: the time is part of both.
func (rt *Runtime) FirstCalls(req Request) FirstCalls {
	msg := strings.TrimSpace(req.Message)
	_, _, timeRef := turnTime(req)
	memTool, others := turnMenus(req)
	c := rt.loopChoice(req, msg, others)
	out := FirstCalls{Planner: req.PlannerModel, PlannerMsgs: plannerMessages(req, msg, timeRef, memTool, c.planner)}
	if c.runs {
		out.Loop = c.role
		out.LoopMsgs = ToolLoop{Voice: req.Voice, Members: req.Members}.messages(req.History, msg, timeRef)
		out.LoopTools = ToolSchemas(others)
	}
	return out
}

// AheadTrace says what became of the answers a turn asked for before its tool loop had ended.
type AheadTrace struct {
	Started int     `json:"started"`
	Used    bool    `json:"used"`
	SavedMS int     `json:"saved_ms,omitempty"` // how much sooner the answer was there
	LostUSD float64 `json:"lost_usd,omitempty"` // what the ones given up cost
}

// ErrGivenUp is why the context of a call made ahead ended when the turn turned out to want something else
// (context.Cause).
var ErrGivenUp = errors.New("chat: a call made ahead was not needed")

// loopNews is what a running tool loop lets its turn know: that all its tools are done and it asks its model whether
// more is needed, and that more was. While it asks, the turn can ask for the answer. After a round of tools nothing more was
// needed nine times in ten (a month of a live bot), and the answer is then a whole model call sooner.
type loopNews struct {
	guard *Guard
	bell  chan struct{} // rung when the loop asks

	mu      sync.Mutex
	so      *loopSoFar     // set while the loop asks, nil while its tools run
	ahead   *answerAhead   // the answer asked for on so
	lost    []*answerAhead // the ones given up
	started int
}

// loopSoFar is what a tool loop has when it asks its model once more.
type loopSoFar struct {
	results []ToolResult
	steps   []LoopStep
}

func newLoopNews(g *Guard) *loopNews { return &loopNews{guard: g, bell: make(chan struct{}, 1)} }

// asks is the loop's word that a round's tools are done and its model is asked once more.
func (n *loopNews) asks(results []ToolResult, steps []LoopStep) {
	if n == nil {
		return
	}
	n.mu.Lock()
	n.so = &loopSoFar{results: slices.Clone(results), steps: slices.Clone(steps)}
	n.mu.Unlock()
	select {
	case n.bell <- struct{}{}:
	default:
	}
}

// goesOn is its word that the model called more tools. It comes before the first of them is let in: the answer asked for
// without their results is given up, and the turn's limits wait for what it cost.
func (n *loopNews) goesOn() {
	if n == nil {
		return
	}
	n.mu.Lock()
	n.so = nil
	n.giveUpLocked()
	n.mu.Unlock()
}

func (n *loopNews) giveUpLocked() {
	if n.ahead != nil {
		n.lost = append(n.lost, n.ahead)
		n.ahead.giveUp(n.guard)
		n.ahead = nil
	}
}

// waiting is what the loop has while it asks, when no answer has been asked for on it yet.
func (n *loopNews) waiting() *loopSoFar {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.ahead != nil {
		return nil
	}
	return n.so
}

// begin makes a the answer asked for on so, unless the loop has gone on since.
func (n *loopNews) begin(so *loopSoFar, a *answerAhead) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.so != so || n.ahead != nil {
		return false
	}
	n.ahead = a
	n.started++
	return true
}

// take is the answer asked for ahead when it was asked with this very prompt; another one is given up.
func (n *loopNews) take(prompt answerPrompt) *answerAhead {
	if n == nil {
		return nil
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if a := n.ahead; a != nil && a.prompt.budget == prompt.budget && reflect.DeepEqual(a.prompt.msgs, prompt.msgs) {
		n.ahead = nil
		return a
	}
	n.giveUpLocked()
	return nil
}

// close gives up an answer nobody took and waits until every one given up has ended, so that nothing of the turn runs
// after it. It returns how many answers were asked for ahead and what the ones given up cost.
func (n *loopNews) close() (started int, lostUSD float64) {
	if n == nil {
		return 0, 0
	}
	n.mu.Lock()
	n.so = nil
	n.giveUpLocked()
	lost, started := n.lost, n.started
	n.mu.Unlock()
	for _, a := range lost {
		<-a.done
		lostUSD += a.out.CostUSD
	}
	return started, lostUSD
}

// answerAhead is an answer asked for while the tool loop asks whether more is needed.
type answerAhead struct {
	prompt answerPrompt
	began  time.Time
	cancel context.CancelCauseFunc
	held   *heldSink // nil: nobody hears this answer while it is written
	done   chan struct{}
	// set before done is closed
	out   Completion
	err   error
	ended time.Time
}

// startAnswer asks for the answer now, while the tool loop asks its model whether more is needed. It is made of what
// the turn has at this moment, on a copy of the turn: only the answer that is taken over (answer) leaves something behind.
func (t *turn) startAnswer(ctx context.Context, n *loopNews, p turnPlan, plan Plan, assessed Assessment) {
	so := n.waiting()
	if so == nil {
		return
	}
	e := *t
	e.res = Result{Timing: map[string]int{}, RagState: t.res.RagState, Plan: plan, Assess: assessed, Intent: p.intent,
		Tools: append(slices.Clone(t.req.Earlier), so.results...), ToolLoop: &LoopTrace{Steps: so.steps}}
	p.loopTools, p.loopRan = so.results, true
	searched := assessed.MemoryState == "search" && p.canSearch
	var mem memoryRun
	if searched && t.pf.early != nil {
		mem = t.pf.early.mem // it has ended (awaitLoop)
	}
	e.takeMemory(&p, mem, searched)
	a := &answerAhead{prompt: e.answerPrompt(&p, nil), done: make(chan struct{})}
	costs := 0.0
	if priced, ok := t.rt.LLM.(PricedLLM); ok {
		costs = priced.AnswerCost(t.req.ResponseModel, a.prompt.msgs, a.prompt.budget)
	}
	if !t.req.Guard.canLose(costs) {
		return
	}
	a.began = time.Now()
	if t.req.First != nil {
		a.held = &heldSink{}
	}
	// the turn's limits hear of it when it is taken over or given up: a tool the loop still calls must not wait for it
	ctx, a.cancel = context.WithCancelCause(withoutGuard(ctx))
	if !n.begin(so, a) {
		a.cancel(ErrGivenUp)
		return
	}
	go func() {
		defer close(a.done)
		defer a.cancel(nil)
		defer func() {
			a.ended = time.Now()
			if p := recover(); p != nil { // it runs on its own goroutine, out of reach of the turn's recover
				a.err = crash.Error(nil, "chat answer", p)
			}
		}()
		a.out, a.err = t.rt.complete(ctx, t.req.ResponseModel, a.prompt.msgs, a.prompt.budget, answerTemperature, a.held.sink())
	}()
}

// takeOver makes the answer the turn's: it counts against the turn's limits from here on, and heard hears what has been
// written so far and then the rest. An answer that is there already is not heard: nothing of it has to go ahead. An
// error is the turn's as well, since it is the call the turn would have made. savedMS is how much sooner the answer is
// there than if it had been asked for now.
func (a *answerAhead) takeOver(g *Guard, heard *opening) (out Completion, savedMS int, err error) {
	now := time.Now()
	end := g.Begin()
	select {
	case <-a.done:
	default:
		if a.held != nil && heard != nil {
			a.held.release(heard)
		}
		<-a.done // its context is the turn's: a stop or the turn's clock ends it as well
	}
	end(a.out.CostUSD)
	return a.out, int(min(now.Sub(a.began), a.ended.Sub(a.began)).Milliseconds()), a.err
}

// giveUp ends the call. What it cost is spent money that a step checked from now on has to know, so those wait for it the
// way they wait for a paying step; it takes none of the turn's calls.
func (a *answerAhead) giveUp(g *Guard) {
	endPaid := g.BeginPaid()
	a.cancel(ErrGivenUp)
	go func() {
		<-a.done
		g.Spend(a.out.CostUSD)
		endPaid()
	}()
}

// heldSink keeps what the model writes until the answer is the turn's: nothing of an answer that may still be given up is
// handed on.
type heldSink struct {
	mu   sync.Mutex
	to   TextSink
	text strings.Builder
}

func (h *heldSink) Text(piece string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.to != nil {
		h.to.Text(piece)
		return
	}
	h.text.WriteString(piece)
}

func (h *heldSink) Void() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.to != nil {
		return h.to.Void()
	}
	h.text.Reset()
	return true
}

func (h *heldSink) release(to TextSink) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.to = to; h.text.Len() > 0 {
		to.Text(h.text.String())
	}
}

// sink is h as a listener, nil for none.
func (h *heldSink) sink() TextSink {
	if h == nil {
		return nil
	}
	return h
}

// awaitLoop waits for the tool loop to end. Meanwhile, each time the loop asks its model whether more is needed and the
// turn has everything else an answer is made of (the plan and what memory gave), it asks for the answer.
func (t *turn) awaitLoop(ctx context.Context, loop *loopRun, p turnPlan, plan Plan, assessed Assessment) {
	if !loop.running() || loop.news == nil || len(t.req.Images) > 0 {
		return
	}
	for _, st := range assessed.Steps {
		if st.State == "runnable" || st.State == "needs_input" {
			return // the plan has tools of its own, which run after the loop
		}
	}
	var memory <-chan struct{}
	if t.pf.early != nil {
		memory = t.pf.early.done
	}
	for {
		select {
		case <-loop.done:
			return
		case <-memory:
			memory = nil
		case <-loop.news.bell:
		}
		if memory == nil && loop.running() {
			t.startAnswer(ctx, loop.news, p, plan, assessed)
		}
	}
}
