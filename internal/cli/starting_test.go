package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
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
	root, lock := startingRoot(t)
	t.Setenv("PATH", filepath.Join(t.TempDir(), "never-made")) // where a masamongd would be found
	if err := launcher.WriteInfo(root, launcher.DaemonInfo{PID: 4711, Supervisor: 4710, Version: "v0", Started: "then"}); err != nil {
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

	// it runs: "not running" would make somebody start a second one, and a script would do so by itself
	status := func(tty bool, args ...string) (string, map[string]any) {
		t.Helper()
		var out, errb bytes.Buffer
		if code := run(context.Background(), append([]string{"--data-root", root, "status"}, args...), &out, &errb, true, tty); code != 0 || errb.Len() > 0 {
			t.Errorf("status %v: exit %d: %s %s", args, code, out.String(), errb.String())
		}
		var res action.Result
		if !tty {
			if err := json.Unmarshal(out.Bytes(), &res); err != nil {
				t.Fatalf("status %v: %v: %q", args, err, out.String())
			}
		}
		return out.String(), res.Output
	}
	raw, got := status(false, "--output", "json", "--locale", "en")
	want := map[string]any{"running": true, "console": false, "starting": false, "maintenance": false, "pid": 4711.0, "supervisor_pid": 4710.0,
		"version": "v0", "started": "then", "message": text.T("en", key), "data_root": root, "autostart": got["autostart"]}
	if !reflect.DeepEqual(got, want) { // no address, and nothing that only its console could tell
		t.Errorf("status: %s, want %v", raw, want)
	}
	if said, _ := status(true, "--locale", "ko"); said != text.T("ko", key)+"\n" {
		t.Errorf("status says %q, want %q", said, text.T("ko", key))
	}
	lock.Release() // killed: its record stays behind
	if raw, got := status(false, "--output", "json"); got["running"] != false || got["starting"] != false || got["console"] != nil || got["pid"] != nil {
		t.Errorf("status of a stopped service: %s", raw)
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
	// nor is it called stopped: that would make somebody start a second service. A folder of one's own can hold the
	// record of a service that another account runs.
	mine := t.TempDir()
	if err := os.WriteFile(filepath.Join(mine, "daemon.json"), []byte(`{"bind":"127.0.0.1:1"}`), 0); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{root, filepath.Join(root, "inside"), mine} {
		for _, cmd := range []string{"status", "stop"} {
			for _, tty := range []bool{false, true} {
				var out, errb bytes.Buffer
				code := run(context.Background(), []string{"--data-root", dir, cmd}, &out, &errb, true, tty)
				if got := out.String() + errb.String(); code != 1 || strings.Contains(got, "not running") || strings.Contains(got, `"running":false`) ||
					!strings.Contains(errb.String(), "may not read the data folder "+dir) {
					t.Errorf("%s %s: exit %d, %s", cmd, dir, code, got)
				}
			}
		}
	}
}

// A stop makes nothing: not the folder somebody mistyped, and no sign-in token in a folder that has no service. Nor
// does it change who may read what is there already.
func TestStopMakesNothing(t *testing.T) {
	old := stopTray
	stopTray = func(string) error { return nil }
	t.Cleanup(func() { stopTray = old })
	missing := filepath.Join(t.TempDir(), "mistyped")
	for _, tty := range []bool{false, true} {
		var out, errb bytes.Buffer
		code := run(context.Background(), []string{"--data-root", missing, "stop"}, &out, &errb, true, tty)
		got := strings.ReplaceAll(out.String(), `\\`, `\`) // JSON writes the separators of a Windows path twice
		if code != 0 || errb.Len() > 0 || !strings.Contains(got, missing) || !strings.Contains(got, "does not exist") {
			t.Errorf("exit %d, stdout %s, stderr %s", code, got, errb.String())
		}
	}
	if _, err := os.Lstat(missing); !os.IsNotExist(err) {
		t.Errorf("stop made the folder: %v", err)
	}

	other := t.TempDir() // a folder of somebody's, not an instance
	if err := os.Chmod(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "notes.txt"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if code := run(context.Background(), []string{"--data-root", other, "--output", "json", "stop"}, &out, &errb, true, false); code != 0 || !strings.Contains(out.String(), `"stopped":false`) {
		t.Errorf("exit %d, stdout %s, stderr %s", code, out.String(), errb.String())
	}
	if left, _ := os.ReadDir(other); len(left) != 1 {
		t.Errorf("stop left %v", left)
	}
	if runtime.GOOS != "windows" {
		for name, want := range map[string]os.FileMode{other: 0o755, filepath.Join(other, "notes.txt"): 0o644} {
			if st, err := os.Stat(name); err != nil || st.Mode().Perm() != want {
				t.Errorf("%s: %v %v", name, st.Mode(), err)
			}
		}
	}
}
