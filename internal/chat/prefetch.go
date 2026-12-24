package chat

import (
	"context"
	"time"

	"masamong/internal/crash"
	"masamong/internal/memory/search"
)

// earlyMemory is a memory search started from the plan while the tool loop still runs.
type earlyMemory struct {
	intent search.Intent
	cancel context.CancelFunc
	done   chan struct{}
	mem    memoryRun
}

// startEarlyMemory starts the search the plan asked for. Its admission is the one it has at its usual
// place (the money cap only), and with or without a cap it starts once the model call and the paying steps
// in flight have ended (WaitSpent), so that what they cost is known. spent is what the turn's models cost so
// far (the planner's).
func (rt *Runtime) startEarlyMemory(ctx context.Context, req Request, msg string, intent search.Intent, spent float64, nowT time.Time, sp *spanLog) *earlyMemory {
	ctx, cancel := context.WithCancel(ctx)
	e := &earlyMemory{intent: intent, cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(e.done)
		defer func() {
			// searchMemory recovers the search itself; this covers the admission and budget steps before it,
			// which also run on this goroutine, out of reach of the turn's recover
			if p := recover(); p != nil {
				e.mem = memoryRun{ran: true, intent: intent, err: crash.Error(nil, "chat early memory", p)}
			}
		}()
		if req.Guard.AllowMoneyContext(ctx, "memory.search") {
			req.Guard.WaitSpent(ctx)
			remaining := memoryBudget(ctx, req.Guard, func() float64 { return earlyRemaining(req, spent) })
			defer sp.begin("memory")()
			e.mem = rt.searchMemory(ctx, req, msg, intent, remaining, nowT)
		}
	}()
	return e
}

// earlyRemaining is what a memory search that starts beside the tool loop may count on having left: the
// budget less what the turn has been charged so far, its model calls that have ended and the fees its tools
// paid or hold. What the loop may still spend is not set aside. It was, so that this search was never told
// more than one after the loop would be; but with a tool on offer that pays, that left the usual budget short
// of what the rerank model needs, and the question was answered from memories nobody had checked, to save a
// call that costs less than a tenth of one web search.
func earlyRemaining(req Request, planCost float64) float64 {
	held := req.Guard.HeldTotal() // before the spending, see feesSoFar
	_, spent, _ := req.Guard.Totals()
	return req.BudgetUSD - max(planCost, spent) - held
}

// wait is the search's result, once it has ended.
func (e *earlyMemory) wait() memoryRun {
	<-e.done
	e.cancel()
	return e.mem
}

// discard gives the search up and waits for it to end. It returns what it spent by then, also added to the
// guard's spending (not its call count). A nil search is no search.
func (e *earlyMemory) discard(g *Guard) float64 {
	if e == nil {
		return 0
	}
	e.cancel()
	mem := e.wait()
	if !mem.ran {
		return 0
	}
	rerank, _ := mem.sr.Trace["rerank_cost_usd"].(float64)
	g.Spend(rerank) // its cost only: a search nobody used takes no call from the tools still to come
	return rerank + mem.firstRerank
}

// warmRun is the embedding of the turn's message started ahead of the plan (QueryWarmer).
type warmRun struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// startWarm starts it where the turn's memory search may run: memory on for the channel and a room to
// search, the conditions the search itself has. The message goes to the embedding provider the search
// would send it to, also on a turn whose plan then searches nothing.
func (rt *Runtime) startWarm(ctx context.Context, req Request, msg string) *warmRun {
	warmer, ok := rt.Memory.(QueryWarmer)
	if !ok || !req.MemoryOn || len(req.Rooms) == 0 {
		return nil
	}
	ctx, cancel := context.WithCancel(ctx)
	w := &warmRun{cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(w.done)
		defer func() {
			if p := recover(); p != nil { // it runs on its own goroutine, out of reach of the turn's recover
				_ = crash.Error(nil, "chat query embedding", p)
			}
		}()
		warmer.WarmQuery(ctx, msg)
	}()
	return w
}

// stop gives the embedding up without waiting for it; a search that joined it makes its own.
func (w *warmRun) stop() {
	if w != nil {
		w.cancel()
	}
}

// wait gives it up and returns when it has ended, so nothing of the turn runs after the turn.
func (w *warmRun) wait() {
	if w != nil {
		w.cancel()
		<-w.done
	}
}

// prefetch is the memory work a turn starts before its plan is final: the embedding of the message
// (warmRun) and the memory search of a plan made while the tool loop still runs (earlyMemory). Answer
// closes it on every way out, so none of it outlives the turn. A nil part is no work.
type prefetch struct {
	warm  *warmRun
	early *earlyMemory
}

// take waits for the early search and returns what it found; the search is then the turn's.
func (p *prefetch) take() memoryRun {
	mem := p.early.wait()
	p.early = nil
	return mem
}

// drop gives the early search up (a second plan wants another search or none) and returns what it spent.
func (p *prefetch) drop(g *Guard) float64 {
	spent := p.early.discard(g)
	p.early = nil
	return spent
}

// close gives up an early search nobody took and waits for the embedding to end.
func (p *prefetch) close(g *Guard) {
	p.early.discard(g)
	p.warm.wait()
}
