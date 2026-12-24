package application

import (
	"slices"
	"testing"
	"time"

	"masamong/internal/action"
	"masamong/internal/config"
	"masamong/internal/providers/openai"
)

// A key with less left than the month's budget still allows is a warning; a key about to run out is
// danger whatever the budget; a key with room says nothing.
func TestCreditAttention(t *testing.T) {
	t.Parallel()
	s, err := Open(t.TempDir(), nil, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	f := func(v float64) *float64 { return &v }
	s.credit.at = s.Clock.Now() // fresh: no background refresh
	s.credit.keys = map[string]openai.KeyCredit{"openrouter": {Limit: f(20), Remaining: f(8.5)}}
	if att := s.creditAttention(0.15, 15); len(att) != 1 || att[0].Key != "key_credit_low" || att[0].Severity != "warn" {
		t.Fatalf("8.50 left, 14.85 of budget: %+v", att)
	}
	if att := s.creditAttention(10, 15); len(att) != 0 {
		t.Fatalf("8.50 left, 5 of budget: %+v", att)
	}
	s.credit.keys["openrouter"] = openai.KeyCredit{Limit: f(20), Remaining: f(0.3)}
	if att := s.creditAttention(0, 0); len(att) != 1 || att[0].Key != "key_credit_out" || att[0].Severity != "danger" {
		t.Fatalf("0.30 left: %+v", att)
	}
	if att := s.creditAttention(0, 15); len(att) != 1 || att[0].Key != "key_credit_out" {
		t.Fatalf("0.30 left beats the budget rule: %+v", att)
	}
	s.credit.at = s.Clock.Now().Add(-time.Hour)
	_ = s.providerCredit() // stale: a refresh starts in the background and must not block or panic
}

// A failed read keeps the key's last figure for creditKeep; a key answering without a limit, or no
// longer configured, drops out.
func TestCreditStoreKeepsLastFigureOnError(t *testing.T) {
	t.Parallel()
	f := func(v float64) *float64 { return &v }
	var c creditCache
	t0 := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	c.store(map[string]creditRead{"or": {openai.KeyCredit{Limit: f(20), Remaining: f(8)}, true}, "gone": {openai.KeyCredit{Limit: f(5), Remaining: f(1)}, true}}, t0)
	c.store(map[string]creditRead{"or": {ok: false}}, t0.Add(30*time.Minute))
	if k, ok := c.keys["or"]; !ok || *k.Remaining != 8 || len(c.keys) != 1 {
		t.Fatalf("kept on error, removed provider dropped: %+v", c.keys)
	}
	c.store(map[string]creditRead{"or": {ok: false}}, t0.Add(61*time.Minute))
	if len(c.keys) != 0 {
		t.Fatalf("expires after creditKeep: %+v", c.keys)
	}
	c.store(map[string]creditRead{"or": {openai.KeyCredit{Limit: f(20), Remaining: f(8)}, true}}, t0.Add(2*time.Hour))
	c.store(map[string]creditRead{"or": {openai.KeyCredit{}, true}}, t0.Add(3*time.Hour))
	if k := c.keys["or"]; k.Limit != nil || c.running {
		t.Fatalf("limit removed: %+v", c.keys)
	}
}

// What a newcomer's key says before anything fails: nobody has bought credit for the account, or the key
// (the one OpenRouter made at sign-up) ends by itself soon. Keys without a limit of their own are not
// among the figures the usage page shows.
func TestAKeyWithoutCreditOrWithAnEndIsNamed(t *testing.T) {
	t.Parallel()
	s := privacyService(t)
	now := s.Clock.Now()
	att := func(k openai.KeyCredit) (keys []string) {
		s.credit.mu.Lock()
		s.credit.at, s.credit.keys = now, map[string]openai.KeyCredit{"openrouter": k}
		s.credit.mu.Unlock()
		for _, a := range s.creditAttention(0, 10) {
			keys = append(keys, a.Severity+" "+a.Key)
		}
		return keys
	}
	limit, left := 20.0, 0.2
	for _, c := range []struct {
		name string
		k    openai.KeyCredit
		want []string
	}{
		{"a paid account", openai.KeyCredit{}, nil},
		{"no credit bought", openai.KeyCredit{NeverPaid: true}, []string{"warn key_never_paid"}},
		{"ends in 13 days", openai.KeyCredit{Expires: now.Add(13 * 24 * time.Hour)}, []string{"warn key_expires"}},
		{"ends in 15 days", openai.KeyCredit{Expires: now.Add(15 * 24 * time.Hour)}, nil},
		{"ended: the refused key says so itself", openai.KeyCredit{Expires: now.Add(-time.Hour)}, nil},
		{"both, and nearly used up", openai.KeyCredit{NeverPaid: true, Expires: now.Add(time.Hour), Limit: &limit, Remaining: &left},
			[]string{"warn key_never_paid", "warn key_expires", "danger key_credit_out"}},
	} {
		if got := att(c.k); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	att(openai.KeyCredit{NeverPaid: true})
	if shown := s.providerCredit(); len(shown) != 0 {
		t.Errorf("a key without a limit has no figure to show: %v", shown)
	}
	s.mutateConfig(action.Request{}, func(d *config.Document) error {
		p := d.Providers["openrouter"]
		p.ByokOnly = map[string]string{"anthropic": "anthropic"}
		d.Providers["openrouter"] = p
		return nil
	})
	if got := att(openai.KeyCredit{NeverPaid: true}); len(got) != 1 {
		t.Errorf("one company's models run on the operator's own key, the others still need credit: %v", got)
	}
	s.mutateConfig(action.Request{}, func(d *config.Document) error {
		for role := range d.Models {
			d.Models[role] = config.Model{Provider: "openrouter", Model: "anthropic/some-model"}
		}
		return nil
	})
	if got := att(openai.KeyCredit{NeverPaid: true}); len(got) != 0 {
		t.Errorf("every model runs on the operator's own key: %v", got)
	}
}
