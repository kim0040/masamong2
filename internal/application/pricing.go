package application

import (
	"cmp"
	"context"
	"maps"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"masamong/internal/config"
	"masamong/internal/providers"
	"masamong/internal/providers/openai"
)

// Model prices price the calls a provider does not report a cost for (every host but OpenRouter) and
// the estimates shown before a paid run. Order of precedence:
//
//  1. models.<role>.price_in_per_mtok / price_out_per_mtok in config (the operator's number)
//  2. the provider's own model list, fetched at most once a day and kept in admin_state (OpenRouter's
//     is the only list with prices)
//  3. the host's published price (internal/providers/openai/hosts.json, with the date it was read)
//  4. a reference price: the same model on OpenRouter's public list, matched by name (hosts such as
//     CometAPI list no prices and bill a share of the official one, so this errs on the safe side)
//  5. unknown — callers fall back to their per-call estimates and say so
//
// A provider-reported usage.cost always wins over all of these (the adapter only prices a call that
// came back without one).
//
// Input served from the host's prompt cache has its own price, looked up the same way: the operator's
// price_cached_in_per_mtok, the model list's (OpenRouter input_cache_read, also on the reference list),
// the published table's third column. Without one it is priced as ordinary input.

type modelPrice struct {
	In        float64                  `json:"in"`                  // USD per input token
	Out       float64                  `json:"out"`                 // USD per output token
	OutKnown  bool                     `json:"out_known,omitempty"` // the list explicitly gave a valid output rate (positive or zero)
	Cached    float64                  `json:"cached,omitempty"`    // USD per cached input token; 0 = unknown
	Overrides []openai.PricingOverride `json:"overrides,omitempty"`
}

func (p modelPrice) forRequest(promptTokens int, at time.Time) modelPrice {
	for _, o := range p.Overrides {
		if !o.Applies(promptTokens, at) {
			continue
		}
		if o.PromptPrice != nil {
			p.In = *o.PromptPrice
		}
		if o.CompletionPrice != nil {
			p.Out = *o.CompletionPrice
		}
		if o.CachedPrice != nil {
			p.Cached = *o.CachedPrice
		}
	}
	return p
}

// conservative returns the highest listed rate per token for estimates without request context.
func (p modelPrice) conservative() modelPrice {
	for _, o := range p.Overrides {
		if o.PromptPrice != nil && *o.PromptPrice > p.In {
			p.In = *o.PromptPrice
		}
		if o.CompletionPrice != nil && *o.CompletionPrice > p.Out {
			p.Out = *o.CompletionPrice
		}
		if o.CachedPrice != nil && *o.CachedPrice > p.Cached {
			p.Cached = *o.CachedPrice
		}
	}
	return p
}

type priceList struct {
	FetchedAt string                `json:"fetched_at"`
	From      string                `json:"from,omitempty"` // the address it was read at
	Models    map[string]modelPrice `json:"models"`
	// Caps is what the list said about the models' reasoning (model_caps.go seeds a provider's cache from
	// it after a restart); only models it said something about
	Caps map[string]openai.Caps `json:"caps,omitempty"`
	// Until is the first time a listed price stops applying (OpenGateway's scheduled promotions): the
	// list is read again then, not a day later
	Until string `json:"until,omitempty"`
}

// stale reports a list older than a day or past a listed price's end.
func (l *priceList) stale(now time.Time) bool {
	at, err := time.Parse(time.RFC3339, l.FetchedAt)
	if err != nil || now.Sub(at) > priceListTTL {
		return true
	}
	until, err := time.Parse(time.RFC3339, l.Until)
	// a price that ended is fetched again, but not more than once in priceListMinAge: a host whose list
	// always ends a promotion a few minutes ahead would otherwise be asked again after every end
	return err == nil && !now.Before(until) && now.Sub(at) >= priceListMinAge
}

const (
	priceListTTL    = 24 * time.Hour
	priceListMinAge = time.Hour
	priceListRetry  = time.Minute // after a failure; every answer of a model looks its price up
)

// priceState holds one service's price lists by provider (Service.priceLists).
type priceState struct {
	once       sync.Once
	mu         sync.Mutex
	lists      map[string]*priceList
	refreshing map[string]bool
	failed     map[string]time.Time // when the last refresh failed
}

func (s *Service) prices() *priceState {
	st := &s.priceLists
	st.once.Do(func() {
		st.lists = map[string]*priceList{}
		st.refreshing = map[string]bool{}
		st.failed = map[string]time.Time{}
	})
	return st
}

// pricer is the adapter hook for one provider.
func (s *Service) pricer(provider string) openai.Pricer {
	return func(model string) (float64, float64, bool) {
		p, _, ok := s.modelPrice(provider, model)
		p = p.conservative()
		return p.In, p.Out, ok
	}
}

func (s *Service) contextPricer(provider string) openai.ContextPricer {
	return func(model string, promptTokens int, at time.Time) (float64, float64, float64, bool) {
		p, source, ok := s.modelPrice(provider, model)
		if source == "config" && p.Cached == 0 {
			if listed, _, found := s.listedPrice(provider, model); found {
				p.Cached = listed.Cached
			}
		}
		p = p.forRequest(promptTokens, at)
		return p.In, p.Out, p.Cached, ok
	}
}

// cachedPricer is the adapter hook for prompt-cache prices: the operator's, else the first source of
// modelPrice's order that lists one.
func (s *Service) cachedPricer(provider string) openai.CachedPricer {
	return func(model string) (float64, bool) {
		for _, m := range configPrices(s.Doc()) {
			if m.Provider == provider && m.Model == model && m.PriceCachedInPerMTok > 0 {
				return m.PriceCachedInPerMTok / 1e6, true
			}
		}
		p, _, ok := s.listedPrice(provider, model)
		p = p.conservative()
		return p.Cached, ok && p.Cached > 0
	}
}

// modelPrice returns the price per token and where it came from (config | list | published).
// configPrices are the operator's prices: every role's model and its fallbacks (a fallback is a model
// with its own price, here as a Model).
func configPrices(doc config.Document) []config.Model {
	out := make([]config.Model, 0, len(doc.Models))
	for _, m := range doc.Models {
		out = append(out, m)
	}
	for _, m := range doc.Models {
		for _, f := range m.Fallbacks {
			out = append(out, config.Model{Provider: f.Provider, Model: f.Model, PriceInPerMTok: f.PriceInPerMTok,
				PriceOutPerMTok: f.PriceOutPerMTok, PriceCachedInPerMTok: f.PriceCachedInPerMTok})
		}
	}
	return out
}

func (s *Service) modelPrice(provider, model string) (modelPrice, string, bool) {
	for _, m := range configPrices(s.Doc()) {
		if m.Provider == provider && m.Model == model && (m.PriceInPerMTok > 0 || m.PriceOutPerMTok > 0) {
			return modelPrice{In: m.PriceInPerMTok / 1e6, Out: m.PriceOutPerMTok / 1e6, Cached: m.PriceCachedInPerMTok / 1e6}, "config", true
		}
	}
	return s.listedPrice(provider, model)
}

// listedPrice is modelPrice without the operator's numbers: the model list, the published table, the
// reference list.
func (s *Service) listedPrice(provider, model string) (modelPrice, string, bool) {
	if l := s.priceList(provider); l != nil {
		if p, ok := l.Models[model]; ok {
			return p, "list", true
		}
	}
	if p, ok := s.Doc().Providers[provider]; ok && p.Kind == config.KindOpenAI {
		if pub, ok := openai.Published(openai.ResolveAPI(p.API, p.BaseURL), model); ok {
			return modelPrice{In: pub.In, Out: pub.Out, Cached: pub.Cached}, "published", true
		}
		if l := s.priceList(referenceList); l != nil {
			if p, ok := l.Models[openai.ReferenceName(model)]; ok {
				return p, "reference", true
			}
		}
	}
	return modelPrice{}, "", false
}

func (s *Service) referencePricesURL() string {
	if s.referenceURL != "" {
		return s.referenceURL
	}
	url, _ := openai.ReferencePrices()
	return url
}

// referenceList is the price list key of the public reference list (openai.ReferencePrices), kept like
// a provider's list: fetched at most once a day, keyed by openai.ReferenceName.
const referenceList = "@reference"

// priceList returns the cached list for provider, loading it from the database and refreshing it in
// the background when it is missing or older than a day.
func (s *Service) priceList(provider string) *priceList {
	st := s.prices()
	st.mu.Lock()
	l := st.lists[provider]
	if l == nil && s.Store != nil {
		var stored priceList
		if ok, err := s.kvGet("prices:"+provider, &stored); ok && err == nil {
			l = &stored
			st.lists[provider] = l
		}
	}
	switch at := s.listedAt(provider); {
	case l == nil || l.From == at:
	case l.From == "":
		l.From = at // an earlier version did not write down where it had read the list; it read it daily, so that was here
	default:
		l = &priceList{From: at} // what a host charges says nothing about the one that took its place
		st.lists[provider] = l
	}
	now := s.Clock.Now()
	due := (l == nil || l.stale(now)) && now.Sub(st.failed[provider]).Abs() >= priceListRetry
	if due && !st.refreshing[provider] && s.canListModels(provider) {
		st.refreshing[provider] = true
		s.ownedGo("model price refresh", func(ctx context.Context) {
			ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			err := s.refreshPrices(ctx, provider)
			if err != nil {
				s.Log.Debug("model prices not refreshed", "provider", provider, "err", err)
			}
			st.mu.Lock()
			defer st.mu.Unlock()
			st.refreshing[provider] = false
			if delete(st.failed, provider); err != nil {
				st.failed[provider] = s.Clock.Now()
			}
		})
	}
	st.mu.Unlock()
	return l
}

// listedAt is the address a provider's price list is read at, "" when there is none.
func (s *Service) listedAt(provider string) string {
	if provider == referenceList {
		return s.referencePricesURL()
	}
	if r := s.Registry(); r != nil && r.LLM[provider] != nil {
		return r.LLM[provider].BaseURL
	}
	return ""
}

func (s *Service) canListModels(provider string) bool {
	if s.practice || s.Registry() == nil {
		return false
	}
	if provider == referenceList {
		return s.referencePricesURL() != "" && (s.referenceURL != "" || os.Getenv("MASAMONG_OFFLINE") != "1")
	}
	p, ok := s.Doc().Providers[provider]
	if !ok || p.Kind != config.KindOpenAI || !openai.ResolveAPI(p.API, p.BaseURL).PricesInList() {
		return false // only OpenRouter's list carries prices; others' are names only
	}
	a := s.Registry().LLM[provider]
	return a != nil && a.Configured()
}

// refreshPrices fetches the provider's model list and stores the prices it contains.
func (s *Service) refreshPrices(ctx context.Context, provider string) error {
	if provider == referenceList {
		url := s.referencePricesURL()
		c := providers.NewClient(30*time.Second, s.Log)
		c.MaxBody = 32 << 20
		resp, err := c.Get(ctx, url, nil) // a public list: no key is sent
		if err != nil {
			return err
		}
		models, err := openai.ParseModels(resp.ContentType, resp.Body)
		if err != nil {
			return err
		}
		for i := range models {
			models[i].ID = openai.ReferenceName(models[i].ID)
		}
		s.storePrices(provider, models)
		return nil
	}
	a := s.Registry().LLM[provider]
	if a == nil {
		return nil
	}
	models, err := a.ListModels(ctx)
	if err != nil {
		return err
	}
	if s.listedAt(provider) == a.BaseURL { // else its address was changed meanwhile, and the next lookup asks there
		s.storePrices(provider, models)
	}
	return nil
}

// listedModelPrice is one model row's own price per token, with the same validity rules storePrices
// uses: negative or unparsable input is unknown, missing output stays unknown rather than free, and a
// paid-looking model at 0/0 is not treated as free unless its ID says :free.
func listedModelPrice(m openai.Model) (modelPrice, bool) {
	in, okIn := catalogRate(m.PromptPrice)
	out, outKnown := catalogRate(m.CompletionPrice)
	if !okIn {
		return modelPrice{}, false
	}
	if !outKnown {
		out = 0 // unknown output is never a negative number or a proven free output
	}
	if in == 0 && out == 0 && !strings.HasSuffix(m.ID, ":free") {
		return modelPrice{}, false
	}
	mp := modelPrice{In: in, Out: out, OutKnown: outKnown, Overrides: append([]openai.PricingOverride(nil), m.Overrides...)}
	if c, ok := catalogRate(m.CachedPrice); ok && c > 0 && c <= in {
		mp.Cached = c
	}
	return mp, true
}

// catalogRate is one provider-reported per-token rate. ParseFloat accepts NaN and infinities, which
// would poison every comparison and cost total, so a valid rate is finite and nonnegative.
func catalogRate(raw string) (float64, bool) {
	if strings.TrimSpace(raw) == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > math.MaxFloat64/1e6 {
		return 0, false
	}
	return v, true
}

// accountedPrice is the price a paid diagnostic can be accounted with, per the same source order the
// probe's own pricer uses: input and output must both be known — config rows only when the operator set
// both rates, list/reference rows when usablePriceRow passes (their input was parseable by construction),
// published rows as curated — unless the model ID itself says :free.
func (s *Service) accountedPrice(provider, model string) (modelPrice, bool) {
	p, src, ok := s.modelPrice(provider, model)
	if !ok {
		return modelPrice{}, false
	}
	if strings.HasSuffix(model, ":free") {
		return p, true
	}
	if src == "config" {
		if p.In > 0 && p.Out > 0 {
			return p, true
		}
		return modelPrice{}, false
	}
	// list/reference rows carry an unknown output rate as zero: completion tokens would bill at $0
	// unless the provider reports a cost, so they are no accounting basis for a paid diagnostic.
	if !usablePriceRow(model, p) {
		return modelPrice{}, false
	}
	return p, true
}

// usablePriceRow reports a stored list row complete enough to price a paid call with: the output rate
// is positive, explicitly known (free outputs included), or the model ID itself says :free. A row with
// an unknown output would bill completion tokens at zero unless the provider reports the cost.
func usablePriceRow(model string, p modelPrice) bool {
	return p.Out > 0 || p.OutKnown || strings.HasSuffix(model, ":free")
}

// storePrices keeps the priced models of a list. A paid model listed at 0/0 (OpenRouter lists its
// rerankers that way) is left unknown rather than treated as free. The list replaces what was stored
// only where it is at least as complete: a model whose new row is invalid entirely keeps its old row,
// and a new row without an output rate keeps the old row's known output next to the new input — a
// temporarily incomplete catalog must neither strip rates a role already bills with nor freeze a rate
// that moved. A fetch without one valid priced row still writes its date (keeping the old rows), so the
// refresh interval is honored and a price-less host is not re-fetched on every pricing lookup.
func (s *Service) storePrices(provider string, models []openai.Model) {
	l := &priceList{FetchedAt: s.Clock.Now().UTC().Format(time.RFC3339), From: s.listedAt(provider), Models: map[string]modelPrice{}}
	validRows := 0
	for _, m := range models {
		mp, valid := listedModelPrice(m)
		if !valid {
			continue
		}
		validRows++
		if old, dup := l.Models[m.ID]; dup && old.In+old.Out >= mp.In+mp.Out {
			continue // two listings under one name (the reference list): keep the dearer, for budgets
		}
		l.Models[m.ID] = mp
		if u := m.PriceUntil; !u.IsZero() && u.After(s.Clock.Now()) {
			if old, err := time.Parse(time.RFC3339, l.Until); err != nil || u.Before(old) {
				l.Until = u.UTC().Format(time.RFC3339)
			}
		}
	}
	// merge over the stored list: per model, the more complete row wins
	st0 := s.prices()
	st0.mu.Lock()
	var prev *priceList
	if old := st0.lists[provider]; old != nil {
		prev = old
	} else if s.Store != nil {
		var stored priceList
		if ok, err := s.kvGet("prices:"+provider, &stored); ok && err == nil {
			prev = &stored
		}
	}
	if prev != nil && cmp.Or(prev.From, l.From) != l.From {
		prev = nil // another host's
	}
	if validRows == 0 {
		// A successful fetch without one usable priced row — a names-only catalog, an empty answer —
		// still happened: its date is recorded so the refresh interval is honored instead of re-fetching
		// /models on every pricing lookup. The rows a role already bills with are kept whole, and a
		// still-running price promise keeps its end. With no old list this is the empty dated list the
		// baseline stored, so a price-less host is fetched once per interval, not once per turn.
		if prev != nil {
			maps.Copy(l.Models, prev.Models) // the rows stand as they were; nothing mutates them hereafter
			if u, err := time.Parse(time.RFC3339, prev.Until); err == nil && u.After(s.Clock.Now()) {
				l.Until = prev.Until
			}
		}
		st0.mu.Unlock()
		s.commitPriceList(provider, l, models)
		return
	}
	present := map[string]bool{}
	for _, m := range models {
		present[m.ID] = true
	}
	if prev != nil {
		kept := false
		for id, oldRow := range prev.Models {
			newRow, listed := l.Models[id]
			switch {
			case !listed && !present[id]:
				// absent from the new list: dropped as before
			case !listed:
				l.Models[id] = oldRow // listed but invalid entirely (input unknown, paid-looking 0/0): keep the old row
				kept = true
			case newRow.Out == 0 && !newRow.OutKnown && (oldRow.Out > 0 || oldRow.OutKnown):
				// The input rate moved and the output rate vanished: the new input (and cached/overrides)
				// is the fresher billing evidence and stays, only the missing output is copied over.
				newRow.Out, newRow.OutKnown = oldRow.Out, oldRow.OutKnown
				l.Models[id] = newRow
				kept = true
			}
		}
		// A kept old rate may be a promotion that ends: the old list's still-running end stays, so the
		// list is refreshed when that price runs out instead of at the next regular interval.
		if u, err := time.Parse(time.RFC3339, prev.Until); kept && err == nil && u.After(s.Clock.Now()) {
			if cur, err := time.Parse(time.RFC3339, l.Until); err != nil || u.Before(cur) {
				l.Until = prev.Until
			}
		}
	}
	st0.mu.Unlock()
	s.commitPriceList(provider, l, models)
}

// commitPriceList publishes one stored list to the in-memory table and the persisted snapshot. The
// capabilities of the rows it was fetched with ride along regardless of their prices.
func (s *Service) commitPriceList(provider string, l *priceList, models []openai.Model) {
	if provider != referenceList {
		for _, m := range models {
			if c := m.Caps(); c.Known() {
				if l.Caps == nil {
					l.Caps = map[string]openai.Caps{}
				}
				l.Caps[m.ID] = c
			}
		}
	}
	st := s.prices()
	st.mu.Lock()
	st.lists[provider] = l
	st.mu.Unlock()
	if s.Store != nil {
		_ = s.kvSet("prices:"+provider, l)
	}
}

// priceAdapters installs the pricer on every LLM adapter of the current registry and warms the price
// lists, so the first estimate after a start already uses real prices.
func (s *Service) priceAdapters(reg *Registry, doc config.Document) {
	st := s.prices()
	st.mu.Lock()
	clear(st.failed) // the address or the key may be another one now
	st.mu.Unlock()
	reference := false
	for id, a := range reg.LLM {
		if p, ok := doc.Providers[id]; ok && p.Kind == config.KindOpenAI {
			a.Price, a.CachedPrice, a.ContextPrice = s.pricer(id), s.cachedPricer(id), s.contextPricer(id)
			s.shareCaps(a, id, p)
			s.priceList(id) // loads the stored list; refreshes it in the background when stale
			reference = reference || openai.ResolveAPI(p.API, p.BaseURL) == openai.APICompatible
		}
	}
	if reference {
		s.priceList(referenceList) // hosts that may list no prices get the reference ready too
	}
}

// unpricedRoles are the model roles in use (the model or one of its fallbacks) whose price is unknown: their calls count as free, so the
// monthly budget cannot stop them. The dashboard says so rather than letting the budget look safe.
func (s *Service) unpricedRoles() []string {
	if s.practice {
		return nil
	}
	var out []string
	for _, role := range config.AllModelRoles() {
		m, ok := s.Doc().Models[role]
		if !ok || m.Model == "" || role == "rerank" {
			continue
		}
		// the role's own model and every stand-in it may fall back to: a call that lands on an unpriced
		// fallback counts as free just the same
		candidates := []config.ModelFallback{{Provider: m.Provider, Model: m.Model}}
		candidates = append(candidates, m.Fallbacks...)
		for _, c := range candidates {
			if a := s.Registry().LLM[c.Provider]; a == nil || !a.Configured() {
				continue // not in use without a key; the key is its own alert
			}
			if _, _, ok := s.modelPrice(c.Provider, c.Model); !ok {
				out = append(out, role)
				break
			}
		}
	}
	return out
}
