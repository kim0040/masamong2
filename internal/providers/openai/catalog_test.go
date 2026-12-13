package openai

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"masamong/internal/providers"
)

type catalogRedirect struct{ host string }

type catalogGate struct {
	ch   chan struct{}
	once sync.Once
}

func newCatalogGate() *catalogGate { return &catalogGate{ch: make(chan struct{})} }
func (g *catalogGate) close()      { g.once.Do(func() { close(g.ch) }) }

func (t catalogRedirect) RoundTrip(req *http.Request) (*http.Response, error) {
	req.URL.Scheme = "http"
	req.URL.Host = t.host
	return http.DefaultTransport.RoundTrip(req)
}

func catalogAdapter(t *testing.T, handler http.Handler, now *atomic.Value) (*Adapter, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	cred := providers.Offline()
	c := providers.NewClient(2*time.Second, nil)
	c.MaxRetries = 0
	c.HTTP.Transport = catalogRedirect{strings.TrimPrefix(srv.URL, "http://")}
	c.Now = func() time.Time { return now.Load().(time.Time) }
	return New(c, "https://openrouter.ai/api/v1", cred), srv
}

func catalogClock() *atomic.Value {
	now := &atomic.Value{}
	now.Store(time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC))
	return now
}

func TestDiscoverModelsCachesCopiesAndDeduplicates(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	now := catalogClock()
	a, _ := catalogAdapter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/api/v1/models/user" || r.URL.Query().Get("output_modalities") != "all" || r.Header.Get("Authorization") != "Bearer offline" {
			t.Errorf("unexpected scoped request %s %s auth %q", r.Method, r.URL, r.Header.Get("Authorization"))
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"m1","name":"one","architecture":{"input_modalities":["text","image"]},"pricing":{"prompt":"0.01","overrides":[{"utc_days":["monday"],"prompt":"0.02"}]}},{"id":"m1","name":"duplicate"},{"id":"m2"}]}`))
	}), now)
	var before atomic.Int32
	cat, err := a.DiscoverModels(context.Background(), false, true, func() error { before.Add(1); return nil })
	if err != nil || cat.Cached || cat.Stale || cat.Source != "account" || len(cat.Models) != 2 || cat.Models[0].Name != "one" {
		t.Fatalf("first discovery: %+v %v", cat, err)
	}
	if calls.Load() != 1 || before.Load() != 1 {
		t.Fatalf("one upstream and one reserve: calls=%d before=%d", calls.Load(), before.Load())
	}
	firstFetched := cat.FetchedAt
	cat.Models[0].Name = "mutated outside"
	if cat.Models[0].ImageInput == nil || len(cat.RawModels[0].Overrides) != 1 || len(cat.RawModels[0].Overrides[0].UTCDays) != 1 {
		t.Fatalf("fixture must parse nested mutable fields: %+v", cat.Models[0])
	}
	*cat.Models[0].ImageInput = false
	*cat.RawModels[0].Overrides[0].PromptPrice = 0
	cat.RawModels[0].Overrides[0].UTCDays[0] = "sunday"
	cat2, err := a.DiscoverModels(context.Background(), false, true, func() error { before.Add(1); return nil })
	if err != nil || !cat2.Cached || cat2.Stale || !cat2.FetchedAt.Equal(firstFetched) || cat2.Models[0].Name != "one" {
		t.Fatalf("fresh cache copy: %+v %v", cat2, err)
	}
	if cat2.Models[0].ImageInput == nil || !*cat2.Models[0].ImageInput {
		t.Fatalf("a mutated handed-out copy must not write through into the cache: %+v", cat2.Models[0].ImageInput)
	}
	if len(cat2.RawModels[0].Overrides) != 1 || cat2.RawModels[0].Overrides[0].PromptPrice == nil || *cat2.RawModels[0].Overrides[0].PromptPrice != 0.02 {
		t.Fatalf("nested override price survives outside mutation: %+v", cat2.RawModels[0].Overrides)
	}
	if cat2.RawModels[0].Overrides[0].UTCDays[0] != "monday" {
		t.Fatalf("nested override days survive outside mutation: %v", cat2.RawModels[0].Overrides[0].UTCDays)
	}
	if calls.Load() != 1 || before.Load() != 1 {
		t.Fatalf("a fresh hit must not fetch or reserve: calls=%d before=%d", calls.Load(), before.Load())
	}
	if _, err := a.DiscoverModels(context.Background(), true, true, func() error { before.Add(1); return nil }); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 || before.Load() != 2 {
		t.Fatalf("refresh forces one flight: calls=%d before=%d", calls.Load(), before.Load())
	}
	now.Store(now.Load().(time.Time).Add(11 * time.Minute))
	if _, err := a.DiscoverModels(context.Background(), false, true, func() error { before.Add(1); return nil }); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 3 || before.Load() != 3 {
		t.Fatalf("an expired entry fetches again: calls=%d before=%d", calls.Load(), before.Load())
	}
}

func TestDiscoverModelsCoalescesAndCancellationDoesNotStick(t *testing.T) {
	t.Parallel()
	now := catalogClock()
	started := []*catalogGate{nil, newCatalogGate(), newCatalogGate(), newCatalogGate()}
	release := []*catalogGate{nil, newCatalogGate(), newCatalogGate(), newCatalogGate()}
	for i := 1; i <= 3; i++ {
		i := i
		defer release[i].close() // a failing assertion must not leave the server handler blocked
	}
	var calls atomic.Int32
	a, _ := catalogAdapter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := int(calls.Add(1))
		if n <= 3 {
			started[n].close()
			select {
			case <-release[n].ch:
			case <-r.Context().Done():
				return
			}
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"m"}]}`))
	}), now)

	leaderCtx, cancelLeader := context.WithCancel(context.Background())
	leaderDone := make(chan error, 2)
	go func() {
		_, err := a.DiscoverModels(leaderCtx, false, true, nil)
		leaderDone <- err
	}()
	<-started[1].ch
	waiterCtx, cancelWaiter := context.WithCancel(context.Background())
	waiterDone := make(chan error, 1)
	go func() {
		_, err := a.DiscoverModels(waiterCtx, false, true, nil)
		waiterDone <- err
	}()
	cancelWaiter()
	if err := <-waiterDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("waiter cancellation: %v", err)
	}
	select {
	case err := <-leaderDone:
		t.Fatalf("waiter cancellation canceled the leader: %v", err)
	default:
	}
	release[1].close()
	if err := <-leaderDone; err != nil {
		t.Fatalf("leader completes after its waiter left: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("shared one flight, got %d", calls.Load())
	}

	// A canceled leader ends the shared flight but does not poison the adapter: the next caller starts again.
	leaderCtx, cancelLeader = context.WithCancel(context.Background())
	go func() {
		_, err := a.DiscoverModels(leaderCtx, true, true, nil)
		leaderDone <- err
	}()
	<-started[2].ch
	cancelLeader()
	// The held response stays held until the leader has returned: releasing it together with the
	// cancellation would let a fast response win the race and end the flight without an error.
	if err := <-leaderDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("leader cancellation: %v", err)
	}
	release[2].close()
	release[3].close() // the next caller's own fetch answers at once, so a fresh list proves the retry
	cat, err := a.DiscoverModels(context.Background(), true, true, nil)
	if err != nil || len(cat.Models) != 1 || cat.Stale || cat.Cached {
		t.Fatalf("the next caller retries cleanly: %+v %v", cat, err)
	}
	if calls.Load() != 3 {
		t.Fatalf("the next caller fetches again, got %d calls", calls.Load())
	}
}

func TestDiscoverModelsStaleOnlyForTransientAndAuthInvalidates(t *testing.T) {
	t.Parallel()
	now := catalogClock()
	var status atomic.Int32
	a, _ := catalogAdapter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch status.Load() {
		case 0:
			_, _ = w.Write([]byte(`{"data":[{"id":"m"}]}`))
		case 401:
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"error":{"message":"bad key","code":401}}`))
		default:
			w.WriteHeader(500)
			_, _ = w.Write([]byte(`{"error":{"message":"upstream unavailable","code":500}}`))
		}
	}), now)
	first, err := a.DiscoverModels(context.Background(), false, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	now.Store(now.Load().(time.Time).Add(11 * time.Minute))
	status.Store(500)
	stale, err := a.DiscoverModels(context.Background(), false, true, nil)
	if err != nil || !stale.Cached || !stale.Stale || !stale.FetchedAt.Equal(first.FetchedAt) {
		t.Fatalf("transient failure serves the bounded stale copy: %+v %v", stale, err)
	}
	// Auth failure invalidates the copy even when the caller did not ask to refresh.
	status.Store(401)
	if _, err := a.DiscoverModels(context.Background(), false, true, nil); !errors.Is(err, ErrAuth) {
		t.Fatalf("auth failure: %v", err)
	}
	status.Store(500)
	if _, err := a.DiscoverModels(context.Background(), false, true, nil); err == nil {
		t.Fatal("after an auth failure there is no stale entry to serve")
	}
}

func TestDiscoverModelsStaleExpiresAfter24Hours(t *testing.T) {
	t.Parallel()
	now := catalogClock()
	var fail atomic.Bool
	a, _ := catalogAdapter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			w.WriteHeader(500)
			_, _ = w.Write([]byte(`{"error":{"message":"down","code":500}}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"m"}]}`))
	}), now)
	if _, err := a.DiscoverModels(context.Background(), false, true, nil); err != nil {
		t.Fatal(err)
	}
	fail.Store(true)
	now.Store(now.Load().(time.Time).Add(25 * time.Hour))
	if _, err := a.DiscoverModels(context.Background(), false, true, nil); err == nil {
		t.Fatal("a copy older than 24 hours must not be served stale")
	}
}

func TestDiscoverModelsOpenRouterScopedFallbackRules(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		scopedStatus int
		keyStatus    int
		wantSource   string
		wantPaths    []string
		wantErr      bool
	}{
		"404 falls back":       {404, 200, "public", []string{"/api/v1/models/user", "/api/v1/key", "/api/v1/models"}, false},
		"405 falls back":       {405, 200, "public", []string{"/api/v1/models/user", "/api/v1/key", "/api/v1/models"}, false},
		"404 bad key stops":    {404, 401, "", []string{"/api/v1/models/user", "/api/v1/key"}, true},
		"403 verifies key":     {403, 200, "public", []string{"/api/v1/models/user", "/api/v1/key", "/api/v1/models"}, false},
		"403 bad key stops":    {403, 401, "", []string{"/api/v1/models/user", "/api/v1/key"}, true},
		"401 never falls back": {401, 200, "", []string{"/api/v1/models/user"}, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			now := catalogClock()
			var mu sync.Mutex
			var paths []string
			a, _ := catalogAdapter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				paths = append(paths, r.URL.Path)
				mu.Unlock()
				switch r.URL.Path {
				case "/api/v1/models/user":
					if tc.scopedStatus != 200 {
						w.WriteHeader(tc.scopedStatus)
						_, _ = fmt.Fprintf(w, `{"error":{"message":"scoped","code":%d}}`, tc.scopedStatus)
						return
					}
				case "/api/v1/key":
					if tc.keyStatus != 200 {
						w.WriteHeader(tc.keyStatus)
						_, _ = fmt.Fprintf(w, `{"error":{"message":"key","code":%d}}`, tc.keyStatus)
						return
					}
					_, _ = w.Write([]byte(`{"data":{"limit":null}}`))
					return
				}
				_, _ = w.Write([]byte(`{"data":[{"id":"m"}]}`))
			}), now)
			cat, err := a.DiscoverModels(context.Background(), false, true, nil)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v cat=%+v", err, cat)
			}
			if err == nil && cat.Source != tc.wantSource {
				t.Fatalf("source %q want %q", cat.Source, tc.wantSource)
			}
			mu.Lock()
			got := append([]string(nil), paths...)
			mu.Unlock()
			if strings.Join(got, ",") != strings.Join(tc.wantPaths, ",") {
				t.Fatalf("paths %v want %v", got, tc.wantPaths)
			}
		})
	}
}

func TestDiscoverModelsDoesNotFallBackOnMalformedScopedList(t *testing.T) {
	t.Parallel()
	now := catalogClock()
	var public atomic.Int32
	a, _ := catalogAdapter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/models" {
			public.Add(1)
		}
		_, _ = w.Write([]byte(`{"unexpected":true}`))
	}), now)
	if _, err := a.DiscoverModels(context.Background(), false, true, nil); err == nil {
		t.Fatal("malformed scoped catalog")
	}
	if public.Load() != 0 {
		t.Fatalf("invalid shape fell back to public %d times", public.Load())
	}
}

func TestDiscoverModelsMixedStalePolicySharing(t *testing.T) {
	t.Parallel()
	now := catalogClock()
	var calls atomic.Int32
	gate := newCatalogGate()
	defer gate.close()
	a, _ := catalogAdapter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			_, _ = w.Write([]byte(`{"data":[{"id":"m"}]}`))
			return
		}
		<-gate.ch
		w.WriteHeader(500)
		_, _ = w.Write([]byte(`{"error":{"message":"down","code":500}}`))
	}), now)
	first, err := a.DiscoverModels(context.Background(), false, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	now.Store(now.Load().(time.Time).Add(11 * time.Minute))

	// The leader refuses stale data; a coalesced browser that allows it still receives the old copy.
	leaderErr := make(chan error, 1)
	go func() {
		_, err := a.DiscoverModels(context.Background(), false, false, nil)
		leaderErr <- err
	}()
	for calls.Load() < 2 {
		time.Sleep(time.Millisecond)
	}
	followerOut := make(chan Catalog, 1)
	followerErr := make(chan error, 1)
	go func() {
		cat, err := a.DiscoverModels(context.Background(), false, true, nil)
		followerOut <- cat
		followerErr <- err
	}()
	gate.close()
	if err := <-leaderErr; err == nil {
		t.Fatal("the no-stale leader must see the upstream error")
	}
	if cat, err := <-followerOut, <-followerErr; err != nil || !cat.Stale || !cat.FetchedAt.Equal(first.FetchedAt) {
		t.Fatalf("stale follower: %+v %v", cat, err)
	}
}

func TestDiscoverModelsMalformedResponseIsNotStaleWorthy(t *testing.T) {
	t.Parallel()
	now := catalogClock()
	var malformed atomic.Bool
	a, _ := catalogAdapter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if malformed.Load() {
			_, _ = w.Write([]byte(`{"unexpected":true}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"m"}]}`))
	}), now)
	if _, err := a.DiscoverModels(context.Background(), false, true, nil); err != nil {
		t.Fatal(err)
	}
	malformed.Store(true)
	now.Store(now.Load().(time.Time).Add(11 * time.Minute))
	if _, err := a.DiscoverModels(context.Background(), false, true, nil); err == nil {
		t.Fatal("a malformed answer must not be hidden by the stale copy")
	}
}

func TestDiscoverModelsKeyRejectionSupersedesInFlight(t *testing.T) {
	t.Parallel()
	now := catalogClock()
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	a, _ := catalogAdapter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/models/user":
			if calls.Add(1) == 1 {
				close(started)
				<-release
			}
			_, _ = w.Write([]byte(`{"data":[{"id":"m"}]}`))
		case "/api/v1/key":
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"error":{"message":"bad key","code":401}}`))
		default:
			w.WriteHeader(404)
		}
	}), now)
	leader := make(chan error, 1)
	go func() {
		_, err := a.DiscoverModels(context.Background(), false, true, nil)
		leader <- err
	}()
	<-started
	follower := make(chan error, 1)
	go func() {
		_, err := a.DiscoverModels(context.Background(), false, true, nil)
		follower <- err
	}()
	if err := a.CheckKey(context.Background()); !errors.Is(err, ErrAuth) {
		t.Fatalf("explicit key rejection: %v", err)
	}
	close(release)
	for name, ch := range map[string]chan error{"leader": leader, "follower": follower} {
		if err := <-ch; !errors.Is(err, ErrAuth) {
			t.Fatalf("%s must not publish the superseded account catalog: %v", name, err)
		}
	}
	cat, err := a.DiscoverModels(context.Background(), false, true, nil)
	if err != nil || len(cat.Models) != 1 || calls.Load() != 2 {
		t.Fatalf("the next read starts a fresh flight after invalidation: %+v %v calls=%d", cat, err, calls.Load())
	}
}

// Finding 6 regression: an OpenRouter key-proof denial with an empty body (no auth-shaped JSON for
// mapErr to classify) must still invalidate the account catalog. Otherwise the old account list
// stays fresh and, worse, becomes eligible for the stale fallback when the scoped route later fails.
func TestDiscoverModelsEmptyKeyDenialInvalidatesStaleFallback(t *testing.T) {
	t.Parallel()
	now := catalogClock()
	var keyStatus, scopedStatus atomic.Int32
	a, _ := catalogAdapter(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/models/user":
			if s := scopedStatus.Load(); s != 0 {
				w.WriteHeader(int(s))
				_, _ = w.Write([]byte(`{"error":{"message":"upstream unavailable","code":503}}`))
				return
			}
			_, _ = w.Write([]byte(`{"data":[{"id":"m"}]}`))
		case "/api/v1/key":
			if s := keyStatus.Load(); s != 0 {
				w.WriteHeader(int(s)) // an empty body: nothing for the auth mapping to read
				return
			}
			_, _ = w.Write([]byte(`{"data":{"limit":null}}`))
		default:
			_, _ = w.Write([]byte(`{"data":[{"id":"m"}]}`))
		}
	}), now)
	// Warm the account-scoped list.
	first, err := a.DiscoverModels(context.Background(), false, true, nil)
	if err != nil || first.Source != "account" {
		t.Fatalf("warm account list: %+v %v", first, err)
	}
	// The key's own proof denies it with an empty 403: plain providers.Error, class Permission.
	keyStatus.Store(403)
	if err := a.CheckKey(context.Background()); err == nil {
		t.Fatal("the empty 403 must fail the key check")
	}
	// The scoped route now fails transiently: without the invalidation this would serve the old
	// account list stale, presenting a rejected key's catalog as usable evidence.
	scopedStatus.Store(503)
	if _, err := a.DiscoverModels(context.Background(), false, true, nil); err == nil {
		t.Fatal("after an empty key-proof denial there is no account list to serve stale")
	}
}
