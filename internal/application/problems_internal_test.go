package application

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"masamong/internal/action"
	"masamong/internal/config"
	"masamong/internal/fsutil"
	"masamong/internal/providers"
	"masamong/internal/providers/websearch"
)

// Before the first setup there is nothing to judge, and "all clear" would be wrong.
func TestTheFirstProblemIsAMissingSetup(t *testing.T) {
	s, err := Open(t.TempDir(), nil, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	h := s.Health(context.Background(), "ko")
	if len(h.Problems) != 1 || h.Problems[0].Key != "setup" || h.Problems[0].Label != "긴급" || !strings.Contains(h.Problems[0].Text, "처음 설정을 하지 않았습니다") {
		t.Fatalf("problems: %+v", h.Problems)
	}
}

// The doctor and the emergency page say what is wrong as sentences, the worst first: the dashboard's rules in the
// console's words, and what only the doctor finds. Nothing is said twice.
func TestProblemsAreSentencesTheWorstFirst(t *testing.T) {
	s := privacyService(t)
	ctx := context.Background()
	awayConfig(t, s, func(d *config.Document) {
		d.I18n.Timezone = "Asia/Nowhere"
		d.Limits.MonthlyBudgetUSD = "10"
	})
	if err := s.kvSet("restore:last", RestoreResult{Name: "backup-x", At: s.Clock.Now().UTC().Format("2006-01-02T15:04:05Z07:00"), RollbackOK: true, Safety: "backup-y"}); err != nil {
		t.Fatal(err)
	}
	res := s.Execute(ctx, action.Request{Action: "runtime.doctor", Locale: "ko"})
	list, _ := res.Output["problems"].([]Problem)
	if !res.OK || len(list) == 0 {
		t.Fatalf("doctor: %+v", res)
	}
	order := map[string]int{"danger": 0, "warn": 1, "info": 2}
	if !slices.IsSortedFunc(list, func(a, b Problem) int { return order[a.Severity] - order[b.Severity] }) {
		t.Errorf("not the worst first: %+v", list)
	}
	find := func(key string) *Problem {
		var found *Problem
		for i := range list {
			if list[i].Key == key {
				if found != nil {
					t.Errorf("%s is said twice", key)
				}
				found = &list[i]
			}
		}
		return found
	}
	if p := find("llm_unconfigured"); p == nil || p.Label != "긴급" || p.Page != "연결" || p.Route != "/connections" || p.Text != uiCatalog().T("ko", "attention.llm_unconfigured") {
		t.Errorf("no model key: %+v", p)
	}
	if p := find("restore_failed"); p == nil || !strings.Contains(p.Text, "backup-x") || p.Page != "유지보수" {
		t.Errorf("failed restore: %+v", p)
	}
	if p := find("doctor.restore"); p != nil {
		t.Errorf("the doctor's own line about the restore repeats the rule: %+v", p)
	}
	if p := find("doctor.timezone"); p == nil || p.Severity != "warn" || !strings.Contains(p.Text, "Asia/Nowhere") || !strings.Contains(p.Text, "시간대") {
		t.Errorf("a finding without a rule: %+v", p)
	}
	for _, p := range list {
		if p.Text == "" || p.Label == "" || p.Page == "" || strings.HasPrefix(p.Text, "attention.") || strings.HasPrefix(p.Page, "/") {
			t.Errorf("not in words: %+v", p)
		}
	}

	h := s.Health(ctx, "en")
	if len(h.Problems) == 0 || h.Problems[0].Severity != "danger" || h.Problems[0].Label != "Urgent" {
		t.Errorf("health: %+v", h.Problems)
	}
	// the emergency page never says "all clear" while the doctor has something to say
	keys := func(list []Problem) (out []string) {
		for _, p := range list {
			out = append(out, p.Key)
		}
		return out
	}
	if !slices.Equal(keys(h.Problems), keys(list)) {
		t.Errorf("the emergency page has %v, the doctor %v", keys(h.Problems), keys(list))
	}
	if h.Model.Status == "ready" || h.Model.Reason == "" || h.Discord.Status == "ready" || h.Discord.Reason == "" {
		t.Errorf("health says why the model and Discord are not there: %+v %+v", h.Model, h.Discord)
	}
}

// Several folders with the same trouble are one problem each, told apart by what was found.
func TestAFolderOthersCanReadIsAProblemInWords(t *testing.T) {
	// sequential: the permission warnings belong to the whole process
	s := privacyService(t)
	fsutil.ResetWarnings()
	t.Cleanup(fsutil.ResetWarnings)
	fsutil.Warn("a", "the first folder")
	fsutil.Warn("b", "the second folder")
	for _, locale := range []string{"ko", "en", "ja", "zh-Hans", "es"} {
		var found []string
		for _, p := range s.Health(context.Background(), locale).Problems {
			if p.Key == "doctor.data_folder" {
				found = append(found, p.Text)
			}
		}
		if len(found) != 2 || !strings.Contains(found[0], "the first folder") || !strings.Contains(found[1], "the second folder") || strings.Contains(found[0], "data_folder_permissions") {
			t.Errorf("%s: %q", locale, found)
		}
	}
}

// A refused key stays refused until the provider accepts it or the operator saves another one: a busy or broken
// provider in between says nothing about the key.
func TestARefusedKeyStaysRefused(t *testing.T) {
	t.Parallel()
	s := privacyService(t)
	events, stop := s.Subscribe()
	defer stop()
	told := func() (n int) {
		for {
			select {
			case ev := <-events:
				if ev.Kind == "provider" {
					n++
				}
			default:
				return n
			}
		}
	}
	refused, broken := &providers.Error{Status: 403}, &providers.Error{Status: 500}
	for _, step := range []struct {
		name    string
		do      func()
		refused bool
		told    int
	}{
		{"the provider is broken", func() { s.noteProvider("openrouter", broken) }, false, 0},
		{"the key is refused", func() { s.noteProvider("openrouter", refused) }, true, 1},
		{"then the provider is broken", func() { s.noteProvider("openrouter", broken) }, true, 0},
		{"another key is saved", func() {
			out := s.Execute(context.Background(), action.Request{Action: "providers.credentials", Input: json.RawMessage(`{"id":"openrouter","credential_ref":"env:MASAMONG_OTHER_KEY"}`)})
			if !out.OK {
				t.Fatalf("saving a key: %+v", out.Error)
			}
		}, false, 1},
		{"the new key is refused too", func() { s.noteProvider("openrouter", refused) }, true, 1},
		{"the key is accepted", func() { s.noteProvider("openrouter", nil) }, false, 1},
	} {
		step.do()
		if h := s.providerHealth()["openrouter"]; h.Rejected != step.refused {
			t.Errorf("%s: rejected %v, want %v", step.name, h.Rejected, step.refused)
		}
		if n := told(); n != step.told {
			t.Errorf("%s: told %d times, want %d", step.name, n, step.told)
		}
	}
}

// A provider added again after it was removed does not start with the refused key of the one before.
func TestARemovedProviderIsForgotten(t *testing.T) {
	t.Parallel()
	s := privacyService(t)
	do := func(act, in string) {
		t.Helper()
		if out := s.Execute(context.Background(), action.Request{Action: act, Input: json.RawMessage(in)}); !out.OK {
			t.Fatalf("%s: %+v", act, out.Error)
		}
	}
	s.noteProvider("tavily", &providers.Error{Status: 401})
	if h := s.providerHealth()["tavily"]; !h.Rejected {
		t.Fatalf("a refused key: %+v", h)
	}
	do("providers.remove", `{"id":"tavily"}`)
	do("providers.add", `{"kind":"tavily"}`)
	if h := s.providerHealth()["tavily"]; h.Rejected || h.LastError != "" {
		t.Fatalf("after it was added again: %+v", h)
	}
}

// The services a member's card names are called as in the console, not by their id.
func TestServicesInCardsHaveNames(t *testing.T) {
	for _, locale := range uiCatalog().Locales() {
		for _, id := range append([]string{"kma", "openmeteo", "finnhub", "kakao", "jina", "exchangerate"}, websearch.Kinds...) {
			if id == "kakao_search" {
				id = "kakao" // a provider's id, as in the search order
			}
			if got := providerName(locale, id); got == id {
				t.Errorf("%s: %s has no name", locale, id)
			}
		}
	}
}

// Roles are named in an alert message as they are in the console.
func TestAlertsNameModelRoles(t *testing.T) {
	c := uiCatalog()
	for _, locale := range []string{"ko", "en", "ja", "zh-Hans", "es"} {
		got := alertText(locale, "price_unknown", map[string]any{"roles": "response, planner"})
		if !strings.Contains(got, c.T(locale, "role.response")+", "+c.T(locale, "role.planner")) {
			t.Errorf("%s: %s", locale, got)
		}
	}
}

// The outcome of every call of a busy or broken provider is not worth a write. What a person reads next to the key stays
// true: that a call works again is noted at once, and so is a failure of another kind.
func TestProviderHealthIsWrittenWhenSomethingChanged(t *testing.T) {
	t.Parallel()
	s, clk := deliveryService(t)
	start := clk.Now()
	down, slow := &providers.Error{Status: 500}, &providers.Error{Status: 429}
	at := func(d time.Duration) string { return start.Add(d).Format(time.RFC3339) }
	for _, step := range []struct {
		after     time.Duration
		err       error
		ok, wrong time.Duration // when the last noted success and failure were; -1 = none
	}{
		{0, nil, 0, -1},
		{5 * time.Minute, nil, 0, -1},
		{6 * time.Minute, down, 0, 6 * time.Minute},
		{6*time.Minute + 30*time.Second, down, 0, 6 * time.Minute},
		{6*time.Minute + 40*time.Second, slow, 0, 6*time.Minute + 40*time.Second},
		{8 * time.Minute, slow, 0, 8 * time.Minute},
		{8*time.Minute + 10*time.Second, nil, 8*time.Minute + 10*time.Second, 8 * time.Minute},
		{8*time.Minute + 20*time.Second, slow, 8*time.Minute + 10*time.Second, 8*time.Minute + 20*time.Second},
		{8*time.Minute + 30*time.Second, nil, 8*time.Minute + 30*time.Second, 8*time.Minute + 20*time.Second},
		{18 * time.Minute, nil, 8*time.Minute + 30*time.Second, 8*time.Minute + 20*time.Second},
		{19 * time.Minute, nil, 19 * time.Minute, 8*time.Minute + 20*time.Second},
		{-time.Hour, down, -time.Hour, -time.Hour}, // the clock was set back
		{-time.Hour + 5*time.Second, down, -time.Hour, -time.Hour + 5*time.Second},
		{-time.Hour + 10*time.Second, down, -time.Hour, -time.Hour + 5*time.Second},
		{-time.Hour + 20*time.Second, nil, -time.Hour + 20*time.Second, -time.Hour + 5*time.Second},
		{-3 * time.Hour, nil, -3 * time.Hour, -3 * time.Hour},
		{-2 * time.Hour, nil, -2 * time.Hour, -3 * time.Hour},
		{-150 * time.Minute, nil, -150 * time.Minute, -3 * time.Hour}, // set back while it works
		{-1 * time.Hour, down, -150 * time.Minute, -1 * time.Hour},
		{-2 * time.Hour, down, -150 * time.Minute, -2 * time.Hour}, // and while it does not
	} {
		clk.Set(start.Add(step.after))
		if step.err == nil {
			s.noteProvider("tavily", nil)
		} else {
			s.noteProvider("tavily", step.err)
		}
		h, wrong := s.providerHealth()["tavily"], ""
		if step.wrong != -1 {
			wrong = at(step.wrong)
		}
		if h.LastOK != at(step.ok) || h.LastErrorAt != wrong {
			t.Errorf("after %v (%v): worked %s, failed %s; want %s and %q", step.after, step.err, h.LastOK, h.LastErrorAt, at(step.ok), wrong)
		}
	}
}
