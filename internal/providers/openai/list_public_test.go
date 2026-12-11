package openai

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"masamong/internal/providers"
)

// The credentialless proof must ask exactly the normalized list route the keyed list used; only an
// explicit auth rejection proves key protection.
func TestListIsPublicUsesNormalizedListRoute(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		api      API
		base     string
		wantPath string
		wantQ    string
	}{
		"compatible detail": {APICompatible, "/v1", "/v1/models", "detailed=true"},
		"anthropic limit":   {APIAnthropic, "/anthropic", "/anthropic/v1/models", "limit=1000"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.URL.Path != tc.wantPath || r.URL.RawQuery != tc.wantQ {
					t.Errorf("credentialless proof route %s?%s, want %s?%s", r.URL.Path, r.URL.RawQuery, tc.wantPath, tc.wantQ)
				}
				if r.Header.Get("Authorization") != "" || r.Header.Get("x-api-key") != "" {
					t.Errorf("credentialless proof carried a credential: authorization=%q x-api-key=%q", r.Header.Get("Authorization"), r.Header.Get("x-api-key"))
				}
				if tc.api == APIAnthropic && r.Header.Get("anthropic-version") == "" {
					t.Error("Anthropic's required version header missing")
				}
				w.WriteHeader(401)
				_, _ = w.Write([]byte(`{"error":{"message":"authentication required","code":401}}`))
			}))
			defer srv.Close()
			client := providers.NewClient(2*time.Second, nil)
			client.MaxRetries = 0
			a := New(client, srv.URL+tc.base, providers.Offline())
			a.API = tc.api
			public, err := a.ListIsPublic(context.Background())
			if err != nil || public {
				t.Fatalf("explicit auth rejection is key-protected, not public/inconclusive: public=%v err=%v", public, err)
			}
			if calls.Load() != 1 {
				t.Fatalf("one credentialless list request, got %d", calls.Load())
			}
		})
	}
}

func TestListIsPublicNetworkFailureIsInconclusive(t *testing.T) {
	t.Parallel()
	client := providers.NewClient(20*time.Millisecond, nil)
	client.MaxRetries = 0
	a := New(client, "http://127.0.0.1:1/v1", providers.Offline())
	a.API = APICompatible
	public, err := a.ListIsPublic(context.Background())
	if err == nil || public {
		t.Fatalf("a network failure must not prove either public or key-protected: public=%v err=%v", public, err)
	}
	if errors.Is(err, ErrAuth) {
		t.Fatalf("a network failure is not an auth rejection: %v", err)
	}
}
