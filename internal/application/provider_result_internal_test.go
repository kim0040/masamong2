package application

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"masamong/internal/action"
	"masamong/internal/errcode"
	"masamong/internal/i18n"
	"masamong/internal/providers"
	"masamong/internal/providers/openai"
	"masamong/internal/providers/websearch"
)

// providerResultService is the bare service both providerResult tests use: only the i18n catalog
// is real, so the construction stays a single auditable site.
func providerResultService() *Service { return &Service{I18n: i18n.New()} }

// The console action for a provider failure shows the error's class and HTTP status, never the
// service's own words or the address it was sent to: either can repeat the key back.
func TestProviderResultShowsClassAndStatusOnly(t *testing.T) {
	t.Parallel()
	const serviceWords = "service-says the key was refused"
	refuse := func(status int) (*httptest.Server, error) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"message":"` + serviceWords + `"}`))
		}))
		c := providers.NewClient(5*time.Second, nil)
		c.MaxRetries = 0
		var creds credentialStandIns
		creds.setForTest(t, "PR_KEY", "synthetic-provider-key-0123456789")
		cred, _ := creds.resolve("env:PR_KEY")
		searcher, err := websearch.New("tavily", c, srv.URL, cred)
		if err != nil {
			srv.Close()
			t.Fatal(err)
		}
		_, aerr := searcher.Search(context.Background(), websearch.Query{Text: "q", Max: 1})
		return srv, aerr
	}
	s := providerResultService()
	assert := func(name string, err error, srv *httptest.Server, code string, status int) {
		t.Helper()
		defer srv.Close()
		res := s.providerResult(action.Request{Locale: "en"}, "tavily", err)
		if res.OK || res.Error.Code != code || res.Error.Args["status"] != status {
			t.Fatalf("%s: the error keeps its class and HTTP status, got %+v", name, res.Error)
		}
		raw, _ := json.Marshal(res.Error)
		for _, leak := range []string{serviceWords, srv.URL, "synthetic-provider-key", `"url"`, `"detail"`} {
			if strings.Contains(string(raw), leak) {
				t.Fatalf("%s: the console action carries %q: %s", name, leak, raw)
			}
		}
	}
	srv, err := refuse(401)
	assert("refused key", err, srv, errcode.ProviderRejected, 401)
	srv, err = refuse(500)
	assert("server error", err, srv, errcode.ProviderUnavailable, 500)

	// a typed service error keeps its HTTP status and shows neither its type nor its code: both are
	// the service's own words. A 503 is the host's own failure, never a key rejection.
	res := s.providerResult(action.Request{Locale: "en"}, "openai", &openai.APIError{Status: 503, Type: "service-type", Code: "service-code", Message: serviceWords})
	if res.OK || res.Error.Code != errcode.ProviderUnavailable || res.Error.Args["status"] != 503 || !res.Error.Retryable {
		t.Fatalf("a 503 typed error is unavailable-and-retryable, not a rejected key: %+v", res.Error)
	}
	raw, _ := json.Marshal(res.Error)
	for _, leak := range []string{serviceWords, "service-type", "service-code"} {
		if strings.Contains(string(raw), leak) {
			t.Fatalf("the console action carries %q: %s", leak, raw)
		}
	}
}

// Only the host's transient failure classes (5xx, timeout) leave the baseline mapping: every other
// typed APIError — a bad request, an unknown model, quota, a rate limit, an auth or permission
// rejection — stays the rejected answer 70eaa789 gave.
func TestProviderResultAPIErrorMapping(t *testing.T) {
	t.Parallel()
	s := providerResultService()
	cases := []struct {
		status    int
		code      string
		retryable bool
	}{
		{400, errcode.ProviderRejected, false},
		{401, errcode.ProviderRejected, false},
		{402, errcode.ProviderRejected, false},
		{403, errcode.ProviderRejected, false},
		{404, errcode.ProviderRejected, false},
		{422, errcode.ProviderRejected, false},
		{429, errcode.ProviderRejected, false},
		{500, errcode.ProviderUnavailable, true},
		{503, errcode.ProviderUnavailable, true},
	}
	for _, c := range cases {
		err := &openai.APIError{Status: c.status, Type: "fixture", Message: "fixture"}
		res := s.providerResult(action.Request{Locale: "en"}, "openai", err)
		if res.OK || res.Error.Code != c.code || res.Error.Retryable != c.retryable {
			t.Fatalf("status %d: got code %s retryable %v, want %s/%v", c.status, res.Error.Code, res.Error.Retryable, c.code, c.retryable)
		}
		if res.Error.Args["status"] != c.status {
			t.Fatalf("status %d: the HTTP status is kept in args: %+v", c.status, res.Error.Args)
		}
	}
}
