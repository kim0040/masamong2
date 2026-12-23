package config

import (
	"strings"
	"testing"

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
	for value, written := range map[string]bool{"": false, "persona": false, "short": true} {
		doc := Default("i", t.TempDir())
		ch := DefaultChannelPolicy()
		ch.Conversation.ReplyLength = value
		doc.Guilds = map[string]GuildSettings{"1": {Channels: map[string]ChannelPolicy{"2": ch}}}
		raw, err := Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		// as it is saved: parsed, filled in and written again, twice
		for range 2 {
			got, problems, err := ParseCommitted(raw)
			if err != nil || len(problems) > 0 {
				t.Fatalf("%q: %v %v", value, err, problems)
			}
			if raw, err = Marshal(got); err != nil {
				t.Fatal(err)
			}
		}
		if strings.Contains(string(raw), "reply_length") != written {
			t.Errorf("%q: written %v, want %v", value, !written, written)
		}
	}
}
