package application_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"masamong/internal/action"
	"masamong/internal/config"
	"masamong/internal/errcode"
)

// Round-3 finding 1: one spend write failure latches. While the ledger cannot record, every later
// paid diagnostic of EITHER kind is refused before its POST — a readable-but-unwritable ledger must
// not turn the monthly cap into a sieve.
func TestPaidProbeStickySpendFailureRefusesLaterProbes(t *testing.T) {
	t.Parallel()
	var visionPosts, chatPosts atomic.Int32
	vsrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/chat/completions") {
			visionPosts.Add(1)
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
	defer vsrv.Close()
	csrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/chat/completions") {
			chatPosts.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{"message": map[string]any{"content": "ok"}, "finish_reason": "stop"}},
				"usage":   map[string]any{"prompt_tokens": 16, "completion_tokens": 1, "cost": 0.0001},
			})
			return
		}
		w.WriteHeader(404) // no model list: the key proof is the only evidence
	}))
	defer csrv.Close()

	svc := setupSvc(t)
	out(t, svc, "providers.add", map[string]any{"api": "compatible", "id": "vp", "base_url": vsrv.URL + "/v1"})
	svc.SetEnvForTest(t, "VP_KEY", "vp-key")
	out(t, svc, "providers.credentials", map[string]any{"id": "vp", "credential_ref": "env:VP_KEY"})
	out(t, svc, "providers.add", map[string]any{"api": "compatible", "id": "cp", "base_url": csrv.URL + "/v1"})
	svc.SetEnvForTest(t, "CP_KEY", "cp-key")
	out(t, svc, "providers.credentials", map[string]any{"id": "cp", "credential_ref": "env:CP_KEY"})
	applyDoc(t, svc, func(d *config.Document) {
		d.Limits.MonthlyBudgetUSD = "" // the write failure itself, not the cap gate
		d.Models["response"] = config.Model{Provider: "cp", Model: "cp-chat", PriceInPerMTok: 1, PriceOutPerMTok: 2}
	})
	exec(svc, "models.list", map[string]any{"provider": "vp"})

	// Reads keep answering; only the spend write fails — the hole the sticky flag closes.
	eng, err := svc.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Store.DB.DB.Exec(`CREATE TRIGGER block_spend_write BEFORE INSERT ON memory_spend BEGIN SELECT RAISE(FAIL, 'spend writes blocked'); END`); err != nil {
		t.Fatal(err)
	}

	r := exec(svc, "models.test_vision", map[string]any{"provider": "vp", "model": "priced-vision", "confirm_cost": true})
	if r.OK || r.Error == nil || r.Error.Code != errcode.IO {
		t.Fatalf("the first probe's settlement failure is the IO accounting error: %+v", r)
	}
	if visionPosts.Load() != 1 {
		t.Fatalf("the first request did happen: %d posts", visionPosts.Load())
	}

	// Every later paid diagnostic is refused before its POST, of either kind.
	r = exec(svc, "models.test_vision", map[string]any{"provider": "vp", "model": "priced-vision", "confirm_cost": true})
	if r.OK || r.Error == nil || r.Error.Code != errcode.IO || !strings.Contains(r.Error.Message, "restart") {
		t.Fatalf("the next vision probe is the latched refusal, not another attempt: %+v", r)
	}
	r = exec(svc, "providers.test", map[string]any{"id": "cp", "confirm_chat_model": "cp-chat"})
	if r.OK || r.Error == nil || r.Error.Code != errcode.IO {
		t.Fatalf("a confirmed chat proof is refused the same way: %+v", r)
	}
	if visionPosts.Load() != 1 || chatPosts.Load() != 0 {
		t.Fatalf("not one more request may be sent: vision %d, chat %d", visionPosts.Load(), chatPosts.Load())
	}
}

// Round-3 finding 1: the confirmed chat proof and the vision probe share one admission boundary —
// a probe of one kind in flight rejects the other kind immediately instead of both passing the same
// cap reading.
func TestPaidProbeAdmissionSharedAcrossKinds(t *testing.T) {
	t.Parallel()
	started := make(chan struct{})
	release := make(chan struct{})
	var chatPosts, visionPosts atomic.Int32
	csrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/chat/completions") {
			chatPosts.Add(1)
			close(started)
			<-release // the proof is in flight, holding the admission, until the test lets it finish
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{"message": map[string]any{"content": "ok"}, "finish_reason": "stop"}},
				"usage":   map[string]any{"prompt_tokens": 16, "completion_tokens": 1, "cost": 0.0001},
			})
			return
		}
		w.WriteHeader(404)
	}))
	defer csrv.Close()
	vsrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/chat/completions") {
			visionPosts.Add(1)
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
	defer vsrv.Close()

	svc := setupSvc(t)
	out(t, svc, "providers.add", map[string]any{"api": "compatible", "id": "cp", "base_url": csrv.URL + "/v1"})
	svc.SetEnvForTest(t, "CP_KEY", "cp-key")
	out(t, svc, "providers.credentials", map[string]any{"id": "cp", "credential_ref": "env:CP_KEY"})
	out(t, svc, "providers.add", map[string]any{"api": "compatible", "id": "vp", "base_url": vsrv.URL + "/v1"})
	svc.SetEnvForTest(t, "VP_KEY", "vp-key")
	out(t, svc, "providers.credentials", map[string]any{"id": "vp", "credential_ref": "env:VP_KEY"})
	applyDoc(t, svc, func(d *config.Document) {
		d.Limits.MonthlyBudgetUSD = ""
		d.Models["response"] = config.Model{Provider: "cp", Model: "cp-chat"}
	})
	exec(svc, "models.list", map[string]any{"provider": "vp"})

	proofDone := make(chan action.Result, 1)
	go func() {
		proofDone <- exec(svc, "providers.test", map[string]any{"id": "cp", "confirm_chat_model": "cp-chat"})
	}()
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("the confirmed proof never reached its request")
	}
	// The chat proof is inside its POST, holding the admission. A vision probe now is refused at once.
	r := exec(svc, "models.test_vision", map[string]any{"provider": "vp", "model": "priced-vision", "confirm_cost": true})
	if r.OK || r.Error == nil || r.Error.Code != errcode.ConfigConflict || !strings.Contains(r.Error.Message, "another paid test") {
		t.Fatalf("the concurrent vision probe is refused, not queued: %+v", r)
	}
	if visionPosts.Load() != 0 {
		t.Fatalf("the refused probe must not post, got %d", visionPosts.Load())
	}
	close(release)
	select {
	case res := <-proofDone:
		if !res.OK {
			t.Fatalf("the released proof finishes normally: %+v", res)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the proof did not finish after release")
	}

	// And the other way around: a vision probe in flight rejects a confirmed chat proof.
	started2 := make(chan struct{})
	release2 := make(chan struct{})
	vsrv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/chat/completions") {
			close(started2)
			<-release2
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
	defer vsrv2.Close()
	out(t, svc, "providers.add", map[string]any{"api": "compatible", "id": "vp2", "base_url": vsrv2.URL + "/v1"})
	svc.SetEnvForTest(t, "VP2_KEY", "vp2-key")
	out(t, svc, "providers.credentials", map[string]any{"id": "vp2", "credential_ref": "env:VP2_KEY"})
	exec(svc, "models.list", map[string]any{"provider": "vp2"})
	visionDone := make(chan action.Result, 1)
	go func() {
		visionDone <- exec(svc, "models.test_vision", map[string]any{"provider": "vp2", "model": "priced-vision", "confirm_cost": true})
	}()
	select {
	case <-started2:
	case <-time.After(10 * time.Second):
		t.Fatal("the vision probe never reached its request")
	}
	r = exec(svc, "providers.test", map[string]any{"id": "cp", "confirm_chat_model": "cp-chat"})
	if r.OK || r.Error == nil || r.Error.Code != errcode.ConfigConflict {
		t.Fatalf("the concurrent chat proof is refused, not queued: %+v", r)
	}
	if chatPosts.Load() != 1 {
		t.Fatalf("the refused proof must not post again, got %d", chatPosts.Load())
	}
	close(release2)
	select {
	case res := <-visionDone:
		if !res.OK {
			t.Fatalf("the released vision probe finishes normally: %+v", res)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the vision probe did not finish after release")
	}
}
