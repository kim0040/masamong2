package application

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"masamong/internal/action"
	"masamong/internal/config"
	"masamong/internal/errclass"
	"masamong/internal/errcode"
	"masamong/internal/hostprofile"
	"masamong/internal/memory/store"
	"masamong/internal/providers/openai"
	"masamong/internal/providers/websearch"
	"masamong/internal/secrets"
)

func (s *Service) providers(ctx context.Context, req action.Request) action.Result {
	in := inputMap(req)
	switch req.Action {
	case "providers.list":
		list := s.Registry().Statuses()
		out := make([]any, 0, len(list))
		for _, st := range list {
			out = append(out, st)
		}
		prices := map[string]any{}
		for role, m := range s.Doc().Models {
			if m.Model == "" {
				continue
			}
			if p, src, ok := s.modelPrice(m.Provider, m.Model); ok {
				row := map[string]any{"in_per_mtok": p.In * 1e6, "out_per_mtok": p.Out * 1e6, "source": src}
				if c, ok := s.cachedPricer(m.Provider)(m.Model); ok {
					row["cached_per_mtok"] = c * 1e6
				}
				if pv, ok := s.Doc().Providers[m.Provider]; ok && src == "published" {
					if pub, ok := openai.Published(openai.ResolveAPI(pv.API, pv.BaseURL), m.Model); ok {
						row["checked"] = pub.Checked
					}
				}
				prices[role] = row
			} else {
				prices[role] = map[string]any{"source": "unknown"}
			}
		}
		// what each model provider can do, so the console need not know hosts by name
		caps := map[string]any{}
		for id, p := range s.Doc().Providers {
			if p.Kind == config.KindOpenAI {
				api := openai.ResolveAPI(p.API, p.BaseURL)
				c := map[string]any{"api": api, "rerank": openai.RerankAt(api, p.BaseURL), "prices_in_list": api.PricesInList()}
				if h, ok := openai.HostByURL(p.BaseURL); ok {
					c["host"] = h.ID // a listed host: the console shows its name, note and key page
				}
				caps[id] = c
			}
		}
		return action.OK(req, map[string]any{"providers": out, "kinds": config.ProviderKinds, "credential_values_included": false, "health": s.providerHealth(),
			"model_prices": prices, "keychain": secrets.KeychainSupported(), "hosts": openai.Hosts(), "web_hosts": websearch.Hosts, "data_hosts": dataHosts, "model_providers": caps,
			"search_order": s.searchOrder(), "embed_width": s.embedWidthInfo(), "resting_models": s.restingModels(), "model_reasoning": s.modelReasoning()})
	case "providers.add":
		return s.providerAdd(req, in)
	case "providers.remove":
		id := strVal(in, "id", "")
		res := s.mutateConfig(req, func(d *config.Document) error {
			p, ok := d.Providers[id]
			if !ok {
				return fmt.Errorf("unknown provider %s", id)
			}
			if p.Kind != config.KindOpenAI && !config.SearchKind(p.Kind) && p.Kind != config.KindJinaReader {
				return fmt.Errorf("providers.%s: only model, search and reader providers are removed here (switch others off instead)", id)
			}
			if i := slices.Index(d.WebSearch.Order, id); i >= 0 {
				d.WebSearch.Order = slices.Delete(slices.Clone(d.WebSearch.Order), i, i+1)
			}
			for role, m := range d.Models {
				if m.Provider == id {
					return fmt.Errorf("providers.%s is used by the %s model; choose another provider for it first", id, role)
				}
			}
			// a fallback on the removed provider goes with it, as its place in the search order does
			for role, m := range d.Models {
				if kept := slices.DeleteFunc(slices.Clone(m.Fallbacks), func(f config.ModelFallback) bool { return f.Provider == id }); len(kept) != len(m.Fallbacks) {
					m.Fallbacks = kept
					d.Models[role] = m
				}
			}
			delete(d.Providers, id)
			return nil
		})
		if res.OK { // one added later under the same name starts clean, not with this one's refused key
			s.providerForgotten(id)
		}
		return res
	case "models.recommend":
		return s.modelsRecommend(ctx, req, in)
	case "models.embed_width":
		return s.modelsEmbedWidth(req, in)
	case "models.test_vision":
		return s.modelVisionProbe(ctx, req, in)
	case "providers.test":
		id := strVal(in, "id", strVal(in, "provider", ""))
		if id == "" {
			return action.Fail(req, errcode.InvalidInput, "generic.error", "provider id required", map[string]any{"known": providerIDs(s.Doc())})
		}
		snap := s.snapshot()
		reg := snap.reg
		st, ok := reg.Status(id)
		if !ok {
			return action.Fail(req, errcode.InvalidInput, "generic.error", "unknown provider "+id, map[string]any{"known": providerIDs(snap.doc)})
		}
		if !st.Configured {
			return action.Fail(req, errcode.ProviderUnconfigured, "provider.unconfigured", s.msg(req, "provider.unconfigured", "provider", id), map[string]any{"provider": id, "credential_ref": st.CredentialRef})
		}
		if !boolVal(in, "list_only") {
			s.resetShapes(id) // a full test and the calls after it learn the route's refusals again
		}
		replaced := func() action.Result {
			return action.Fail(req, errcode.ConfigConflict, "config.conflict", s.msg(req, "config.conflict"), map[string]any{"provider": id})
		}
		if s.snapshot() != snap {
			return replaced()
		}
		var catalog openai.Catalog
		out, err := reg.probe(ctx, id, &catalog)
		if err == nil {
			err = s.proveModelKey(ctx, snap, id, out, boolVal(in, "list_only"), strVal(in, "confirm_chat_model", ""))
		}
		// All provider I/O is done. The final snapshot check and the local updates it gates are one
		// unit against a concurrent config writer: a success proven on a replaced credential must
		// neither reach the console nor mark health nor rewrite prices. The lock never covers network.
		s.cfgMu.Lock()
		defer s.cfgMu.Unlock()
		if s.snapshot() != snap {
			return replaced()
		}
		// A passive check never writes the authoritative price table: prices persist only on the
		// explicit refresh paths (refreshPrices, models.list/recommend), so a proof that raced a
		// subset catalog cannot evict the rates a production role bills with.
		if err != nil {
			// A proof refusal is the operator's stale consent or the budget gate, never the provider:
			// it neither notes health nor reads as a provider failure, and it names the current model
			// so the console can re-offer the exact consent.
			var pr *proofRefusal
			if errors.As(err, &pr) {
				return action.Fail(req, pr.code, pr.msgKey, s.msg(req, pr.msgKey), map[string]any{"provider": id, "chat_probe_model": pr.model})
			}
			// A sent proof whose spend row failed: the operator must know the cap cannot count it. Not
			// the provider's fault either — health is not noted.
			var pa *probeAccountingError
			if errors.As(err, &pa) {
				return action.Fail(req, errcode.IO, "error.storage", pa.Error(), map[string]any{"provider": id, "accounting_error": true})
			}
			return s.providerFail(req, id, err)
		}
		if off, _ := out["not_enabled"].([]string); len(off) > 0 {
			out["message"] = s.partsOff(req, st.Kind, off)
		} else if out["key_check"] != "unverified" {
			s.noteProvider(id, nil)
		}
		// the one time the host is asked about its role models' reasoning: after the answer, not before it
		// (one GET per model, up to 20 s in all). caps_pending tells the console to read providers.list
		// again shortly, when the lookup has had time to finish
		s.ownedGo("providers.test model caps", func(ctx context.Context) { s.lookupModelCaps(ctx, id) })
		if p, ok := snap.doc.Providers[id]; ok && s.looksUpCaps(p) {
			out["caps_pending"] = true
		}
		out["ok"] = true
		out["live"] = true
		out["credential_ref"] = st.CredentialRef
		return action.OK(req, out)
	case "providers.credentials":
		// Secrets are never accepted through an Action payload; only the reference is stored (11장 §3).
		id := strVal(in, "id", "")
		ref := strVal(in, "credential_ref", "")
		if id == "" || ref == "" {
			return action.Fail(req, errcode.InvalidInput, "generic.error", "id and credential_ref ("+secrets.Hint+") required", nil)
		}
		if _, ok := in["value"]; ok || in["secret"] != nil {
			return action.Fail(req, errcode.InvalidInput, "generic.error", "secret values are not accepted; set the environment variable or file and pass its reference", nil)
		}
		// expect_host is the preset host the operator meant when the secret was saved (the web secret
		// handler passes it through). The host is re-validated here, inside the same locked mutation
		// the binding commits with: an endpoint swapped after the handler's first check can never
		// receive the preset's key. A non-model provider can never satisfy it.
		expectHost := strVal(in, "expect_host", "")
		hostMismatch := false
		res := s.mutateConfig(req, func(d *config.Document) error {
			p, ok := d.Providers[id]
			if !ok {
				return fmt.Errorf("unknown provider %s", id)
			}
			if expectHost != "" {
				resolved := ""
				if p.Kind == config.KindOpenAI {
					if h, ok := openai.HostByURL(p.BaseURL); ok {
						resolved = h.ID
					}
				}
				if resolved != expectHost {
					hostMismatch = true
					return fmt.Errorf("provider %s is not the %s endpoint", id, expectHost)
				}
			}
			p.CredentialRef = ref
			d.Providers[id] = p
			return nil
		})
		if !res.OK && hostMismatch {
			// mutateConfig wraps the mutation's error as invalid input; the host conflict is the
			// operator's stale binding, reported with its own stable code.
			res = action.Fail(req, errcode.ConfigConflict, "config.conflict", s.msg(req, "config.conflict"), map[string]any{"provider": id})
		}
		if res.OK {
			res.Output["value_echoed"] = false
			res.Output["credential_ref"] = ref
			s.credentialsChanged() // the same reference may now hold another key
			s.keyReplaced(id)
			s.resetShapes(id) // and another account's route
		}
		return res
	case "models.list":
		reg := s.Registry()
		id := strVal(in, "provider", "")
		if id == "" {
			id = defaultModelProvider(s.Doc(), reg)
		}
		a, ok := reg.LLM[id]
		if !ok {
			return action.Fail(req, errcode.InvalidInput, "generic.error", "no openai_compat provider named "+id, nil)
		}
		if !a.Configured() {
			return action.OK(req, map[string]any{"provider": id, "status": "unconfigured", "models": []any{}, "list_is_not_inference": true, "message": s.msg(req, "provider.unconfigured", "provider", id)})
		}
		catalog, err := a.DiscoverModels(ctx, boolVal(in, "refresh"), true, func() error { return reg.reserve(id) })
		// Network I/O ends here. The registry-identity check and the price write it gates are one locked
		// unit against a concurrent rotation: a snapshot belonging to replaced credentials must neither
		// reach the console nor rewrite the authoritative prices.
		s.cfgMu.Lock()
		if current := s.Registry().LLM[id]; current != a {
			s.cfgMu.Unlock()
			// A reload replaced the adapter while the request was away: its account snapshot belongs to the old credentials.
			return action.Fail(req, errcode.ProviderError, "generic.error", s.msg(req, "generic.error"), map[string]any{"provider": id})
		}
		if errors.Is(err, openai.ErrNoModelList) {
			s.cfgMu.Unlock()
			// an Anthropic-format host that takes /messages only: the operator types the model ID (the
			// console offers a field for it); its reasoning is then learned from its answers
			return action.OK(req, map[string]any{"provider": id, "status": "no_list", "models": []any{}, "total": 0, "list_is_not_inference": true})
		}
		if err != nil {
			s.cfgMu.Unlock()
			return s.providerResult(req, id, err)
		}
		// A catalog answer is not inference evidence and never clears a rejected key by itself. Only a
		// newly fetched unscoped list may refresh the authoritative price snapshot; an account-scoped
		// subset must not replace it, and a cache hit must not rewrite its timestamps.
		if !catalog.Cached && catalog.Source != "account" {
			s.storePrices(id, catalog.RawModels)
		}
		s.cfgMu.Unlock()
		filter := strings.ToLower(strVal(in, "filter", ""))
		role := strVal(in, "role", "")
		items := []any{}
		price := s.catalogPrice(id, catalog.Source, catalog.RawModels)
		api := openai.APICompatible
		if p, ok := s.Doc().Providers[id]; ok {
			api = openai.ResolveAPI(p.API, p.BaseURL)
		}
		for _, m := range catalog.Models {
			if filter != "" && !strings.Contains(strings.ToLower(m.ID+" "+m.Name), filter) {
				continue
			}
			if (role == "embedding" && m.Kind != "embedding") || (role == "image" && !m.ImageOutput) {
				continue
			}
			pr, priced := price(m)
			items = append(items, modelRow(api, m, pr, priced))
		}
		out := map[string]any{"provider": id, "status": "ok", "live": !catalog.Cached, "models": items, "total": len(catalog.Models), "list_is_not_inference": true,
			"catalog_source": catalog.Source, "cached": catalog.Cached, "stale": catalog.Stale}
		if !catalog.FetchedAt.IsZero() {
			out["fetched_at"] = catalog.FetchedAt.UTC().Format(time.RFC3339)
		}
		return action.OK(req, out)
	case "models.select":
		role := strVal(in, "role", "response")
		provider := strVal(in, "provider", "")
		model := strVal(in, "model", "")
		if boolVal(in, "clear") {
			// an optional role goes back to unset (vision: the planner and response models read pictures;
			// image: image generation answers "not configured"); the others cannot be empty
			if !slices.Contains(config.OptionalModelRoles, role) {
				return action.Fail(req, errcode.InvalidInput, "generic.error", fmt.Sprintf("only optional roles can be cleared (%v)", config.OptionalModelRoles), map[string]any{"role": role})
			}
			return s.mutateConfig(req, func(d *config.Document) error {
				delete(d.Models, role)
				return nil
			})
		}
		if provider == "" || model == "" {
			return action.Fail(req, errcode.InvalidInput, "generic.error", "provider and model required", nil)
		}
		if !config.ValidModelRole(role) {
			return action.Fail(req, errcode.InvalidInput, "generic.error", fmt.Sprintf("role must be one of %v", config.AllModelRoles()), map[string]any{"role": role})
		}
		// the same rule as models.recommend: while an index exists, a different embedding model is only
		// selected with include_embed=true (the console asks the operator to confirm the re-index the refusal's
		// estimate shows, then sends the request again with include_embed; this is the server side)
		if cur := s.Doc().Models["embed"]; role == "embed" && (cur.Provider != provider || cur.Model != model) && !boolVal(in, "include_embed") {
			if indexed := s.embeddedRooms(); len(indexed) > 0 {
				return embedReindexRequired(req, indexed)
			}
		}
		return s.mutateConfig(req, func(d *config.Document) error {
			if _, ok := d.Providers[provider]; !ok {
				return fmt.Errorf("unknown provider %s", provider)
			}
			selectModel(d, role, provider, model)
			return nil
		})
	}
	return action.Fail(req, errcode.ActionUnknown, "action.unknown", s.msg(req, "action.unknown"), nil)
}

// EmbedReindexRequiredKey is the message_key of the refusal to switch an indexed embedding model without
// include_embed=true. The console recognises it (never the English text) and asks the operator, then
// sends the same request again with include_embed=true; args.reindex is the estimate it shows.
const EmbedReindexRequiredKey = "models.embed_reindex_required"

func embedReindexRequired(req action.Request, indexed map[string]store.RoomText) action.Result {
	return action.Fail(req, errcode.InvalidInput, EmbedReindexRequiredKey,
		"changing the embedding model empties memory search until every room is indexed again: pass include_embed=true to confirm", map[string]any{"reindex": reindexEstimate(indexed, nil)})
}

// defaultModelProvider is the console's default model provider: configured entries first, then IDs.
func defaultModelProvider(doc config.Document, reg *Registry) string {
	ids := make([]string, 0, len(doc.Providers))
	for id, p := range doc.Providers {
		if p.Kind == config.KindOpenAI {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool {
		ai, bi := reg.LLM[ids[i]], reg.LLM[ids[j]]
		ac, bc := ai != nil && ai.Configured(), bi != nil && bi.Configured()
		if ac != bc {
			return ac
		}
		return ids[i] < ids[j]
	})
	if len(ids) == 0 {
		return ""
	}
	return ids[0]
}

// catalogPrice resolves row prices for catalog presentation. Unscoped catalogs use the same stored,
// published and reference rules as cost accounting; deduplicating their rows for display never picks a
// cheaper duplicate over those rules. An account-scoped catalog is a subset and never writes those rules,
// but a valid price on its own row is still a useful fallback when they know nothing. For duplicate rows
// there the higher combined input+output rate wins, matching the stored-price safety rule.
func (s *Service) catalogPrice(provider, source string, rows []openai.Model) openai.PriceFunc {
	base := s.modelListPrice(provider)
	if source != "account" {
		return base
	}
	type rowPrice struct {
		mp       modelPrice
		outKnown bool
	}
	scoped := map[string]rowPrice{}
	for _, row := range rows {
		mp, outKnown, ok := accountRowPrice(row)
		if !ok {
			continue
		}
		if old, dup := scoped[row.ID]; !dup || old.mp.In+old.mp.Out < mp.In+mp.Out || (old.mp.In+old.mp.Out == mp.In+mp.Out && !old.outKnown && outKnown) {
			scoped[row.ID] = rowPrice{mp: mp, outKnown: outKnown}
		}
	}
	return func(m openai.Model) (openai.ModelPrice, bool) {
		if pr, ok := base(m); ok {
			return pr, true
		}
		row, ok := scoped[m.ID]
		if !ok {
			return openai.ModelPrice{}, false
		}
		return openai.ModelPrice{In: row.mp.In * 1e6, Out: row.mp.Out * 1e6, Cached: row.mp.Cached * 1e6, OutKnown: row.outKnown, Source: "list"}, true
	}
}

// accountRowPrice validates a price carried by an account-scoped catalog row. Input must be a finite
// nonnegative number; output may be absent, but a missing or negative output is unknown rather than a
// proven free output. These rows are presentation fallback only and are never persisted as the
// provider's authoritative price list.
func accountRowPrice(m openai.Model) (modelPrice, bool, bool) {
	in, okIn := catalogRate(m.PromptPrice)
	out, outKnown := catalogRate(m.CompletionPrice)
	if !okIn {
		return modelPrice{}, false, false
	}
	if !outKnown {
		out = 0
	}
	if in == 0 && out == 0 && !strings.HasSuffix(m.ID, ":free") {
		return modelPrice{}, false, false
	}
	mp := modelPrice{In: in, Out: out, Overrides: append([]openai.PricingOverride(nil), m.Overrides...)}
	if c, ok := catalogRate(m.CachedPrice); ok && c > 0 && c <= in {
		mp.Cached = c
	}
	return mp, outKnown, true
}

// modelListPrice resolves a listed model's price the way the cost accounting does (listedPrice: the
// provider's list, then the family's published table, then the public reference list matched by name),
// so the console's model browser and the budget ranking show the same numbers the bot is billed by.
func (s *Service) modelListPrice(provider string) openai.PriceFunc {
	return func(m openai.Model) (openai.ModelPrice, bool) {
		p, src, ok := s.listedPrice(provider, m.ID)
		if !ok {
			return openai.ModelPrice{}, false
		}
		out := openai.ModelPrice{In: p.In * 1e6, Out: p.Out * 1e6, Cached: p.Cached * 1e6, Source: src}
		if src == "list" {
			out.OutKnown = p.OutKnown || p.Out > 0 // a missing, negative or non-finite output price is unknown, not free
		} else {
			out.OutKnown = p.Out > 0 || m.Kind != "chat"
		}
		return out, true
	}
}

// modelRow is one model of models.list. Prices stay the host's per-token strings (prompt_price,
// completion_price; "unknown" when the list has none) and also come as numbers per million tokens
// (in_per_mtok, out_per_mtok, cached_per_mtok, price_source), resolved by modelListPrice. Each is absent
// when unknown: never 0 for "unknown", and a model whose output price is unknown has no out_per_mtok.
// image_input and supports_tools are true/false when the list says and absent when it does not, and so
// are reasoning, efforts and thinking_off (reasoningRow).
func modelRow(api openai.API, m openai.Model, pr openai.ModelPrice, priced bool) map[string]any {
	price := "unknown"
	if _, ok := catalogRate(m.PromptPrice); ok {
		price = m.PromptPrice
	}
	completion := "unknown"
	if _, ok := catalogRate(m.CompletionPrice); ok {
		completion = m.CompletionPrice
	}
	row := map[string]any{"id": m.ID, "name": m.Name, "context_length": m.ContextLength, "prompt_price": price, "completion_price": completion, "kind": m.Kind, "image_output": m.ImageOutput}
	if m.ImageInput != nil {
		row["image_input"] = *m.ImageInput
		row["image_input_source"] = "catalog"
	} else if openai.PublishedImageInput(api, m.ID) {
		// hosts.json names only models known to read pictures; absence there is never a negative.
		row["image_input"] = true
		row["image_input_source"] = "published"
	}
	if m.SupportsTools != nil {
		row["supports_tools"] = *m.SupportsTools
	}
	for k, v := range reasoningRow(m.Caps()) {
		row[k] = v
	}
	if priced {
		row["in_per_mtok"], row["price_source"] = pr.In, pr.Source
		if pr.OutKnown {
			row["out_per_mtok"] = pr.Out
		}
		if pr.Cached > 0 && pr.Cached <= pr.In {
			row["cached_per_mtok"] = pr.Cached
		}
	}
	return row
}

// budgetRows is openai.Budget as the action's output: {role: [alternatives]}, each marked when it is the
// role's current model on this provider.
func (s *Service) budgetRows(id string, budget map[string][]openai.BudgetPick) map[string]any {
	out := map[string]any{}
	for _, role := range openai.BudgetRoles {
		rows := []any{}
		for _, b := range budget[role] {
			cur := s.Doc().Models[role]
			row := map[string]any{"model": b.ID, "name": b.Name, "in_per_mtok": b.InPerMTok, "out_per_mtok": b.OutPerMTok, "blended_per_mtok": b.BlendedPerMTok,
				"context_length": b.ContextLength, "known_family": b.Known, "price_source": b.PriceSource, "current": cur.Provider == id && cur.Model == b.ID}
			if b.CachedPerMTok > 0 {
				row["cached_per_mtok"] = b.CachedPerMTok
			}
			if b.SupportsTools != nil {
				row["supports_tools"] = *b.SupportsTools
			}
			if b.ImageInput != nil {
				row["image_input"] = *b.ImageInput
			}
			rows = append(rows, row)
		}
		if len(rows) > 0 {
			out[role] = rows
		}
	}
	return out
}

// selectModel drops provider/model-specific pricing on either change. Embedding
// dimensions reset only for a different model; switching its provider keeps the
// operator's width because the engine space does not include the provider.
func selectModel(d *config.Document, role, provider, model string) {
	if d.Models == nil {
		d.Models = map[string]config.Model{}
	}
	m := d.Models[role]
	if m.Provider != provider || m.Model != model {
		m.PriceInPerMTok, m.PriceOutPerMTok = 0, 0
		if role == "embed" && m.Model != model {
			m.Dimensions = 0
			if width, ok := openai.EmbedFullWidth(model); ok && width > config.DefaultEmbedDimensions {
				m.Dimensions = config.DefaultEmbedDimensions
			}
		}
	}
	m.Provider, m.Model = provider, model
	// the new model is no longer its own fallback
	m.Fallbacks = slices.DeleteFunc(slices.Clone(m.Fallbacks), func(f config.ModelFallback) bool { return f.Provider == provider && f.Model == model })
	if len(m.Fallbacks) == 0 {
		m.Fallbacks = nil
	}
	d.Models[role] = m
}

var providerIDRE = regexp.MustCompile(`^[a-z][a-z0-9_-]{1,31}$`)

// providerAdd adds a model provider: a listed host by its api (openrouter | openai | gemini | anthropic) or its id
// (host: cometapi | nanogpt), or any OpenAI-compatible address (api compatible, base_url required). The key is stored separately
// (/api/secret or providers.credentials); an environment variable named for the host is used when set.
func (s *Service) providerAdd(req action.Request, in map[string]any) action.Result {
	if kind := strVal(in, "kind", ""); kind != "" && kind != config.KindOpenAI {
		return s.webProviderAdd(req, kind, strVal(in, "id", ""))
	}
	api := openai.API(strVal(in, "api", ""))
	host, listed := openai.HostByID(strVal(in, "host", ""))
	if listed {
		api = host.API // a listed host (CometAPI, NanoGPT) brings its family, address and key variable
	} else if h, ok := openai.HostFor(api); ok {
		// the family's own host, unless the address is another one: an Anthropic-format endpoint of
		// another company must not inherit Anthropic's key variable (that key would go to that host)
		if b := strings.TrimRight(strings.TrimSpace(strVal(in, "base_url", "")), "/"); b == "" || b == strings.TrimRight(h.BaseURL, "/") {
			host, listed = h, true
		}
	}
	if !openai.ValidAPI(string(api)) || api == "" {
		return action.Fail(req, errcode.InvalidInput, "generic.error", fmt.Sprintf("api must be one of %v, or host one of the listed hosts", openai.APIs), nil)
	}
	p := config.Provider{Kind: config.KindOpenAI, BaseURL: strings.TrimRight(strings.TrimSpace(strVal(in, "base_url", "")), "/")}
	id := strVal(in, "id", "")
	if h, ok := host, listed; ok {
		if strVal(in, "host", "") != "" && p.BaseURL != "" {
			if at, same := openai.HostByURL(p.BaseURL); !same || at.ID != h.ID {
				return action.Fail(req, errcode.InvalidInput, "generic.error", "base_url does not match the selected preset host", nil)
			}
		}
		if p.BaseURL == "" {
			p.BaseURL = h.BaseURL
		}
		if id == "" {
			id = h.ID
		}
		if id == h.ID {
			p.CredentialRef = "env:" + h.KeyEnv
		}
	}
	if p.BaseURL == "" || id == "" {
		return action.Fail(req, errcode.InvalidInput, "generic.error", "an OpenAI-compatible provider needs id and base_url", nil)
	}
	if !providerIDRE.MatchString(id) {
		return action.Fail(req, errcode.InvalidInput, "generic.error", "id: 2–32 lowercase letters, digits, - or _", nil)
	}
	if openai.DetectAPI(p.BaseURL) != api {
		p.API = string(api) // said explicitly only when the address alone would not tell
	}
	res := s.mutateConfig(req, func(d *config.Document) error {
		if _, ok := d.Providers[id]; ok {
			return fmt.Errorf("provider %s already exists", id)
		}
		d.Providers[id] = p
		return nil
	})
	if res.OK {
		res.Output["id"] = id
		res.Output["api"] = api
	}
	return res
}

// webProviderAdd adds a web search service or the page reader (websearch.Hosts) with its default
// address, a daily call limit, and the key taken from the host's environment variable until one is
// stored.
func (s *Service) webProviderAdd(req action.Request, kind, id string) action.Result {
	h, ok := websearch.HostFor(kind)
	if !ok {
		return action.Fail(req, errcode.InvalidInput, "generic.error", "kind must be a model provider (api) or one of "+strings.Join(websearch.Kinds, ", ")+", jina_reader", nil)
	}
	if id == "" {
		id = h.ID
	}
	if !providerIDRE.MatchString(id) {
		return action.Fail(req, errcode.InvalidInput, "generic.error", "id: 2–32 lowercase letters, digits, - or _", nil)
	}
	p := config.Provider{Kind: kind, BaseURL: h.BaseURL, CredentialRef: "env:" + h.KeyEnv, DailyLimit: 100}
	res := s.mutateConfig(req, func(d *config.Document) error {
		if _, ok := d.Providers[id]; ok {
			return fmt.Errorf("provider %s already exists", id)
		}
		d.Providers[id] = p
		return nil
	})
	if res.OK {
		res.Output["id"] = id
		res.Output["kind"] = kind
	}
	return res
}

// modelsRecommend lists a provider's models and picks one per role it can serve (openai.Recommend).
// apply=true points those roles at the picks in one change; roles it cannot serve (rerank on OpenAI or
// Gemini) keep their current model. apply with picks ({role: model}, from the preview the operator
// saw, only the roles they kept) applies exactly those without listing the models again.
//
// The embedding model is special: search reads only leaves embedded by the current model, so a new one
// leaves memory empty until everything is embedded again. While an index exists, apply changes it only
// with include_embed=true (the console asks with the preview's reindex estimate); reindex=true then
// starts re-embedding every indexed room at once.
func (s *Service) modelsRecommend(ctx context.Context, req action.Request, in map[string]any) action.Result {
	id := strVal(in, "provider", "")
	p, ok := s.Doc().Providers[id]
	reg := s.Registry()
	a, aok := reg.LLM[id]
	if !ok || !aok || p.Kind != config.KindOpenAI {
		return action.Fail(req, errcode.InvalidInput, "generic.error", "no model provider named "+id, nil)
	}
	api := openai.ResolveAPI(p.API, p.BaseURL)
	embedChanges := func(picks map[string]string) bool {
		e, ok := picks["embed"]
		cur := s.Doc().Models["embed"]
		return ok && (cur.Provider != id || cur.Model != e)
	}
	// The stored width follows the model string, as in selectModel: the engine space has no provider in
	// it, so the same model on another host keeps the operator's width and gets no width proposal.
	widthChanges := func(picks map[string]string) bool {
		e, ok := picks["embed"]
		return ok && s.Doc().Models["embed"].Model != e
	}
	indexed := s.embeddedRooms()
	apply := func(picks map[string]string, out map[string]any) action.Result {
		changes := embedChanges(picks)
		if changes && len(indexed) > 0 && !boolVal(in, "include_embed") {
			if _, given := in["picks"]; given {
				return embedReindexRequired(req, indexed)
			}
			delete(picks, "embed") // recommend --apply keeps the indexed embedding model unless asked
			changes = false
			out["embed_kept"] = true
		}
		delete(out, "embed_dimensions")
		delete(out, "embed_dimensions_reason")
		delete(out, "embed_full_width")
		delete(out, "embed_width_without_rerank_pick")
		embedDimensions, embedDimensionsReason, hasEmbedDimensions := s.recommendationEmbedDimensions(
			picks, id, hostprofile.Current().Tier == hostprofile.TierSmall,
		)
		widthChanged := widthChanges(picks)
		if widthChanged && hasEmbedDimensions {
			setRecommendedEmbedWidth(out, picks["embed"], embedDimensions, embedDimensionsReason)
		}
		res := s.mutateConfig(req, func(d *config.Document) error {
			for role, model := range picks {
				if config.ValidModelRole(role) {
					differs := role == "embed" && d.Models["embed"].Model != model
					selectModel(d, role, id, model)
					if differs && hasEmbedDimensions {
						m := d.Models[role]
						m.Dimensions = embedDimensions
						d.Models[role] = m
					}
				}
			}
			return nil
		})
		if !res.OK {
			return res
		}
		for k, v := range out {
			res.Output[k] = v
		}
		res.Output["provider"], res.Output["applied"], res.Output["embed_changes"] = id, true, changes
		if changes && len(indexed) > 0 && boolVal(in, "reindex") {
			res.Output["reindex_jobs"] = s.reindexAll(indexed, picks["embed"], id)
		}
		return res
	}
	if given, _ := in["picks"].(map[string]any); boolVal(in, "apply") && len(given) > 0 {
		picks := map[string]string{}
		for role, v := range given {
			model, _ := v.(string)
			if !config.ValidModelRole(role) || strings.TrimSpace(model) == "" {
				return action.Fail(req, errcode.InvalidInput, "generic.error", "picks: {role: model} with known roles", map[string]any{"role": role})
			}
			picks[role] = strings.TrimSpace(model)
		}
		return apply(picks, map[string]any{})
	}
	if !a.Configured() {
		return action.Fail(req, errcode.ProviderUnconfigured, "provider.unconfigured", s.msg(req, "provider.unconfigured", "provider", id), map[string]any{"provider": id})
	}
	catalog, err := a.DiscoverModels(ctx, boolVal(in, "refresh"), false, func() error { return reg.reserve(id) })
	s.cfgMu.Lock()
	if current := s.Registry().LLM[id]; current != a {
		s.cfgMu.Unlock()
		return action.Fail(req, errcode.ProviderError, "generic.error", s.msg(req, "generic.error"), map[string]any{"provider": id})
	}
	if err != nil {
		s.cfgMu.Unlock()
		return s.providerResult(req, id, err)
	}
	// A newly fetched unscoped list refreshes the authoritative prices before the per-role reads
	// below; a cache hit must not rewrite timestamps and an account subset must not replace them.
	if !catalog.Cached && catalog.Source != "account" {
		s.storePrices(id, catalog.RawModels)
	}
	s.cfgMu.Unlock()
	models := catalog.Models
	// A recommendation list is evidence of a catalog route only, never of inference.
	picks := openai.Recommend(api, p.BaseURL, models)
	changes := []any{}
	for _, role := range config.AllModelRoles() {
		model, ok := picks[role]
		if !ok {
			continue
		}
		cur := s.Doc().Models[role]
		row := map[string]any{"role": role, "model": model, "current_provider": cur.Provider, "current_model": cur.Model,
			"changed": cur.Provider != id || cur.Model != model}
		if pr, src, ok := s.modelPrice(id, model); ok {
			row["in_per_mtok"], row["out_per_mtok"], row["price_source"] = pr.In*1e6, pr.Out*1e6, src
		}
		changes = append(changes, row)
	}
	budget := s.budgetRows(id, openai.Budget(api, p.BaseURL, models, s.catalogPrice(id, catalog.Source, catalog.RawModels)))
	if len(changes) == 0 && len(budget) == 0 {
		return action.Fail(req, errcode.NoRecommendation, "models.recommend.none", s.msg(req, "models.recommend.none"),
			map[string]any{"provider": id, "reason": s.msg(req, "models.recommend.none.reason")})
	}
	out := map[string]any{"provider": id, "api": api, "picks": changes, "rerank": openai.RerankAt(api, p.BaseURL), "embed_changes": embedChanges(picks),
		"budget": budget, "embed_indexed": len(indexed) > 0}
	small := hostprofile.Current().Tier == hostprofile.TierSmall
	if dimensions, reason, ok := s.recommendationEmbedDimensions(picks, id, small); ok && widthChanges(picks) {
		setRecommendedEmbedWidth(out, picks["embed"], dimensions, reason)
		// The operator may untick the rerank pick, and the width the server would then apply differs when
		// that pick is what makes reranking usable: offer the matching proposal for that case too.
		if _, picked := picks["rerank"]; picked {
			without := maps.Clone(picks)
			delete(without, "rerank")
			if d, r, ok := s.recommendationEmbedDimensions(without, id, small); ok {
				out["embed_width_without_rerank_pick"] = embedWidthProposal(picks["embed"], d, r)
			}
		}
	}
	if embedChanges(picks) && len(indexed) > 0 {
		var price *float64
		if pr, _, ok := s.modelPrice(id, picks["embed"]); ok {
			v := pr.In
			price = &v
		}
		out["reindex"] = reindexEstimate(indexed, price)
	}
	if !boolVal(in, "apply") {
		return action.OK(req, out)
	}
	return apply(picks, out)
}

// recommendationEmbedDimensions returns the width proposed alongside a known MRL embedding pick.
// Unknown models intentionally have no proposed width, so applying them keeps their full width.
func (s *Service) recommendationEmbedDimensions(picks map[string]string, provider string, smallHost bool) (int, string, bool) {
	model := picks["embed"]
	if model == "" {
		return 0, "", false
	}
	width, known := openai.EmbedFullWidth(model)
	if !known {
		return 0, "", false
	}

	if width <= config.DefaultEmbedDimensions {
		return 0, "default", true
	}
	// Assess the document the operator will apply, including retained roles on
	// other providers. A model name alone does not make reranking available.
	doc := s.Doc()
	doc.Models = maps.Clone(doc.Models)
	for role, picked := range picks {
		if config.ValidModelRole(role) {
			selectModel(&doc, role, provider, picked)
		}
	}
	if !s.rerankUsable(doc) {
		if smallHost {
			return config.DefaultEmbedDimensions, "small_host", true
		}
		return 0, "no_rerank", true
	}
	return config.DefaultEmbedDimensions, "default", true
}

func setRecommendedEmbedWidth(out map[string]any, model string, dimensions int, reason string) {
	out["embed_dimensions"], out["embed_dimensions_reason"] = dimensions, reason
	if dimensions == 0 {
		out["embed_full_width"], _ = openai.EmbedFullWidth(model)
	}
}

// embedWidthProposal is one width proposal as a unit: dimensions (0 = the model's full width, then
// full_width says how many), and why.
func embedWidthProposal(model string, dimensions int, reason string) map[string]any {
	out := map[string]any{"dimensions": dimensions, "reason": reason}
	if dimensions == 0 {
		out["full_width"], _ = openai.EmbedFullWidth(model)
	}
	return out
}

// embeddedRooms is what the memory index holds per room (empty without an index).
func (s *Service) embeddedRooms() map[string]store.RoomText {
	eng, err := s.MemoryEngine()
	if err != nil {
		return nil
	}
	rooms, err := eng.Store.EmbeddedRooms()
	if err != nil {
		return nil
	}
	return rooms
}

// reindexEstimate is what embedding every indexed leaf again takes: leaves, tokens (one per non-ASCII
// character, a quarter per ASCII one, as openai.EstimateTokens counts; the character total is used as
// an upper bound) and, with the new model's price per token, its cost.
func reindexEstimate(rooms map[string]store.RoomText, pricePerToken *float64) map[string]any {
	var leaves int
	var chars int64
	for _, t := range rooms {
		leaves += t.Leaves
		chars += t.Chars
	}
	out := map[string]any{"rooms": len(rooms), "leaves": leaves, "tokens": chars}
	if pricePerToken != nil {
		out["usd"] = float64(chars) * *pricePerToken
	}
	return out
}

// reindexAll starts a background prepare job per indexed room so memory search comes back as soon as
// possible under the new embedding model. Each job's budget covers its room at the new price with room
// to spare, and never less than the usual indexing budget.
func (s *Service) reindexAll(rooms map[string]store.RoomText, model, provider string) []string {
	base := parseUSD(s.Doc().Memory.IndexBudgetUSD, 1.0)
	perToken := 0.0
	if pr, _, ok := s.modelPrice(provider, model); ok {
		perToken = pr.In
	}
	names := make([]string, 0, len(rooms))
	for r := range rooms {
		names = append(names, r)
	}
	sort.Strings(names)
	var ids []string
	for _, room := range names {
		if _, ok := s.blockBySource(room); !ok {
			continue // a live room without a block is re-embedded by its own resync
		}
		budget := max(base, math.Ceil(float64(rooms[room].Chars)*perToken*1.5*100)/100)
		if j, _, err := s.startPrepareJob(preparePayload{SourceRoom: room, BudgetUSD: min(budget, 1000)}); err == nil {
			ids = append(ids, j.ID)
		}
	}
	return ids
}

func providerIDs(d config.Document) []string {
	out := make([]string, 0, len(d.Providers))
	for k := range d.Providers {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// mutateConfig applies a typed change through the same CAS path as config.apply, so GUI/CLI edits and
// file edits share one revision history (06장 §3).
func (s *Service) mutateConfig(req action.Request, fn func(*config.Document) error) action.Result {
	// Held from reading the live document to committing the change: a concurrent edit (the console and
	// a Discord command at once) waits instead of being overwritten by a change built on stale data.
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	live := s.snapshot()
	// a deep copy: a failed or refused mutation never leaks into the live document, and no field is lost
	doc := live.doc.Clone()
	// the mutations write into these maps directly: they are never nil here (Tools stays nil when unset)
	if doc.Providers == nil {
		doc.Providers = map[string]config.Provider{}
	}
	if doc.Models == nil {
		doc.Models = map[string]config.Model{}
	}
	if doc.Features == nil {
		doc.Features = map[string]bool{}
	}
	if doc.Guilds == nil {
		doc.Guilds = map[string]config.GuildSettings{}
	}
	if doc.Personas == nil {
		doc.Personas = map[string]config.Persona{}
	}
	if err := fn(&doc); err != nil {
		return s.configFail(req, errcode.InvalidInput, err, nil)
	}
	raw, err := config.Marshal(doc)
	if err != nil {
		return s.failErr(req, errcode.IO, "config.failed", err, nil)
	}
	base := live.rev
	if req.BaseRevision > 0 {
		base = req.BaseRevision
	}
	return s.applyCandidateLocked(req, raw, base)
}

// cloneGuilds is a deep copy of the server settings (config.Document.Clone); nil gives an empty map.
func cloneGuilds(in map[string]config.GuildSettings) map[string]config.GuildSettings {
	if in == nil {
		return map[string]config.GuildSettings{}
	}
	return config.Document{Guilds: in}.Clone().Guilds
}

func (s *Service) stats(req action.Request) action.Result {
	if req.Action == "reports.create" {
		return s.reportCreate(req)
	}
	// The read pool, not the single writer connection: the console now shows these totals, and a count over
	// hundreds of thousands of messages must not make captures and replies wait on a 1-core box.
	db, err := s.adminDB()
	if err != nil {
		return s.failErr(req, errcode.IO, "error.storage", err, nil)
	}
	r := db.Reader()
	var polls, jobs, messages int
	_ = r.QueryRow(`SELECT COUNT(*) FROM polls`).Scan(&polls)
	_ = r.QueryRow(`SELECT COUNT(*) FROM jobs`).Scan(&jobs)
	_ = r.QueryRow(`SELECT COUNT(*) FROM memory_observations WHERE deleted_at=''`).Scan(&messages)
	return action.OK(req, map[string]any{
		"window": "all_time", "polls": polls, "jobs": jobs, "messages": messages, "denominator": "stored_rows",
		"note": "counts are exact stored table sizes",
	})
}

// proveModelKey: a model host whose list opens without a key (NanoGPT) accepted a wrong key in the
// connection test. There the chat model a role uses on it is asked for one token; out["key_check"]
// says how the key was proven (list | chat), or that it could not be yet (unverified: no role uses the
// host, the first real call will show). A host without a model list is proven the same way.
// chat_probe_model names the exact model the paid one-token proof would use. The default is free: the
// paid proof runs only when confirm_chat_model names that exact model (the operator's informed consent);
// a mismatch is a ConfigConflict refusal, a list-only test or a replaced registry stays unverified, and
// no path charges a model the operator did not see. When a monthly budget is set, the spend ledger must
// answer and have room before the proof, or the proof is refused without a request.
func (s *Service) proveModelKey(ctx context.Context, snap *configSnapshot, id string, out map[string]any, listOnly bool, confirmModel string) error {
	reg, doc := snap.reg, snap.doc
	a := reg.LLM[id]
	p := doc.Providers[id]
	if a == nil || p.Kind != config.KindOpenAI {
		return nil
	}
	// OpenRouter's /key proof ran before discovery in Registry.Probe and is the exact key evidence.
	if a.API == openai.APIOpenRouter {
		out["key_check"] = "key"
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	// One credentialless probe answers both questions: whether the keyed list proves the key, and what
	// the console/Setup may report about the catalog evidence (list_public yes/no/unknown).
	listPublic := "unknown"
	if out["model_list"] != "unavailable" {
		public, err := a.ListIsPublic(ctx)
		if err == nil {
			if public {
				listPublic = "yes"
			} else {
				listPublic = "no"
			}
		}
		if err == nil && !public {
			// Only an explicit authentication rejection proves that the successful keyed list needed the key.
			out["key_check"] = "list"
			out["list_public"] = listPublic
			return nil
		}
		// A public list proves nothing; a network/malformed credentialless answer is inconclusive either way.
	}
	out["key_check"] = "unverified"
	out["list_public"] = listPublic
	for _, role := range []string{"response", "planner", "summary", "vision"} {
		if m := doc.Models[role]; m.Provider == id && m.Model != "" {
			out["chat_probe_model"] = m.Model
			// The paid one-token proof runs only on explicit informed consent: list_only false and the
			// exact model the operator was shown. Anything else stays a free unverified answer.
			if listOnly || s.snapshot() != snap {
				return nil
			}
			if confirmModel == "" {
				return nil
			}
			if confirmModel != m.Model {
				return &proofRefusal{code: errcode.ConfigConflict, msgKey: "config.conflict", model: m.Model,
					msg: fmt.Sprintf("the role model is now %s, not %s; review and test again", m.Model, confirmModel)}
			}
			// One paid diagnostic at a time across both kinds (this proof and the vision probe share
			// the mutex): the lock is held from the budget check through the spend write, so two
			// confirmed probes can never both pass the same cap reading. The second caller is refused.
			if !s.stateLocks.paidProbe.TryLock() {
				return &proofRefusal{code: errcode.ConfigConflict, msgKey: "config.conflict", model: m.Model,
					msg: "another paid test is already running; wait for it to finish"}
			}
			defer s.stateLocks.paidProbe.Unlock()
			// A spend write that failed leaves the cap uncountable until the daemon is restarted:
			// every later paid diagnostic is refused before it can POST, so the failure cannot repeat
			// uncounted. Read under the admission lock, so a proof admitted right after a failed
			// settlement still sees it.
			if s.probeSpendBroken.Load() {
				return &proofRefusal{code: errcode.IO, msgKey: "error.storage", model: m.Model,
					msg: "an earlier paid test's spend could not be recorded; check storage and restart before running paid tests again"}
			}
			// The accounting basis is captured before dispatch: the same prices the reply would bill
			// with, frozen ahead of any concurrent refresh.
			basis, _, found := s.modelPrice(id, m.Model)
			basisKnown := found && (basis.In > 0 || basis.Out > 0 || strings.HasSuffix(m.Model, ":free"))
			if budget := parseUSD(doc.Limits.MonthlyBudgetUSD, 0); budget > 0 {
				if _, spent, ok := s.monthSpend(); !ok {
					return &proofRefusal{code: errcode.IO, msgKey: "error.storage", model: m.Model,
						msg: "cannot read the month's spend; the paid proof is refused"}
				} else if spent >= budget {
					return &proofRefusal{code: errcode.BudgetExceeded, msgKey: "summary.budget", model: m.Model,
						msg: "the monthly model budget is reached"}
				}
				// Under a cap the proof must be accountable: with no price at all a host that omits
				// usage.cost would bill tokens the cap never counts.
				if !basisKnown {
					return &proofRefusal{code: errcode.InvalidInput, msgKey: "generic.error", model: m.Model,
						msg: "price unknown for " + m.Model + ", cannot account the proof against the monthly cap"}
				}
			}
			res, err := a.ProbeChat(ctx, m.Model)
			if err == nil || !errors.Is(err, openai.ErrProbeNotSent) {
				// The request was sent: settle it whether or not the reply proves the key. Without
				// reported cost or usage the conservative estimate stands in (a 1-token probe's
				// prompt is about 16 tokens), so repeated proofs can never bleed money uncounted.
				cost, _ := probeCost(res.CostUSD, res.PromptTokens, res.CompletionTokens, basis, basisKnown, 16, 1)
				if aerr := s.recordProbeSpend("key_proof", cost); aerr != nil {
					return aerr
				}
				s.noteLLMCall(ctx, llmCall{Role: "key_proof", Model: m.Model, Provider: id, FinishReason: res.FinishReason,
					PromptTokens: res.PromptTokens, CompletionTokens: res.CompletionTokens, CachedTokens: res.CachedTokens, ReasoningTokens: res.ReasoningTokens, Upstream: res.Upstream,
					Latency: res.Elapsed, CostUSD: cost, Class: errclass.Of(err)})
			}
			if err != nil {
				return err
			}
			out["key_check"] = "chat"
			return nil
		}
	}
	return nil
}

// proofRefusal is the paid chat proof declined before any request was sent: the mismatch between the
// confirmed model and the role's current one is the operator's stale consent, never the provider's fault
// (health is not noted for it).
type proofRefusal struct {
	code   string
	msgKey string
	model  string
	msg    string
}

func (e *proofRefusal) Error() string { return e.msg }
