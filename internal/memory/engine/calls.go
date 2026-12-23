package engine

import (
	"context"
	"time"

	"masamong/internal/errclass"
	"masamong/internal/providers/openai"
)

// CallProviders names the configured provider for each memory model role.
type CallProviders struct {
	Embed, Rerank, Summary string
}

// CallInfo is a body-free account of one memory model request.
type CallInfo struct {
	Role             string
	Model            string
	Provider         string
	CostUSD          float64
	Latency          time.Duration
	Class            errclass.Class
	PromptTokens     int
	CompletionTokens int
	CachedTokens     int
	ReasoningTokens  int    // the part of CompletionTokens spent thinking, when the provider says
	Upstream         string // the host behind a reseller, when the answer names it
}

// summaryCall is the account of one summary request.
func summaryCall(model, provider string, res openai.ChatResult, latency time.Duration) CallInfo {
	return CallInfo{Role: "summary", Model: model, Provider: provider, Latency: latency,
		PromptTokens: res.PromptTokens, CompletionTokens: res.CompletionTokens, CachedTokens: res.CachedTokens,
		ReasoningTokens: res.ReasoningTokens, Upstream: res.Upstream}
}

// recordCall reports a provider request to the optional application ledger hook. The caller invokes
// it only after crossing the adapter's preflight checks, so cache hits and rejected local inputs do not
// look like provider calls. Cost fallback values match the corresponding existing memory_spend path.
func (e *Engine) recordCall(ctx context.Context, c CallInfo, cost *float64, fallback float64, err error) {
	if e.OnCall == nil {
		return
	}
	c.CostUSD, c.Class = costOf(cost, fallback), errclass.Of(err)
	e.OnCall(ctx, c)
}

// emptyReply marks, in the call log, a call that succeeded without text (a reasoning model that spent the
// whole output budget thinking), so the dashboard shows it as empty instead of fine.
type emptyReply struct{ finish string }

func (e emptyReply) Error() string          { return "model returned no text (finish_reason=" + e.finish + ")" }
func (emptyReply) ErrClass() errclass.Class { return errclass.Empty }
