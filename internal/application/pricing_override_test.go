package application

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"masamong/internal/action"
	"masamong/internal/clock"
	"masamong/internal/providers/openai"
)

func TestConditionalPricingOverridesPersistAndApplyPerRequest(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	openReadyService := func() *Service {
		t.Helper()
		svc, err := Open(root, nil, false)
		if err != nil {
			t.Fatal(err)
		}
		input, _ := json.Marshal(map[string]any{"instance": "pricing-override-test"})
		if res := svc.Execute(context.Background(), action.Request{Action: "setup.resume", Input: input, Locale: "en"}); !res.OK {
			t.Fatalf("setup: %+v", res)
		}
		return svc
	}
	first := openReadyService()
	raw := []byte(`{"data":[{"id":"tier-model","pricing":{"prompt":"0.000001","completion":"0.000002","input_cache_read":"0.0000001","overrides":[` +
		`{"min_prompt_tokens":200000,"prompt":"0.000002","completion":"0.000004","input_cache_read":"0.0000002"},` +
		`{"min_prompt_tokens":200000,"completion":"0.000005"}]}}]}`)
	models, err := openai.ParseModels("application/json", raw)
	if err != nil || len(models) != 1 {
		t.Fatalf("parse model prices: %+v %v", models, err)
	}
	first.storePrices("test-provider", models)
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	svc := openReadyService() // proves the conditional entries survive the persisted price list.
	t.Cleanup(func() { _ = svc.Close() })
	at := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	price := svc.contextPricer("test-provider")
	in, out, cached, ok := price("tier-model", 200000, at)
	if !ok || in != 1e-6 || out != 2e-6 || cached != 0.1e-6 {
		t.Fatalf("at threshold should use base rates: %g %g %g ok=%v", in, out, cached, ok)
	}
	in, out, cached, ok = price("tier-model", 200001, at)
	if !ok || in != 2e-6 || out != 5e-6 || cached != 0.2e-6 {
		t.Fatalf("above threshold should apply ordered per-key overrides: %g %g %g ok=%v", in, out, cached, ok)
	}
	conservativeIn, conservativeOut, ok := svc.pricer("test-provider")("tier-model")
	if !ok || conservativeIn != 2e-6 || conservativeOut != 5e-6 {
		t.Fatalf("context-free estimate should use the conservative listed bound: %g %g %v", conservativeIn, conservativeOut, ok)
	}
}

// OpenGateway's prices are scheduled promotions that end at pricing.until: the list is read again then,
// not up to a day later; a list without an end keeps the daily refresh.
func TestPriceListStaleAtListedPriceEnd(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	fetched := now.Add(-time.Hour).Format(time.RFC3339)
	ends := &priceList{FetchedAt: fetched, Until: now.Add(time.Hour).Format(time.RFC3339)}
	if ends.stale(now) || !ends.stale(now.Add(time.Hour)) {
		t.Fatal("stale from the listed end on")
	}
	daily := &priceList{FetchedAt: fetched}
	if daily.stale(now) || !daily.stale(now.Add(24*time.Hour)) {
		t.Fatal("a list without an end lasts a day")
	}
	// Sonnet 19: a host whose list always ends a promotion a few minutes ahead is not read again after
	// every end: at most once an hour (priceListMinAge)
	rolling := &priceList{FetchedAt: now.Add(-10 * time.Minute).Format(time.RFC3339), Until: now.Add(-5 * time.Minute).Format(time.RFC3339)}
	if rolling.stale(now) || !rolling.stale(now.Add(50*time.Minute)) {
		t.Fatal("an ended price is read again, but not within an hour of the last read")
	}
	// storePrices keeps the first end still ahead
	s := &Service{Clock: clock.Fixed{T: now}}
	s.storePrices("og", []openai.Model{
		{ID: "a", PromptPrice: "0.000001", PriceUntil: now.Add(48 * time.Hour)},
		{ID: "b", PromptPrice: "0.000001", PriceUntil: now.Add(6 * time.Hour)},
		{ID: "c", PromptPrice: "0.000001", PriceUntil: now.Add(-time.Hour)},
	})
	if l := s.prices().lists["og"]; l == nil || l.Until != now.Add(6*time.Hour).Format(time.RFC3339) {
		t.Fatalf("stored list %+v", l)
	}
}

// A promotional rate kept from the old list (its new row lost every price) keeps the promotion's end, so
// the list is read again when the promotion runs out rather than at the next daily refresh.
func TestKeptPromotionalRateKeepsItsEnd(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	s := &Service{Clock: clock.Fixed{T: now}}
	end := now.Add(6 * time.Hour)
	s.storePrices("og", []openai.Model{{ID: "a", PromptPrice: "0.000001", CompletionPrice: "0.000002", PriceUntil: end}})
	for name, second := range map[string][]openai.Model{
		"row lost its prices":  {{ID: "a"}, {ID: "b", PromptPrice: "0.000003", CompletionPrice: "0.000004"}},
		"row lost its output":  {{ID: "a", PromptPrice: "0.000005"}, {ID: "b", PromptPrice: "0.000003", CompletionPrice: "0.000004"}},
		"later end of its own": {{ID: "a"}, {ID: "b", PromptPrice: "0.000003", CompletionPrice: "0.000004", PriceUntil: now.Add(48 * time.Hour)}},
	} {
		s.storePrices("og", second)
		l := s.prices().lists["og"]
		if l == nil || l.Until != end.Format(time.RFC3339) {
			t.Fatalf("%s: stored list %+v", name, l)
		}
		if _, ok := l.Models["a"]; !ok {
			t.Fatalf("%s: the old row was not kept: %+v", name, l)
		}
		s.storePrices("og", []openai.Model{{ID: "a", PromptPrice: "0.000001", CompletionPrice: "0.000002", PriceUntil: end}})
	}
	// a new list that replaces every old row whole sets its own end
	s.storePrices("og", []openai.Model{{ID: "a", PromptPrice: "0.000001", CompletionPrice: "0.000002"}})
	if l := s.prices().lists["og"]; l.Until != "" {
		t.Fatalf("a fully priced list kept the old end: %+v", l)
	}
}
