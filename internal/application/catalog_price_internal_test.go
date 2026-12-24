package application

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"masamong/internal/action"
	"masamong/internal/config"
	"masamong/internal/providers/openai"
	"masamong/internal/testutil"
)

func TestCatalogPriceUsesAuthoritativeHigherDuplicateForUnscopedRows(t *testing.T) {
	t.Parallel()
	s := privacyService(t)
	rows := []openai.Model{
		{ID: "vendor/unique-chat", Kind: "chat", PromptPrice: "0.000001", CompletionPrice: "0.000002"},
		{ID: "vendor/unique-chat", Kind: "chat", PromptPrice: "0.000010", CompletionPrice: "0.000020"},
	}
	s.storePrices("priced", rows)
	price := s.catalogPrice("priced", "public", rows)
	pr, ok := price(rows[0])
	if !ok || pr.In != 10 || pr.Out != 20 || !pr.OutKnown {
		t.Fatalf("unscoped display must use the authoritative dearer duplicate, got %+v ok=%v", pr, ok)
	}
}

func TestCatalogPriceScopedFallbackUsesHigherDuplicateAndValidatesRates(t *testing.T) {
	t.Parallel()
	s := privacyService(t)
	rows := []openai.Model{
		{ID: "vendor/scoped-only", Kind: "chat", PromptPrice: "0.000001", CompletionPrice: "0.000002"},
		{ID: "vendor/scoped-only", Kind: "chat", PromptPrice: "0.000010", CompletionPrice: "0.000020"},
		{ID: "vendor/negative-out", Kind: "chat", PromptPrice: "0.000001", CompletionPrice: "-1"},
		{ID: "vendor/nan-in", Kind: "chat", PromptPrice: "NaN", CompletionPrice: "0.000001"},
		{ID: "vendor/huge-in", Kind: "chat", PromptPrice: "1e303", CompletionPrice: "0.000001"},
	}
	price := s.catalogPrice("scoped", "account", rows)
	pr, ok := price(rows[0])
	if !ok || pr.In != 10 || pr.Out != 20 || pr.Source != "list" {
		t.Fatalf("scoped duplicate fallback: %+v ok=%v", pr, ok)
	}
	neg, ok := price(rows[2])
	if !ok || neg.OutKnown || neg.Out != 0 {
		t.Fatalf("a negative completion rate is unknown, never a known zero: %+v ok=%v", neg, ok)
	}
	if row := modelRow(openai.APICompatible, rows[2], neg, true); row["completion_price"] != "unknown" {
		t.Fatalf("negative completion rendered as %+v", row)
	}
	if pr, ok := price(rows[3]); ok {
		t.Fatalf("a non-finite input rate is not a price: %+v", pr)
	}
	if pr, ok := price(rows[4]); ok {
		t.Fatalf("a rate whose per-million conversion overflows is not a price: %+v", pr)
	}
}

// Round-3 finding 3: a successful fetch without one valid priced row still writes its date — the old
// rows stand, but the refresh interval is honored instead of re-fetching /models on every pricing
// lookup. With no old list at all the empty dated list is stored (baseline 70eaa789 behavior), so a
// price-less host is fetched once per interval, not once per turn.
func TestPricelessRefreshWritesTheFetchDate(t *testing.T) {
	t.Parallel()
	var mode atomic.Int32
	var fetches atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/models") {
			fetches.Add(1)
			if mode.Load() == 0 {
				_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"fixture/chat","object":"model","pricing":{"prompt":1,"completion":2,"currency":"USD","unit":"per_million_tokens"}}]}`))
			} else {
				// names only, no prices at all: a legitimate answer of a compatible host
				_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"fixture/chat","object":"model"}]}`))
			}
			return
		}
		w.WriteHeader(404)
	}))
	defer srv.Close()
	s := privacyService(t)
	s.SetEnvForTest(t, "PL_KEY", "k")
	if r := s.mutateConfig(action.Request{}, func(d *config.Document) error {
		d.Providers["pl"] = config.Provider{Kind: config.KindOpenAI, API: "compatible", BaseURL: srv.URL + "/v1", CredentialRef: "env:PL_KEY"}
		return nil
	}); !r.OK {
		t.Fatal(r.Error)
	}
	ctx := context.Background()

	// Seed a priced list; then the host's answer loses every price.
	if err := s.refreshPrices(ctx, "pl"); err != nil {
		t.Fatalf("seed refresh: %v", err)
	}
	row := func() (modelPrice, bool) {
		l := s.priceList("pl")
		if l == nil {
			return modelPrice{}, false
		}
		r, ok := l.Models["fixture/chat"]
		return r, ok
	}
	if r, ok := row(); !ok || r.In != 1e-6 || r.Out != 2e-6 {
		t.Fatalf("seeded row: %+v ok=%v", r, ok)
	}
	mode.Store(1)
	fetches.Store(0)
	if err := s.refreshPrices(ctx, "pl"); err != nil {
		t.Fatalf("price-less refresh: %v", err)
	}
	if fetches.Load() != 1 {
		t.Fatalf("the refresh itself is one fetch: %d", fetches.Load())
	}
	// The old rows are preserved whole, and the list carries the fresh fetch date.
	if r, ok := row(); !ok || r.In != 1e-6 || r.Out != 2e-6 || !r.OutKnown {
		t.Fatalf("a price-less refresh must not erase the rows a role bills with: %+v ok=%v", r, ok)
	}
	l := s.priceList("pl")
	if l == nil || l.stale(s.Clock.Now()) {
		t.Fatalf("the fetch date is recorded, so the list is fresh: %+v", l)
	}
	// Two consecutive pricing lookups make not one more /models request.
	_ = s.priceList("pl")
	_ = s.priceList("pl")
	if fetches.Load() != 1 {
		t.Fatalf("no re-fetch after a recorded price-less answer: %d fetches", fetches.Load())
	}

	// With no old list at all the empty dated list is stored, and it is not re-fetched either.
	if r := s.mutateConfig(action.Request{}, func(d *config.Document) error {
		d.Providers["pl2"] = config.Provider{Kind: config.KindOpenAI, API: "compatible", BaseURL: srv.URL + "/v1", CredentialRef: "env:PL_KEY"}
		return nil
	}); !r.OK {
		t.Fatal(r.Error)
	}
	fetches.Store(0)
	if err := s.refreshPrices(ctx, "pl2"); err != nil {
		t.Fatalf("price-less refresh without history: %v", err)
	}
	l2 := s.priceList("pl2")
	if l2 == nil || len(l2.Models) != 0 || l2.stale(s.Clock.Now()) {
		t.Fatalf("no-history price-less host stores an empty dated list: %+v", l2)
	}
	_ = s.priceList("pl2")
	_ = s.priceList("pl2")
	if fetches.Load() != 1 {
		t.Fatalf("the empty dated list is not re-fetched per lookup: %d fetches", fetches.Load())
	}
}

// What one host charges says nothing about the one that takes its place: its list is asked for at once, and until it is
// there, or when it does not come, the old prices do not count.
func TestAPriceListBelongsToItsAddress(t *testing.T) {
	t.Parallel()
	host := func(list string) string {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if list == "" || !strings.HasSuffix(r.URL.Path, "/models") {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, list)
		}))
		t.Cleanup(srv.Close)
		return srv.URL + "/v1"
	}
	charges := func(in string) string {
		return `{"data":[{"id":"m","pricing":{"prompt":"` + in + `","completion":"0.000002"}}]}`
	}
	s := privacyService(t)
	s.SetEnvForTest(t, "PL_KEY", "k")
	st := s.prices()
	for _, step := range []struct {
		what, url string
		in        float64 // 0 = not known
	}{{"the first host", host(charges("0.000001")), 1e-6}, {"a host that charges more", host(charges("0.000003")), 3e-6}, {"a host that does not say", host(""), 0}} {
		if r := s.mutateConfig(action.Request{}, func(d *config.Document) error {
			d.Providers["pl"] = config.Provider{Kind: config.KindOpenAI, API: "compatible", BaseURL: step.url, CredentialRef: "env:PL_KEY"}
			return nil
		}); !r.OK {
			t.Fatal(r.Error)
		}
		s.priceList("pl")
		testutil.WaitFor(t, 30*time.Second, "the list of "+step.what, func() bool { st.mu.Lock(); defer st.mu.Unlock(); return !st.refreshing["pl"] })
		if p, _, ok := s.listedPrice("pl", "m"); p.In != step.in || ok != (step.in > 0) {
			t.Errorf("%s: %g (%v), want %g", step.what, p.In, ok, step.in)
		}
	}
}

// The list of an earlier version does not say where it was read. It counts for the address in use at the update, also when
// that host leaves its prices out for once, and not for the host that takes its place.
func TestThePriceListOfAnEarlierVersionBelongsToTheAddressInUse(t *testing.T) {
	t.Parallel()
	names := func() string { // a host that lists its models without prices
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"data":[{"id":"m"}]}`)
		}))
		t.Cleanup(srv.Close)
		return srv.URL + "/v1"
	}
	for what, age := range map[string]time.Duration{"read lately": time.Hour, "due": 2 * priceListTTL} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			s := privacyService(t)
			s.SetEnvForTest(t, "PL_KEY", "k")
			if err := s.kvSet("prices:pl", map[string]any{"fetched_at": s.Clock.Now().Add(-age).UTC().Format(time.RFC3339),
				"models": map[string]modelPrice{"m": {In: 1e-6, Out: 2e-6, OutKnown: true}}}); err != nil {
				t.Fatal(err)
			}
			st := s.prices()
			for _, host := range []struct {
				what string
				in   float64 // 0 = not known
			}{{"the host of before", 1e-6}, {"another host", 0}} {
				if r := s.mutateConfig(action.Request{}, func(d *config.Document) error {
					d.Providers["pl"] = config.Provider{Kind: config.KindOpenAI, API: "compatible", BaseURL: names(), CredentialRef: "env:PL_KEY"}
					return nil
				}); !r.OK {
					t.Fatal(r.Error)
				}
				for _, when := range []string{"at once", "with its own list"} {
					if p, _, ok := s.listedPrice("pl", "m"); p.In != host.in || ok != (host.in > 0) {
						t.Errorf("%s, %s: %g (%v), want %g", host.what, when, p.In, ok, host.in)
					}
					testutil.WaitFor(t, 30*time.Second, "the list of "+host.what, func() bool { st.mu.Lock(); defer st.mu.Unlock(); return !st.refreshing["pl"] })
				}
			}
		})
	}
}

// A host that does not give its list is asked again a minute later, not at every answer of a model, and at once when
// the settings change.
func TestAFailedPriceListIsAskedForAgainAfterAMinute(t *testing.T) {
	t.Parallel()
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/models") {
			asked.Add(1)
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	s := privacyService(t)
	s.SetEnvForTest(t, "PL_KEY", "k")
	save := func(edit func(d *config.Document)) {
		t.Helper()
		if r := s.mutateConfig(action.Request{}, func(d *config.Document) error { edit(d); return nil }); !r.OK {
			t.Fatal(r.Error)
		}
	}
	st := s.prices()
	answers := func(when string, before, want int32) { // a model answers five times; before is how often the host had been asked
		t.Helper()
		for range 5 {
			s.priceList("pl")
			testutil.WaitFor(t, 30*time.Second, "the request", func() bool { st.mu.Lock(); defer st.mu.Unlock(); return !st.refreshing["pl"] })
		}
		if n := asked.Load() - before; n != want {
			t.Errorf("%s: asked %d times, want %d", when, n, want)
		}
	}
	save(func(d *config.Document) {
		d.Providers["pl"] = config.Provider{Kind: config.KindOpenAI, API: "compatible", BaseURL: srv.URL + "/v1", CredentialRef: "env:PL_KEY"}
	})
	answers("at first", 0, 1)
	answers("within the minute", asked.Load(), 0)
	st.mu.Lock()
	st.failed["pl"] = st.failed["pl"].Add(-priceListRetry)
	st.mu.Unlock()
	answers("a minute later", asked.Load(), 1)
	before := asked.Load() // the change itself asks again, beside whoever saved it
	save(func(d *config.Document) { d.Memory.Summaries = !d.Memory.Summaries })
	answers("after the settings changed", before, 1)
}
