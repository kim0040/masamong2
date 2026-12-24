package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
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

// The launcher commands speak the terminal's language, and their JSON stays the English Action schema.
func TestTerminalLanguageReachesLauncherCommands(t *testing.T) {
	onTerminal(t)
	withSystemLang(t, "ko")
	text := i18n.New()
	root := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("MASAMONG_DATA_ROOT", "")

	var out, errb bytes.Buffer
	if code := run(context.Background(), []string{"--data-root", root, "status"}, &out, &errb, false, true); code != 0 {
		t.Fatalf("status: exit %d: %s%s", code, out.String(), errb.String())
	}
	if !strings.Contains(out.String(), text.T("ko", "daemon.not_running")) {
		t.Fatalf("status on a terminal not in Korean:\n%s", out.String())
	}

	out.Reset()
	errb.Reset()
	if code := run(context.Background(), []string{"--data-root", root, "--output", "json", "status"}, &out, &errb, false, true); code != 0 {
		t.Fatalf("status json: exit %d: %s%s", code, out.String(), errb.String())
	}
	if strings.Contains(out.String(), "마사몽") || strings.Contains(out.String(), "실행 중") {
		t.Fatalf("JSON status must stay English:\n%s", out.String())
	}
}

func jsonQuoted(t *testing.T, s string) string {
	t.Helper()
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		t.Fatal(err)
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// The JSON a script reads keeps its fields, codes and English messages byte for byte, on a pipe and
// with --output json on a Korean terminal.
func TestJSONOutputForLauncherCommandsIsUnchanged(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("MASAMONG_DATA_ROOT", "")
	t.Setenv("PATH", t.TempDir())
	oldStop := stopTray
	stopTray = func(string) error { return nil }
	t.Cleanup(func() { stopTray = oldStop })
	qRoot := jsonQuoted(t, root)

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if r, err := filepath.EvalSymlinks(self); err == nil {
		self = r
	}
	missingKey := "daemon.masamongd_missing"
	if runtime.GOOS == "windows" {
		missingKey = "daemon.masamongd_missing_windows"
	}
	missing := i18n.New().T("en", missingKey, "folder", filepath.Dir(self))
	qMissing := jsonQuoted(t, missing)
	startJSON := `{"ok":false,"action":"launcher.start","output":{"bind":"","browser_opened":false,"data_root":` + qRoot +
		`,"log_file":"","maintenance":false,"started":false,"starting":false,"url":""},"error":{"code":"IO","message_key":"","message":` + qMissing + `,"retryable":false}}` + "\n"
	for _, tc := range []struct {
		cmd, want string
	}{
		{"status", `{"ok":true,"action":"launcher.status","output":{"autostart":false,"data_root":` + qRoot + `,"maintenance":false,"running":false,"starting":false}}` + "\n"},
		{"stop", `{"ok":true,"action":"launcher.stop","output":{"data_root":` + qRoot + `,"stopped":false}}` + "\n"},
		{"restart", startJSON},
		{"start", startJSON},
	} {
		t.Run(tc.cmd, func(t *testing.T) {
			for _, runCase := range []struct {
				name string
				tty  bool
				args []string
			}{
				{"pipe", false, []string{tc.cmd}},
				{"json", false, []string{"--output", "json", tc.cmd}},
				{"terminal json", true, []string{"--output", "json", tc.cmd}},
			} {
				var out, errb bytes.Buffer
				args := append([]string{"--data-root", root}, runCase.args...)
				code := run(context.Background(), args, &out, &errb, true, runCase.tty)
				if tc.cmd == "start" || tc.cmd == "restart" {
					if code != 1 {
						t.Fatalf("%s: exit %d, want 1: %s%s", runCase.name, code, out.String(), errb.String())
					}
				} else if code != 0 {
					t.Fatalf("%s: exit %d: %s%s", runCase.name, code, out.String(), errb.String())
				}
				if out.String() != tc.want {
					t.Fatalf("%s:\n got %q\nwant %q", runCase.name, out.String(), tc.want)
				}
			}
		})
	}
}
