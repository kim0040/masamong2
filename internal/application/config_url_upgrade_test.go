package application

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"go.yaml.in/yaml/v3"

	"masamong/internal/action"
	"masamong/internal/config"
	"masamong/internal/testutil"
)

// committedWithProviderURL stores a committed revision holding a provider address as an earlier
// release accepted it (it only checked the https:// prefix), closes the service and returns its root.
func committedWithProviderURL(t *testing.T, baseURL string) string {
	t.Helper()
	return committedByAnotherVersion(t, func(tree map[string]any) {
		tree["providers"].(map[string]any)["proxy"] = map[string]any{"kind": config.KindOpenAI, "base_url": baseURL}
	})
}

// committedByAnotherVersion stores a committed revision as change leaves it, whatever this version thinks of it,
// closes the service and returns its root.
func committedByAnotherVersion(t *testing.T, change func(tree map[string]any)) string {
	t.Helper()
	s := privacyService(t)
	root := s.DataRoot
	tree, err := config.Tree([]byte(committedConfig(t, s)))
	if err != nil {
		t.Fatal(err)
	}
	change(tree)
	raw, err := yaml.Marshal(tree)
	if err != nil {
		t.Fatal(err)
	}
	rev := config.Revision{Revision: 2, Status: config.StatusCommitted, ContentHash: config.Hash(raw), Content: raw, BaseRevision: 1}
	if err := persistRevision(s.Store, rev); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	return root
}

func committedConfig(t *testing.T, s *Service) (content string) {
	t.Helper()
	if err := s.Store.DB.QueryRow(`SELECT content FROM config_revisions WHERE status='committed' ORDER BY revision DESC LIMIT 1`).Scan(&content); err != nil {
		t.Fatal(err)
	}
	return content
}

// An address the stricter policy refuses must not stop a daemon that ran with it before the upgrade:
// the provider is switched off, the rest of the bot runs, and doctor says what to change.
func TestUpgradeKeepsRunningWithAnAddressThePolicyNowRefuses(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ url, reason string }{
		{"https://user:secret@gateway.example/v1", "user name or password"},
		{"http://localhost.internal/v1", "only looks like"},
		{"http://127.0.0.1.nip.io/v1", "only looks like"},
		{"http://localhost./v1", "only looks like"},
		{"http://gateway.example/v1", "use https"},
	} {
		t.Run(tc.url, func(t *testing.T) {
			root := committedWithProviderURL(t, tc.url)
			s, err := Open(root, nil, false)
			if err != nil {
				t.Fatalf("an upgrade must not stop the daemon over a committed address: %v", err)
			}
			defer s.Close()
			if !s.Ready() || s.Revision() != 2 {
				t.Fatalf("the committed revision is not live: ready=%v rev=%d", s.Ready(), s.Revision())
			}
			if p := s.Doc().Providers["proxy"]; !p.Disabled {
				t.Fatal("the provider with the refused address must be switched off")
			}
			if st, ok := s.Registry().Status("proxy"); !ok || !st.Disabled {
				t.Fatalf("the registry still offers the provider: %+v", st)
			}
			doctor := s.Execute(context.Background(), action.Request{Action: "runtime.doctor"})
			raw, _ := json.Marshal(doctor.Output)
			if !strings.Contains(string(raw), "providers.proxy.base_url") || !strings.Contains(string(raw), tc.reason) {
				t.Fatalf("doctor does not name the setting and the real reason (%q): %s", tc.reason, raw)
			}
			if strings.Contains(string(raw), "secret") {
				t.Fatalf("doctor leaks the credential from the address: %s", raw)
			}
		})
	}
}

// A program that was put back over a newer one starts with the settings it knows. The others are named in the log and by
// doctor, never with their values; they stay in the stored configuration, and neither a backup nor the next change
// stumbles over them.
func TestAnOlderVersionStartsWithTheSettingsOfANewerOne(t *testing.T) {
	t.Parallel()
	const value = "synthetic new value"
	root := committedByAnotherVersion(t, func(tree map[string]any) {
		tree["memory"].(map[string]any)["new_switch"] = value
		tree["new_section"] = map[string]any{"key": value}
		tree["models"].(map[string]any)["new_role"] = map[string]any{"provider": "openrouter", "model": value}
		tree["tools"].(map[string]any)["new_group.tool"] = map[string]any{"enabled": false, "description": value}
		tree["i18n"].(map[string]any)["timezone"] = "Asia/Tokyo"
	})
	var log bytes.Buffer
	var logMu sync.Mutex
	s, err := openService(root, nil, false, false, slog.New(slog.NewTextHandler(&lockedBuffer{b: &log, mu: &logMu}, nil)), nil)
	if err != nil {
		t.Fatalf("the settings of a newer version must not stop the bot: %v", err)
	}
	defer s.Close()
	if !s.Ready() || s.Revision() != 2 || s.Doc().I18n.Timezone != "Asia/Tokyo" {
		t.Fatalf("the committed revision is not live: ready=%v rev=%d %+v", s.Ready(), s.Revision(), s.Doc().I18n)
	}
	unknown := func() (feature, attention map[string]any) {
		t.Helper()
		r := s.Execute(t.Context(), action.Request{Action: "runtime.doctor", Locale: "en"})
		raw, _ := json.Marshal(r.Output)
		var got struct {
			Features  map[string]map[string]any
			Attention []map[string]any
		}
		if err := json.Unmarshal(raw, &got); err != nil || strings.Contains(string(raw), value) {
			t.Fatalf("doctor: %v %s", err, raw)
		}
		for _, a := range got.Attention {
			if a["item"] == "unknown_settings" {
				attention = a
			}
		}
		return got.Features["unknown_settings"], attention
	}
	feature, attention := unknown()
	text, _ := attention["reason_text"].(string)
	if feature["status"] != "degraded" || !strings.Contains(text, "memory.new_switch, new_section, models.new_role, tools.new_group.tool") || feature["reason_text"] != text {
		t.Errorf("doctor: %v %v", feature, attention)
	}
	logMu.Lock()
	logged := log.String()
	logMu.Unlock()
	for _, setting := range []string{"memory.new_switch", "new_section", "models.new_role", "tools.new_group.tool"} {
		if !strings.Contains(logged, "setting="+setting) {
			t.Errorf("the log does not name %s: %s", setting, logged)
		}
	}
	if strings.Contains(logged, value) || strings.Contains(logged, "level=ERROR") {
		t.Errorf("log: %s", logged)
	}
	if !strings.Contains(committedConfig(t, s), value) {
		t.Error("starting changed the stored configuration")
	}

	// what cannot be read may be a key: the backup says so
	b := s.Execute(t.Context(), action.Request{Action: "backup.create", Locale: "en"})
	if !b.OK {
		t.Fatalf("backup: %+v", b.Error)
	}
	target, err := s.backupPath(b.Output["name"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if manifest, err := os.ReadFile(filepath.Join(target, "manifest.json")); err != nil || !strings.Contains(string(manifest), `"secrets_included": true`) {
		t.Errorf("manifest: %v %s", err, manifest)
	}

	r := s.Execute(t.Context(), action.Request{Action: "config.patch", Input: testutil.MustJSON(t, map[string]any{"ops": []any{
		map[string]any{"path": []string{"i18n", "timezone"}, "value": "Asia/Seoul"}}})})
	if !r.OK || s.Revision() != 3 || s.Doc().I18n.Timezone != "Asia/Seoul" {
		t.Fatalf("the next change: %+v, revision %d", r.Error, s.Revision())
	}
	if feature, attention := unknown(); feature != nil || attention != nil || strings.Contains(committedConfig(t, s), "new_") {
		t.Errorf("after a change with this version: %v %v", feature, attention)
	}
}

// A service that came with a newer version, in a kind this one does not know, stops nothing after going back: a role
// goes on with its fallback, and a search that may only ask that service asks none, as when it is switched off. The log
// and doctor name the service and its kind.
func TestAnOlderVersionWorksWithoutTheServicesOfANewerOne(t *testing.T) {
	t.Parallel()
	const secret = "synthetic new value"
	key := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(key, []byte("made-up-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := committedByAnotherVersion(t, func(tree map[string]any) {
		providers := tree["providers"].(map[string]any)
		providers["newsearch"] = map[string]any{"kind": "new_search", "base_url": secret}
		providers["newmodels"] = map[string]any{"kind": "new_models", "credential_ref": secret}
		providers["tavily"] = map[string]any{"kind": config.KindTavily, "base_url": "https://api.tavily.com", "credential_ref": "file:" + key}
		tree["web_search"] = map[string]any{"order": []string{"newsearch"}}
		tree["models"].(map[string]any)["response"] = map[string]any{"provider": "newmodels", "model": "a",
			"fallbacks": []any{map[string]any{"provider": "openrouter", "model": "the/fallback"}}}
	})
	var log bytes.Buffer
	var logMu sync.Mutex
	s, err := openService(root, nil, false, false, slog.New(slog.NewTextHandler(&lockedBuffer{b: &log, mu: &logMu}, nil)), nil)
	if err != nil {
		t.Fatalf("a service of a newer version must not stop the bot: %v", err)
	}
	defer s.Close()
	routes, err := s.chatRoutes(s.Doc())
	if err != nil || routes["response"].model != "the/fallback" || routes["response"].provider != "openrouter" {
		t.Errorf("the answers come from %+v (%v)", routes["response"], err)
	}
	if order := s.searchOrder(); len(order) > 0 {
		t.Errorf("a search asks %v, which nobody named", order)
	}
	doctor, err := json.Marshal(s.Execute(t.Context(), action.Request{Action: "runtime.doctor", Locale: "en"}).Output)
	if err != nil {
		t.Fatal(err)
	}
	logMu.Lock()
	logged := log.String()
	logMu.Unlock()
	for _, service := range []string{"providers.newmodels (kind new_models)", "providers.newsearch (kind new_search)"} {
		if !strings.Contains(string(doctor), service) || !strings.Contains(logged, `setting="`+service+`"`) {
			t.Errorf("%s is not named by doctor or in the log:\n%s\n%s", service, doctor, logged)
		}
	}
	if strings.Contains(string(doctor)+logged, secret) || strings.Contains(logged, "level=ERROR") {
		t.Errorf("doctor: %s\nlog: %s", doctor, logged)
	}
	if !strings.Contains(committedConfig(t, s), "new_search") {
		t.Error("starting changed the stored configuration")
	}

	r := s.Execute(t.Context(), action.Request{Action: "config.patch", Input: testutil.MustJSON(t, map[string]any{"ops": []any{
		map[string]any{"path": []string{"i18n", "timezone"}, "value": "Asia/Tokyo"}}})})
	if !r.OK || s.Doc().I18n.Timezone != "Asia/Tokyo" || s.Doc().Models["response"].Model != "the/fallback" {
		t.Errorf("the next change: %+v", r.Error)
	}
	if order := s.searchOrder(); len(order) > 0 {
		t.Errorf("after the next change a search asks %v, which nobody named", order)
	}
}

// New changes are validated strictly, and the message names the rule that failed.
func TestNewConfigChangesStillRefuseThoseAddresses(t *testing.T) {
	t.Parallel()
	s := privacyService(t)
	for _, tc := range []struct{ url, reason string }{
		{"https://user:secret@gateway.example/v1", "user name or password"},
		{"http://127.0.0.1.nip.io/v1", "only looks like"},
	} {
		doc := s.Doc()
		doc.Providers = map[string]config.Provider{"p2": {Kind: config.KindOpenAI, BaseURL: tc.url}}
		raw, _ := config.Marshal(doc)
		r := s.Execute(context.Background(), action.Request{Action: "config.apply", Input: testutil.MustJSON(t, map[string]any{"yaml": string(raw), "base_revision": s.Revision()})})
		if r.OK || !strings.Contains(r.Error.Message, tc.reason) || strings.Contains(r.Error.Message, "must use https") {
			t.Fatalf("%s: %+v", tc.url, r.Error)
		}
	}
}

// A provider that is already switched off sends nothing, so an unrelated change can be applied while
// its address is still wrong; turning it on again fails with the reason.
func TestDisabledProviderWithRefusedAddressDoesNotBlockOtherChanges(t *testing.T) {
	t.Parallel()
	root := committedWithProviderURL(t, "https://user:secret@gateway.example/v1")
	s, err := Open(root, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	doc := s.Doc() // the provider is switched off in memory
	raw, _ := config.Marshal(doc)
	apply := func(yaml []byte) action.Result {
		return s.Execute(context.Background(), action.Request{Action: "config.apply", Input: testutil.MustJSON(t, map[string]any{"yaml": string(yaml), "base_revision": s.Revision()})})
	}
	if r := apply(raw); !r.OK {
		t.Fatalf("an unrelated change must apply: %+v", r.Error)
	}
	doc = s.Doc()
	p := doc.Providers["proxy"]
	p.Disabled = false
	doc.Providers["proxy"] = p
	raw, _ = config.Marshal(doc)
	if r := apply(raw); r.OK || !strings.Contains(r.Error.Message, "user name or password") {
		t.Fatalf("enabling it again must fail with the reason: %+v", r)
	}
}
