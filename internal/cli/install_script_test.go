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
