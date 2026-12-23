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
	"time"

	"masamong/internal/action"
	"masamong/internal/i18n"
	"masamong/internal/launcher"
	"masamong/internal/transport/web"
)

// startingRoot is a data folder that a service has taken without a console listening yet, as in the minutes after an
// update or a restore.
func startingRoot(t *testing.T) (string, *launcher.Lock) {
	t.Helper()
	if !web.Embedded() {
		t.Skip("built without the console: a service never answers, starting or not")
	}
	root := t.TempDir()
	lock, err := launcher.AcquireLock(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lock.Release)
	if !launcher.Running(root, "daemon.lock") {
		t.Skip("this system cannot see its own process's lock as held")
	}
	return root, lock
}

// "Not running", or nothing but "not available", is what makes somebody start the service again or end it in the
// middle of a migration.
func TestCommandsSayThatTheServiceIsStarting(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("CI", "")
	trayClosed := false
	old := stopTray
	stopTray = func(string) error { trayClosed = true; return nil }
	t.Cleanup(func() { stopTray = old })
	root, lock := startingRoot(t)
	text := i18n.New()

	for _, tc := range []struct {
		args []string
		code int
		key  string
	}{
		{[]string{"status"}, 0, "daemon.starting"},
		{[]string{"stop"}, 1, "daemon.starting_stop"},
		{[]string{"doctor"}, 1, "daemon.starting"},
		{[]string{"backup", "list"}, 1, "daemon.starting"},
		{[]string{"admin", "token"}, 1, "daemon.starting"},
		{[]string{"admin", "url"}, 1, "daemon.starting"},
		{[]string{"admin", "token", "rotate"}, 1, "daemon.starting"},
	} {
		// a script finds it in a field of its own; running keeps its meaning
		var out, errb bytes.Buffer
		if code := run(context.Background(), append([]string{"--data-root", root, "--output", "json"}, tc.args...), &out, &errb, true, false); code != tc.code {
			t.Errorf("%v: exit %d, want %d: %s %s", tc.args, code, tc.code, out.String(), errb.String())
		}
		var res action.Result
		if err := json.Unmarshal(out.Bytes(), &res); err != nil {
			t.Errorf("%v: %v: %q, stderr %q", tc.args, err, out.String(), errb.String())
			continue
		}
		state := res.Output
		if res.Error != nil && state["starting"] == nil {
			state = res.Error.Args
		}
		if res.OK != (tc.code == 0) || state["starting"] != true || state["running"] == true || state["stopped"] == true {
			t.Errorf("%v: %s", tc.args, out.String())
		}

		// a person reads one sentence, in the language asked for
		out.Reset()
		errb.Reset()
		if code := run(context.Background(), append([]string{"--data-root", root, "--locale", "ko"}, tc.args...), &out, &errb, true, true); code != tc.code {
			t.Errorf("%v: exit %d, want %d", tc.args, code, tc.code)
		}
		want, _, _ := strings.Cut(text.T("ko", tc.key), "{command}")
		if got := out.String() + errb.String(); !text.Has(tc.key) || !strings.Contains(got, want) || strings.Contains(got, "not running") {
			t.Errorf("%v says %q, want %q", tc.args, got, want)
		}
	}
	if trayClosed {
		t.Error("the icon was closed although the service was not stopped")
	}

	// an address left by a service that is gone says nothing while nobody holds the folder
	lock.Release()
	if err := launcher.WriteInfo(root, launcher.DaemonInfo{PID: 1, Bind: "127.0.0.1:1"}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if code := run(context.Background(), []string{"--data-root", root, "--output", "json", "status"}, &out, ioDiscard(), true, false); code != 0 {
		t.Fatalf("exit %d", code)
	}
	var res action.Result
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Output["running"] != false || res.Output["starting"] != false {
		t.Fatalf("a stopped service: %s", out.String())
	}
}

// start and open wait for a service that is starting already, tell a person why nothing happens, and do not call it a
// failure of a service they never started when it takes longer than they wait.
func TestStartWaitsForAServiceThatIsStarting(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("CI", "")
	openWait, openMaxWait = 100*time.Millisecond, 600*time.Millisecond
	t.Cleanup(func() { openWait, openMaxWait = 0, 0 })
	root, _ := startingRoot(t)
	t.Setenv("PATH", filepath.Join(t.TempDir(), "never-made")) // where a masamongd would be found
	wait, end := i18n.New().T("ko", "daemon.starting_wait"), i18n.New().T("ko", "daemon.starting")
	for _, name := range []string{"start", "open"} {
		var out, errb bytes.Buffer
		args := []string{"--data-root", root, "--no-tray", "--no-browser", "--locale", "ko", "--output", "json", name}
		if code := run(context.Background(), args, &out, &errb, true, false); code != 1 {
			t.Fatalf("%s: exit %d: %s", name, code, out.String())
		}
		if got := errb.String(); strings.Count(got, wait) != 1 {
			t.Fatalf("%s for a script says %q, want why it waits", name, got)
		}
		var res action.Result
		if err := json.Unmarshal(out.Bytes(), &res); err != nil {
			t.Fatalf("%s: %v: %s", name, err, out.String())
		}
		if res.OK || res.Output["starting"] != true || res.Output["started"] != false || res.Error.MessageKey != "daemon.starting" {
			t.Fatalf("%s: %s", name, out.String())
		}
		out.Reset()
		errb.Reset()
		if code := run(context.Background(), []string{"--data-root", root, "--no-tray", "--no-browser", "--locale", "ko", name}, &out, &errb, true, true); code != 1 {
			t.Fatalf("%s: exit %d", name, code)
		}
		if got := errb.String(); strings.Count(got, wait) != 1 || strings.Count(got, end) != 1 {
			t.Fatalf("%s says %q, want why it waits and, once, why it stopped waiting", name, got)
		}
	}
}

// A service that runs with its console turned off answers no command, however often one is tried again. The answer says
// that and how to end it, not "wait a moment and try again".
func TestNobodyIsAskedToWaitForAServiceWithoutItsConsole(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("CI", "")
	openWait, openMaxWait = 100*time.Millisecond, 100*time.Millisecond
	t.Cleanup(func() { openWait, openMaxWait = 0, 0 })
	root, _ := startingRoot(t)
	t.Setenv("PATH", filepath.Join(t.TempDir(), "never-made")) // where a masamongd would be found
	if err := launcher.WriteInfo(root, launcher.DaemonInfo{PID: 1}); err != nil {
		t.Fatal(err)
	}
	const key = "daemon.no_console"
	text := i18n.New()
	if !text.Has(key) {
		t.Errorf("no text %s", key)
	}
	for _, args := range [][]string{{"stop"}, {"restart"}, {"start"}, {"open"}, {"doctor"}, {"backup", "list"}, {"admin", "token"}, {"admin", "url"}, {"admin", "token", "rotate"}} {
		var out, errb bytes.Buffer
		if code := run(context.Background(), append([]string{"--data-root", root, "--no-tray", "--no-browser", "--output", "json"}, args...), &out, &errb, true, false); code != 1 {
			t.Errorf("%v: exit %d, want 1: %s %s", args, code, out.String(), errb.String())
		}
		var res action.Result
		if err := json.Unmarshal(out.Bytes(), &res); err != nil {
			t.Errorf("%v: %v: %q, stderr %q", args, err, out.String(), errb.String())
			continue
		}
		if res.OK || res.Error == nil || res.Error.MessageKey != key || res.Error.Retryable || res.Output["starting"] == true || res.Output["stopped"] == true || res.Output["started"] == true {
			t.Errorf("%v: %s", args, out.String())
		}

		out.Reset()
		errb.Reset()
		if code := run(context.Background(), append([]string{"--data-root", root, "--no-tray", "--no-browser", "--locale", "ko"}, args...), &out, &errb, true, true); code != 1 {
			t.Errorf("%v: exit %d, want 1", args, code)
		}
		if got := out.String() + errb.String(); !strings.Contains(got, text.T("ko", key)) {
			t.Errorf("%v says %q, want %q", args, got, text.T("ko", key))
		}
	}
}

// A data folder of another account cannot be looked into: whether its service starts, runs or is gone is unknown, so
// nobody is told to wait for the end of a start.
func TestAFolderThatCannotBeReadIsNotCalledStarting(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("file modes do not lock this account out")
	}
	root := filepath.Join(t.TempDir(), "other")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "daemon.lock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(root, 0o700) })
	for _, args := range [][]string{{"status"}, {"stop"}, {"doctor"}, {"admin", "token"}, {"admin", "token", "rotate"}} {
		var out, errb bytes.Buffer
		run(context.Background(), append([]string{"--data-root", root, "--output", "json"}, args...), &out, &errb, true, false)
		if got := out.String() + errb.String(); strings.Contains(got, `"starting":true`) || strings.Contains(got, "daemon.starting") {
			t.Errorf("%v: %s", args, got)
		}
	}
}
