package application

import (
	"context"
	"slices"
	"strings"
	"testing"

	"masamong/internal/action"
	"masamong/internal/config"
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
	if h.Model.Status == "ready" || h.Model.Reason == "" || h.Discord.Status == "ready" || h.Discord.Reason == "" {
		t.Errorf("health says why the model and Discord are not there: %+v %+v", h.Model, h.Discord)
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
