package application

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"masamong/internal/action"
)

// Problem is one thing an operator has to look at, in words: what the terminal, the emergency page and scripts read.
type Problem struct {
	Severity string `json:"severity"` // danger, warn or info
	Label    string `json:"label"`    // the severity in the reader's language
	Key      string `json:"key"`      // the dashboard's rule, or "doctor." and the doctor's item
	Text     string `json:"text"`
	Route    string `json:"route,omitempty"` // the console page it is solved on
	Page     string `json:"page,omitempty"`  // that page as the console's menu calls it
}

// ruledFindings are the doctor's findings the dashboard has a rule for: said once, in the rule's words.
var ruledFindings = map[string]bool{"memory": true, "restore": true, "discord_reconciliation": true, "waiting_changes": true}

// problems are the dashboard's attention items in words, the worst first, and after the warnings what the doctor
// found that the dashboard has no rule for.
func (s *Service) problems(ctx context.Context, locale string, found []map[string]any) []Problem {
	c := uiCatalog()
	locale = c.Resolve(cmp.Or(locale, s.alertLocale()))
	add := func(to []Problem, severity, key, text, route string) []Problem {
		page, _, _ := strings.Cut(strings.TrimPrefix(route, "/"), "?")
		page, _, _ = strings.Cut(page, "/")
		name, _ := c.Lookup(locale, "nav."+cmp.Or(page, "home"))
		return append(to, Problem{Severity: severity, Label: c.T(locale, "severity."+severity), Key: key, Text: text, Route: route, Page: name})
	}
	if !s.Ready() { // nothing else can be judged yet
		return add(nil, "danger", "setup", s.setupNeeded(locale), "/setup")
	}
	by := map[string][]Problem{}
	discordDown := false
	for _, a := range s.attentionItems(ctx) {
		args, _ := a.Args.(map[string]any)
		by[a.Severity] = add(by[a.Severity], a.Severity, a.Key, alertText(locale, a.Key, args), a.Route)
		discordDown = discordDown || a.Key == "discord_down"
	}
	for _, f := range found {
		item := strVal(f, "item", "")
		if ruledFindings[item] || item == "discord" && discordDown {
			continue
		}
		text := strVal(f, "reason_text", "")
		if text == "" {
			code, arg, _ := strings.Cut(strVal(f, "reason", ""), ":")
			if text = strVal(f, "reason", ""); s.I18n != nil && s.I18n.Has("features.reason."+code) {
				text = s.I18n.T(locale, "features.reason."+code, "arg", arg)
			}
			if id, ok := strings.CutPrefix(item, "provider:"); ok {
				if name, ok := c.Lookup(locale, "conn.provider."+id); ok {
					id = name
				}
				text = id + ": " + text
			}
		}
		if !slices.ContainsFunc(by["warn"], func(p Problem) bool { return p.Text == text }) { // several folders, one sentence
			by["warn"] = add(by["warn"], "warn", "doctor."+item, text, "/logs?tab=doctor")
		}
	}
	return slices.Concat([]Problem{}, by["danger"], by["warn"], by["info"])
}

// Health is the short answer to "is anything wrong?": the problems, and the two things no reply can do without.
type Health struct {
	Problems []Problem
	Discord  HealthItem
	Model    HealthItem
}

// HealthItem is one item of the doctor. Reason says, in the reader's language, why it is not ready.
type HealthItem struct{ Status, Reason string }

// Health is for the emergency page: the same problems as the doctor's, without the checks that count the memory
// (what they find has a rule of its own, see ruledFindings).
func (s *Service) Health(ctx context.Context, locale string) Health {
	r := &doctorRun{s: s, ctx: ctx, req: action.Request{Locale: locale}, features: map[string]any{}}
	for _, c := range doctorChecks {
		if !c.counts {
			c.run(r)
		}
	}
	item := func(name string) HealthItem {
		m, _ := r.features[name].(map[string]any)
		return HealthItem{strVal(m, "status", ""), strVal(m, "reason_text", strVal(m, "reason", ""))}
	}
	return Health{Problems: s.problems(ctx, locale, r.attention), Discord: item("discord"), Model: item("llm")}
}
