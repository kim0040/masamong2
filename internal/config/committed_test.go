package config

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"masamong/internal/tools"
)

func TestParseCommittedSwitchesOffWhatThePolicyNowRefuses(t *testing.T) {
	d := Default("i", "/data")
	d.Providers["proxy"] = Provider{Kind: KindOpenAI, BaseURL: "https://u:p@gw.example/v1"}
	off := tools.Settings{Description: "x", HTTP: &tools.HTTP{URL: "http://localhost.internal/api"}}
	d.Tools = map[string]tools.Settings{"my.tool": off}
	raw, err := Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(raw); err == nil || !strings.Contains(err.Error(), "user name or password") {
		t.Fatalf("a new change is refused with the reason: %v", err)
	}
	got, problems, err := ParseCommitted(raw)
	if err != nil {
		t.Fatalf("a committed document is loaded: %v", err)
	}
	if !got.Providers["proxy"].Disabled {
		t.Fatal("provider still on")
	}
	if e := got.Tools["my.tool"].Enabled; e == nil || *e {
		t.Fatal("tool still on")
	}
	if len(problems) != 2 {
		t.Fatalf("problems: %+v", problems)
	}
	// other errors still stop the load
	bad := strings.Replace(string(raw), "schema_version: 1", "schema_version: 9", 1)
	if _, _, err := ParseCommitted([]byte(bad)); err == nil {
		t.Fatal("an unsupported schema must still fail")
	}
}

// A version refuses a configuration with a setting it does not know. The settings that came with 1.12 are written only
// when somebody uses them, so that going back to the version before it is possible until then.
func TestAnUnusedNewSettingIsNotWritten(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		key    string
		set    func(*ChannelConversation, string)
		values map[string]bool // value → written
	}{
		{"reply_length", func(c *ChannelConversation, v string) { c.ReplyLength = v }, map[string]bool{"": false, "persona": false, "short": true}},
		{"reply_start", func(c *ChannelConversation, v string) { c.ReplyStart = v }, map[string]bool{"": false, "early": false, "whole": true}},
	} {
		for value, written := range c.values {
			doc := Default("i", t.TempDir())
			ch := DefaultChannelPolicy()
			c.set(&ch.Conversation, value)
			doc.Guilds = map[string]GuildSettings{"1": {Channels: map[string]ChannelPolicy{"2": ch}}}
			raw, err := Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			// as it is saved: parsed, filled in and written again, twice
			for range 2 {
				got, problems, err := ParseCommitted(raw)
				if err != nil || len(problems) > 0 {
					t.Fatalf("%s %q: %v %v", c.key, value, err, problems)
				}
				if raw, err = Marshal(got); err != nil {
					t.Fatal(err)
				}
			}
			if strings.Contains(string(raw), c.key) != written {
				t.Errorf("%s %q: written %v, want %v", c.key, value, !written, written)
			}
		}
	}
}

// Settings of a newer version do not stop an older program that was put back: it leaves out what it does not know, says
// which settings those are, and reads everything else as ever. Whoever writes a configuration now is still told.
func TestParseCommittedLeavesOutTheSettingsOfANewerVersion(t *testing.T) {
	t.Parallel()
	doc := Default("i", "/data")
	ch := DefaultChannelPolicy()
	ch.Rules = "rules of the room"
	doc.Guilds = map[string]GuildSettings{"100100000000000001": {Channels: map[string]ChannelPolicy{"100100000000000002": ch, "100100000000000003": ch}}}
	raw, err := Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	known, problems, err := ParseCommitted(raw)
	if err != nil || len(problems) > 0 {
		t.Fatalf("%v %v", problems, err)
	}
	tree, err := Tree(raw)
	if err != nil {
		t.Fatal(err)
	}
	const value = "a private value"
	rooms := tree["guilds"].(map[string]any)["100100000000000001"].(map[string]any)["channels"].(map[string]any)
	for _, room := range rooms { // the same new setting in every room is one problem
		room.(map[string]any)["conversation"] = map[string]any{"new_shape": value}
	}
	tree["memory"].(map[string]any)["new_list"] = []any{value, map[string]any{"capture": value}}
	tree["providers"].(map[string]any)["openrouter"].(map[string]any)["new_auth"] = map[string]any{"kind": value}
	tree["new_section"] = map[string]any{"schema_version": 9}
	newer, err := yaml.Marshal(tree)
	if err != nil {
		t.Fatal(err)
	}
	asJSON, err := json.Marshal(tree)
	if err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string][]byte{"yaml": newer, "json": asJSON} {
		if _, err := Parse(raw); err == nil || !strings.Contains(err.Error(), "field new_section not found") {
			t.Errorf("%s: somebody who writes this now must be told: %v", name, err)
		}
		got, problems, err := ParseCommitted(raw)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if !reflect.DeepEqual(got, known) {
			t.Errorf("%s: the settings that are known changed:\n got  %+v\n want %+v", name, got, known)
		}
		var paths []string
		for _, p := range problems {
			paths = append(paths, p.Path)
			if !p.Unknown || p.Reason == "" || p.Off != p.Path || strings.Contains(fmt.Sprint(p), value) || strings.Contains(fmt.Sprint(p), "1001000") {
				t.Errorf("%s: %+v", name, p)
			}
		}
		if want := []string{"guilds.*.channels.*.conversation.new_shape", "memory.new_list", "new_section", "providers.*.new_auth"}; !slices.Equal(paths, want) {
			t.Errorf("%s: problems %v, want %v", name, paths, want)
		}
	}

	// what is wrong with a setting this version knows stops the load as before, with the same words
	for _, fault := range []string{"memory:\n  capture: sometimes\n", "memory:\n  retrieve: telepathy\n", "backup:\n  keep: [1]\n"} {
		doc := "schema_version: 1\ninstance:\n  id: i\n" + fault
		_, _, before := ParseCommitted([]byte(doc))
		_, _, err := ParseCommitted([]byte(doc + "new_section: 1\n"))
		if before == nil || err == nil {
			t.Errorf("%q was accepted: %v %v", fault, before, err)
		}
	}
}

// A model role, a built-in tool and a tool in a room's list are names in the configuration, not fields. One that only a
// newer version has is left out in the same way, whatever was saved under it, and what is known beside it stays.
func TestParseCommittedLeavesOutTheRolesAndToolsOfANewerVersion(t *testing.T) {
	t.Parallel()
	doc := Default("i", "/data")
	doc.Tools["ops.demo"] = tools.Settings{Description: "a tool of the operator", HTTP: &tools.HTTP{URL: "https://api.example/x"}}
	ch := DefaultChannelPolicy()
	ch.Tools = map[string]bool{"weather.query": false, "ops.demo": true}
	doc.Guilds = map[string]GuildSettings{"100100000000000001": {Channels: map[string]ChannelPolicy{"100100000000000002": ch, "100100000000000003": ch}}}
	raw, err := Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	known, problems, err := ParseCommitted(raw)
	if err != nil || len(problems) > 0 {
		t.Fatalf("%v %v", problems, err)
	}
	const value = "a private value"
	newer := map[string]func(t tree){
		"guilds.*.channels.*.tools.maps.route": func(t tree) { // in every room, and still one problem
			for _, room := range []string{"100100000000000002", "100100000000000003"} {
				set(t, true, "guilds", "100100000000000001", "channels", room, "tools", "maps.route")
			}
		},
		"models.speech": func(t tree) {
			set(t, map[string]any{"provider": value, "model": value, "timeout_seconds": 1}, "models", "speech")
		},
		"tools.maps.route": func(t tree) { set(t, map[string]any{"enabled": false}, "tools", "maps.route") },
		"tools.maps.show": func(t tree) {
			set(t, map[string]any{"description": value, "limits": map[string]any{"per_day": -1}}, "tools", "maps.show")
		},
	}
	check := func(names ...string) {
		t.Helper()
		saved, err := Tree(raw)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range names {
			newer[name](saved)
		}
		raw, err := yaml.Marshal(saved)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Parse(raw); err == nil {
			t.Errorf("%v: somebody who writes this now must be told", names)
		}
		got, problems, err := ParseCommitted(raw)
		if err != nil {
			t.Errorf("%v: %v", names, err)
			return
		}
		if !reflect.DeepEqual(got, known) {
			t.Errorf("%v: the settings that are known changed:\n got  %+v\n want %+v", names, got, known)
		}
		var paths []string
		for _, p := range problems {
			paths = append(paths, p.Path)
			if !p.Unknown || p.Reason == "" || p.Off != p.Path || strings.Contains(fmt.Sprint(p), value) || strings.Contains(fmt.Sprint(p), "1001000") {
				t.Errorf("%v: %+v", names, p)
			}
		}
		if !slices.Equal(paths, names) {
			t.Errorf("problems %v, want %v", paths, names)
		}
	}
	all := slices.Sorted(maps.Keys(newer))
	for _, name := range all {
		check(name)
	}
	check(all...)
}

// A service of a kind that only a newer version has is left out with everything that refers to it: the search asks the
// next one, and a role's first fallback answers. A role without one is as if it was never set. Only the embeddings keep
// their model and width without a service, because the stored vectors are found by those.
func TestParseCommittedLeavesOutTheServicesOfANewerVersion(t *testing.T) {
	t.Parallel()
	const kind, secret = "new_kind", "a private value"
	service := map[string]any{"kind": kind, "base_url": "http://plain.example/v1", "credential_ref": secret, "new_auth": secret}
	settings := func(change func(tree)) []byte {
		t.Helper()
		raw, err := Marshal(Default("i", "/data"))
		if err != nil {
			t.Fatal(err)
		}
		saved, err := Tree(raw)
		if err != nil {
			t.Fatal(err)
		}
		change(saved)
		if raw, err = yaml.Marshal(saved); err != nil {
			t.Fatal(err)
		}
		return raw
	}
	fallback := func(provider, model string, more tree) map[string]any {
		f := map[string]any{"provider": provider, "model": model}
		maps.Copy(f, more)
		return f
	}
	newer := settings(func(t tree) {
		set(t, service, "providers", "ours")
		set(t, []any{"exa", "ours", "tavily"}, "web_search", "order")
		set(t, map[string]any{"provider": "ours", "model": "a", "effort": "high", "timeout_seconds": 500, "price_in_per_mtok": 9, "fallbacks": []any{
			fallback("ours", "b", nil), fallback("openrouter", "c", tree{"timeout_seconds": 20, "price_out_per_mtok": 2}), fallback("openrouter", "d", nil)}}, "models", "response")
		set(t, map[string]any{"provider": "openrouter", "model": "e", "fallbacks": []any{fallback("ours", "f", nil)}}, "models", "planner")
		set(t, "ours", "models", "summary", "provider")
		set(t, "ours", "models", "rerank", "provider")
		set(t, "ours", "models", "embed", "provider")
	})
	want, err := Parse(settings(func(t tree) {
		set(t, []any{"exa", "tavily"}, "web_search", "order")
		set(t, map[string]any{"provider": "openrouter", "model": "c", "effort": "high", "timeout_seconds": 20, "price_out_per_mtok": 2,
			"fallbacks": []any{fallback("openrouter", "d", tree{"effort": "high"})}}, "models", "response") // the effort of the role
		set(t, map[string]any{"provider": "openrouter", "model": "e"}, "models", "planner")
		models := t["models"].(map[string]any)
		delete(models, "summary")
		delete(models, "rerank")
		set(t, "", "models", "embed", "provider")
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(newer); err == nil {
		t.Error("somebody who writes this now must be told")
	}
	got, problems, err := ParseCommitted(newer)
	if err != nil {
		t.Fatalf("the service of a newer version stops the load: %v", err)
	}
	// by its name and kind, and never with what else is saved for it
	var paths []string
	for _, p := range problems {
		paths = append(paths, p.Path)
		if !p.Unknown || p.Reason == "" || strings.Contains(fmt.Sprint(p), secret) {
			t.Errorf("%+v", p)
		}
	}
	if want := []string{"providers.*.new_auth", "providers.ours (kind new_kind)"}; !slices.Equal(paths, want) {
		t.Errorf("problems %v, want %v", paths, want)
	}
	// what is left can be saved, so that the next change does not stumble over it
	raw, err := Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if saved, err := Parse(raw); err != nil || !reflect.DeepEqual(saved, want) {
		t.Errorf("read and saved again: %v\n %+v\nwant\n %+v", err, saved, want)
	}

	// an order of nothing but such services is no search, as when they are switched off, and not every other service: also
	// after the next change, which saves what was read here
	for name, tc := range map[string]struct{ order, want []string }{
		"only new ones":       {[]string{"ours"}, []string{NoSearch}},
		"a known one is left": {[]string{"ours", "tavily"}, []string{"tavily"}},
		"none was named":      {nil, nil},
	} {
		got, _, err := ParseCommitted(settings(func(t tree) {
			set(t, service, "providers", "ours")
			set(t, tc.order, "web_search", "order")
		}))
		if err != nil || !slices.Equal(got.WebSearch.Order, tc.want) {
			t.Errorf("%s: %v, want %v (%v)", name, got.WebSearch.Order, tc.want, err)
		}
		raw, err := Marshal(got.Clone())
		if err != nil {
			t.Fatal(err)
		}
		if saved, err := Parse(raw); err != nil || !slices.Equal(saved.WebSearch.Order, tc.want) {
			t.Errorf("%s: saved as %v, want %v (%v)", name, saved.WebSearch.Order, tc.want, err)
		}
	}
	// the word stands alone: beside a service it is one that nobody configured
	for _, order := range [][]string{{NoSearch, "tavily"}, {"tavily", NoSearch}, {NoSearch, NoSearch}} {
		if _, err := Parse(settings(func(t tree) { set(t, order, "web_search", "order") })); err == nil || !strings.Contains(err.Error(), "is not a search provider") {
			t.Errorf("order %v: %v", order, err)
		}
	}

	// a service without a kind is no newer version's: that mistake stops the load as before
	none := settings(func(t tree) { set(t, map[string]any{"credential_ref": "env:X"}, "providers", "ours") })
	_, strict := Parse(none)
	if _, _, err := ParseCommitted(none); err == nil || strict == nil || err.Error() != strict.Error() {
		t.Errorf("no kind: %v, want %v", err, strict)
	}
}
