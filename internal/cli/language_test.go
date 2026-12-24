package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"masamong/internal/action"
	"masamong/internal/i18n"
)

// Tests must not depend on the language of the computer they run on.
func TestMain(m *testing.M) {
	systemLang = func() string { return "en" }
	os.Exit(m.Run())
}

func withSystemLang(t *testing.T, lang string) {
	t.Helper()
	old := systemLang
	systemLang = func() string { return lang }
	t.Cleanup(func() { systemLang = old })
}

// A person at a terminal gets the bot set up in the language of their computer; --locale and pipes keep their choice.
func TestTerminalLanguageDrivesSetupAndExplicitLocaleWins(t *testing.T) {
	onTerminal(t)
	withSystemLang(t, "ko")
	text := i18n.New()
	config := func(root string) string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(root, "config.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	root := t.TempDir()
	var out, errb bytes.Buffer
	if code := run(context.Background(), []string{"--data-root", root, "setup", "--instance", "gate"}, &out, &errb, false, true); code != 0 {
		t.Fatalf("setup: exit %d: %s%s", code, out.String(), errb.String())
	}
	if !strings.Contains(out.String(), text.T("ko", "setup.complete")) || !strings.Contains(config(root), "default_locale: ko") {
		t.Fatalf("terminal setup was not Korean:\n%s\n%s", out.String(), config(root))
	}

	// an explicit --locale wins over the computer's language
	root = t.TempDir()
	out.Reset()
	errb.Reset()
	if code := run(context.Background(), []string{"--data-root", root, "--locale", "en", "setup", "--instance", "gate"}, &out, &errb, false, true); code != 0 {
		t.Fatalf("setup en: exit %d: %s%s", code, out.String(), errb.String())
	}
	if !strings.Contains(out.String(), text.T("en", "setup.complete")) || !strings.Contains(config(root), "default_locale: en") {
		t.Fatalf("explicit --locale en did not win:\n%s\n%s", out.String(), config(root))
	}

	// a pipe and --output json stay English, whatever the computer's language is
	for _, tc := range []struct {
		args []string
		tty  bool
	}{
		{[]string{"setup", "--instance", "gate"}, false},
		{[]string{"--output", "json", "setup", "--instance", "gate"}, false},
		{[]string{"--output", "json", "setup", "--instance", "gate"}, true},
	} {
		root = t.TempDir()
		out.Reset()
		errb.Reset()
		args := append([]string{"--data-root", root}, tc.args...)
		if code := run(context.Background(), args, &out, &errb, false, tc.tty); code != 0 {
			t.Fatalf("%v: exit %d: %s%s", tc.args, code, out.String(), errb.String())
		}
		var res action.Result
		if err := json.Unmarshal(out.Bytes(), &res); err != nil {
			t.Fatalf("%v: %v: %s", tc.args, err, out.String())
		}
		if msg, _ := res.Output["message"].(string); !strings.Contains(msg, text.T("en", "setup.complete")) || !strings.Contains(config(root), "default_locale: en") {
			t.Fatalf("%v was not English: %s\n%s", tc.args, msg, config(root))
		}
	}
}
