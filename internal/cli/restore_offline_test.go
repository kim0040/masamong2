package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"masamong/internal/action"
	"masamong/internal/application"
	"masamong/internal/launcher"
)

// command runs one command as a person on a terminal sees it, or as a script reads it.
func command(t *testing.T, root string, terminal bool, args ...string) (code int, printed string, res action.Result) {
	t.Helper()
	var out, errb bytes.Buffer
	code = run(context.Background(), append([]string{"--data-root", root}, args...), &out, &errb, false, terminal)
	if !terminal {
		if err := json.Unmarshal(out.Bytes(), &res); err != nil {
			t.Fatalf("%v: %v: %s", args, err, out.String())
		}
	}
	return code, out.String() + errb.String(), res
}

// Restoring with the service stopped only stages the backup: nothing restarts by itself, so the command
// says what loads it, and every command after it says the same instead of reporting broken maintenance.
func TestRestoreWithoutAServiceSaysWhatLoadsTheBackup(t *testing.T) {
	onTerminal(t)
	root := t.TempDir()
	if code, out, _ := command(t, root, true, "setup", "--instance", "moved"); code != 0 {
		t.Fatal(out)
	}
	_, _, made := command(t, root, false, "backup", "create")
	name, _ := made.Output["name"].(string)
	if name == "" {
		t.Fatalf("no backup: %+v", made)
	}
	start := `masamong --data-root "` + root + `" start`

	_, _, staged := command(t, root, false, "backup", "restore", "--name", name, "--confirm", name)
	if msg, _ := staged.Output["message"].(string); !staged.OK || !strings.Contains(msg, start) || strings.Contains(msg, "restarts") {
		t.Fatalf("restore answered %+v", staged)
	}
	for _, args := range [][]string{{"doctor"}, {"runtime", "status"}, {"backup", "list"}, {"backup", "restore", "--name", name, "--confirm", name}} {
		_, printed, _ := command(t, root, true, args...)
		if !strings.Contains(printed, start) || strings.Contains(printed, "stopped for maintenance") || strings.Contains(printed, "recovery required") {
			t.Errorf("%v on a terminal printed\n%s", args, printed)
		}
		_, raw, res := command(t, root, false, args...)
		state := res.Output
		if !res.OK {
			state = res.Error.Args
		}
		if state["waiting_for_start"] != true || state["case"] != "restore_requested" {
			t.Errorf("%v in JSON: %s", args, raw)
		}
		if strings.Contains(printed+raw, "maintenance.effect.") {
			t.Errorf("%v printed a translation key:\n%s\n%s", args, printed, raw)
		}
	}
	// what forgets the request is one readable line
	_, printed, _ := command(t, root, true, "doctor")
	if !strings.Contains(printed, `--maintenance cancel - Forgets the request.`) {
		t.Errorf("doctor does not say how to forget the restore:\n%s", printed)
	}
	if _, printed, _ = command(t, root, true, "--locale", "ko", "doctor"); !strings.Contains(printed, "복원") || !strings.Contains(printed, start) {
		t.Errorf("doctor in Korean:\n%s", printed)
	}

	// the start does what was promised, and nothing waits any more
	if err := application.RecoverMaintenance(root, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	if code, printed, _ := command(t, root, true, "doctor"); code != 0 || strings.Contains(printed, "maintenance") {
		t.Fatalf("doctor after the start: exit %d\n%s", code, printed)
	}
	if _, raw, res := command(t, root, false, "doctor"); !res.OK || res.Output["waiting_for_start"] != nil || res.Output["features"] == nil {
		t.Fatalf("doctor after the start: %s", raw)
	}
}

// An operation that did start, or a record nobody can read, still needs recovery: each command that can
// work is one line that says what it does.
func TestDoctorSpellsOutTheRecoveryCommands(t *testing.T) {
	onTerminal(t)
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "maintenance-operation.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"doctor"}, {"backup", "list"}} {
		_, printed, _ := command(t, root, true, args...)
		for _, want := range []string{"Masamong is stopped for maintenance", "could not be read", `--data-root "` + root + `" --maintenance cancel - Moves the unreadable record aside`} {
			if !strings.Contains(printed, want) {
				t.Errorf("%v does not print %q:\n%s", args, want, printed)
			}
		}
		_, raw, _ := command(t, root, false, args...)
		if strings.Contains(printed+raw, "maintenance.effect.") {
			t.Errorf("%v printed a translation key:\n%s\n%s", args, printed, raw)
		}
	}
}

// A service that is stopped for maintenance takes no commands, so doctor reads the state from the data
// folder. The restore it stopped over is not waiting for a start: the start is what failed.
func TestDoctorExplainsAServiceStoppedForMaintenance(t *testing.T) {
	onTerminal(t)
	root := t.TempDir()
	if code, out, _ := command(t, root, true, "setup", "--instance", "moved"); code != 0 {
		t.Fatal(out)
	}
	_, _, made := command(t, root, false, "backup", "create")
	name, _ := made.Output["name"].(string)
	if _, out, res := command(t, root, false, "backup", "restore", "--name", name, "--confirm", name); !res.OK {
		t.Fatal(out)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/api/health" { // what the maintenance console says to a sign-in
			_, _ = w.Write([]byte(`{"maintenance":true,"ready":false}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"maintenance":true,"ready":false}`))
	}))
	defer srv.Close()
	lock, err := launcher.AcquireLock(root)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	if err := launcher.WriteInfo(root, launcher.DaemonInfo{PID: 1, Bind: strings.TrimPrefix(srv.URL, "http://")}); err != nil {
		t.Fatal(err)
	}
	of := ` --data-root "` + root + `" `
	for _, args := range [][]string{{"doctor"}, {"backup", "list"}} {
		code, printed, _ := command(t, root, true, args...)
		last := -1
		for _, want := range []string{"Masamong is stopped for maintenance", "A backup restore was requested, but it could not be completed", "masamong" + of + "stop\n",
			"masamongd" + of + "--maintenance retry - Continues the interrupted work", "masamongd" + of + "--maintenance cancel - Forgets the request", "start Masamong again"} {
			at := strings.Index(printed, want)
			if at <= last {
				t.Errorf("%v does not print %q in its place:\n%s", args, want, printed)
			}
			last = at
		}
		_, raw, res := command(t, root, false, args...)
		if res.OK != (args[0] == "doctor") || (code == 0) != res.OK || strings.Contains(raw, "waiting_for_start") || !strings.Contains(raw, "recovery_commands") {
			t.Errorf("%v: exit %d, JSON %s", args, code, raw)
		}
	}
	if _, printed, _ := command(t, root, true, "runtime", "status"); strings.TrimSpace(printed) != "masamong is stopped for maintenance" {
		t.Errorf("runtime status printed %q", printed)
	}
}
