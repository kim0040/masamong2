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
)

// Finding 5 regression: a keyed catalog fetch that started before the key rotated must never publish
// its capabilities over what the new credential's catalog learned. The fixture blocks the old key's
// list answer advertising "reasons"; the key rotates at the same URL; the new key's list answers
// "does not reason"; only then is the old answer released. The shared capability cache must still say
// the new list's answer — the rejected old one overwriting it would also clear the production shapes
// learned with it.
func TestRotatedCatalogFlightDoesNotOverwriteCaps(t *testing.T) {
	t.Parallel()
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var armed, blocked atomic.Bool
	releaseAll := func() { once.Do(func() { close(release) }) }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/chat/completions") {
			w.WriteHeader(500)
			return
		}
		if !strings.HasSuffix(r.URL.Path, "/models") {
			w.WriteHeader(404)
			return
		}
		// Only the goroutine's fetch is held: arming happens after every background warm of the old
		// key's registry has settled, and once the key rotates nothing but that fetch still sends v1.
		if armed.Load() && r.Header.Get("Authorization") == "Bearer v1" && blocked.CompareAndSwap(false, true) {
			close(started)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
			// the old key's list answer, advertising the opposite of what the new key's list says
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"fixture/chat","object":"model","capabilities":{"reasoning":true}}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"fixture/chat","object":"model","capabilities":{"reasoning":false}}]}`))
	}))
	defer srv.Close()
	defer releaseAll() // before srv.Close's wait: a still-blocked handler must not hang the test
	svc := setupSvc(t)
	out(t, svc, "providers.add", map[string]any{"api": "compatible", "id": "rot", "base_url": srv.URL + "/v1"})
	svc.SetEnvForTest(t, "ROT_KEY", "v1")
	out(t, svc, "providers.credentials", map[string]any{"id": "rot", "credential_ref": "env:ROT_KEY"})
	out(t, svc, "models.select", map[string]any{"role": "response", "provider": "rot", "model": "fixture/chat"})

	// Let the registry's background price warm and any other startup list traffic finish before the
	// fixture arms, so the held request is the goroutine's own keyed fetch and no other's.
	if r := exec(svc, "models.list", map[string]any{"provider": "rot", "refresh": true}); !r.OK {
		t.Fatalf("settling browse: %+v", r)
	}
	time.Sleep(300 * time.Millisecond)
	armed.Store(true)
	first := make(chan action.Result, 1)
	go func() { first <- exec(svc, "models.list", map[string]any{"provider": "rot", "refresh": true}) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the first catalog fetch never reached the host")
	}
	// Rotate the key at the same URL under the same reference: the document is unchanged, but the
	// adapters are rebuilt and every flight of the old key's adapter is superseded.
	svc.SetEnvForTest(t, "ROT_KEY", "v2")
	out(t, svc, "providers.credentials", map[string]any{"id": "rot", "credential_ref": "env:ROT_KEY"})
	// The new key's catalog answers at once and publishes its capabilities.
	second := exec(svc, "models.list", map[string]any{"provider": "rot", "refresh": true})
	if !second.OK || second.Output["status"] != "ok" {
		t.Fatalf("the rotated fetch: %+v", second)
	}
	// Only now the old key's blocked answer is released; its result is rejected or stale, never published.
	releaseAll()
	select {
	case <-first:
		// the console result may be a conflict or a success; the shared evidence is what matters
	case <-time.After(5 * time.Second):
		t.Fatal("the first fetch never returned")
	}
	row := out(t, svc, "providers.list", nil)["model_reasoning"].(map[string]any)["rot/fixture/chat"].(map[string]any)
	if row["reasoning"] != false {
		t.Fatalf("the superseded catalog must not overwrite what the rotated key's list learned: %+v", row)
	}
	// And the effect is stable: reading the list again (a cache hit or a refetch) changes nothing.
	again := exec(svc, "models.list", map[string]any{"provider": "rot"})
	if !again.OK {
		t.Fatalf("re-browse: %+v", again)
	}
	row = out(t, svc, "providers.list", nil)["model_reasoning"].(map[string]any)["rot/fixture/chat"].(map[string]any)
	if row["reasoning"] != false {
		t.Fatalf("the rotated list's capabilities must hold: %+v", row)
	}
}
