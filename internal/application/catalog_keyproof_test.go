package application_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"masamong/internal/action"
	"masamong/internal/config"
	"masamong/internal/errcode"
)

func TestCatalogForcedErrorDoesNotDriveRecommendation(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	var mode atomic.Int32 // 0 seed rows, 1 transient failure, 2 a fresh empty catalog
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			w.WriteHeader(404)
			return
		}
		calls.Add(1)
		switch mode.Load() {
		case 1:
			w.WriteHeader(500)
			_, _ = w.Write([]byte(`{"error":{"message":"upstream unavailable","code":500}}`))
		case 2:
			_, _ = w.Write([]byte(`{"data":[]}`))
		default:
			_, _ = w.Write([]byte(`{"data":[{"id":"fixture/chat","name":"Fixture Chat","context_length":128000}]}`))
		}
	}))
	defer srv.Close()
	svc := setupSvc(t)
	out(t, svc, "providers.add", map[string]any{"api": "compatible", "id": "cat", "base_url": srv.URL + "/v1"})
	svc.SetEnvForTest(t, "CAT_KEY", "fixture-key")
	out(t, svc, "providers.credentials", map[string]any{"id": "cat", "credential_ref": "env:CAT_KEY"})

	seed := exec(svc, "models.list", map[string]any{"provider": "cat"})
	if !seed.OK || seed.Output["status"] != "ok" {
		t.Fatalf("seed catalog: %+v", seed)
	}
	mode.Store(1)
	stale := exec(svc, "models.list", map[string]any{"provider": "cat", "refresh": true})
	if !stale.OK || stale.Output["stale"] != true {
		t.Fatalf("the forced transient failure may serve a marked stale copy only here: %+v", stale)
	}
	mode.Store(2)
	rec := exec(svc, "models.recommend", map[string]any{"provider": "cat"})
	if rec.OK {
		t.Fatalf("a forced-error catalog must not drive a non-refresh recommendation: %+v", rec)
	}
	// The fresh empty catalog produces no recommendation. Had the stale seeded rows been treated as
	// fresh, fixture/chat would have been picked instead.
}

func TestNoListChatProofFailureIsNotSuccessAndPostsOnce(t *testing.T) {
	t.Parallel()
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/models"):
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"error":{"message":"no such route","code":404}}`))
		case strings.HasSuffix(r.URL.Path, "/chat/completions"):
			posts.Add(1)
			w.WriteHeader(500)
			_, _ = w.Write([]byte(`{"error":{"message":"inference failed","code":500}}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	svc := setupSvc(t)
	out(t, svc, "providers.add", map[string]any{"api": "compatible", "id": "nolist", "base_url": srv.URL + "/v1"})
	svc.SetEnvForTest(t, "NOLIST_KEY", "fixture-key")
	out(t, svc, "providers.credentials", map[string]any{"id": "nolist", "credential_ref": "env:NOLIST_KEY"})
	applyDoc(t, svc, func(d *config.Document) {
		d.Models["response"] = config.Model{Provider: "nolist", Model: "fixture/chat"}
		d.Models["embed"] = config.Model{Provider: "nolist", Model: "fixture/embed"}
	})
	// A list-only test never posts: it names the exact chat model the paid proof would use, and the
	// response role wins over embed even though embed is a role-table model on the same host.
	r := exec(svc, "providers.test", map[string]any{"id": "nolist", "list_only": true})
	if !r.OK || r.Output["key_check"] != "unverified" || r.Output["chat_probe_model"] != "fixture/chat" {
		t.Fatalf("list-only names the proposed proof model without proving anything: %+v", r)
	}
	if posts.Load() != 0 {
		t.Fatalf("list-only must not post, got %d", posts.Load())
	}
	// The default is free: a bare input (the legacy CLI route included) never posts. It answers
	// unverified and names the exact model the paid proof would use, and list_public says what the
	// credentialless probe answered (unknown here: there is no list at all).
	r = exec(svc, "providers.test", map[string]any{"id": "nolist"})
	if !r.OK || r.Output["key_check"] != "unverified" || r.Output["chat_probe_model"] != "fixture/chat" {
		t.Fatalf("the bare default is a free unverified answer, not a charged probe: %+v", r)
	}
	if r.Output["list_public"] != "unknown" {
		t.Fatalf("a host without a list has unknown public evidence: %+v", r.Output)
	}
	if posts.Load() != 0 {
		t.Fatalf("the bare input must not post, got %d", posts.Load())
	}
	// The operator confirmed fixture/chat, but response was since changed: the stale confirmation is a
	// ConfigConflict refusal naming the current model, never a charge and never provider evidence.
	applyDoc(t, svc, func(d *config.Document) {
		d.Models["response"] = config.Model{Provider: "nolist", Model: "fixture/replacement", PriceInPerMTok: 1, PriceOutPerMTok: 2}
	})
	r = exec(svc, "providers.test", map[string]any{"id": "nolist", "confirm_chat_model": "fixture/chat"})
	if r.OK || r.Error == nil || r.Error.Code != errcode.ConfigConflict {
		t.Fatalf("a stale confirmed model is a conflict refusal, not a charged probe: %+v", r)
	}
	if r.Error.Args["chat_probe_model"] != "fixture/replacement" {
		t.Fatalf("the refusal names the current model so the console can re-offer it: %+v", r.Error.Args)
	}
	if posts.Load() != 0 {
		t.Fatalf("the mismatched confirmation must not post, got %d", posts.Load())
	}
	health := out(t, svc, "providers.list", nil)["health"].(map[string]any)
	if h, ok := health["nolist"].(map[string]any); ok && h["rejected"] == true {
		t.Fatalf("a stale confirmation is the operator's, not the provider's: %+v", h)
	}
	// The exact match is the informed consent: the proof posts once, and its inference failure is not
	// a successful key test.
	r = exec(svc, "providers.test", map[string]any{"id": "nolist", "confirm_chat_model": "fixture/replacement"})
	if r.OK {
		t.Fatalf("a failed inference proof must not be a successful key test: %+v", r)
	}
	if posts.Load() != 1 {
		t.Fatalf("the confirmed key proof must send exactly one POST, got %d", posts.Load())
	}
	// Under a reached monthly cap the same confirmed proof is refused before any request.
	applyDoc(t, svc, func(d *config.Document) { d.Limits.MonthlyBudgetUSD = "0.01" })
	eng, err := svc.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.Store.AddSpend("chat", 1, 1); err != nil {
		t.Fatal(err)
	}
	r = exec(svc, "providers.test", map[string]any{"id": "nolist", "confirm_chat_model": "fixture/replacement"})
	if r.OK || r.Error == nil || r.Error.Code != errcode.BudgetExceeded {
		t.Fatalf("the capped proof is a budget refusal: %+v", r)
	}
	if posts.Load() != 1 {
		t.Fatalf("the capped proof must not post again, got %d", posts.Load())
	}
	// And when the spend ledger itself cannot answer, the proof is refused the same safe way.
	if err := eng.Store.DB.Reader().Close(); err != nil {
		t.Fatal(err)
	}
	r = exec(svc, "providers.test", map[string]any{"id": "nolist", "confirm_chat_model": "fixture/replacement"})
	if r.OK {
		t.Fatalf("an uncountable paid proof must not run: %+v", r)
	}
	if posts.Load() != 1 {
		t.Fatalf("the spend-blind proof must not post, got %d", posts.Load())
	}
}

// Finding 1 round-2 regression: a confirmed paid proof settles against the monthly cap. The fixture
// reports usage.cost 0.001 under a $0.001 cap: the first proof's charge reaches the ledger, the second
// is refused before any request.
func TestConfirmedChatProofSettlesAgainstTheMonthlyCap(t *testing.T) {
	t.Parallel()
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/models"):
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"error":{"message":"no such route","code":404}}`))
		case strings.HasSuffix(r.URL.Path, "/chat/completions"):
			posts.Add(1)
			_, _ = w.Write([]byte(`{"id":"c","choices":[{"index":0,"message":{"role":"assistant","content":"hi"},"finish_reason":"length"}],"usage":{"prompt_tokens":16,"completion_tokens":1,"cost":0.001}}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	svc := setupSvc(t)
	out(t, svc, "providers.add", map[string]any{"api": "compatible", "id": "settle", "base_url": srv.URL + "/v1"})
	svc.SetEnvForTest(t, "SETTLE_KEY", "fixture-key")
	out(t, svc, "providers.credentials", map[string]any{"id": "settle", "credential_ref": "env:SETTLE_KEY"})
	applyDoc(t, svc, func(d *config.Document) {
		d.Models["response"] = config.Model{Provider: "settle", Model: "fixture/chat", PriceInPerMTok: 1, PriceOutPerMTok: 2}
		d.Limits.MonthlyBudgetUSD = "0.001"
	})
	r := exec(svc, "providers.test", map[string]any{"id": "settle", "confirm_chat_model": "fixture/chat"})
	if !r.OK || r.Output["key_check"] != "chat" {
		t.Fatalf("the first confirmed proof posts and proves the key: %+v", r)
	}
	if posts.Load() != 1 {
		t.Fatalf("exactly one POST for the first proof, got %d", posts.Load())
	}
	eng, err := svc.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	by, total, err := eng.Store.SpendSince(time.Now().UTC().Format("2006-01") + "-01")
	if err != nil {
		t.Fatal(err)
	}
	if total < 0.001 {
		t.Fatalf("the provider-reported 0.001 charge must reach the month's spend, got total %v by %v", total, by)
	}
	// The cap is exactly reached: the same confirmed proof is refused before any second request.
	r = exec(svc, "providers.test", map[string]any{"id": "settle", "confirm_chat_model": "fixture/chat"})
	if r.OK || r.Error == nil || r.Error.Code != errcode.BudgetExceeded {
		t.Fatalf("the second proof is a budget refusal, not another charge: %+v", r)
	}
	if posts.Load() != 1 {
		t.Fatalf("the refused proof must not post, got %d", posts.Load())
	}
}

func TestProviderKeyProofDiscardsRotatedCredential(t *testing.T) {
	t.Parallel()
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	releaseAll := func() { once.Do(func() { close(release) }) }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/models") {
			if r.Header.Get("Authorization") == "" {
				// The credentialless public-list probe is the one request this test flow sends without
				// a key (the price warm and the discovery are keyed). Holding it holds the proof open
				// while the credential underneath it is replaced.
				close(started)
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"fixture/chat","object":"model","pricing":{"prompt":1,"completion":2,"currency":"USD","unit":"per_million_tokens"}}]}`))
			return
		}
		w.WriteHeader(404)
	}))
	defer srv.Close()
	defer releaseAll() // runs before the server close: a failed assertion must never strand the held request
	svc := setupSvc(t)
	out(t, svc, "providers.add", map[string]any{"api": "compatible", "id": "rot", "base_url": srv.URL + "/v1"})
	svc.SetEnvForTest(t, "ROTATE_OLD", "old-key")
	svc.SetEnvForTest(t, "ROTATE_NEW", "new-key")
	out(t, svc, "providers.credentials", map[string]any{"id": "rot", "credential_ref": "env:ROTATE_OLD"})
	done := make(chan action.Result, 1)
	go func() { done <- exec(svc, "providers.test", map[string]any{"id": "rot", "list_only": true}) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the proof never reached the host")
	}
	out(t, svc, "providers.credentials", map[string]any{"id": "rot", "credential_ref": "env:ROTATE_NEW"})
	releaseAll()
	select {
	case r := <-done:
		if r.OK || r.Error == nil || r.Error.Code != errcode.ConfigConflict {
			t.Fatalf("a success proven with the replaced credential must be discarded: %+v", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the released proof never returned")
	}
}

func TestExplicitRefreshUpdatesAuthoritativePrice(t *testing.T) {
	t.Parallel()
	var mode, posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/chat/completions"):
			posts.Add(1)
			w.WriteHeader(500)
		case strings.HasSuffix(r.URL.Path, "/models"):
			if mode.Load() == 0 {
				_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"fixture/chat","object":"model","pricing":{"prompt":1,"completion":2,"currency":"USD","unit":"per_million_tokens"}}]}`))
			} else {
				// the same model listed twice: the dearer listing is the one budgets keep
				_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"fixture/chat","object":"model","pricing":{"prompt":1,"completion":2,"currency":"USD","unit":"per_million_tokens"}},{"id":"fixture/chat","object":"model","pricing":{"prompt":10,"completion":20,"currency":"USD","unit":"per_million_tokens"}}]}`))
			}
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	svc := setupSvc(t)
	out(t, svc, "providers.add", map[string]any{"api": "compatible", "id": "warm", "base_url": srv.URL + "/v1"})
	svc.SetEnvForTest(t, "WARM_KEY", "k")
	out(t, svc, "providers.credentials", map[string]any{"id": "warm", "credential_ref": "env:WARM_KEY"})
	seed := exec(svc, "models.list", map[string]any{"provider": "warm"})
	if !seed.OK || seed.Output["status"] != "ok" {
		t.Fatalf("seed catalog: %+v", seed)
	}
	// The warm-up refresh started when the key was set must have finished before the host changes
	// its answer, or that late fetch (not the proof) would store the dearer listing.
	svc.WaitPriceListForTest(t, "warm")
	// A passive list-only proof never writes the price table: even with the host now listing the
	// dearer duplicate, the stored rates stay the seeded ones until an explicit refresh.
	mode.Store(1)
	r := exec(svc, "providers.test", map[string]any{"id": "warm", "list_only": true})
	if !r.OK {
		t.Fatalf("list-only proof: %+v", r)
	}
	out(t, svc, "models.select", map[string]any{"role": "response", "provider": "warm", "model": "fixture/chat"})
	rowBefore := func() map[string]any {
		prices := out(t, svc, "providers.list", nil)["model_prices"].(map[string]any)
		rp, _ := prices["response"].(map[string]any)
		return rp
	}
	if rp := rowBefore(); rp["in_per_mtok"].(float64) != 1 {
		t.Fatalf("a passive proof must not rewrite the authoritative prices at all: %+v", rp)
	}
	// The explicit refresh is the path that rewrites prices; after it the browse is a cache hit and
	// must not ask the host again (adapter tests own the exact GET counts).
	if rf := exec(svc, "models.list", map[string]any{"provider": "warm", "refresh": true}); !rf.OK {
		t.Fatalf("explicit refresh: %+v", rf)
	}
	lst := exec(svc, "models.list", map[string]any{"provider": "warm"})
	if !lst.OK || lst.Output["status"] != "ok" {
		t.Fatalf("cached browse: %+v", lst)
	}
	if lst.Output["cached"] != true {
		t.Fatalf("the refreshed catalog must serve the browse from cache: %+v", lst.Output)
	}
	var inPrice float64 = -1
	for _, raw := range lst.Output["models"].([]any) {
		m := raw.(map[string]any)
		if m["id"] == "fixture/chat" {
			if v, ok := m["in_per_mtok"].(float64); ok {
				inPrice = v
			}
		}
	}
	if inPrice != 10 {
		t.Fatalf("the warmed catalog must price the dearer duplicate, got in_per_mtok %v", inPrice)
	}
	// The same stored list prices the role's model: never the cheaper stale duplicate.
	prices := out(t, svc, "providers.list", nil)["model_prices"].(map[string]any)
	rp, _ := prices["response"].(map[string]any)
	if v, _ := rp["in_per_mtok"].(float64); v != 10 || rp["source"] != "list" {
		t.Fatalf("role price from the refreshed authoritative list: %+v", rp)
	}
	if posts.Load() != 0 {
		t.Fatalf("the whole warm-and-browse path is list traffic only, got %d POSTs", posts.Load())
	}
	// fixture/chat parses as a chat model (object "model", no embed/rerank/image marker in its ID), so
	// it is a guaranteed budget candidate; its prices come from the same refreshed authoritative list.
	rec := out(t, svc, "models.recommend", map[string]any{"provider": "warm"})
	row := rec["budget"].(map[string]any)["response"].([]any)[0].(map[string]any)
	if row["model"] != "fixture/chat" || row["in_per_mtok"].(float64) != 10 || row["out_per_mtok"].(float64) != 20 {
		t.Fatalf("budget pick priced from the refreshed list: %+v", row)
	}
}

// Finding 4 regression: a temporarily incomplete catalog must not strip rates a role already bills
// with. The role's price row is exactly what the reply spend accounting multiplies its tokens with
// (chat_input.go prices through the same modelPrice), so an unchanged row is an unchanged bill.
func TestListOnlyProofWithIncompleteCatalogKeepsAuthoritativePrices(t *testing.T) {
	t.Parallel()
	var mode atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/chat/completions"):
			w.WriteHeader(500)
		case strings.HasSuffix(r.URL.Path, "/models"):
			switch mode.Load() {
			case 0: // complete rates: $1/M in, $2/M out
				_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"fixture/chat","object":"model","pricing":{"prompt":1,"completion":2,"currency":"USD","unit":"per_million_tokens"}}]}`))
			case 1: // the same model at a moved input rate, its completion rate temporarily missing
				_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"fixture/chat","object":"model","pricing":{"prompt":3,"currency":"USD","unit":"per_million_tokens"}}]}`))
			case 2: // an empty catalog answer
				_, _ = w.Write([]byte(`{"object":"list","data":[]}`))
			default: // the same model complete but at different rates: a passive proof must ignore it
				_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"fixture/chat","object":"model","pricing":{"prompt":9,"completion":8,"currency":"USD","unit":"per_million_tokens"}}]}`))
			}
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	svc := setupSvc(t)
	out(t, svc, "providers.add", map[string]any{"api": "compatible", "id": "incomplete", "base_url": srv.URL + "/v1"})
	svc.SetEnvForTest(t, "INC_KEY", "k")
	out(t, svc, "providers.credentials", map[string]any{"id": "incomplete", "credential_ref": "env:INC_KEY"})
	if seed := exec(svc, "models.list", map[string]any{"provider": "incomplete", "refresh": true}); !seed.OK || seed.Output["status"] != "ok" {
		t.Fatalf("seed catalog: %+v", seed)
	}
	out(t, svc, "models.select", map[string]any{"role": "response", "provider": "incomplete", "model": "fixture/chat"})
	row := func() map[string]any {
		prices := out(t, svc, "providers.list", nil)["model_prices"].(map[string]any)
		rp, _ := prices["response"].(map[string]any)
		return rp
	}
	if rp := row(); rp["in_per_mtok"].(float64) != 1 || rp["out_per_mtok"].(float64) != 2 || rp["source"] != "list" {
		t.Fatalf("seeded rates: %+v", rp)
	}
	// The warm-up refresh started when the key was set must have finished before the host changes
	// its answer, or that late fetch (not the proof) would store the new listing.
	svc.WaitPriceListForTest(t, "incomplete")
	// A passive list-only check never touches the table at all, even with the host now listing the
	// model at different complete rates.
	mode.Store(3)
	if r := exec(svc, "providers.test", map[string]any{"id": "incomplete", "list_only": true}); !r.OK {
		t.Fatalf("list-only proof: %+v", r)
	}
	if rp := row(); rp["in_per_mtok"].(float64) != 1 || rp["out_per_mtok"].(float64) != 2 || rp["source"] != "list" {
		t.Fatalf("a passive proof must not modify the stored price table at all: %+v", rp)
	}
	// The completion rate vanishes from the host's list while the input rate moves to $3/M; the
	// explicit refresh path runs against it. The merge keeps the fresh input — a moved rate must not
	// freeze — and copies only the missing output from the old row: {in:3, out:2}.
	mode.Store(1)
	if rf := exec(svc, "models.list", map[string]any{"provider": "incomplete", "refresh": true}); !rf.OK {
		t.Fatalf("explicit refresh on the incomplete catalog: %+v", rf)
	}
	if rp := row(); rp["in_per_mtok"].(float64) != 3 || rp["out_per_mtok"].(float64) != 2 || rp["source"] != "list" {
		t.Fatalf("the merge keeps the new input with the old known output: %+v", rp)
	}
	// An empty catalog answer erases nothing either: the old list and its rates stand.
	mode.Store(2)
	if rf := exec(svc, "models.list", map[string]any{"provider": "incomplete", "refresh": true}); !rf.OK {
		t.Fatalf("explicit refresh on the empty catalog: %+v", rf)
	}
	if rp := row(); rp["in_per_mtok"].(float64) != 3 || rp["out_per_mtok"].(float64) != 2 || rp["source"] != "list" {
		t.Fatalf("an empty catalog must not erase any rate: %+v", rp)
	}
}

// Finding 3 round-2 regression: providers.credentials re-validates expect_host inside the commit
// lock — an endpoint swapped after the secret handler's static check can never receive the preset's
// key. Positive cases: the explicit default port, a trailing slash and hostname case are the same
// endpoint.
func TestProvidersCredentialsExpectHostRevalidatedAtCommit(t *testing.T) {
	t.Parallel()
	svc := setupSvc(t)
	svc.SetEnvForTest(t, "OR_KEY", "k")
	mk := func(id, baseURL string) {
		applyDoc(t, svc, func(d *config.Document) {
			d.Providers[id] = config.Provider{Kind: config.KindOpenAI, BaseURL: baseURL}
		})
	}
	bound := func(id string) string {
		doc := out(t, svc, "config.document", nil)["document"].(map[string]any)
		p, _ := doc["providers"].(map[string]any)[id].(map[string]any)
		ref, _ := p["credential_ref"].(string)
		return ref
	}

	// The preset endpoint with the explicit default port, a trailing slash or a different hostname
	// case is still the preset endpoint: the binding commits.
	for i, baseURL := range []string{
		"https://openrouter.ai/api/v1",
		"https://openrouter.ai:443/api/v1",
		"https://openrouter.ai/api/v1/",
		"https://OpenRouter.AI/api/v1",
	} {
		id := "or-positive"
		mk(id, baseURL)
		r := exec(svc, "providers.credentials", map[string]any{"id": id, "credential_ref": "env:OR_KEY", "expect_host": "openrouter"})
		if !r.OK {
			t.Fatalf("case %d (%s): the same endpoint spelled differently must bind: %+v", i, baseURL, r)
		}
		if bound(id) != "env:OR_KEY" {
			t.Fatalf("case %d: bound ref: %q", i, bound(id))
		}
	}

	// The preset ID taken over by a custom endpoint: the commit-time check refuses and binds nothing.
	mk("or-swapped", "http://127.0.0.1:1/v1")
	r := exec(svc, "providers.credentials", map[string]any{"id": "or-swapped", "credential_ref": "env:OR_KEY", "expect_host": "openrouter"})
	if r.OK || r.Error == nil || r.Error.Code != errcode.ConfigConflict {
		t.Fatalf("a swapped endpoint is a conflict at commit, not a binding: %+v", r)
	}
	if bound("or-swapped") != "" {
		t.Fatalf("nothing may be bound on the mismatch: %q", bound("or-swapped"))
	}

	// A non-model provider can never satisfy a model preset assertion.
	applyDoc(t, svc, func(d *config.Document) {
		d.Providers["not-model"] = config.Provider{Kind: config.KindOpenMeteo}
	})
	r = exec(svc, "providers.credentials", map[string]any{"id": "not-model", "credential_ref": "env:OR_KEY", "expect_host": "openrouter"})
	if r.OK || r.Error == nil || r.Error.Code != errcode.ConfigConflict {
		t.Fatalf("a non-model kind never satisfies a model preset: %+v", r)
	}

	// Without expect_host nothing changes: named accounts bind by ID as before (no preset implied).
	r = exec(svc, "providers.credentials", map[string]any{"id": "or-swapped", "credential_ref": "env:OR_KEY"})
	if !r.OK || bound("or-swapped") != "env:OR_KEY" {
		t.Fatalf("the plain binding path is unchanged: %+v", r)
	}
}
