package application

import (
	"context"
	"errors"
	"maps"
	"strings"
	"time"

	"masamong/internal/action"
	"masamong/internal/errclass"
	"masamong/internal/errcode"
	"masamong/internal/providers/openai"
)

// modelVisionProbe runs the operator-confirmed image-recognition diagnostic. It sends only a built-in
// generated sample image through the provider's own credentials and route; it never changes a role,
// config, or the production refusal/shape memories.
func (s *Service) modelVisionProbe(ctx context.Context, req action.Request, in map[string]any) action.Result {
	id := strings.TrimSpace(strVal(in, "provider", ""))
	model := strings.TrimSpace(strVal(in, "model", ""))
	if id == "" || model == "" || len(model) > 256 {
		return action.Fail(req, errcode.InvalidInput, "generic.error", "provider and a model of at most 256 characters required", nil)
	}
	if !boolVal(in, "confirm_cost") {
		return action.Fail(req, errcode.InvalidInput, "generic.error", "confirm_cost=true is required: the probe sends one paid model request", map[string]any{"confirm_cost": false})
	}
	if s.practice {
		return action.Fail(req, errcode.InvalidInput, "practice.blocked", "not available in practice mode: the probe calls a real provider", map[string]any{"reason": "practice"})
	}
	reg := s.Registry()
	a, ok := reg.LLM[id]
	if !ok {
		return action.Fail(req, errcode.InvalidInput, "generic.error", "no model provider named "+id, nil)
	}
	if !a.Configured() {
		return action.Fail(req, errcode.ProviderUnconfigured, "provider.unconfigured", s.msg(req, "provider.unconfigured", "provider", id), map[string]any{"provider": id})
	}
	// One paid diagnostic at a time across both kinds, and the lock is held from the budget check
	// through the spend write: two confirmed probes can never both pass the same cap reading. The
	// second caller is refused, not queued.
	if !s.stateLocks.paidProbe.TryLock() {
		return action.Fail(req, errcode.ConfigConflict, "generic.error", "another paid test is already running; wait for it to finish", nil)
	}
	defer s.stateLocks.paidProbe.Unlock()
	// A spend write that failed leaves the cap uncountable until the daemon is restarted: every later
	// paid diagnostic is refused before it can POST, so the failure cannot repeat uncounted. Read under
	// the admission lock, so a probe admitted right after a failed settlement still sees it.
	if s.probeSpendBroken.Load() {
		return action.Fail(req, errcode.IO, "error.storage", "an earlier paid test's spend could not be recorded; check storage and restart before running paid tests again", nil)
	}
	if budget := parseUSD(s.Doc().Limits.MonthlyBudgetUSD, 0); budget > 0 {
		_, spent, ok := s.monthSpend()
		if !ok {
			return action.Fail(req, errcode.IO, "error.storage", "cannot read the month's spend; the paid probe is refused", nil)
		}
		if spent >= budget {
			return action.Fail(req, errcode.BudgetExceeded, "summary.budget", s.msg(req, "summary.budget"), nil)
		}
		// Under a cap the probe must be accountable: without a known input and output price a provider
		// that omits usage.cost would bill tokens the cap never counts.
		if _, known := s.accountedPrice(id, model); !known {
			return action.Fail(req, errcode.InvalidInput, "generic.error",
				"price unknown for "+model+", cannot account the probe against the monthly cap", map[string]any{"provider": id, "model": model})
		}
	}
	if err := reg.reserve(id); err != nil {
		return s.providerResult(req, id, err)
	}

	// The accounting basis is captured before dispatch: the prices the probe settles with are frozen
	// here, not re-resolved from mutable pricing state after the request comes back.
	basis, _, basisFound := s.modelPrice(id, model)
	basisKnown := basisFound && (basis.In > 0 || basis.Out > 0 || strings.HasSuffix(model, ":free"))

	// The probe gets its own adapter so a refusal or learned shape can never affect production chat.
	// The single-attempt client rules live in ProbeVision itself; it copies what it needs.
	probe := openai.New(a.Client, a.BaseURL, a.Cred)
	probe.API = a.API
	probe.Headers = maps.Clone(a.Headers)
	probe.ByokOnly = maps.Clone(a.ByokOnly)
	probe.Price, probe.CachedPrice, probe.ContextPrice = s.pricer(id), s.cachedPricer(id), s.contextPricer(id)

	pctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	status, res, err := probe.ProbeVision(pctx, model)
	class := errclass.Of(err)
	if err == nil && status == "inconclusive" {
		class = errclass.Empty
	} else if err == nil && status == "unsupported" {
		class = errclass.Unsupported
	}
	// Settlement: the reported cost wins; the adapter's own estimate is recomputed here from the
	// captured basis rather than trusted (the pricers need not agree). Without usage at all — a valid
	// answer that omits it, or any error after the request went out — the conservative charge is the
	// probe's worst case: a 128×128 PNG plus the instruction is well under 2000 prompt tokens, and the
	// output cap is the probe's own max_tokens.
	var reported *float64
	if res.CostUSD != nil && !res.CostEstimated {
		reported = res.CostUSD
	}
	cost := 0.0
	estimated := false
	if err == nil || !errors.Is(err, openai.ErrProbeNotSent) {
		cost, estimated = probeCost(reported, res.PromptTokens, res.CompletionTokens, basis, basisKnown, 2000, openai.VisionProbeMaxTokens)
		if aerr := s.recordProbeSpend("vision_probe", cost); aerr != nil { // Usage and the monthly budget count the probe with other model spend
			s.Log.Error("vision probe: spend row not written", "err", aerr, "provider", id, "model", model, "cost", cost)
			// The request already happened and was billed; the cap cannot count it. The action fails
			// rather than reporting a success whose spend is missing.
			return action.Fail(req, errcode.IO, "error.storage", aerr.Error(), map[string]any{"provider": id, "model": model, "accounting_error": true})
		}
	}
	s.noteLLMCall(ctx, llmCall{Role: "vision_probe", Model: model, Provider: id, FinishReason: res.FinishReason, PromptTokens: res.PromptTokens,
		CompletionTokens: res.CompletionTokens, CachedTokens: res.CachedTokens, ReasoningTokens: res.ReasoningTokens, Upstream: res.Upstream, Latency: res.Elapsed, CostUSD: cost, Class: class})
	// Spend and ledger above belong to the probe whichever config was live. What follows decides
	// whether the answer may stand as evidence for the account now in config: one locked local section
	// after all network I/O, so a concurrent rotation cannot slip between the check and the health write.
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	sameRegistry := s.Registry() == reg
	if err != nil {
		// A diagnostic names one model: its model-specific failure must not condemn the account. Only an
		// explicit credential rejection is provider health evidence; everything else is just this probe's result.
		if sameRegistry && errors.Is(err, openai.ErrAuth) {
			return s.providerFail(req, id, err)
		}
		return s.providerResult(req, id, err)
	}
	if !sameRegistry {
		// The answer belongs to a key or route the operator has already replaced. Count its cost above,
		// but never present it as proof of the account now in config.
		return action.Fail(req, errcode.ProviderError, "generic.error", s.msg(req, "generic.error"), map[string]any{"provider": id})
	}
	if status == "recognized" {
		s.noteProvider(id, nil) // a real inference answer proves both key and route
	}
	out := map[string]any{"provider": id, "model": model, "status": status}
	if cost > 0 {
		out["cost_usd"] = cost
		if estimated {
			out["cost_estimated"] = true
		}
	}
	return action.OK(req, out)
}
