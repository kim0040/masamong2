// Package openai adapts OpenAI-compatible chat APIs (OpenRouter, OpenAI, Gemini, DeepSeek…).
// "Compatible" is loose: request fields differ per host family (api.go), model lists differ in fields,
// errors differ in envelope, and some hosts wrap usage differently. Every response goes through
// strict shape validation here.
package openai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"masamong/internal/errclass"
	"masamong/internal/providers"
	"masamong/internal/providers/decode"
)

type Adapter struct {
	Client  *providers.Client
	BaseURL string // e.g. https://openrouter.ai/api/v1
	Cred    providers.Credential
	API     API               // host family; New detects it from BaseURL, config can name it
	Headers map[string]string // optional extra headers (OpenRouter HTTP-Referer / X-Title)
	// ByokOnly (OpenRouter) maps a model family (before "/") to the only upstream provider its chat
	// requests may use, with no fallback (config providers.<id>.byok_only).
	ByokOnly map[string]string
	// Price fills CostUSD from token counts when the host does not report usage.cost (every host but
	// OpenRouter). Nil leaves such costs unknown.
	Price Pricer
	// CachedPrice prices input tokens the host served from its prompt cache (OpenAI, Gemini and
	// DeepSeek bill them at a fraction of the input price). Nil, or unknown for a model, prices them as
	// ordinary input: an estimate errs on the side of the budget.
	CachedPrice CachedPricer
	// ContextPrice evaluates conditional rates using total prompt tokens and the request instant.
	// Price remains the conservative fallback for callers that do not provide request context.
	ContextPrice ContextPricer

	// shapeSeen marks models whose plain chat request (no tools) succeeded once, so their shape is known
	// even when it refused nothing (ShapeLearned); model → true
	shapeSeen sync.Map
	// noneOff marks request kinds (shapeKey) whose effort "none" request worked only without the effort
	// field. A live request learns it again each time (the model may take "low"); a batch item cannot, so
	// its body leaves the field out (batchShapeOf); shapeKey → true
	noneOff sync.Map
	// imageAPI remembers models of a compatible host that refused a chat image request and answer on
	// /images/generations instead (NanoGPT's image models); model → true
	imageAPI sync.Map
	// toolsOff remembers models that refused a request carrying tools (tools.go); model → true
	toolsOff sync.Map
	// visionOff remembers models that refused a request carrying pictures (vision.go); model → when
	visionOff sync.Map
	// Failover, when set, sends a failed chat request for its model on to the fallbacks (failover.go).
	Failover *Failover
	// Gate, when set, is asked before every chat, embedding, rerank and image call (not before key
	// checks or model lists): the operator's daily call limit for this provider. Its error ends the
	// call; with a Failover the next model is asked.
	Gate func() error
	// Caps keeps what model lists said about the models' reasoning (caps.go). The application shares one
	// per provider across the adapters it builds; nil makes one for this adapter on first use.
	Caps     *CapsCache
	capsOnce sync.Once
	// catalog is the adapter-owned model discovery cache (catalog.go), dropped with this adapter on reload.
	catalog modelCatalogCache
	// RoleEffort is the effort configured for the role this adapter serves (models.<role>.effort, or a
	// fallback's own effort); "" when none is set. A Quick request (a call the code makes thinking-free on
	// purpose) asks for "none" unless this is set, and then asks for this level with room for the thinking.
	RoleEffort string
}

func (a *Adapter) gate() error {
	if a.Gate == nil {
		return nil
	}
	return a.Gate()
}

// Pricer returns a model's price in USD per token (input, output); ok is false when unknown.
type Pricer func(model string) (in, out float64, ok bool)

// ContextPricer evaluates a model's input, output and cached-input rates for one request.
type ContextPricer func(model string, promptTokens int, at time.Time) (in, out, cached float64, ok bool)

// CachedPricer returns a model's price in USD per cached input token; ok is false when unknown.
type CachedPricer func(model string) (cached float64, ok bool)

// estimate sets *cost from tokens × price when the host reported none.
func (a *Adapter) estimate(cost **float64, estimated *bool, model string, in, out int) {
	a.estimateAt(cost, estimated, model, in, out, time.Now())
}

func (a *Adapter) estimateAt(cost **float64, estimated *bool, model string, in, out int, at time.Time) {
	a.estimateCachedAt(cost, estimated, model, in, 0, out, at)
}

// estimateCached is estimate with cached of the in tokens served from the host's prompt cache.
func (a *Adapter) estimateCached(cost **float64, estimated *bool, model string, in, cached, out int) {
	a.estimateCachedAt(cost, estimated, model, in, cached, out, time.Now())
}

func (a *Adapter) estimateCachedAt(cost **float64, estimated *bool, model string, in, cached, out int, at time.Time) {
	a.estimateWrittenAt(cost, estimated, model, in, cached, 0, out, at)
}

// cacheWriteFactor is the host's prompt-cache write price as a share of the input price
// (hosts.json cache_write_factor): Anthropic's five-minute write is 1.25 by default on an Anthropic
// route, the plain input price elsewhere.
func (a *Adapter) cacheWriteFactor(model string) float64 {
	if strings.HasPrefix(strings.ToLower(model), "anthropic/") {
		return 1.25 // a Claude model on a router still bills Anthropic's five-minute write
	}
	if h, ok := HostByURL(a.BaseURL); ok && h.CacheWriteFactor > 0 {
		return h.CacheWriteFactor
	}
	if a.API == APIAnthropic {
		return 1.25
	}
	return 1
}

// estimateWrittenAt is estimateCachedAt with written of the in tokens written to the prompt cache.
func (a *Adapter) estimateWrittenAt(cost **float64, estimated *bool, model string, in, cached, written, out int, at time.Time) {
	if *cost != nil || (a.Price == nil && a.ContextPrice == nil) || in+out == 0 {
		return
	}
	var pin, pout, pc float64
	var ok, contextual bool
	if a.ContextPrice != nil {
		pin, pout, pc, ok = a.ContextPrice(model, in, at)
		contextual = ok
	}
	if !ok {
		pin, pout, ok = a.Price(model)
		pc = pin
		if a.CachedPrice != nil {
			if p, found := a.CachedPrice(model); found {
				pc = p
			}
		}
	}
	if !ok {
		return
	}
	if contextual && pc <= 0 {
		pc = pin
	}
	cached = min(max(cached, 0), in)
	written = min(max(written, 0), in-cached)
	v := float64(in-cached-written)*pin + float64(cached)*pc + float64(written)*pin*a.cacheWriteFactor(model) + float64(out)*pout
	*cost, *estimated = &v, true
}

func New(client *providers.Client, baseURL string, cred providers.Credential) *Adapter {
	return &Adapter{Client: client, BaseURL: strings.TrimRight(baseURL, "/"), Cred: cred, API: DetectAPI(baseURL)}
}

func (a *Adapter) Configured() bool { return a.Cred.Present() && a.BaseURL != "" }

// anthropicVersion is the API version Anthropic's endpoints are asked for.
const anthropicVersion = "2023-06-01"

func (a *Adapter) headers() map[string]string {
	h := map[string]string{"Authorization": "Bearer " + a.Cred.Value()}
	if a.API == APIAnthropic {
		h["anthropic-version"] = anthropicVersion // its model list refuses a request without one
	}
	for k, v := range a.Headers {
		h[k] = v
	}
	return h
}

// ---------------------------------------------------------------------------
// Models
// ---------------------------------------------------------------------------

type Model struct {
	ID              string
	Name            string
	ContextLength   int
	PromptPrice     string // decimal string per token; "" when unknown (never "0")
	CompletionPrice string
	CachedPrice     string // per cached input token (OpenRouter pricing.input_cache_read); "" when not listed
	Kind            string // chat | embedding | unknown
	ImageOutput     bool   // writes images (OpenRouter architecture.output_modalities): the image role
	// SupportsTools is whether the host's list says the model takes tools (OpenRouter's
	// supported_parameters); nil when the list does not say.
	SupportsTools *bool
	// ImageInput is whether the host's list says the model reads pictures (OpenRouter's
	// architecture.input_modalities holds "image"); nil when the list does not say (name-based lists).
	ImageInput *bool
	// Reasoning, Efforts and Thinking are what the list says about the model's reasoning (caps.go): whether
	// it thinks, the effort levels it takes, and (Anthropic) the thinking types it takes, which say how
	// thinking is turned off. nil when the list does not say.
	Reasoning *bool
	Efforts   []string
	Thinking  []string
	Overrides []PricingOverride
	// paramsNoReasoning marks a Reasoning false read from a supported_parameters list without a
	// reasoning parameter (OpenRouter's way of saying so; ListModels keeps it for OpenRouter only)
	paramsNoReasoning bool
	// ignoredPrices are override price names this code does not know, skipped (pricingOverrides)
	ignoredPrices []string
	// PriceUntil is when the listed price stops applying (OpenGateway's pricing.until: a scheduled
	// promotion, its next price taking over); zero when the list gives no end
	PriceUntil time.Time
}

// PricingOverride is one OpenRouter conditional rate entry. A missing price inherits the base rate.
type PricingOverride struct {
	MinPromptTokens *int     `json:"min_prompt_tokens,omitempty"`
	UTCStart        *int     `json:"utc_start,omitempty"`
	UTCEnd          *int     `json:"utc_end,omitempty"`
	UTCDays         []string `json:"utc_days,omitempty"`
	PromptPrice     *float64 `json:"prompt,omitempty"`
	CompletionPrice *float64 `json:"completion,omitempty"`
	CachedPrice     *float64 `json:"input_cache_read,omitempty"`
	CacheWritePrice *float64 `json:"input_cache_write,omitempty"`
	ImagePrice      *float64 `json:"image_output,omitempty"`
}

// Applies reports whether all conditions on this entry match the request.
func (o PricingOverride) Applies(promptTokens int, at time.Time) bool {
	if o.MinPromptTokens != nil && promptTokens <= *o.MinPromptTokens {
		return false
	}
	if len(o.UTCDays) > 0 {
		day := strings.ToLower(at.UTC().Weekday().String())
		if !slices.Contains(o.UTCDays, day) {
			return false
		}
	}
	if o.UTCStart != nil && o.UTCEnd != nil {
		clock := at.UTC().Hour()*100 + at.UTC().Minute()
		start, end := *o.UTCStart, *o.UTCEnd
		if start <= end {
			if clock < start || clock >= end {
				return false
			}
		} else if clock < start && clock >= end {
			return false
		}
	}
	return true
}

// ErrAuth is a refused key. It is class Auth for errclass.
var ErrAuth error = classedError{msg: "openai: unauthorized", class: errclass.Auth}

func (a *Adapter) ListModels(ctx context.Context) ([]Model, error) {
	models, _, err := a.listModelsRoute(ctx, false)
	return models, err
}

// listModelsRoute is ListModels with the scoped catalog route when scoped is true. account reports
// that OpenRouter's account-scoped list answered (false when the public fallback did).
func (a *Adapter) listModelsRoute(ctx context.Context, scoped bool) ([]Model, bool, error) {
	if !a.Configured() {
		return nil, false, providers.ErrNoCredential
	}
	models, account, err := a.fetchModelList(ctx, scoped)
	if err != nil {
		return nil, account, err
	}
	return a.finishModelList(models), account, nil
}

// modelListRequest is the exact normalized unscoped model-list request: its query carries the fields
// each host family needs (OpenRouter modalities, a compatible host's detail flag, Anthropic's page limit).
func (a *Adapter) modelListRequest() (string, map[string]string) {
	url, headers := a.BaseURL+"/models", a.headers()
	switch a.API {
	case APIOpenRouter:
		url += "?output_modalities=all" // embedding and rerank models are listed only with this
	case APICompatible:
		url += "?detailed=true" // NanoGPT lists prices (and capabilities) only then; other hosts ignore it
	case APIAnthropic:
		url, headers = a.anthropicBase()+"/models?limit=1000", a.anthropicHeaders() // pages of 20 by default
	}
	return url, headers
}

func (a *Adapter) fetchModelList(ctx context.Context, scoped bool) ([]Model, bool, error) {
	if !a.Configured() {
		return nil, false, providers.ErrNoCredential
	}
	url, headers := a.modelListRequest()
	scopedOpenRouter := scoped && a.API == APIOpenRouter && officialOpenRouter(a.BaseURL)
	if scopedOpenRouter {
		url = a.BaseURL + "/models/user?output_modalities=all"
	}
	account := scopedOpenRouter
	resp, err := a.Client.Get(ctx, url, headers)
	if err != nil {
		err = mapErr(err, resp)
		if scopedOpenRouter && resp != nil && (resp.Status == 404 || resp.Status == 405 || resp.Status == 403) {
			account = false
			// A missing or refused scoped route is not evidence the key works: a key that is itself
			// refused must not silently become the public catalog either.
			if keyErr := a.CheckKey(ctx); keyErr != nil {
				return nil, false, keyErr
			}
			publicURL, _ := a.modelListRequest()
			resp, err = a.Client.Get(ctx, publicURL, headers)
			if err != nil {
				return nil, false, mapErr(err, resp)
			}
		} else {
			if (a.API == APIAnthropic || scoped && a.API == APICompatible) && listRouteMissing(err, resp, a.BaseURL) {
				return nil, false, fmt.Errorf("%w: %v", ErrNoModelList, err)
			}
			return nil, false, err
		}
	}
	models, err := ParseModels(resp.ContentType, resp.Body)
	if err != nil && a.API == APIAnthropic && noModelList(err) {
		return nil, false, fmt.Errorf("%w: %v", ErrNoModelList, err)
	}
	if err != nil {
		return nil, false, err
	}
	return models, account, nil
}

// finishModelList applies the adapter family's post-processing to a parsed raw list. It does not
// publish model capabilities into the shared cache: a fetch answers before the discovery flight's
// generation check, and a superseded account's list must never overwrite what the current key learned.
// Caps reach the cache in DiscoverModels, only after that check passes.
func (a *Adapter) finishModelList(models []Model) []Model {
	if a.API != APIOpenRouter {
		for i := range models {
			if models[i].paramsNoReasoning {
				// a parameter list without "reasoning" says "does not think" on OpenRouter only: another host
				// may name the field otherwise (reasoning_effort), and unknown stays unknown
				models[i].Reasoning = nil
			}
		}
	}
	for _, m := range models {
		for _, k := range m.ignoredPrices {
			if a.caps().note("price\x00"+m.ID+"\x00"+k) && a.Client != nil && a.Client.Log != nil {
				a.Client.Log.Warn("model list: an unknown price in a pricing override is ignored", "model", m.ID, "key", k)
			}
		}
	}
	if a.API == APIOpenRouter {
		return models
	}
	// Other hosts list names only: what a model does is read from its name, and Gemini's
	// "models/" prefix is dropped so the ID is the one config and prices use.
	out := models[:0]
	for _, m := range models {
		if m.Name == m.ID {
			m.Name = a.API.trimModelID(m.ID)
		}
		m.ID = a.API.trimModelID(m.ID)
		kind, image := ModelKind(m.ID)
		m.Kind = kind
		m.ImageOutput = m.ImageOutput || image
		out = append(out, m)
	}
	return out
}

// keyProofDenied reports a plain HTTP 401/403 answer from the key's own proof endpoint, including one
// whose empty body kept mapErr from classifying it as an auth error.
func keyProofDenied(err error) bool {
	var pe *providers.Error
	if errors.As(err, &pe) {
		return pe.Status == 401 || pe.Status == 403
	}
	return false
}

// CheckKey proves the credential with a request that needs it and costs nothing. OpenRouter lists its
// models without any key, so there the key's own info (GET /key) is asked for; elsewhere the model list
// needs the key.
func (a *Adapter) CheckKey(ctx context.Context) error {
	if !a.Configured() {
		return providers.ErrNoCredential
	}
	if a.API != APIOpenRouter {
		_, err := a.ListModels(ctx)
		return err
	}
	_, err := a.KeyInfo(ctx)
	return err
}

// KeyInfo is CheckKey on OpenRouter with what the host says about the key. An answer whose fields do not
// read still proves the key: they stay empty then.
func (a *Adapter) KeyInfo(ctx context.Context) (KeyCredit, error) {
	if a.API != APIOpenRouter {
		return KeyCredit{}, ErrNoCredit
	}
	if !a.Configured() {
		return KeyCredit{}, providers.ErrNoCredential
	}
	resp, err := a.Client.Get(ctx, a.BaseURL+"/key", a.headers())
	if err != nil {
		mapped := mapErr(err, resp)
		// Any 401/403 invalidates the catalog, even one the body-length guard leaves a plain
		// providers.Error: the key's own proof denied it, so the account list it read is no longer
		// evidence — fresh or stale. A scoped-list permission refusal with a passing /key still is.
		if catalogAuthFailure(mapped) || keyProofDenied(mapped) {
			a.invalidateCatalog(mapped)
		}
		return KeyCredit{}, mapped
	}
	obj, err := decode.Object(resp.ContentType, resp.Body)
	if err != nil {
		return KeyCredit{}, err
	}
	if e, ok := obj["error"]; ok {
		err := &authError{detail: apiError(e, 0).Error()}
		a.invalidateCatalog(err)
		return KeyCredit{}, err
	}
	k, _ := keyCredit(resp.Body)
	return k, nil
}

// KeyCredit is what OpenRouter's GET /key says about the key: Limit and Remaining are its own spending
// limit, nil for a key without one; Reset is "" for a lifetime limit (the dashboard's default), else
// "daily", "weekly" or "monthly".
type KeyCredit struct {
	Limit     *float64 `json:"limit"`
	Remaining *float64 `json:"remaining"`
	Usage     float64  `json:"usage"`
	Reset     string   `json:"reset,omitempty"`
	// NeverPaid: nobody has bought credit for the account yet (is_free_tier). Only the small allowance of
	// a new account pays for answers then, and they fail once it is used up.
	NeverPaid bool `json:"never_paid,omitempty"`
	// Expires is when the key stops working by itself; zero for a key without an end. The key OpenRouter
	// makes for a new account ends after 180 days.
	Expires time.Time `json:"expires,omitzero"`
}

// ErrNoCredit is returned by Credit for a host that reports no key limit (every host but OpenRouter).
var ErrNoCredit = errors.New("openai: the host reports no key credit")

// Credit reads the key's spending limit. A key that runs out answers every call with 403 "Key limit
// exceeded" while the bot's own monthly budget still has room (2026-10-14: a lifetime $20 limit hit at
// night), so the console warns before that.
func (a *Adapter) Credit(ctx context.Context) (KeyCredit, error) {
	if a.API != APIOpenRouter {
		return KeyCredit{}, ErrNoCredit
	}
	if !a.Configured() {
		return KeyCredit{}, providers.ErrNoCredential
	}
	resp, err := a.Client.Get(ctx, a.BaseURL+"/key", a.headers())
	if err != nil {
		return KeyCredit{}, mapErr(err, resp)
	}
	return keyCredit(resp.Body)
}

func keyCredit(raw []byte) (KeyCredit, error) {
	var body struct {
		Data struct {
			Limit          *float64 `json:"limit"`
			LimitRemaining *float64 `json:"limit_remaining"`
			Usage          float64  `json:"usage"`
			LimitReset     *string  `json:"limit_reset"`
			FreeTier       bool     `json:"is_free_tier"`
			ExpiresAt      *string  `json:"expires_at"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return KeyCredit{}, err
	}
	c := KeyCredit{Limit: body.Data.Limit, Remaining: body.Data.LimitRemaining, Usage: body.Data.Usage, NeverPaid: body.Data.FreeTier}
	if body.Data.LimitReset != nil {
		c.Reset = *body.Data.LimitReset
	}
	if c.Limit == nil {
		c.Remaining = nil
	}
	if body.Data.ExpiresAt != nil {
		c.Expires, _ = time.Parse(time.RFC3339, *body.Data.ExpiresAt)
	}
	return c, nil
}

// ListIsPublic reports whether the host's model list answers without a key (NanoGPT's does). The error
// result is for an inconclusive check: a network failure, timeout or malformed answer is neither a
// public list nor proof that the list is key-protected. Only an explicit authentication rejection is
// proof of key protection.
func (a *Adapter) ListIsPublic(ctx context.Context) (bool, error) {
	url, _ := a.modelListRequest()
	h := map[string]string{}
	if a.API == APIAnthropic {
		h["anthropic-version"] = anthropicVersion // the version header is routing metadata, not a credential
	}
	for k, v := range a.Headers {
		h[k] = v
	}
	resp, err := a.Client.Get(ctx, url, h)
	if err != nil {
		mapped := mapErr(err, resp)
		if catalogAuthFailure(mapped) {
			return false, nil
		}
		return false, mapped
	}
	if _, err = ParseModels(resp.ContentType, resp.Body); err != nil {
		return false, err
	}
	return true, nil
}

// ErrKeyNoReply is a key probe whose response was syntactically a chat answer but carried no actual
// reply (no text, tool call or completion token): it does not prove inference.
var ErrKeyNoReply = errors.New("openai: key probe returned no reply")

// ErrProbeNotSent wraps a probe failure from before the request reached the wire (a missing
// credential, a body the shape rules could not build): the host was never asked, so there is
// nothing to settle. Every other probe failure is ambiguous about whether the request was sent.
var ErrProbeNotSent = errors.New("openai: probe request never sent")

// ProbeChat proves the key with the smallest request a chat model takes (one token, a fraction of a
// cent). It is exactly one isolated POST: no retry, no redirect re-post and no production headroom or
// fallback behavior. Only a response carrying an actual reply proves chat inference. The result is
// the raw parse: CostUSD is only a provider-reported usage.cost here, never an estimate, so the
// caller's settlement can tell reported charges from its own token arithmetic.
func (a *Adapter) ProbeChat(ctx context.Context, model string) (ChatResult, error) {
	if !a.Configured() {
		return ChatResult{}, fmt.Errorf("%w: %v", ErrProbeNotSent, providers.ErrNoCredential)
	}
	client := *a.Client
	client.MaxRetries = 0
	if client.HTTP != nil {
		hc := *client.HTTP
		hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		client.HTTP = &hc
	}
	probe := New(&client, a.BaseURL, a.Cred)
	probe.API = a.API
	probe.Headers = maps.Clone(a.Headers)
	probe.ByokOnly = maps.Clone(a.ByokOnly)
	probe.Price, probe.CachedPrice, probe.ContextPrice = a.Price, a.CachedPrice, a.ContextPrice
	probe.Caps = a.Caps
	req := ChatRequest{Model: model, Messages: []Message{{Role: "user", Content: "hi"}}, MaxTokens: 1, Once: true}
	body, err := probe.shapedBody(req, shape{}, probe.knownCaps(req.Model))
	if err != nil {
		return ChatResult{}, fmt.Errorf("%w: %v", ErrProbeNotSent, err)
	}
	addr, headers := probe.BaseURL+"/chat/completions", probe.headers()
	if probe.API == APIAnthropic {
		addr, headers = probe.anthropicBase()+"/messages", probe.anthropicHeaders()
	}
	resp, err := client.PostJSON(final(ctx), addr, headers, body)
	if err != nil {
		failed := ChatResult{}
		if resp != nil {
			failed.Elapsed = resp.Elapsed
		}
		return failed, mapErr(err, resp)
	}
	parse := ParseChat
	if probe.API == APIAnthropic {
		parse = ParseAnthropicChat
	}
	out, err := parse(resp.ContentType, resp.Body)
	out.Elapsed = resp.Elapsed
	if err != nil {
		// The reply is lost but the request was sent: the tokens the parse did read still settle.
		return out, err
	}
	if strings.TrimSpace(out.Content) == "" && len(out.ToolCalls) == 0 && out.CompletionTokens == 0 {
		return out, ErrKeyNoReply
	}
	return out, nil
}

// ParseModels accepts {"data":[...]} (OpenAI/OpenRouter) and a bare list. Unknown price stays "".
func ParseModels(contentType string, body []byte) ([]Model, error) {
	var raw json.RawMessage
	if decode.Sniff(contentType, body) == decode.JSON && strings.HasPrefix(strings.TrimSpace(string(body)), "[") {
		raw = body
	} else {
		obj, err := decode.Object(contentType, body)
		if err != nil {
			return nil, err
		}
		if e, ok := obj["error"]; ok {
			return nil, apiError(e, 0)
		}
		raw = obj["data"]
		if raw == nil {
			return nil, fmt.Errorf("%w: no data list", decode.ErrUnexpected)
		}
	}
	var items []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("%w: data: %v", decode.ErrUnexpected, err)
	}
	out := make([]Model, 0, len(items))
	for _, it := range items {
		id := decode.Str(it["id"])
		if id == "" {
			continue
		}
		// OpenGateway lists models it no longer serves too (status active|deprecated|inactive|retired)
		if st := decode.Str(it["status"]); st == "inactive" || st == "retired" {
			continue
		}
		m := Model{ID: id, Name: decode.Str(it["name"]), Kind: "unknown"}
		if m.Name == "" {
			m.Name = decode.Str(it["display_name"]) // Gemini
		}
		if m.Name == "" {
			m.Name = id
		}
		if n, ok := decode.Number(it["context_length"]); ok {
			m.ContextLength = int(n)
		} else if n, ok := decode.Number(it["max_input_tokens"]); ok {
			m.ContextLength = int(n) // Anthropic
		} else if n, ok := decode.Number(it["context_window"]); ok {
			m.ContextLength = int(n) // OpenGateway
		}
		if p, ok := it["pricing"]; ok {
			var pr map[string]json.RawMessage
			if json.Unmarshal(p, &pr) == nil {
				m.PromptPrice = priceStr(pr["prompt"])
				m.CompletionPrice = priceStr(pr["completion"])
				m.CachedPrice = priceStr(pr["input_cache_read"])
				m.Overrides, m.ignoredPrices = pricingOverrides(pr["overrides"])
				m.PriceUntil = listedTime(pr["until"])
				// NanoGPT's detailed list: numbers per million tokens, {"unit":"per_million_tokens"}
				if strings.Contains(strings.ToLower(decode.Str(pr["unit"])), "million") {
					m.PromptPrice, m.CompletionPrice = perToken(m.PromptPrice), perToken(m.CompletionPrice)
					for i := range m.Overrides {
						m.Overrides[i].PromptPrice = scalePrice(m.Overrides[i].PromptPrice)
						m.Overrides[i].CompletionPrice = scalePrice(m.Overrides[i].CompletionPrice)
						m.Overrides[i].CachedPrice = scalePrice(m.Overrides[i].CachedPrice)
						m.Overrides[i].CacheWritePrice = scalePrice(m.Overrides[i].CacheWritePrice)
						m.Overrides[i].ImagePrice = scalePrice(m.Overrides[i].ImagePrice)
					}
				}
				// an image model's output is mostly picture tokens, priced on their own (OpenRouter's
				// image_output: $60/M for gemini-3.1-flash-image against $3/M for its text)
				if img := priceStr(pr["image_output"]); img != "" {
					if v, err := strconv.ParseFloat(img, 64); err == nil {
						if c, err := strconv.ParseFloat(m.CompletionPrice, 64); err != nil || v > c {
							m.CompletionPrice = img
						}
					}
				}
			}
		}
		if a, ok := it["architecture"]; ok {
			var arch struct {
				Input  []string `json:"input_modalities"`
				Output []string `json:"output_modalities"`
			}
			if json.Unmarshal(a, &arch) == nil {
				m.ImageOutput = slices.Contains(arch.Output, "image")
				if arch.Input != nil { // a list that names no input modalities says nothing either way
					has := slices.Contains(arch.Input, "image")
					m.ImageInput = &has
				}
			}
		}
		if md, ok := it["modalities"]; ok && it["architecture"] == nil { // OpenGateway: {input, output}
			var mods struct {
				Input  []string `json:"input"`
				Output []string `json:"output"`
			}
			if json.Unmarshal(md, &mods) == nil {
				m.ImageOutput = slices.Contains(mods.Output, "image")
				if mods.Input != nil {
					has := slices.Contains(mods.Input, "image")
					m.ImageInput = &has
				}
			}
		}
		if sp, ok := it["supported_parameters"]; ok {
			var params []string
			if json.Unmarshal(sp, &params) == nil {
				has := slices.Contains(params, "tools")
				m.SupportsTools = &has
			}
		}
		parseCaps(it, &m)
		arch := decode.Str(it["object"])
		if strings.Contains(id, "embed") {
			m.Kind = "embedding"
		} else if strings.Contains(id, "rerank") {
			m.Kind = "rerank"
		} else if arch == "model" || m.ContextLength > 0 {
			m.Kind = "chat"
		}
		out = append(out, m)
	}
	return out, nil
}

// listedTime reads a list's point in time: an RFC 3339 string or Unix seconds (milliseconds when that
// large); zero when absent or unreadable.
func listedTime(raw json.RawMessage) time.Time {
	if s := decode.Str(raw); s != "" {
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			return t
		}
	}
	if n, ok := decode.Number(raw); ok && n > 0 {
		if n > 1e12 {
			return time.UnixMilli(int64(n))
		}
		return time.Unix(int64(n), 0)
	}
	return time.Time{}
}

// perToken turns a price per million tokens into one per token ("" stays unknown).
func perToken(perMillion string) string {
	v, err := strconv.ParseFloat(perMillion, 64)
	if err != nil {
		return ""
	}
	return strconv.FormatFloat(v/1e6, 'g', -1, 64)
}

func priceStr(raw json.RawMessage) string {
	s := decode.Str(raw)
	if s == "" {
		return ""
	}
	return s
}

// otherPrices are the override keys that are another price, not a condition (OpenRouter's pricing
// object; input_cache_write_1h, audio and input_audio_cache seen live 2026-11-03). They are ignored.
var otherPrices = map[string]bool{
	"request": true, "image": true, "image_token": true, "input_image": true, "web_search": true, "internal_reasoning": true,
	"input_cache_write_5m": true, "input_cache_write_1h": true, "audio": true, "input_audio_cache": true, "output_audio": true,
}

// extraPrice reports an override key that is another price this code does not use: a decimal string
// under a name otherPrices lists.
func extraPrice(key string, value json.RawMessage) bool {
	return otherPrices[key] && decimalValue(value)
}

// decimalValue reports a value that reads as a price: a non-negative decimal, as a string or a number.
func decimalValue(value json.RawMessage) bool {
	s := decode.Str(value)
	if s == "" {
		s = strings.TrimSpace(string(value))
	}
	f, err := strconv.ParseFloat(s, 64)
	return err == nil && f >= 0 && !math.IsInf(f, 0)
}

// priceName reports an override key named like a price (prompt_audio, input_cache_write_1h, web_fetch,
// a *_price or *_cost): an unknown one with a decimal value is skipped and its entry kept. Any other
// unknown key drops the entry: a threshold (context_over, above_tokens "200000"), a tier or an hour read
// as a price, or skipped, would make the entry apply to every request.
func priceName(key string) bool {
	if strings.Contains(key, "price") || strings.Contains(key, "cost") {
		return true
	}
	for _, p := range []string{"input_", "output_", "cache", "audio", "image", "web_", "internal_", "request", "prompt_", "completion_"} {
		if strings.HasPrefix(key, p) {
			return true
		}
	}
	return false
}

func parsePricingOverrides(raw json.RawMessage) []PricingOverride {
	out, _ := pricingOverrides(raw)
	return out
}

// pricingOverrides reads a pricing.overrides list. Each entry's keys are the conditions it applies under
// and the prices it sets. A condition this code does not know drops the entry. A key named like a price
// (priceName), with a decimal value, is a price this code does not use (OpenRouter adds price names, input_cache_write_1h
// and audio among them): it is skipped, the entry kept, and its name returned in ignored (logged once
// per model by ListModels), so a surcharge entry is not lost for one new price name.
func pricingOverrides(raw json.RawMessage) (out []PricingOverride, ignored []string) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var entries []json.RawMessage
	if json.Unmarshal(raw, &entries) != nil {
		return nil, nil
	}
	known := map[string]bool{
		"min_prompt_tokens": true, "utc_start": true, "utc_end": true, "utc_days": true,
		"prompt": true, "completion": true, "input_cache_read": true, "input_cache_write": true, "image_output": true,
	}
	for _, entry := range entries {
		var fields map[string]json.RawMessage
		if json.Unmarshal(entry, &fields) != nil || fields == nil {
			continue
		}
		valid := true
		var skipped []string
		for key, value := range fields {
			switch {
			case known[key] || extraPrice(key, value):
			case priceName(key) && decimalValue(value):
				skipped = append(skipped, key)
			default:
				valid = false // unknown condition fields must not make an override apply too broadly.
			}
		}
		if !valid {
			continue
		}
		var override PricingOverride
		if value, ok := fields["min_prompt_tokens"]; ok {
			var n int
			if json.Unmarshal(value, &n) != nil || n < 0 {
				continue
			}
			override.MinPromptTokens = &n
		}
		for key, target := range map[string]**int{"utc_start": &override.UTCStart, "utc_end": &override.UTCEnd} {
			if value, ok := fields[key]; ok {
				var n int
				if json.Unmarshal(value, &n) != nil || !validHHMM(n) {
					valid = false
					break
				}
				*target = &n
			}
		}
		if !valid || (override.UTCStart == nil) != (override.UTCEnd == nil) {
			continue
		}
		if value, ok := fields["utc_days"]; ok {
			var days []string
			if json.Unmarshal(value, &days) != nil || len(days) == 0 {
				continue
			}
			for i, day := range days {
				days[i] = strings.ToLower(strings.TrimSpace(day))
				if !slices.Contains([]string{"monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"}, days[i]) {
					valid = false
					break
				}
			}
			if !valid {
				continue
			}
			override.UTCDays = days
		}
		for key, target := range map[string]**float64{
			"prompt": &override.PromptPrice, "completion": &override.CompletionPrice,
			"input_cache_read": &override.CachedPrice, "input_cache_write": &override.CacheWritePrice, "image_output": &override.ImagePrice,
		} {
			if value, ok := fields[key]; ok {
				price, err := strconv.ParseFloat(priceStr(value), 64)
				if err != nil || price < 0 || math.IsNaN(price) || math.IsInf(price, 0) {
					valid = false
					break
				}
				*target = &price
			}
		}
		if valid {
			out = append(out, override)
			for _, k := range skipped {
				if !slices.Contains(ignored, k) {
					ignored = append(ignored, k)
				}
			}
		}
	}
	sort.Strings(ignored)
	return out, ignored
}

func validHHMM(value int) bool {
	return value >= 0 && value <= 2359 && value%100 < 60
}

func scalePrice(price *float64) *float64 {
	if price == nil {
		return nil
	}
	value := *price / 1e6
	return &value
}

// ---------------------------------------------------------------------------
// Chat completions
// ---------------------------------------------------------------------------

type ChatRequest struct {
	Model       string
	Messages    []Message
	MaxTokens   int
	Temperature *float64
	// Effort asks a reasoning model to think little ("low") so it does not spend the completion budget
	// thinking (docs/rag §4). It is sent the way the host family expects (api.go); a model that takes
	// no such field gets the request without it (shape.go).
	Effort string
	// Tools, ToolChoice ("auto", "none", "required" or an object naming one function) and
	// ParallelToolCalls are sent only when Tools is not empty (tools.go).
	Tools             []Tool
	ToolChoice        any
	ParallelToolCalls *bool
	// EmptyOK: an answer with no text and no tool calls that the model ended on purpose (finish_reason
	// stop, or none sent) is an answer, not a failure for a fallback to retry. A tool round is one: the model needs
	// no more tools, and the reply is written by another call.
	EmptyOK bool
	// Quick marks a call the code makes thinking-free on purpose (a classifier of tens of tokens, a
	// one-line summary): Effort should be "none". When the role behind the adapter has an effort of its
	// own (Adapter.RoleEffort), that level is asked instead, with output room for the thinking.
	Quick bool
	// Once sends the request one time: an answer cut at the output limit with no text comes back as it
	// is (finish reason "length") instead of being asked again without thinking or with more room, or of
	// a fallback model (failover.go). For a caller that reserved the price of exactly one call (the paid
	// people backfill) or that may send a text only once (live extraction's one-line request).
	Once bool
	// Sink, when set, hears the answer's text while the model writes it, on a host that can stream and for a
	// request that may be (stream.go). The result is the same as without it.
	Sink TextSink
	// thinkRoom adds thinkingHeadroom to the output limit (a Quick call asked to think)
	thinkRoom bool
	// bareToolTurn (Anthropic) marks a request whose last assistant turn calls a tool without a thinking
	// block (one stripped after a failover, or an answer of another host): see anthropicThinking
	bareToolTurn bool
}

type ChatResult struct {
	Content          string
	FinishReason     string
	Model            string
	PromptTokens     int
	CompletionTokens int
	// CachedTokens is the part of PromptTokens the host served from its prompt cache
	// (usage.prompt_tokens_details.cached_tokens; DeepSeek: usage.prompt_cache_hit_tokens)
	CachedTokens int
	// CacheWriteTokens is the part of PromptTokens written to the prompt cache (Anthropic
	// cache_creation_input_tokens), billed above the input price
	CacheWriteTokens int
	// ReasoningTokens is the part of CompletionTokens spent thinking, when the host says
	// (usage.completion_tokens_details.reasoning_tokens; Anthropic output_tokens_details.thinking_tokens)
	ReasoningTokens int
	// Upstream is the host that served the call behind a reseller, when the answer names it (OpenRouter's
	// "provider"): the same model can be fast on one and slow on the next
	Upstream string
	Elapsed  time.Duration
	// CostUSD is the provider-reported usage.cost (OpenRouter), else tokens × Price; nil when neither is known.
	CostUSD       *float64
	CostEstimated bool
	// ToolCalls are the calls the model asked for (finish reason "tool_calls"); Content may then be empty,
	// which is an answer, not an error.
	ToolCalls []ToolCall
	// Message is the exact choices[0].message the host returned. Send it back as Message{Raw: …} to
	// continue a tool loop: provider-only fields (DeepSeek reasoning_content, Gemini thought signatures)
	// must come back unchanged.
	Message json.RawMessage
	// ThinkingBound is true for an answer of an Anthropic-format host (a fallback's included): the thinking
	// blocks it carries are valid in a later request only while the system prompt and the tools offered
	// stay as they were sent (BindsThinking)
	ThinkingBound bool
	// Provider is the config provider that answered and Fallback is true when it was a fallback; both
	// are set only when the adapter has a Failover. Attempts lists every model asked, in order.
	Provider string
	Fallback bool
	Attempts []Attempt
}

// Chat asks req.Model, then its fallbacks when the adapter has a Failover for that model.
func (a *Adapter) Chat(ctx context.Context, req ChatRequest) (ChatResult, error) {
	if f := a.Failover; f != nil && len(f.Fallbacks) > 0 && req.Model == f.Model {
		return a.chatFailover(ctx, req)
	}
	return a.chat(ctx, req)
}

func (a *Adapter) chat(ctx context.Context, req ChatRequest) (ChatResult, error) {
	if !a.Configured() {
		return ChatResult{}, providers.ErrNoCredential
	}
	if req.Model == "" || len(req.Messages) == 0 {
		return ChatResult{}, fmt.Errorf("openai: model and messages required")
	}
	if err := a.gate(); err != nil {
		return ChatResult{}, err
	}
	if len(req.Tools) > 0 && a.ToolsUnsupported(req.Model) {
		return ChatResult{}, fmt.Errorf("%w: %s", ErrToolsUnsupported, req.Model)
	}
	if hasImages(req) && a.VisionUnsupported(req.Model) {
		return ChatResult{}, fmt.Errorf("%w: %s", ErrVisionUnsupported, req.Model)
	}
	req = a.resolveQuick(req)
	if !a.cachePointOK(req.Model) {
		// a host that takes no breakpoint never sees the field — on this attempt's own copy of the
		// messages, so the caller's (and a fallback attempt's) keep the mark
		req.Messages = slices.Clone(req.Messages)
		for i := range req.Messages {
			req.Messages[i].CachePoint = false
		}
	}
	out, err := a.chatOnce(ctx, req, true)
	if err != nil || req.Once || !thoughtAway(out) || req.MaxTokens == 1 { // a 1-token probe (ProbeChat) wants no answer
		return out, err
	}
	// on Anthropic "minimal" already went out with thinking off, as "none" does (anthropic.go)
	if req.Effort != "none" && !(a.API == APIAnthropic && thinkingOff(req.Effort)) {
		// A reasoning model can spend the whole output budget thinking and return no text (DeepSeek V4.1
		// Flash thinks 120+ tokens at "low"). Ask once more without thinking; both calls are charged.
		again := req
		again.Effort = "none"
		next, err := a.chatOnce(ctx, again, false)
		if err != nil {
			out.Elapsed += next.Elapsed
			return out, err // the retry's failure (a cancel, a refused key) is the call's; out carries the first call's cost
		}
		if out = addUsage(next, out); !thoughtAway(out) {
			return out, nil
		}
		req = again
	}
	if req.MaxTokens <= 0 || a.shapeOf(req).Headroom {
		return out, nil
	}
	// It thought through the budget even when asked not to: Claude Opus 5.5 thinks about 35 tokens
	// before a 13-token classifier answer at any level, and Anthropic's own API ignores the effort
	// field. Ask once more with room past the thinking, and keep the room for the model's later calls.
	// The room is kept only when it helped, so a model that answers empty for another reason keeps the
	// output limit its callers asked for.
	_, gen := a.shapeAt(req)
	roomy := req
	roomy.thinkRoom = true // the room Headroom gives
	next, err := a.chatOnce(ctx, roomy, false)
	if err == nil && !thoughtAway(next) {
		a.caps().updateShape(shapeKey(req), gen, func(old shape) shape { old.Headroom = true; return old })
	}
	if err != nil {
		out.Elapsed += next.Elapsed
		return out, err
	}
	return addUsage(next, out), nil
}

// resolveQuick applies the effort precedence to a Quick request: "none", unless the role this adapter
// serves has an explicit effort (RoleEffort), which then applies with output room for the thinking.
// Every other request keeps the effort its caller set (the role's, else "low").
func (a *Adapter) resolveQuick(req ChatRequest) ChatRequest {
	if !req.Quick {
		return req
	}
	req.Effort = "none"
	if a.RoleEffort != "" {
		req.Effort = a.RoleEffort
	}
	req.thinkRoom = !thinkingOff(req.Effort) && req.MaxTokens > 0
	return req
}

// cachePointOK reports whether this host may receive an explicit prompt-cache breakpoint: only a host
// flagged in hosts.json (a compatible host that would refuse the field is never flagged), and on
// OpenRouter only the models its prompt-caching doc names for explicit breakpoints — anthropic/* and
// google/gemini-*; gemma and the other families cache implicitly and take none.
func (a *Adapter) cachePointOK(model string) bool {
	h, ok := HostByURL(a.BaseURL)
	if !ok || !h.CacheBreakpoints {
		return false
	}
	if a.API == APIOpenRouter {
		return strings.HasPrefix(model, "anthropic/") || strings.HasPrefix(model, "google/gemini-")
	}
	return true
}

// addUsage is next with out's tokens, time and cost added: both calls are charged.
func addUsage(next, out ChatResult) ChatResult {
	next.PromptTokens += out.PromptTokens
	next.CompletionTokens += out.CompletionTokens
	next.CachedTokens += out.CachedTokens
	next.CacheWriteTokens += out.CacheWriteTokens
	next.ReasoningTokens += out.ReasoningTokens
	next.Elapsed += out.Elapsed
	next.CostEstimated = next.CostEstimated || out.CostEstimated
	if out.CostUSD != nil {
		sum := *out.CostUSD
		if next.CostUSD != nil {
			sum += *next.CostUSD
		}
		next.CostUSD = &sum
	}
	return next
}

func (a *Adapter) chatOnce(ctx context.Context, req ChatRequest, learn bool) (ChatResult, error) {
	requestedAt := time.Now()
	st := a.listen(req, requestedAt)
	if st != nil && !st.again() { // an answer before this one was passed on: there must be no second one
		return ChatResult{}, ErrBrokenOff
	}
	resp, err := a.postShaped(ctx, req, st, learn)
	var out ChatResult
	switch {
	case st.streaming():
		out, err = st.parsed(err)
	case err != nil:
		return st.done(ChatResult{}, err)
	default:
		out, err = a.parseChat(resp.ContentType, resp.Body)
	}
	if out.Elapsed = time.Since(requestedAt); resp != nil {
		out.Elapsed = resp.Elapsed
	}
	if a.API == APIAnthropic && len(out.Message) > 0 {
		out.Message = withOrigin(out.Message, a.thinkingOrigin(req.Model))
		out.ThinkingBound = true
	}
	// a refused answer or a provider's failure inside a 200 answer is still billed
	if !st.streaming() && (err == nil || errors.Is(err, ErrRefused) || out.PromptTokens+out.CompletionTokens > 0) {
		a.estimateWrittenAt(&out.CostUSD, &out.CostEstimated, req.Model, out.PromptTokens, out.CachedTokens, out.CacheWriteTokens, out.CompletionTokens, requestedAt)
	}
	return st.done(out, err)
}

// thoughtAway is an answer with no text and no tool calls cut at the output limit: the budget went to
// reasoning, whatever effort was asked (a model writing text would have written some).
func thoughtAway(out ChatResult) bool {
	return out.FinishReason == "length" && strings.TrimSpace(out.Content) == "" && len(out.ToolCalls) == 0
}

// ParseChat validates choices[0].message.content and usage. Hosts that return an error object with
// HTTP 200 (some proxies do) are handled the same as a 4xx.
func ParseChat(contentType string, body []byte) (ChatResult, error) {
	obj, err := decode.Object(contentType, body)
	if err != nil {
		return ChatResult{}, err
	}
	if e, ok := obj["error"]; ok && string(e) != "null" {
		return ChatResult{}, apiError(e, 0)
	}
	var choices []struct {
		Message      json.RawMessage `json:"message"`
		FinishReason string          `json:"finish_reason"`
		Error        json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(obj["choices"], &choices); err != nil || len(choices) == 0 {
		return ChatResult{}, fmt.Errorf("%w: choices missing", decode.ErrUnexpected)
	}
	out := ChatResult{FinishReason: choices[0].FinishReason, Model: decode.Str(obj["model"]), Upstream: upstreamName(obj["provider"])}
	var msg struct {
		Content   json.RawMessage `json:"content"`
		ToolCalls []ToolCall      `json:"tool_calls"`
	}
	if len(choices[0].Message) > 0 && string(choices[0].Message) != "null" {
		if err := json.Unmarshal(choices[0].Message, &msg); err != nil {
			return ChatResult{}, fmt.Errorf("%w: message: %v", decode.ErrUnexpected, err)
		}
		out.Message = choices[0].Message
	}
	for _, tc := range msg.ToolCalls {
		if tc.Type == "" {
			tc.Type = "function" // some hosts leave it out
		}
		out.ToolCalls = append(out.ToolCalls, tc)
	}
	out.Content = contentText(msg.Content)
	if u, ok := obj["usage"]; ok {
		var usage map[string]json.RawMessage
		if json.Unmarshal(u, &usage) == nil {
			if n, ok := decode.Number(usage["prompt_tokens"]); ok {
				out.PromptTokens = int(n)
			}
			if n, ok := decode.Number(usage["completion_tokens"]); ok {
				out.CompletionTokens = int(n)
			}
			out.CachedTokens = cachedTokens(usage)
			out.CacheWriteTokens = cacheWriteTokens(usage)
			out.ReasoningTokens = reasoningTokens(usage)
			out.CostUSD = usageCost(usage)
		}
	}
	// OpenRouter: "the error is embedded in the final response alongside any partial content" with
	// finish_reason "error" when the provider failed mid-answer. That is the provider's failure, not a
	// cut answer: it goes to the fallback, its tokens still counted.
	if e := choices[0].Error; choiceError(e) {
		return out, apiError(e, 0)
	}
	if out.FinishReason == "error" {
		return out, &APIError{Type: "provider_error", Message: "the provider stopped the answer (finish_reason=error)"}
	}
	return out, nil
}

// contentText is a message's text: its content may be a string or a list of {type:"text",text:...} parts.
func contentText(content json.RawMessage) string {
	var s string
	if json.Unmarshal(content, &s) == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(content, &parts) != nil {
		return ""
	}
	var b strings.Builder
	for _, p := range parts {
		if p.Type == "text" || p.Type == "" {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

// choiceError reports a choice-level error with something in it (null and {} are no error).
func choiceError(raw json.RawMessage) bool {
	var e map[string]json.RawMessage
	return len(raw) > 0 && json.Unmarshal(raw, &e) == nil && len(e) > 0
}

// cachedTokens reads the prompt-cache hits: OpenAI, OpenRouter and Gemini's OpenAI endpoint report
// prompt_tokens_details.cached_tokens, DeepSeek prompt_cache_hit_tokens.
func cachedTokens(usage map[string]json.RawMessage) int {
	var details map[string]json.RawMessage
	if json.Unmarshal(usage["prompt_tokens_details"], &details) == nil {
		if n, ok := decode.Number(details["cached_tokens"]); ok && n > 0 {
			return int(n)
		}
	}
	if n, ok := decode.Number(usage["prompt_cache_hit_tokens"]); ok && n > 0 {
		return int(n)
	}
	return 0
}

// cacheWriteTokens reads the prompt-cache writes: OpenRouter reports
// prompt_tokens_details.cache_write_tokens (the Anthropic route reports cache_creation_input_tokens,
// anthropic.go).
func cacheWriteTokens(usage map[string]json.RawMessage) int {
	var details map[string]json.RawMessage
	if json.Unmarshal(usage["prompt_tokens_details"], &details) == nil {
		if n, ok := decode.Number(details["cache_write_tokens"]); ok && n > 0 {
			return int(n)
		}
	}
	return 0
}

// reasoningTokens reads what a call spent thinking: OpenAI, OpenRouter and most hosts of the format report
// completion_tokens_details.reasoning_tokens.
func reasoningTokens(usage map[string]json.RawMessage) int {
	var details map[string]json.RawMessage
	if json.Unmarshal(usage["completion_tokens_details"], &details) == nil {
		if n, ok := decode.Number(details["reasoning_tokens"]); ok && n > 0 {
			return int(n)
		}
	}
	return 0
}

// upstreamName is the name in an answer's top-level "provider", or "" when it holds anything but a name.
func upstreamName(raw json.RawMessage) string {
	var name string
	if json.Unmarshal(raw, &name) != nil {
		return ""
	}
	if r := []rune(strings.TrimSpace(name)); len(r) > 64 {
		return string(r[:64])
	}
	return strings.TrimSpace(name)
}

// usageCost is what a call cost. OpenRouter's usage.cost is what it charged; a request it ran on
// your own provider key (is_byok) was also billed by that provider, cost_details.upstream_inference_cost,
// and the budget counts both.
func usageCost(usage map[string]json.RawMessage) *float64 {
	n, ok := decode.Number(usage["cost"])
	if !ok || n < 0 {
		return nil
	}
	var byok bool
	if json.Unmarshal(usage["is_byok"], &byok) == nil && byok {
		var details map[string]json.RawMessage
		if json.Unmarshal(usage["cost_details"], &details) == nil {
			if up, ok := decode.Number(details["upstream_inference_cost"]); ok && up > 0 {
				n += up
			}
		}
	}
	return &n
}

// ---------------------------------------------------------------------------
// Embeddings and rerank (OpenRouter-compatible endpoints)
// ---------------------------------------------------------------------------

// EmbedResult is one /embeddings call.
type EmbedResult struct {
	Vectors       [][]float32
	PromptTokens  int
	CostUSD       *float64
	CostEstimated bool
	Elapsed       time.Duration
}

// Embed calls /embeddings. Rows are returned in input order (the response `index` is honored).
func (a *Adapter) Embed(ctx context.Context, model string, inputs []string) (EmbedResult, error) {
	if !a.Configured() {
		return EmbedResult{}, providers.ErrNoCredential
	}
	if model == "" || len(inputs) == 0 {
		return EmbedResult{}, fmt.Errorf("openai: embed model and inputs required")
	}
	if err := a.gate(); err != nil {
		return EmbedResult{}, err
	}
	requestedAt := time.Now()
	body, _ := json.Marshal(map[string]any{"model": model, "input": inputs})
	resp, err := a.Client.PostJSON(final(ctx), a.BaseURL+"/embeddings", a.headers(), body)
	if err != nil {
		return EmbedResult{}, mapErr(err, resp)
	}
	out, err := ParseEmbeddings(resp.ContentType, resp.Body, len(inputs))
	out.Elapsed = resp.Elapsed
	if err == nil {
		tokens := out.PromptTokens
		if tokens == 0 {
			tokens = EstimateTokens(inputs...) // Gemini reports no usage for embeddings
		}
		a.estimateAt(&out.CostUSD, &out.CostEstimated, model, tokens, 0, requestedAt)
	}
	return out, err
}

// EstimateTokens is a deliberately high token count for texts a host did not count: four ASCII bytes
// or one other character (Hangul, kana, Han) per token. Costs priced from it err on the side of the
// budget.
func EstimateTokens(texts ...string) int {
	n := 0
	for _, t := range texts {
		ascii := 0
		for _, r := range t {
			if r < 0x80 {
				ascii++
			} else {
				n++
			}
		}
		n += (ascii + 3) / 4
	}
	return n
}

// ParseEmbeddings validates data[*].embedding and count.
func ParseEmbeddings(contentType string, body []byte, want int) (EmbedResult, error) {
	if want <= 0 {
		return EmbedResult{}, fmt.Errorf("%w: embeddings count must be positive", decode.ErrUnexpected)
	}
	obj, err := decode.Object(contentType, body)
	if err != nil {
		return EmbedResult{}, err
	}
	if e, ok := obj["error"]; ok && string(e) != "null" {
		return EmbedResult{}, apiError(e, 0)
	}
	var rows []struct {
		Index     *int      `json:"index"`
		Embedding []float32 `json:"embedding"`
	}
	if err := json.Unmarshal(obj["data"], &rows); err != nil || len(rows) != want {
		return EmbedResult{}, fmt.Errorf("%w: embeddings count %d want %d", decode.ErrUnexpected, len(rows), want)
	}
	out := EmbedResult{Vectors: make([][]float32, want)}
	dimensions := 0
	missingIndices := 0
	for _, r := range rows {
		if r.Index == nil {
			missingIndices++
		}
	}
	positional := missingIndices == len(rows)
	if missingIndices == 1 && rows[0].Index == nil {
		// Gemini's OpenAI-compatible endpoint omits only index 0; later rows still carry their exact
		// position. Accept that known shape as a positional batch, never as arbitrary row fallback.
		positional = true
		for i := 1; i < len(rows); i++ {
			if rows[i].Index == nil || *rows[i].Index != i {
				positional = false
				break
			}
		}
	}
	if missingIndices != 0 && !positional {
		return EmbedResult{}, fmt.Errorf("%w: incomplete embedding indices", decode.ErrUnexpected)
	}
	for i, r := range rows {
		idx := i
		if !positional {
			idx = *r.Index
		}
		if idx < 0 || idx >= want || out.Vectors[idx] != nil {
			return EmbedResult{}, fmt.Errorf("%w: duplicate or out-of-range embedding index %d", decode.ErrUnexpected, idx)
		}
		if len(r.Embedding) == 0 {
			return EmbedResult{}, fmt.Errorf("%w: empty embedding at index %d", decode.ErrUnexpected, idx)
		}
		if dimensions == 0 {
			dimensions = len(r.Embedding)
		} else if len(r.Embedding) != dimensions {
			return EmbedResult{}, fmt.Errorf("%w: embedding dimension %d at index %d, want %d", decode.ErrUnexpected, len(r.Embedding), idx, dimensions)
		}
		for _, value := range r.Embedding {
			if math.IsNaN(float64(value)) || math.IsInf(float64(value), 0) {
				return EmbedResult{}, fmt.Errorf("%w: non-finite embedding value at index %d", decode.ErrUnexpected, idx)
			}
		}
		out.Vectors[idx] = r.Embedding
	}
	for i, vector := range out.Vectors {
		if len(vector) != dimensions {
			return EmbedResult{}, fmt.Errorf("%w: missing embedding index %d", decode.ErrUnexpected, i)
		}
	}
	if u, ok := obj["usage"]; ok {
		var usage map[string]json.RawMessage
		if json.Unmarshal(u, &usage) == nil {
			out.CostUSD = usageCost(usage)
			out.PromptTokens = usageTokens(usage, "prompt_tokens")
		}
	}
	return out, nil
}

// usageTokens reads a token count, falling back to total_tokens.
func usageTokens(usage map[string]json.RawMessage, key string) int {
	if n, ok := decode.Number(usage[key]); ok && n > 0 {
		return int(n)
	}
	if n, ok := decode.Number(usage["total_tokens"]); ok && n > 0 {
		return int(n)
	}
	return 0
}

// RerankResult is one /rerank call; Indices/Scores in relevance order.
type RerankResult struct {
	Indices       []int
	Scores        []float64
	Model         string
	TotalTokens   int
	CostUSD       *float64
	CostEstimated bool
	Elapsed       time.Duration
}

// ErrUnsupported is returned for a call the host family has no endpoint for (rerank on OpenAI or Gemini).
var ErrUnsupported = errors.New("openai: not offered by this provider")

// CanRerank reports whether this provider can answer Rerank at all.
func (a *Adapter) CanRerank() bool { return RerankAt(a.API, a.BaseURL) }

// Rerank calls /rerank (OpenRouter exposes Voyage/Cohere rerankers there).
func (a *Adapter) Rerank(ctx context.Context, model, query string, docs []string, topN int) (RerankResult, error) {
	if !a.Configured() {
		return RerankResult{}, providers.ErrNoCredential
	}
	if !a.CanRerank() {
		return RerankResult{}, ErrUnsupported
	}
	if err := a.gate(); err != nil {
		return RerankResult{}, err
	}
	if model == "" || strings.TrimSpace(query) == "" || len(docs) == 0 || topN < 1 || topN > len(docs) {
		return RerankResult{}, fmt.Errorf("openai: bad rerank request")
	}
	h, _ := HostByURL(a.BaseURL)
	limit := h.RerankMaxDocs
	if limit <= 0 || len(docs) <= limit {
		out, err := a.rerankOnce(ctx, model, query, docs, topN)
		h.normalize(out.Scores)
		return out, err
	}
	// more documents than the host takes in one call: rerank them in parts and keep the best topN of
	// all (the scores of one model are comparable across calls). A part that fails ends the call, and
	// what the parts up to it spent (billed calls) comes back with the error: cost, tokens and time,
	// without a ranking.
	var all RerankResult
	for start := 0; start < len(docs); start += limit {
		part := docs[start:min(start+limit, len(docs))]
		res, err := a.rerankOnce(ctx, model, query, part, min(topN, len(part)))
		for i, idx := range res.Indices {
			all.Indices = append(all.Indices, start+idx)
			all.Scores = append(all.Scores, res.Scores[i])
		}
		all.Model, all.Elapsed, all.TotalTokens = res.Model, all.Elapsed+res.Elapsed, all.TotalTokens+res.TotalTokens
		all.CostEstimated = all.CostEstimated || res.CostEstimated
		if res.CostUSD != nil {
			c := *res.CostUSD
			if all.CostUSD != nil {
				c += *all.CostUSD
			}
			all.CostUSD = &c
		}
		if err != nil {
			all.Indices, all.Scores = nil, nil
			return all, err
		}
	}
	order := make([]int, len(all.Indices))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(x, y int) bool { return all.Scores[order[x]] > all.Scores[order[y]] })
	out := all
	out.Indices, out.Scores = nil, nil
	for _, i := range order[:min(topN, len(order))] {
		out.Indices = append(out.Indices, all.Indices[i])
		out.Scores = append(out.Scores, all.Scores[i])
	}
	h.normalize(out.Scores)
	return out, nil
}

// rerankOnce is one /rerank call.
func (a *Adapter) rerankOnce(ctx context.Context, model, query string, docs []string, topN int) (RerankResult, error) {
	requestedAt := time.Now()
	body, _ := json.Marshal(map[string]any{"model": model, "query": query, "documents": docs, "top_n": topN})
	resp, err := a.Client.PostJSON(final(ctx), a.BaseURL+"/rerank", a.headers(), body)
	if err != nil {
		return RerankResult{}, mapErr(err, resp)
	}
	obj, err := decode.Object(resp.ContentType, resp.Body)
	if err != nil {
		return RerankResult{}, err
	}
	if e, ok := obj["error"]; ok && string(e) != "null" {
		return RerankResult{}, apiError(e, 0)
	}
	out := RerankResult{Model: decode.Str(obj["model"]), Elapsed: resp.Elapsed}
	if u, ok := obj["usage"]; ok {
		var usage map[string]json.RawMessage
		if json.Unmarshal(u, &usage) == nil {
			out.CostUSD = usageCost(usage)
			out.TotalTokens = usageTokens(usage, "total_tokens")
		}
	}
	a.estimateAt(&out.CostUSD, &out.CostEstimated, model, out.TotalTokens, 0, requestedAt)
	// an answer that cannot be used was billed all the same: its cost goes back with the error, without a ranking
	unusable := func(what string) (RerankResult, error) {
		out.Indices, out.Scores = nil, nil
		return out, fmt.Errorf("%w: rerank %s", decode.ErrUnexpected, what)
	}
	var rows []struct {
		Index          int      `json:"index"`
		RelevanceScore *float64 `json:"relevance_score"`
		Score          *float64 `json:"score"`
	}
	if err := json.Unmarshal(obj["results"], &rows); err != nil || len(rows) == 0 {
		return unusable("results missing")
	}
	for _, r := range rows {
		if r.Index < 0 || r.Index >= len(docs) {
			return unusable("index out of range")
		}
		sc := r.RelevanceScore
		if sc == nil {
			sc = r.Score
		}
		if sc == nil {
			return unusable("score missing")
		}
		out.Indices = append(out.Indices, r.Index)
		out.Scores = append(out.Scores, *sc)
	}
	return out, nil
}

type APIError struct {
	Status  int // HTTP status when known
	Type    string
	Code    string
	Message string
	// BYOK: OpenRouter ran the request on the operator's own provider key (error.metadata.is_byok),
	// so a refusal is about that key, not the OpenRouter one.
	BYOK bool
	// LimitSource is OpenRouter's error.metadata.limit_source on a 403 a budget blocked or a 402
	// (openrouter_key_limit, openrouter_workspace_budget, openrouter_guardrail_budget,
	// openrouter_credits: class Quota; openrouter_in_flight_budget: class RateLimited)
	LimitSource string
	// MetaType is OpenRouter's error.metadata.error_type (content_policy_violation, refusal, …)
	MetaType string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("openai api error %s/%s: %s", e.Type, e.Code, e.Message)
}

// apiError reads an error object: OpenAI's {message,type,code} or Google's {code,message,status}.
func apiError(raw json.RawMessage, status int) error {
	var e struct {
		Message string          `json:"message"`
		Type    string          `json:"type"`
		Status  json.RawMessage `json:"status"` // Google: "INVALID_ARGUMENT"; NanoGPT: 401
		Code    json.RawMessage `json:"code"`
		Meta    struct {
			BYOK        bool   `json:"is_byok"`
			LimitSource string `json:"limit_source"`
			ErrorType   string `json:"error_type"`
		} `json:"metadata"`
		// Anthropic's error.details {error_code} (enforced_spend_limit_reached on the monthly cap's 429);
		// Google's details are a list
		Details json.RawMessage `json:"details"`
	}
	if json.Unmarshal(raw, &e) != nil {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return &APIError{Status: status, Message: s}
		}
		return &APIError{Status: status, Message: "unparseable error"}
	}
	if st := decode.Str(e.Status); e.Type == "" && st != "" && (st[0] < '0' || st[0] > '9') {
		e.Type = st
	}
	code := decode.Str(e.Code)
	var details struct {
		ErrorCode string `json:"error_code"`
	}
	if code == "" && json.Unmarshal(e.Details, &details) == nil {
		code = details.ErrorCode
	}
	return &APIError{Status: status, Type: e.Type, Code: code, Message: e.Message, BYOK: e.Meta.BYOK,
		LimitSource: e.Meta.LimitSource, MetaType: e.Meta.ErrorType}
}

// errorField finds the error object in a failed response: {"error":{...}} or, from Gemini's
// OpenAI-compatible endpoint, the same wrapped in a one-element list.
func errorField(contentType string, body []byte) (json.RawMessage, bool) {
	if decode.Sniff(contentType, body) != decode.JSON {
		return nil, false
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(body, &obj) != nil {
		var list []map[string]json.RawMessage
		if json.Unmarshal(body, &list) != nil || len(list) == 0 {
			return nil, false
		}
		obj = list[0]
	}
	e, ok := obj["error"]
	return e, ok && string(e) != "null"
}

// rejectedKey reports a refused credential. Most hosts answer 401/403; Gemini answers 400 with
// "API key not valid" / "Please pass a valid API key".
func rejectedKey(status int, e *APIError) bool {
	if status == 403 && e != nil {
		// a 403 is not always the key: a spent budget (Quota) or a content filter (about this request)
		// must not rest the provider as a refused key
		if c := classify(e); c == errclass.Quota || c == errclass.Empty {
			return false
		}
	}
	if status == 401 || status == 403 {
		return true
	}
	if status != 400 || e == nil {
		return false
	}
	m := strings.ToLower(e.Message + " " + e.Code)
	return strings.Contains(m, "api key") || strings.Contains(m, "api_key_invalid")
}

// finalAnswer is the client's test for a 429 or 5xx answer no retry can change (providers.WithFinal): a
// used-up balance or spending cap (class Quota: OpenAI credit_balance_exhausted, NanoGPT
// api_key_usd_limit, OpenGateway budget_exceeded, …) or a model the host cannot route (NotFound:
// CometAPI's 503 model_not_found). Retrying those only spent two more calls.
func finalAnswer(status int, body []byte) bool {
	raw, ok := errorField("application/json", body)
	if !ok {
		return false
	}
	ae, _ := apiError(raw, status).(*APIError)
	if ae == nil {
		return false
	}
	if shortRetry(body) {
		return false
	}
	c := classify(ae)
	return c == errclass.Quota || c == errclass.NotFound || c == errclass.Auth
}

// retryHint finds a wait an error body names: Gemini's RetryInfo "retryDelay": "41s" and its message
// "Please retry in 41.6s" (or 300ms).
var retryHint = regexp.MustCompile(`(?i)(?:"retryDelay"\s*:\s*"|retry in )(\d+(?:\.\d+)?)(ms|s)\b`)

// shortRetry reports a body that asks for a retry soon: a per-minute limit, or a named wait of two
// minutes or less. Gemini words its per-minute 429 as "You exceeded your current quota" (class Quota),
// and that one must still be retried.
func shortRetry(body []byte) bool {
	m := strings.ToLower(string(body))
	if strings.Contains(m, "perminute") || strings.Contains(m, "per_minute") || strings.Contains(m, "per minute") {
		return true
	}
	if g := retryHint.FindSubmatch(body); g != nil {
		n, err := strconv.ParseFloat(string(g[1]), 64)
		if err == nil && strings.EqualFold(string(g[2]), "ms") {
			n /= 1000
		}
		return err == nil && n <= 120
	}
	return false
}

// final marks ctx so the client does not retry a lasting answer (finalAnswer).
func final(ctx context.Context) context.Context { return providers.WithFinal(ctx, finalAnswer) }

func mapErr(err error, resp *providers.Response) error {
	var pe *providers.Error
	if errors.As(err, &pe) && resp != nil && len(resp.Body) > 0 {
		if raw, ok := errorField(resp.ContentType, resp.Body); ok {
			ae, _ := apiError(raw, pe.Status).(*APIError)
			if ae != nil && ae.BYOK && rejectedKey(pe.Status, ae) {
				return &byokError{detail: ae.Error()}
			}
			if rejectedKey(pe.Status, ae) {
				return &authError{detail: ae.Error()}
			}
			return ae
		}
		if pe.Status == 401 || pe.Status == 403 {
			return ErrAuth
		}
	}
	return err
}
