package application

import (
	"errors"
	"strings"
	"testing"

	"masamong/internal/action"
	"masamong/internal/i18n"
	"masamong/internal/launcher"
)

// The autostart Actions say what holds now and what a server's registration does not do, in the person's language.
func TestAutostartMessagesAndNotices(t *testing.T) {
	s := privacyService(t)
	oldWSL := inWSL
	inWSL = func() bool { return false }
	t.Cleanup(func() { inWSL = oldWSL })
	text := i18n.New()

	for _, lang := range []string{"ko", "en", "ja", "es", "zh-Hans"} {
		req := action.Request{Action: "runtime.autostart", Locale: lang}
		onServer := s.autostartResult(req, launcher.Autostart{Enabled: true, Method: "systemd"})
		if got, want := onServer.Output["message"], text.T(lang, "autostart.on_server"); got != want {
			t.Errorf("%s server: %q, want %q", lang, got, want)
		}
		untilLogout := s.autostartResult(req, launcher.Autostart{Enabled: true, Method: "systemd", Linger: "off"})
		if got, want := untilLogout.Output["message"], text.T(lang, "autostart.on_desktop"); got != want {
			t.Errorf("%s server that waits for a login: %q, want %q", lang, got, want)
		}
		onDesktop := s.autostartResult(req, launcher.Autostart{Enabled: true, Method: "launchd"})
		if got, want := onDesktop.Output["message"], text.T(lang, "autostart.on_desktop"); got != want {
			t.Errorf("%s desktop: %q, want %q", lang, got, want)
		}
		off := s.autostartResult(req, launcher.Autostart{Enabled: false, Method: "systemd"})
		wantOff := text.T(lang, "autostart.is_off", "command", launcher.CommandFor(s.DataRoot, "autostart on"))
		if got := off.Output["message"]; got != wantOff {
			t.Errorf("%s off: %q, want %q", lang, got, wantOff)
		}
		if _, ok := off.Output["notice"]; ok {
			t.Errorf("%s off: unexpected notice %v", lang, off.Output["notice"])
		}
	}

	// linger and WSL both hold: both sentences are kept
	req := action.Request{Action: "runtime.autostart", Locale: "en"}
	inWSL = func() bool { return true }
	both := s.autostartResult(req, launcher.Autostart{Enabled: true, Method: "systemd", Linger: "off"})
	notice, _ := both.Output["notice"].(string)
	if !strings.Contains(notice, text.T("en", "autostart.wsl")) || !strings.HasSuffix(strings.TrimSuffix(notice, " "+text.T("en", "autostart.wsl")), launcher.LingerCommand()) {
		t.Errorf("both notices: %q", notice)
	}
	off := s.autostartResult(req, launcher.Autostart{Enabled: false, Method: "systemd"})
	if notice, _ := off.Output["notice"].(string); !strings.Contains(notice, text.T("en", "autostart.wsl")) {
		t.Errorf("WSL notice when off: %q", notice)
	}
}

// Each systemd failure carries the sentence that tells the person what to do.
func TestAutostartFailureKeys(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		key  string
		line string
	}{
		{"no systemd", &launcher.AutostartError{Reason: "no_systemd", Command: "/opt/masamong start"}, "autostart.no_systemd", "/opt/masamong start"},
		{"no session", &launcher.AutostartError{Reason: "no_session"}, "autostart.no_session", ""},
		{"other", &launcher.AutostartError{Reason: "failed"}, "autostart.failed", ""},
		{"plain error", errors.New("disk full"), "autostart.failed", ""},
	} {
		key, pairs := autostartFailure(tc.err)
		if key != tc.key {
			t.Errorf("%s: key %q, want %q", tc.name, key, tc.key)
		}
		if tc.line != "" && (len(pairs) != 2 || pairs[0] != "line" || pairs[1] != tc.line) {
			t.Errorf("%s: pairs %v, want line %q", tc.name, pairs, tc.line)
		}
	}
}

func TestDetectWSLSeesWSLDistroName(t *testing.T) {
	t.Setenv("WSL_DISTRO_NAME", "Ubuntu")
	if !detectWSL() {
		t.Fatal("WSL_DISTRO_NAME must count as WSL")
	}
}
