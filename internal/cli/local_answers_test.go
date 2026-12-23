package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"masamong/internal/action"
	"masamong/internal/application"
	"masamong/internal/launcher"
)

// An update asks the program it just downloaded for its version while the old service runs on the same
// default data folder. The answer must be the new program's own, not the running service's.
func TestVersionIsThisProgramsOwnWhileAServiceRuns(t *testing.T) {
	root := t.TempDir()
	t.Setenv("MASAMONG_DATA_ROOT", root)
	var asked atomic.Int32
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"action":"help.version","output":{"name":"masamong","version":"0.0.1"}}`))
	}))
	defer old.Close()
	lock, err := launcher.AcquireLock(root)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	if err := launcher.WriteInfo(root, launcher.DaemonInfo{PID: 1, Bind: strings.TrimPrefix(old.URL, "http://"), Version: "0.0.1"}); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"version", "--output", "json"}, {"--version"}, {"--version", "--output", "json"}, {"--output", "json", "version"}} {
		var out, errb bytes.Buffer
		if code := Run(context.Background(), args, &out, &errb, true); code != 0 {
			t.Fatalf("%v: exit %d, %s %s", args, code, out.String(), errb.String())
		}
		var res action.Result
		if err := json.Unmarshal(out.Bytes(), &res); err != nil {
			t.Fatalf("%v: %v: %s", args, err, out.String())
		}
		if !res.OK || res.Action != "help.version" || res.Output["version"] != application.Version || res.Output["web_build"] != true {
			t.Fatalf("%v answered %+v, want version %s", args, res, application.Version)
		}
	}
	if n := asked.Load(); n != 0 {
		t.Fatalf("%d requests went to the running service", n)
	}
}

// Asking the program about itself, or typing a command it does not have, must not create a data folder
// and must not open one: opening runs the database migrations of whatever version was asked.
func TestHelpVersionAndUnknownCommandsLeaveDataFoldersAlone(t *testing.T) {
	cases := []struct {
		args []string
		code int
		want string // in stdout
	}{
		{nil, 0, "masamong open"},
		{[]string{"help"}, 0, "masamong open"},
		{[]string{"--help"}, 0, "masamong open"},
		{[]string{"-h"}, 0, "masamong open"},
		{[]string{"backup", "list", "--help"}, 0, "masamong open"},
		{[]string{"--output", "json", "help"}, 0, `"action":"help.version"`},
		{[]string{"--output", "json"}, 0, `"action":"help.version"`},
		{[]string{"version"}, 0, `"version":"` + application.Version + `"`},
		{[]string{"--version"}, 0, `"version":"` + application.Version + `"`},
		{[]string{"staus"}, 1, `"code":"ACTION_UNKNOWN"`},
		{[]string{"--output", "json", "backup", "craete"}, 1, `"code":"ACTION_UNKNOWN"`},
		{[]string{"admin", "tokne"}, 2, ""},
	}
	for _, tc := range cases {
		missing := filepath.Join(t.TempDir(), "never-made")
		existing := t.TempDir()
		// not a database: opening it would fail or replace it, and either shows
		db := filepath.Join(existing, "masamong.db")
		if err := os.WriteFile(db, []byte("do not touch"), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, root := range []string{missing, existing} {
			for _, viaEnv := range []bool{false, true} {
				args := tc.args
				t.Setenv("MASAMONG_DATA_ROOT", root)
				if !viaEnv {
					t.Setenv("MASAMONG_DATA_ROOT", filepath.Join(existing, "wrong-folder"))
					args = append([]string{"--data-root", root}, args...)
				}
				var out, errb bytes.Buffer
				if code := Run(context.Background(), args, &out, &errb, false); code != tc.code || !strings.Contains(out.String(), tc.want) {
					t.Errorf("%v: exit %d (want %d), out %s, err %s", args, code, tc.code, out.String(), errb.String())
				}
			}
		}
		if _, err := os.Lstat(missing); !os.IsNotExist(err) {
			t.Errorf("%v created the data folder (%v)", tc.args, err)
		}
		entries, err := os.ReadDir(existing)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 {
			t.Errorf("%v left files in the data folder: %v", tc.args, entries)
		}
		if body, _ := os.ReadFile(db); string(body) != "do not touch" {
			t.Errorf("%v changed the database file", tc.args)
		}
	}
}

// `updates notes --version 1.2.3` names a release: only the option on its own asks for this program's.
func TestVersionOptionStaysAnInputAfterACommand(t *testing.T) {
	_, act, raw, err := ParseArgs([]string{"updates", "notes", "--version", "1.2.3"})
	if err != nil || act != "updates.notes" || string(raw) != `{"version":"1.2.3"}` {
		t.Fatalf("%s %s %v", act, raw, err)
	}
}

// A tool the operator defined is an Action without a catalog entry: scripts that call it by its name keep
// working, and it is told apart from a typing mistake by the data folder's own configuration.
func TestOperatorToolStillRunsByNameFromAScript(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	var errb bytes.Buffer
	if code := Run(ctx, []string{"--data-root", dir, "setup", "--instance", "gate"}, ioDiscard(), &errb, false); code != 0 {
		t.Fatal(errb.String())
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"numbers":[1,2,3]}`))
	}))
	defer srv.Close()
	body, err := os.ReadFile(filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	tool := "    lotto.latest:\n        description: lotto\n        params: [{name: round, required: true}]\n        http:\n            url: " + srv.URL + "/lotto/{round}\n"
	next := strings.Replace(string(body), "\ntools:\n", "\ntools:\n"+tool, 1)
	if next == string(body) {
		t.Fatal("the default configuration has no tools section to extend")
	}
	file := filepath.Join(t.TempDir(), "next.yaml")
	if err := os.WriteFile(file, []byte(next), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if code := Run(ctx, []string{"--data-root", dir, "config", "apply", "--file", file, "--base_revision", "1"}, &out, &errb, false); code != 0 {
		t.Fatalf("config apply: %s %s", out.String(), errb.String())
	}
	out.Reset()
	if code := Run(ctx, []string{"--data-root", dir, "lotto", "latest", "--round", "7"}, &out, &errb, false); code != 0 || !strings.Contains(out.String(), `"action":"lotto.latest"`) {
		t.Fatalf("exit %d: %s %s", code, out.String(), errb.String())
	}
}
