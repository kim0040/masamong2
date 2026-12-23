//go:build !windows

package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// install.sh asks the new program for its version before it installs it. That question must not reach the
// person's data folder: with the service stopped, a program that looks there opens (and migrates) the live
// database although it is not installed yet. The archive here holds such a program, as older releases are.
func TestInstallScriptKeepsTheNewProgramAwayFromTheDataFolder(t *testing.T) {
	script, err := os.ReadFile(filepath.Join("..", "..", "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	archive, home, live, prefix := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	const program = `#!/bin/sh
root="${MASAMONG_DATA_ROOT:-$HOME/data}"
[ -d "$root" ] && echo "opened: $*" >>"$root/masamong.db"
echo '{"ok":true,"output":{"version":"9.9.9","running":false}}'
`
	for name, body := range map[string]string{"install.sh": string(script), "masamong": program, "masamongd": program} {
		if err := os.WriteFile(filepath.Join(archive, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	db := filepath.Join(live, "masamong.db")
	if err := os.WriteFile(db, []byte("live"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", filepath.Join(archive, "install.sh"), "--prefix", prefix, "--no-modify-path")
	cmd.Env = append(os.Environ(), "HOME="+home, "MASAMONG_DATA_ROOT="+live)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("install.sh: %v\n%s", err, out)
	}
	for _, name := range []string{"masamong", "masamongd"} {
		if got, err := os.ReadFile(filepath.Join(prefix, "bin", name)); err != nil || string(got) != program {
			t.Fatalf("%s was not installed: %v\n%s", name, err, out)
		}
	}
	if got, _ := os.ReadFile(db); strings.TrimSpace(string(got)) != "live" {
		t.Fatalf("the installer let the new program open the database: %q", got)
	}
}

// An update that meets a service which is still starting cannot restart it yet. The script says so: otherwise the
// service goes on with the old version and nobody knows.
func TestInstallScriptSaysThatAStartingServiceNeedsARestart(t *testing.T) {
	script, err := os.ReadFile(filepath.Join("..", "..", "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	archive, home, prefix := t.TempDir(), t.TempDir(), t.TempDir()
	asked := filepath.Join(t.TempDir(), "asked")
	program := "#!/bin/sh\necho \"$*\" >>'" + asked + "'\n" + `echo '{"ok":true,"output":{"version":"9.9.9","running":false,"starting":true}}'` + "\n"
	bin := filepath.Join(prefix, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{filepath.Join(archive, "install.sh"): string(script), filepath.Join(archive, "masamong"): program,
		filepath.Join(archive, "masamongd"): program, filepath.Join(bin, "masamong"): program} {
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("sh", filepath.Join(archive, "install.sh"), "--prefix", prefix, "--no-modify-path")
	cmd.Env = append(os.Environ(), "HOME="+home, "MASAMONG_DATA_ROOT="+filepath.Join(home, "data"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("install.sh: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "still starting with the old version") || !strings.Contains(string(out), "masamong restart") {
		t.Errorf("the script says nothing about the starting service:\n%s", out)
	}
	if raw, _ := os.ReadFile(asked); strings.Contains(string(raw), "restart") || !strings.Contains(string(raw), "status") {
		t.Errorf("the script ran:\n%s", raw)
	}
}

// What an update says about a service it leaves running with the old version. An older program calls one that is still
// starting "not running" and has no word for it; the new one, which is in place by then, knows it.
func TestInstallScriptNamesTheServiceItCouldNotRestart(t *testing.T) {
	script, err := os.ReadFile(filepath.Join("..", "..", "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	const older, stopped, up = `"running":false`, `"running":false,"starting":false`, `"running":true,"starting":false`
	for name, tc := range map[string]struct {
		before, after string // the status of the installed program, and of the new one; no before = nothing was installed
		says          string // empty = nothing about a service
		restarts      bool
	}{
		"starting, and the installed version cannot say so": {older, `"running":false,"starting":true`, "still starting with the old version: run 'masamong restart'", false},
		"it came up while the files were replaced":          {older, up, "restarted the running service", true},
		"stopped, by an installed version that cannot say":  {older, stopped, "", false},
		"stopped":                     {stopped, up, "", false}, // it was asked, and somebody else started this one with the new files
		"running without its console": {`"console":false,"running":true,"starting":false`, "", "console is turned off: restart it where it was started", false},
		"running without its console, and only the new version knows": {older, `"console":false,"running":true,"starting":false`, "console is turned off: restart it where it was started", false},
		"a first installation": {"", up, "", false},
	} {
		t.Run(name, func(t *testing.T) {
			archive, home, prefix := t.TempDir(), t.TempDir(), t.TempDir()
			asked := filepath.Join(t.TempDir(), "asked")
			program := func(which, status string) string {
				return "#!/bin/sh\necho \"" + which + " $*\" >>'" + asked + "'\n" + `echo '{"ok":true,"output":{"version":"9.9.9",` + status + "}}'\n"
			}
			files := map[string]string{filepath.Join(archive, "install.sh"): string(script), filepath.Join(archive, "masamong"): program("new", tc.after),
				filepath.Join(archive, "masamongd"): program("new", tc.after)}
			bin := filepath.Join(prefix, "bin")
			if tc.before != "" {
				if err := os.Mkdir(bin, 0o755); err != nil {
					t.Fatal(err)
				}
				files[filepath.Join(bin, "masamong")] = program("old", tc.before)
			}
			for path, body := range files {
				if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command("sh", filepath.Join(archive, "install.sh"), "--prefix", prefix, "--no-modify-path")
			cmd.Env = append(os.Environ(), "HOME="+home, "MASAMONG_DATA_ROOT="+filepath.Join(home, "data"))
			raw, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("install.sh: %v\n%s", err, raw)
			}
			var said []string // about a service, before the list of commands at the end
			for _, line := range strings.Split(strings.Split(string(raw), "\nNext:")[0], "\n") {
				if strings.Contains(line, "service") {
					said = append(said, line)
				}
			}
			if got := strings.Join(said, "\n"); tc.says == "" && got != "" || len(said) > 1 || !strings.Contains(got, tc.says) {
				t.Errorf("the script says %q, want %q", got, tc.says)
			}
			calls, _ := os.ReadFile(asked)
			if got := strings.Contains(string(calls), "new restart"); got != tc.restarts || strings.Contains(string(calls), "old restart") {
				t.Errorf("the script ran\n%s", calls)
			}
		})
	}
}
