package launcher

import (
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestAutostartWritesAndRemovesUserEntry(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("registry entry is exercised on Windows only by hand")
	}
	bin := t.TempDir()
	for _, n := range []string{"masamong", "masamongd"} {
		if err := os.WriteFile(filepath.Join(bin, n), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	old := executable
	executable = func() (string, error) { return filepath.Join(bin, "masamongd"), nil }
	defer func() { executable = old }()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("DISPLAY", ":0") // desktop session on Linux
	t.Setenv("MASAMONG_AUTOSTART_NO_EXEC", "1")
	root := filepath.Join(t.TempDir(), "data folder")
	if st := AutostartStatus(root); st.Enabled {
		t.Fatal("not registered yet")
	}
	st, err := SetAutostart(root, true)
	if err != nil || !st.Enabled {
		t.Fatalf("enable: %+v %v", st, err)
	}
	raw, err := os.ReadFile(st.Path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "data folder") || !strings.Contains(string(raw), filepath.Join(bin, "masamong")) {
		t.Fatalf("entry must run masamong for this data folder:\n%s", raw)
	}
	if other := AutostartStatus(root + "2"); other.Path == st.Path {
		t.Fatal("two data folders must not share one entry")
	}
	if st, err := SetAutostart(root, false); err != nil || st.Enabled {
		t.Fatalf("disable: %+v %v", st, err)
	}
}

// Without linger a systemd user service stops at logout and does not start with the server. What cannot be read is
// unknown, not off.
func TestLingerIsReadFromSystemd(t *testing.T) {
	u, err := user.Current()
	if err != nil {
		t.Skip(err)
	}
	old := lingerDir
	defer func() { lingerDir = old }()
	state := t.TempDir()

	lingerDir = filepath.Join(state, "missing", "linger") // no systemd here
	if got := lingerState(); got != "unknown" {
		t.Errorf("without systemd's folder: %q, want unknown", got)
	}
	lingerDir = filepath.Join(state, "linger") // systemd, and nobody lingers yet
	if got := lingerState(); got != "off" {
		t.Errorf("before the first user: %q, want off", got)
	}
	if err := os.Mkdir(lingerDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lingerDir, "someone-else"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := lingerState(); got != "off" {
		t.Errorf("another user lingers: %q, want off", got)
	}
	if err := os.WriteFile(filepath.Join(lingerDir, filepath.Base(u.Username)), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := lingerState(); runtime.GOOS != "windows" && got != "on" {
		t.Errorf("this user lingers: %q, want on", got)
	}
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		return // no such permission, or it does not hold
	}
	if err := os.Chmod(lingerDir, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(lingerDir, 0o755)
	if got := lingerState(); got != "unknown" {
		t.Errorf("an unreadable folder: %q, want unknown", got)
	}
}
