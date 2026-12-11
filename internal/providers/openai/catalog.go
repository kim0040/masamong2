package openai

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"masamong/internal/errclass"
	"masamong/internal/providers"
)

// Catalog is one provider model list as the console may show it. Source says whose list it is
// (account, public or provider), never whether any model may be used for inference.
type Catalog struct {
	Models []Model
	// RawModels is the undeduplicated upstream list. Discovery presentation uses Models (first
	// duplicate wins); price persistence uses RawModels because its own duplicate rule keeps the dearer one.
	RawModels []Model
	Source    string
	FetchedAt time.Time
	Cached    bool
	Stale     bool
}

// modelCatalogCache is the adapter-owned discovery cache. It holds one successful list and one
// in-flight request; it is replaced with the adapter when credentials or config are reloaded.
type modelCatalogCache struct {
	mu       sync.Mutex
	entry    *Catalog
	inFlight *catalogFlight
	// generation rises when key proof invalidates the account behind the cache. A flight that started
	// before then may still finish, but its outcome is never published or handed to a waiter.
	generation uint64
	invalidErr error
}

type catalogFlight struct {
	done       chan struct{}
	result     Catalog
	err        error
	upstream   bool
	generation uint64
}

const (
	catalogFreshTTL = 10 * time.Minute
	catalogStaleTTL = 24 * time.Hour
)

// catalogFresh is pure so tests move the provider client's clock rather than a package global.
func catalogFresh(fetchedAt, now time.Time, ttl time.Duration) bool {
	return !fetchedAt.IsZero() && !now.Before(fetchedAt) && now.Sub(fetchedAt) < ttl
}

func catalogNow(c *providers.Client) time.Time {
	if c != nil && c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func copyCatalog(c Catalog) Catalog {
	c.Models = copyCatalogModels(c.Models)
	c.RawModels = copyCatalogModels(c.RawModels)
	return c
}

func catalogPtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// copyCatalogModels clones the slice and every mutable field inside it: a caller that edits a row
// it was handed must never write through into the cache entry shared with other readers.
func copyCatalogModels(models []Model) []Model {
	copied := slices.Clone(models)
	for i := range copied {
		m := &copied[i]
		m.SupportsTools, m.ImageInput, m.Reasoning = catalogPtr(m.SupportsTools), catalogPtr(m.ImageInput), catalogPtr(m.Reasoning)
		m.Efforts, m.Thinking, m.ignoredPrices = slices.Clone(m.Efforts), slices.Clone(m.Thinking), slices.Clone(m.ignoredPrices)
		m.Overrides = slices.Clone(m.Overrides)
		for j := range m.Overrides {
			o := &m.Overrides[j]
			o.MinPromptTokens, o.UTCStart, o.UTCEnd = catalogPtr(o.MinPromptTokens), catalogPtr(o.UTCStart), catalogPtr(o.UTCEnd)
			o.UTCDays = slices.Clone(o.UTCDays)
			o.PromptPrice, o.CompletionPrice, o.CachedPrice = catalogPtr(o.PromptPrice), catalogPtr(o.CompletionPrice), catalogPtr(o.CachedPrice)
			o.CacheWritePrice, o.ImagePrice = catalogPtr(o.CacheWritePrice), catalogPtr(o.ImagePrice)
		}
	}
	return copied
}

func dedupeCatalogModels(models []Model) []Model {
	seen := make(map[string]bool, len(models))
	out := make([]Model, 0, len(models))
	for _, m := range models {
		if seen[m.ID] {
			continue
		}
		seen[m.ID] = true
		out = append(out, m)
	}
	return out
}

// officialOpenRouter reports the exact registered OpenRouter host; a compatible proxy or a test
// double using the openrouter family does not get the account-scoped route.
func officialOpenRouter(baseURL string) bool {
	h, ok := HostByURL(baseURL)
	return ok && h.ID == "openrouter" && h.API == APIOpenRouter
}

// catalogMayGoStale reports an upstream failure that is worth serving a bounded stale copy for:
// the network, a timeout, a rate limit or a 5xx/overloaded answer. Authentication, permission,
// malformed answers, local quota and caller cancellation are not.
func catalogMayGoStale(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	switch errclass.Of(err) {
	case errclass.Network, errclass.Timeout, errclass.RateLimited, errclass.Overloaded:
		return true
	}
	return false
}

func catalogAuthFailure(err error) bool {
	return errors.Is(err, ErrAuth) || errclass.Of(err) == errclass.Auth
}

// DiscoverModels is the model browser's cached catalog. A fresh entry (ten minutes) is returned
// without a request unless refresh is set; concurrent callers share one request; and a transient
// upstream failure may be answered from an entry at most 24 hours old when allowStale is set.
// beforeFetch runs only for a real miss or forced fetch, outside the cache mutex. The shared flight
// publishes only the raw upstream outcome: each caller then applies its own stale policy, so a
// recommendation cannot inherit a browser's stale copy nor a browser fail only because the leader
// refused one.
func (a *Adapter) DiscoverModels(ctx context.Context, refresh, allowStale bool, beforeFetch func() error) (Catalog, error) {
	if !a.Configured() {
		return Catalog{}, providers.ErrNoCredential
	}
	cache := &a.catalog
	cache.mu.Lock()
	now := catalogNow(a.Client)
	if !refresh && cache.entry != nil && !cache.entry.Stale && catalogFresh(cache.entry.FetchedAt, now, catalogFreshTTL) {
		out := copyCatalog(*cache.entry)
		out.Cached, out.Stale = true, false
		cache.mu.Unlock()
		return out, nil
	}
	if flight := cache.inFlight; flight != nil {
		cache.mu.Unlock()
		select {
		case <-flight.done:
			if flight.err == nil {
				// A follower reused the leader's fetch; it is not a fresh response of its own. The
				// flight result is already a private copy frozen when the flight closed, and
				// catalogResult copies again before handing anything out.
				out := flight.result
				out.Cached = true
				return a.catalogResult(ctx, out, nil, allowStale, flight.upstream)
			}
			return a.catalogResult(ctx, Catalog{}, flight.err, allowStale, flight.upstream)
		case <-ctx.Done():
			return Catalog{}, ctx.Err()
		}
	}
	flight := &catalogFlight{done: make(chan struct{}), generation: cache.generation}
	cache.inFlight = flight
	cache.mu.Unlock()
	// The shared capability cache has its own generation, rising when the key rotates or the provider
	// is edited or tested (ResetShapes). This adapter's catalog generation cannot see a rotation —
	// the rotated-in adapter is another instance — so the publish below is guarded by both.
	capsGen := a.caps().generation()

	upstream := true
	result, err := Catalog{}, error(nil)
	if beforeFetch != nil {
		if err = beforeFetch(); err != nil {
			upstream = false // a local quota/refusal is neither stale-worthy nor an auth invalidation
		}
	}
	if upstream {
		result, err = a.fetchCatalog(ctx)
	}

	cache.mu.Lock()
	superseded := cache.generation != flight.generation
	if upstream && !superseded && err != nil && ctx.Err() == nil {
		if catalogMayGoStale(err) {
			if cache.entry != nil {
				cache.entry.Stale = true // later reads must try the provider again; only callers opting into stale data may use it
			}
		} else {
			cache.entry = nil // malformed answers and non-transient upstream failures are evidence the copy cannot be trusted fresh
		}
	}
	if upstream && !superseded {
		if err != nil && catalogAuthFailure(err) {
			cache.entry = nil // a key or account change must not keep an old account-scoped list alive
		}
		if err == nil {
			entry := copyCatalog(result)
			cache.entry = &entry
			cache.invalidErr = nil
			// Capabilities are shared account evidence (model_caps.go): they are published only now,
			// after the generation/invalidation check passed, never in finishModelList — and only when
			// the shared cache has not turned over since the fetch started, so a superseded account's
			// late answer (its key rotated while the request was away) neither overwrites what the
			// current credential's catalog learned nor drops the shapes learned with it.
			entries := map[string]Caps{}
			for _, m := range result.RawModels {
				entries[a.API.trimModelID(m.ID)] = m.Caps()
			}
			a.caps().PutAllIfGeneration(entries, capsGen)
		}
	}
	if cache.inFlight == flight {
		cache.inFlight = nil
	}
	if superseded {
		result = Catalog{}
		if cache.invalidErr != nil {
			err = cache.invalidErr
		} else if err == nil {
			err = ErrAuth
		}
	}
	flight.result, flight.err, flight.upstream = copyCatalog(result), err, upstream
	close(flight.done)
	cache.mu.Unlock()
	return a.catalogResult(ctx, result, err, allowStale, upstream)
}

// invalidateCatalog drops the account snapshot when the key's own proof rejects it. The generation
// also supersedes a fetch already in flight: an older account's list must not be published after the
// rejection, even as a successful result for a waiter.
func (a *Adapter) invalidateCatalog(err error) {
	cache := &a.catalog
	cache.mu.Lock()
	cache.entry = nil
	cache.generation++
	cache.invalidErr = err
	cache.mu.Unlock()
}

// catalogResult applies one caller's stale policy to a raw flight outcome. err is upstream only when
// upstream is true (a beforeFetch refusal is local). A canceled or expired caller never receives stale
// data, even when the transport error only wraps the same deadline.
func (a *Adapter) catalogResult(ctx context.Context, result Catalog, err error, allowStale, upstream bool) (Catalog, error) {
	if err == nil {
		return copyCatalog(result), nil
	}
	if upstream && allowStale && ctx.Err() == nil && catalogMayGoStale(err) {
		a.catalog.mu.Lock()
		var entry *Catalog
		if a.catalog.entry != nil {
			copied := copyCatalog(*a.catalog.entry)
			entry = &copied
		}
		a.catalog.mu.Unlock()
		if entry != nil && catalogFresh(entry.FetchedAt, catalogNow(a.Client), catalogStaleTTL) {
			entry.Cached, entry.Stale = true, true
			return *entry, nil
		}
	}
	return Catalog{}, err
}

func (a *Adapter) fetchCatalog(ctx context.Context) (Catalog, error) {
	models, account, err := a.listModelsRoute(ctx, true)
	if err != nil {
		return Catalog{}, err
	}
	source := "provider"
	if a.API == APIOpenRouter && officialOpenRouter(a.BaseURL) {
		source = "public" // an OpenRouter-format proxy is still its own provider, not OpenRouter's public catalog
		if account {
			source = "account"
		}
	}
	return Catalog{Models: dedupeCatalogModels(models), RawModels: append([]Model(nil), models...), Source: source, FetchedAt: catalogNow(a.Client).UTC()}, nil
}
