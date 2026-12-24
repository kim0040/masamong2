package application

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"masamong/internal/chat"
	"masamong/internal/config"
	"masamong/internal/providers/openai"
)

// Model calls of a turn made before the turn comes to them (chat.prepare_ahead). A turn first asks a small model which
// of the room's other lines the call needs, and two times in three it needs none: the planner and the tool loop are then
// asked exactly what could have been asked at the start. So those calls are made at the start, and the turn takes them
// over when it asks for the same, compared by everything that goes to the model (aheadKey). When the conversation turns
// out differently it asks as it always did, and the calls nobody took have only cost their fraction of a cent. All of
// them, the small model's too, can be made before the turn itself begins (prepare.go).
//
// A call made ahead is not cancelled with what asked for it: it ends by itself within the time that had for it, so what
// it cost is on the books (ask, ChatTools). The turn's limits hear of it when the turn takes it.

type aheadKey [sha256.Size]byte

// aheadCall is one of them. text, loop and err are set before done is closed.
type aheadCall struct {
	done  chan struct{}
	taken bool // aheadCalls.mu
	text  chat.Completion
	loop  chat.LoopReply
	err   error
}

// wait reports whether the call has ended before ctx did.
func (c *aheadCall) wait(ctx context.Context) bool {
	select {
	case <-c.done:
		return true
	case <-ctx.Done():
		return false
	}
}

func (c *aheadCall) costUSD() float64 { return c.text.CostUSD + c.loop.CostUSD }

// aheadCalls are the calls made ahead for one turn.
type aheadCalls struct {
	mu   sync.Mutex
	open map[aheadKey]*aheadCall // made, not taken yet
	made []*aheadCall
}

// errAheadUnfinished is a call's result until it has one: the call panicked, or the service closed before it began.
var errAheadUnfinished = errors.New("chat: a call made ahead did not finish")

// start makes the call now, unless the same one was made already; nil when ctx has ended: a preparation makes no call
// any more once the turn has begun (Preparation.handOver). call fills it in; its context keeps the values of ctx (the
// turn's id, what the ledger calls the role) and its deadline, and ends otherwise only with the service.
func (a *aheadCalls) start(ctx context.Context, s *Service, key aheadKey, call func(context.Context, *aheadCall)) *aheadCall {
	a.mu.Lock()
	defer a.mu.Unlock()
	if ctx.Err() != nil {
		return nil
	}
	if c := a.open[key]; c != nil {
		return c
	}
	c := &aheadCall{done: make(chan struct{}), err: errAheadUnfinished}
	deadline, limited := ctx.Deadline()
	if !s.ownedGoContext("chat call ahead", context.WithoutCancel(ctx), func(ctx context.Context) {
		defer close(c.done)
		if limited {
			var cancel context.CancelFunc
			ctx, cancel = context.WithDeadline(ctx, deadline)
			defer cancel()
		}
		call(ctx, c)
	}) {
		close(c.done)
	}
	if a.open == nil {
		a.open = map[aheadKey]*aheadCall{}
	}
	a.open[key] = c
	a.made = append(a.made, c)
	return c
}

// take is the call made ahead for this very request, once it has ended; nil when there is none. From here on it is the
// turn's: it counts against the turn's limits, and the turn has its error as well, for it is the call the turn would
// have made. A turn that ends first leaves the call to itself.
func (a *aheadCalls) take(ctx context.Context, key aheadKey) *aheadCall {
	a.mu.Lock()
	c := a.open[key]
	delete(a.open, key) // asked for once more it is another call
	if c != nil {
		c.taken = true
	}
	a.mu.Unlock()
	if c == nil {
		return nil
	}
	end := chat.GuardFrom(ctx).Begin()
	if !c.wait(ctx) {
		end(0)
		return &aheadCall{err: ctx.Err()}
	}
	end(c.costUSD())
	return c
}

// any reports whether a call was made.
func (a *aheadCalls) any() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.made) > 0
}

// ended waits until the calls made so far have ended, or ctx has.
func (a *aheadCalls) ended(ctx context.Context) {
	a.mu.Lock()
	made := slices.Clone(a.made)
	a.mu.Unlock()
	for _, c := range made {
		if !c.wait(ctx) {
			return
		}
	}
}

// settle says what became of the calls: how many were made, how many the turn took and what the others cost, as far as
// they have ended.
func (a *aheadCalls) settle() (made, used int, lostUSD float64) {
	if a == nil {
		return 0, 0, 0
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, c := range a.made {
		if c.taken {
			used++
			continue
		}
		select {
		case <-c.done:
			lostUSD += c.costUSD()
		default:
		}
	}
	return len(a.made), used, lostUSD
}

// keyOf tells two requests apart by everything that reaches the model or decides which model is asked: the revision of
// the configuration stands for the addresses, the keys and the fallbacks behind the model's name.
func keyOf(parts ...any) aheadKey {
	h := sha256.New()
	enc := json.NewEncoder(h) // a map's keys are written in order
	for _, p := range parts {
		if err := enc.Encode(p); err != nil {
			return aheadKey{} // never equal to a real one, see textKey and toolsKey
		}
	}
	return aheadKey(h.Sum(nil))
}

func (c chatLLM) textKey(ctx context.Context, role string, msgs []chat.Msg, maxTokens int, temperature float64) (aheadKey, bool) {
	r, ok := c.routes[role]
	key := keyOf("text", c.rev, role, r.provider, r.model, r.effort, quickAnswer(ctx), maxTokens, temperature, msgs)
	return key, ok && r.a != nil && key != aheadKey{}
}

func (c chatLLM) toolsKey(role string, msgs []chat.LoopMsg, specs []chat.ToolSpec, maxTokens int) (aheadKey, bool) {
	r, ok := c.routes[role]
	key := keyOf("tools", c.rev, role, r.provider, r.model, r.effort, maxTokens, msgs, specs)
	return key, ok && r.a != nil && key != aheadKey{}
}

// alone is c without the calls made ahead: what makes them.
func (c chatLLM) alone() chatLLM { return chatLLM{s: c.s, routes: c.routes} }

func (c chatLLM) textAhead(ctx context.Context, key aheadKey, role string, msgs []chat.Msg, maxTokens int, temperature float64) *aheadCall {
	return c.ahead.start(ctx, c.s, key, func(ctx context.Context, call *aheadCall) {
		call.text, call.err = c.alone().ChatDetailed(ctx, role, msgs, maxTokens, temperature)
	})
}

func (c chatLLM) toolsAhead(ctx context.Context, key aheadKey, role string, msgs []chat.LoopMsg, specs []chat.ToolSpec, maxTokens int) *aheadCall {
	return c.ahead.start(ctx, c.s, key, func(ctx context.Context, call *aheadCall) {
		call.loop, call.err = c.alone().ChatTools(ctx, role, msgs, specs, maxTokens)
	})
}

// callsAhead reports whether the turn's calls may be made before it is sure to need them. Not for a lab or practice turn
// or a remark of the bot's own, which nobody waits for, nor for pictures, which change what is asked. And not where one
// call more is in the way or counted: a model server of the operator's own answers one after the other, and a
// daily_limit is there for the calls that are needed. That goes for every service a call may end up at.
func (s *Service) callsAhead(doc config.Document, in ChatInput, routes map[string]chatRoute) bool {
	if !doc.Chat.PrepareAheadOn() || in.DryRun || s.practice || in.Proactive || in.banter || len(in.Images) > 0 {
		return false
	}
	for _, role := range []string{"planner", "response"} { // each stands in for the other (ChatHeard)
		if slices.ContainsFunc(routes[role].services(), func(id string) bool { return !s.takesMore(doc.Providers[id]) }) {
			return false
		}
	}
	return true
}

// takesMore reports whether a provider may get a call that may turn out not to be needed.
func (s *Service) takesMore(p config.Provider) bool {
	return p.DailyLimit == 0 && (!ownServer(p.BaseURL) || s.hooks.aheadToOwn.Load())
}

// services are the providers a call may end up at: the model's and its fallbacks'.
func (r chatRoute) services() []string {
	out := []string{r.provider}
	if r.a != nil && r.a.Failover != nil {
		for _, f := range r.a.Failover.Fallbacks {
			out = append(out, f.Provider)
		}
	}
	return out
}

// sharedAddresses are the ones a VPN such as Tailscale gives its machines (RFC 6598).
var sharedAddresses = net.IPNet{IP: net.IPv4(100, 64, 0, 0).To4(), Mask: net.CIDRMask(10, 32)}

// ownServer reports an address on this machine or in its own network.
func ownServer(baseURL string) bool {
	u, err := url.Parse(baseURL)
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() || sharedAddresses.Contains(ip)
	}
	for _, own := range []string{".localhost", ".local", ".lan", ".internal", ".home.arpa", ".ts.net"} {
		if strings.HasSuffix(host, own) {
			return true
		}
	}
	return host != "" && !strings.Contains(host, ".") // "localhost", a service of the same compose file
}

// firstCallsAhead makes the calls the turn begins with: the planner's, the tool loop's first round and, where the turn
// may embed its message early, that embedding.
func (s *Service) firstCallsAhead(ctx context.Context, in ChatInput, t *turnRun) {
	if t.llm.ahead == nil || ctx.Err() != nil {
		return
	}
	req := s.firstRequest(in, t)
	first := (&chat.Runtime{LLM: t.llm}).FirstCalls(req)
	if key, ok := t.llm.textKey(ctx, first.Planner, first.PlannerMsgs, chat.PlannerMaxTokens, 0); ok {
		t.llm.textAhead(ctx, key, first.Planner, first.PlannerMsgs, chat.PlannerMaxTokens, 0)
	}
	if first.Loop != "" {
		if key, ok := t.llm.toolsKey(first.Loop, first.LoopMsgs, first.LoopTools, chat.LoopMaxTokens); ok {
			t.llm.toolsAhead(ctx, key, first.Loop, first.LoopMsgs, first.LoopTools, chat.LoopMaxTokens)
		}
	}
	if t.memoryOn && s.warmsQueries(t.doc, in) && s.takesMore(t.doc.Providers[t.doc.Models["embed"].Provider]) {
		msg := strings.TrimSpace(req.Message)
		s.ownedGoContext("chat query ahead", context.WithoutCancel(ctx), func(ctx context.Context) { t.eng.WarmQuery(ctx, msg) })
	}
}

// usualAnswer is how many tokens an answer has that nobody can count: the average of a live bot, rounded up.
const usualAnswer = 700

// AnswerCost is about what an answer to msgs costs (chat.PricedLLM).
func (c chatLLM) AnswerCost(role string, msgs []chat.Msg, maxTokens int) float64 {
	return c.s.answerCost(c.routes[role], msgs, maxTokens)
}

// answerCost is that for a model, 0 when its price is not known. An answer given up (chat.ErrGivenUp) is booked at it:
// a host may finish and bill an answer nobody waits for any more, and says nothing of it.
func (s *Service) answerCost(r chatRoute, msgs []chat.Msg, maxTokens int) float64 {
	p, _, ok := s.modelPrice(r.provider, r.model)
	if !ok {
		return 0
	}
	texts := make([]string, len(msgs))
	for i, m := range msgs {
		texts[i] = m.Content
	}
	in := openai.EstimateTokens(texts...)
	p = p.forRequest(in, time.Now())
	return float64(in)*p.In + float64(min(maxTokens, usualAnswer))*p.Out
}
