package application_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image/png"
	"io"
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

func visionAnswerColors(t *testing.T, raw []byte) string {
	t.Helper()
	var body struct {
		Messages []struct {
			Content []struct {
				Type     string `json:"type"`
				ImageURL struct {
					URL string `json:"url"`
				} `json:"image_url"`
			} `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(raw, &body); err != nil || len(body.Messages) == 0 {
		t.Fatalf("probe body: %v", err)
	}
	var dataURL string
	for _, part := range body.Messages[0].Content {
		if part.Type == "image_url" {
			dataURL = part.ImageURL.URL
		}
	}
	if !strings.HasPrefix(dataURL, "data:image/png;base64,") {
		t.Fatalf("the probe did not send an inline png: %q", dataURL)
	}
	rawPNG, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(dataURL, "data:image/png;base64,"))
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(rawPNG))
	if err != nil {
		t.Fatal(err)
	}
	colors := make([]string, 4)
	for stripe, y := range []int{16, 48, 80, 112} {
		r, g, b, _ := img.At(64, y).RGBA()
		switch {
		case r > 50000 && g < 15000:
			colors[stripe] = "red"
		case g > 30000 && r < 15000:
			colors[stripe] = "green"
		case b > 40000:
			colors[stripe] = "blue"
		default:
			colors[stripe] = "yellow"
		}
	}
	return strings.Join(colors, " ")
}

func TestModelVisionProbeRecognizedAndLeavesConfigAlone(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			_, _ = w.Write([]byte(`{"object":"list","data":[]}`))
			return
		}
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer vp-key" {
			t.Errorf("unexpected request %s auth %q", r.URL.Path, r.Header.Get("Authorization"))
			return
		}
		calls.Add(1)
		raw, _ := io.ReadAll(r.Body)
		colors := visionAnswerColors(t, raw)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": colors + "."}, "finish_reason": "stop"}},
			"usage":   map[string]any{"prompt_tokens": 20, "completion_tokens": 1, "cost": 0.000123},
		})
	}))
	defer srv.Close()
	svc := setupSvc(t)
	if r := exec(svc, "providers.add", map[string]any{"api": "compatible", "id": "vp", "base_url": srv.URL + "/v1"}); !r.OK {
		t.Fatalf("add provider: %+v", r)
	}
	svc.SetEnvForTest(t, "VP_KEY", "vp-key")
	out(t, svc, "providers.credentials", map[string]any{"id": "vp", "credential_ref": "env:VP_KEY"})
	applyDoc(t, svc, func(d *config.Document) { d.Limits.MonthlyBudgetUSD = "" }) // probe mechanics, not cap accounting
	before := out(t, svc, "config.document", nil)["document"].(map[string]any)["models"]

	// Opt-in is mandatory and no request is made without it.
	r := exec(svc, "models.test_vision", map[string]any{"provider": "vp", "model": "vision-model"})
	if r.OK || r.Error == nil || r.Error.Code != errcode.InvalidInput || calls.Load() != 0 {
		t.Fatalf("confirm_cost refusal: %+v calls=%d", r, calls.Load())
	}

	r = exec(svc, "models.test_vision", map[string]any{"provider": "vp", "model": "vision-model", "confirm_cost": true})
	if !r.OK || r.Output["status"] != "recognized" || r.Output["provider"] != "vp" || r.Output["model"] != "vision-model" {
		t.Fatalf("probe result: %+v", r)
	}
	if _, raw := r.Output["reply"]; raw {
		t.Fatalf("raw model replies are never emitted: %+v", r.Output)
	}
	if calls.Load() != 1 {
		t.Fatalf("one probe call, got %d", calls.Load())
	}
	if cost, ok := r.Output["cost_usd"].(float64); !ok || cost != 0.000123 {
		t.Fatalf("the provider-reported probe cost is returned exactly once: %+v", r.Output)
	}
	usage := exec(svc, "usage.period", map[string]any{"period": "30d"})
	if !usage.OK || usage.Output["spend_usd"].(map[string]float64)["vision_probe"] != 0.000123 || usage.Output["spend_calls"].(map[string]int)["vision_probe"] != 1 {
		t.Fatalf("the positive probe cost must be counted in Usage: %+v", usage)
	}
	after := out(t, svc, "config.document", nil)["document"].(map[string]any)["models"]
	beforeRaw, _ := json.Marshal(before)
	afterRaw, _ := json.Marshal(after)
	if !bytes.Equal(beforeRaw, afterRaw) {
		t.Fatalf("a diagnostic changed role config: before %s after %s", beforeRaw, afterRaw)
	}
}

func TestModelVisionProbeDoesNotRetryServerFailure(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			_, _ = w.Write([]byte(`{"object":"list","data":[]}`))
			return
		}
		calls.Add(1)
		w.WriteHeader(500)
		_, _ = w.Write([]byte(`{"error":{"message":"backend failed","code":500}}`))
	}))
	defer srv.Close()
	svc := setupSvc(t)
	out(t, svc, "providers.add", map[string]any{"api": "compatible", "id": "vp", "base_url": srv.URL + "/v1"})
	svc.SetEnvForTest(t, "VP_KEY", "vp-key")
	out(t, svc, "providers.credentials", map[string]any{"id": "vp", "credential_ref": "env:VP_KEY"})
	applyDoc(t, svc, func(d *config.Document) { d.Limits.MonthlyBudgetUSD = "" }) // probe mechanics, not cap accounting
	r := exec(svc, "models.test_vision", map[string]any{"provider": "vp", "model": "vision-model", "confirm_cost": true})
	if r.OK {
		t.Fatalf("a 500 probe is an error result: %+v", r)
	}
	if calls.Load() != 1 {
		t.Fatalf("the copied probe client must not retry a chargeable request: %d calls", calls.Load())
	}
}

func TestModelVisionProbeMonthlyBudgetCapSendsNoRequest(t *testing.T) {
	t.Parallel()
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/chat/completions" {
			posts.Add(1)
		}
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer srv.Close()
	svc := setupSvc(t)
	out(t, svc, "providers.add", map[string]any{"api": "compatible", "id": "vp", "base_url": srv.URL + "/v1"})
	svc.SetEnvForTest(t, "VP_KEY", "vp-key")
	out(t, svc, "providers.credentials", map[string]any{"id": "vp", "credential_ref": "env:VP_KEY"})
	applyDoc(t, svc, func(d *config.Document) { d.Limits.MonthlyBudgetUSD = "0.01" })
	eng, err := svc.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.Store.AddSpend("chat", 1, 1); err != nil {
		t.Fatal(err)
	}
	r := exec(svc, "models.test_vision", map[string]any{"provider": "vp", "model": "vision-model", "confirm_cost": true})
	if r.OK || r.Error == nil || r.Error.Code != errcode.BudgetExceeded {
		t.Fatalf("a probe at the monthly budget cap must stop before the provider: %+v", r)
	}
	if posts.Load() != 0 {
		t.Fatalf("the capped probe sent %d paid POSTs", posts.Load())
	}
}

func TestModelVisionProbePracticeFailsClosed(t *testing.T) {
	t.Parallel()
	svc := practiceSvc(t)
	r := exec(svc, "models.test_vision", map[string]any{"provider": "practice", "model": "practice", "confirm_cost": true})
	if r.OK || r.Error == nil || r.Error.MessageKey != "practice.blocked" {
		t.Fatalf("practice mode must fail closed before any provider call: %+v", r)
	}
}

func TestModelVisionProbeUnderCapRequiresAccountablePrice(t *testing.T) {
	t.Parallel()
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/chat/completions" {
			posts.Add(1)
			// billable usage, but no usage.cost and the model is not in any list: nothing can price it
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{"message": map[string]any{"content": "red red red red"}, "finish_reason": "stop"}},
				"usage":   map[string]any{"prompt_tokens": 20, "completion_tokens": 5},
			})
			return
		}
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer srv.Close()
	svc := setupSvc(t)
	out(t, svc, "providers.add", map[string]any{"api": "compatible", "id": "vp", "base_url": srv.URL + "/v1"})
	svc.SetEnvForTest(t, "VP_KEY", "vp-key")
	out(t, svc, "providers.credentials", map[string]any{"id": "vp", "credential_ref": "env:VP_KEY"})
	applyDoc(t, svc, func(d *config.Document) { d.Limits.MonthlyBudgetUSD = "5" })
	for i := range 2 {
		r := exec(svc, "models.test_vision", map[string]any{"provider": "vp", "model": "unlisted-vision", "confirm_cost": true})
		if r.OK {
			t.Fatalf("probe %d under a cap without a known price must be refused: %+v", i+1, r)
		}
	}
	if posts.Load() != 0 {
		t.Fatalf("both probes refused before any POST, got %d", posts.Load())
	}
}

func TestModelVisionProbeSpendLookupFailureSendsNoRequest(t *testing.T) {
	t.Parallel()
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/chat/completions" {
			posts.Add(1)
		}
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer srv.Close()
	svc := setupSvc(t)
	out(t, svc, "providers.add", map[string]any{"api": "compatible", "id": "vp", "base_url": srv.URL + "/v1"})
	svc.SetEnvForTest(t, "VP_KEY", "vp-key")
	out(t, svc, "providers.credentials", map[string]any{"id": "vp", "credential_ref": "env:VP_KEY"})
	applyDoc(t, svc, func(d *config.Document) { d.Limits.MonthlyBudgetUSD = "5" })
	eng, err := svc.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.Store.DB.Reader().Close(); err != nil {
		t.Fatal(err)
	}
	r := exec(svc, "models.test_vision", map[string]any{"provider": "vp", "model": "vision-model", "confirm_cost": true})
	if r.OK {
		t.Fatalf("a probe that cannot check the month's spend must not run: %+v", r)
	}
	if posts.Load() != 0 {
		t.Fatalf("the spend-blind probe sent %d POSTs", posts.Load())
	}
}

func TestModelVisionProbeConcurrentSecondRejected(t *testing.T) {
	t.Parallel()
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/chat/completions" {
			select {
			case <-started:
			default:
				close(started)
			}
			<-release
			raw, _ := io.ReadAll(r.Body)
			colors := visionAnswerColors(t, raw)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{"message": map[string]any{"content": colors}, "finish_reason": "stop"}},
				"usage":   map[string]any{"prompt_tokens": 5, "completion_tokens": 1, "cost": 0.0001},
			})
			return
		}
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer srv.Close()
	defer once.Do(func() { close(release) })
	svc := setupSvc(t)
	out(t, svc, "providers.add", map[string]any{"api": "compatible", "id": "vp", "base_url": srv.URL + "/v1"})
	svc.SetEnvForTest(t, "VP_KEY", "vp-key")
	out(t, svc, "providers.credentials", map[string]any{"id": "vp", "credential_ref": "env:VP_KEY"})
	applyDoc(t, svc, func(d *config.Document) { d.Limits.MonthlyBudgetUSD = "" }) // serialization, not cap accounting
	done := make(chan action.Result, 1)
	go func() {
		done <- exec(svc, "models.test_vision", map[string]any{"provider": "vp", "model": "vision-model", "confirm_cost": true})
	}()
	select {
	case <-started:
	case r1 := <-done:
		t.Fatalf("the first probe finished before reaching the host: ok=%v err=%+v out=%+v", r1.OK, r1.Error, r1.Output)
	case <-time.After(5 * time.Second):
		t.Fatal("the first probe never reached the host")
	}
	// While the first probe holds the serialization lock, the second is refused immediately rather than queued.
	r2 := exec(svc, "models.test_vision", map[string]any{"provider": "vp", "model": "vision-model", "confirm_cost": true})
	if r2.OK {
		t.Fatalf("a concurrent probe must be rejected, not queued: %+v", r2)
	}
	once.Do(func() { close(release) })
	select {
	case r1 := <-done:
		if !r1.OK || r1.Output["status"] != "recognized" {
			t.Fatalf("the first probe completes normally: %+v", r1)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the first probe never returned")
	}
}

func TestModelVisionProbePricedModelWithoutProviderCostAccountsTokens(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/chat/completions" {
			calls.Add(1)
			raw, _ := io.ReadAll(r.Body)
			colors := visionAnswerColors(t, raw)
			// billable usage but no usage.cost: the known catalog price must account the probe
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{"message": map[string]any{"content": colors}, "finish_reason": "stop"}},
				"usage":   map[string]any{"prompt_tokens": 1000, "completion_tokens": 100},
			})
			return
		}
		// the model list carries complete prices: $1/M in, $2/M out
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"priced-vision","object":"model","pricing":{"prompt":"0.000001","completion":"0.000002","currency":"USD"}}]}`))
	}))
	defer srv.Close()
	svc := setupSvc(t)
	out(t, svc, "providers.add", map[string]any{"api": "compatible", "id": "vp", "base_url": srv.URL + "/v1"})
	svc.SetEnvForTest(t, "VP_KEY", "vp-key")
	out(t, svc, "providers.credentials", map[string]any{"id": "vp", "credential_ref": "env:VP_KEY"})
	applyDoc(t, svc, func(d *config.Document) { d.Limits.MonthlyBudgetUSD = "5" })
	exec(svc, "models.list", map[string]any{"provider": "vp"}) // warm the priced list
	r := exec(svc, "models.test_vision", map[string]any{"provider": "vp", "model": "priced-vision", "confirm_cost": true})
	if !r.OK || r.Output["status"] != "recognized" {
		t.Fatalf("a priced model is accountable under the cap: %+v", r)
	}
	usage := exec(svc, "usage.period", map[string]any{"period": "30d"})
	got := usage.Output["spend_usd"].(map[string]float64)["vision_probe"]
	// 1000 in at $1/M + 100 out at $2/M = 0.001 + 0.0002 = 0.0012; never a silent zero
	if got < 0.001 || got > 0.002 {
		t.Fatalf("the token-priced probe cost must reach the ledger, got %v (%+v)", got, usage.Output["spend_usd"])
	}
}

// Finding 2 round-2 regression: a correct answer without any usage still settles — the conservative
// charge of the captured basis — so under a cap the second probe is refused once the first charge
// reaches it. Two confirmed probes can no longer both bill while local spend stays zero.
func TestModelVisionProbeWithoutUsageChargesConservativeEstimate(t *testing.T) {
	t.Parallel()
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/chat/completions" {
			posts.Add(1)
			raw, _ := io.ReadAll(r.Body)
			colors := visionAnswerColors(t, raw)
			// a valid correct answer with NO usage object at all: nothing reports the cost
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{"message": map[string]any{"content": colors}, "finish_reason": "stop"}},
			})
			return
		}
		// $10/M in, $20/M out: the conservative charge is 2000×1e-5 + 64×2e-5 = 0.02128
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"priced-vision","object":"model","pricing":{"prompt":"0.00001","completion":"0.00002","currency":"USD"}}]}`))
	}))
	defer srv.Close()
	svc := setupSvc(t)
	out(t, svc, "providers.add", map[string]any{"api": "compatible", "id": "vp", "base_url": srv.URL + "/v1"})
	svc.SetEnvForTest(t, "VP_KEY", "vp-key")
	out(t, svc, "providers.credentials", map[string]any{"id": "vp", "credential_ref": "env:VP_KEY"})
	applyDoc(t, svc, func(d *config.Document) { d.Limits.MonthlyBudgetUSD = "0.02" })
	exec(svc, "models.list", map[string]any{"provider": "vp"}) // warm the priced list
	r := exec(svc, "models.test_vision", map[string]any{"provider": "vp", "model": "priced-vision", "confirm_cost": true})
	if !r.OK || r.Output["status"] != "recognized" {
		t.Fatalf("the first no-usage probe answers: %+v", r)
	}
	if posts.Load() != 1 {
		t.Fatalf("one POST, got %d", posts.Load())
	}
	usage := exec(svc, "usage.period", map[string]any{"period": "30d"})
	got := usage.Output["spend_usd"].(map[string]float64)["vision_probe"]
	if got < 0.02 || got > 0.022 {
		t.Fatalf("the conservative charge must reach the ledger (never $0), got %v", got)
	}
	// 0.02128 >= the 0.02 cap: the second confirmed probe is refused before any request.
	r = exec(svc, "models.test_vision", map[string]any{"provider": "vp", "model": "priced-vision", "confirm_cost": true})
	if r.OK || r.Error == nil || r.Error.Code != errcode.BudgetExceeded {
		t.Fatalf("the second probe hits the cap the first charge created: %+v", r)
	}
	if posts.Load() != 1 {
		t.Fatalf("the refused probe must not post, got %d", posts.Load())
	}
}

// Finding 2 round-2 regression, write path: the spend write failing after the request was sent fails
// the action with an accounting error — never a success whose spend is missing, never a silent log.
func TestModelVisionProbeSpendWriteFailureFailsTheAction(t *testing.T) {
	t.Parallel()
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/chat/completions" {
			posts.Add(1)
			raw, _ := io.ReadAll(r.Body)
			colors := visionAnswerColors(t, raw)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{"message": map[string]any{"content": colors}, "finish_reason": "stop"}},
				"usage":   map[string]any{"prompt_tokens": 20, "completion_tokens": 1, "cost": 0.0001},
			})
			return
		}
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"priced-vision","object":"model","pricing":{"prompt":"0.00001","completion":"0.00002","currency":"USD"}}]}`))
	}))
	defer srv.Close()
	svc := setupSvc(t)
	out(t, svc, "providers.add", map[string]any{"api": "compatible", "id": "vp", "base_url": srv.URL + "/v1"})
	svc.SetEnvForTest(t, "VP_KEY", "vp-key")
	out(t, svc, "providers.credentials", map[string]any{"id": "vp", "credential_ref": "env:VP_KEY"})
	applyDoc(t, svc, func(d *config.Document) { d.Limits.MonthlyBudgetUSD = "" }) // write failure, not the cap gate
	exec(svc, "models.list", map[string]any{"provider": "vp"})
	eng, err := svc.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	// The reader keeps answering (no cap gate involved); the writer is what the settlement needs.
	if err := eng.Store.DB.DB.Close(); err != nil {
		t.Fatal(err)
	}
	r := exec(svc, "models.test_vision", map[string]any{"provider": "vp", "model": "priced-vision", "confirm_cost": true})
	if r.OK {
		t.Fatalf("a probe whose spend is not recorded is never a success: %+v", r)
	}
	if r.Error == nil || r.Error.Code != errcode.IO {
		t.Fatalf("the accounting failure is an IO-class error: %+v", r.Error)
	}
	if r.Error.Args["accounting_error"] != true {
		t.Fatalf("the failure is marked as the accounting failure it is: %+v", r.Error.Args)
	}
	if posts.Load() != 1 {
		t.Fatalf("the request did happen — that is the point of the error: %d posts", posts.Load())
	}
}
