package launcher

import (
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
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
	t.Setenv("SSH_CONNECTION", "")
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

// The command for a crontab line names the full path of masamong and pins a data folder that is not the default.
func TestAutostartCrontabLineQuotesTheDataFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("crontab is not the fallback on Windows")
	}
	bin, err := filepath.EvalSymlinks(t.TempDir()) // the line names the programs themselves, not a link to them
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"masamong", "masamongd"} {
		if err := os.WriteFile(filepath.Join(bin, n), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	old := executable
	executable = func() (string, error) { return filepath.Join(bin, "masamongd"), nil }
	defer func() { executable = old }()
	t.Setenv("MASAMONG_DATA_ROOT", "")
	root := filepath.Join(t.TempDir(), "data folder")
	want := filepath.Join(bin, "masamong") + ` --data-root "` + root + `" start`
	if got := autostartCrontabLine(root); got != want {
		t.Errorf("crontab line %q, want %q", got, want)
	}
}

// linuxSystemdTest prepares a Linux data folder that registers with a fake systemctl on PATH.
func linuxSystemdTest(t *testing.T) (root, bin string) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("systemd user services are the headless server registration on Linux")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "")
	t.Setenv("XDG_CURRENT_DESKTOP", "")
	t.Setenv("SSH_CONNECTION", "")
	t.Setenv("MASAMONG_AUTOSTART_NO_EXEC", "")
	t.Setenv("MASAMONG_DATA_ROOT", "")
	t.Setenv("XDG_RUNTIME_DIR", "")
	oldSystemd, oldRun, oldLinger := systemdSystemDir, runUserRoot, lingerDir
	systemdSystemDir, runUserRoot, lingerDir = t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "linger")
	t.Cleanup(func() { systemdSystemDir, runUserRoot, lingerDir = oldSystemd, oldRun, oldLinger })
	bin = t.TempDir()
	for _, n := range []string{"masamong", "masamongd"} {
		if err := os.WriteFile(filepath.Join(bin, n), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	old := executable
	executable = func() (string, error) { return filepath.Join(bin, "masamongd"), nil }
	t.Cleanup(func() { executable = old })
	return filepath.Join(t.TempDir(), "data folder"), bin
}

const fakeSystemctl = `#!/bin/sh
echo "XDG=$XDG_RUNTIME_DIR $*" >> "$FAKE_SYSTEMCTL_LOG"
case " $* " in
*" daemon-reload "*)
  if [ "$FAKE_SYSTEMCTL_MODE" = "reload-fail" ]; then
    echo "Failed to reload units" >&2
    exit 1
  fi
  exit 0 ;;
*" enable "*)
  case "$FAKE_SYSTEMCTL_MODE" in
  bus)
    echo "Failed to connect to bus: No medium found" >&2
    exit 1 ;;
  bus-until-runtime)
    if [ -n "$XDG_RUNTIME_DIR" ]; then
      mkdir -p "$(dirname "$FAKE_LINK")"
      ln -sf "$FAKE_UNIT" "$FAKE_LINK"
      exit 0
    fi
    echo "Failed to connect to bus: No medium found" >&2
    exit 1 ;;
  fail)
    echo "systemctl enable refused the unit" >&2
    exit 1 ;;
  *)
    mkdir -p "$(dirname "$FAKE_LINK")"
    ln -sf "$FAKE_UNIT" "$FAKE_LINK"
    exit 0 ;;
  esac ;;
esac
exit 0
`

// fakeLoginctl refuses, as systems do that leave this to an administrator, unless FAKE_LINGER names the folder.
const fakeLoginctl = `#!/bin/sh
echo "loginctl $*" >> "$FAKE_SYSTEMCTL_LOG"
[ -n "$FAKE_LINGER" ] && mkdir -p "$FAKE_LINGER" && : > "$FAKE_LINGER/$3"
`

func withFakeSystemctl(t *testing.T, mode, unit, link, logPath string) {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{"systemctl": fakeSystemctl, "loginctl": fakeLoginctl} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+"/usr/bin:/bin")
	t.Setenv("FAKE_SYSTEMCTL_MODE", mode)
	t.Setenv("FAKE_SYSTEMCTL_LOG", logPath)
	t.Setenv("FAKE_UNIT", unit)
	t.Setenv("FAKE_LINK", link)
}

// Without the link that default.target wants to load, the unit file alone does not start anything.
func TestSystemdAutostartNeedsTheWantedByLink(t *testing.T) {
	root, _ := linuxSystemdTest(t)
	unit := AutostartStatus(root).Path
	link := systemdLink(unit)
	if err := os.MkdirAll(filepath.Dir(unit), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unit, []byte("[Unit]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if st := AutostartStatus(root); st.Enabled {
		t.Fatal("a unit file without its link reported enabled")
	}
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(unit, link); err != nil {
		t.Fatal(err)
	}
	if st := AutostartStatus(root); !st.Enabled {
		t.Fatal("a unit with its link reported off")
	}
	// tests that set no-exec have only the unit file to look at
	t.Setenv("MASAMONG_AUTOSTART_NO_EXEC", "1")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if st := AutostartStatus(root); !st.Enabled {
		t.Fatal("no-exec must count the unit file while the link is gone")
	}
	t.Setenv("MASAMONG_AUTOSTART_NO_EXEC", "")
	if st := AutostartStatus(root); st.Enabled {
		t.Fatal("without no-exec the unit file alone must not count")
	}
}

// ssh -X sets DISPLAY on a server where nobody logs in to a desktop: an entry of the desktop would never run there.
func TestAutostartOverSSHIsForTheServer(t *testing.T) {
	root, _ := linuxSystemdTest(t)
	for _, tc := range []struct{ display, ssh, desktop, want string }{
		{"", "", "", "systemd"},
		{":0", "", "", "xdg"},
		{"localhost:10.0", "192.0.2.7 50000 192.0.2.1 22", "", "systemd"},
		{":0", "192.0.2.7 50000 192.0.2.1 22", "GNOME", "xdg"}, // a desktop that was started from an SSH login
	} {
		t.Setenv("DISPLAY", tc.display)
		t.Setenv("SSH_CONNECTION", tc.ssh)
		t.Setenv("XDG_CURRENT_DESKTOP", tc.desktop)
		if st := AutostartStatus(root); st.Method != tc.want || st.Enabled {
			t.Errorf("DISPLAY=%q SSH_CONNECTION=%q XDG_CURRENT_DESKTOP=%q: %s, enabled %v, want %s", tc.display, tc.ssh, tc.desktop, st.Method, st.Enabled, tc.want)
		}
	}
}

// What was switched on at the desktop is seen and switched off over SSH, and the other way round.
func TestAutostartIsFoundFromAnyLogin(t *testing.T) {
	root, _ := linuxSystemdTest(t)
	t.Setenv("MASAMONG_AUTOSTART_NO_EXEC", "1")
	atDesktop := func() { t.Setenv("DISPLAY", ":0") }
	overSSH := func() { t.Setenv("DISPLAY", "") }
	entries := func() (n int) {
		for _, dir := range []string{"autostart", filepath.Join("systemd", "user")} {
			files, _ := filepath.Glob(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), dir, "masamong-*"))
			n += len(files)
		}
		return n
	}
	for _, tc := range []struct {
		name          string
		first, second func()
		method        string
	}{{"on at the desktop", atDesktop, overSSH, "xdg"}, {"on over SSH", overSSH, atDesktop, "systemd"}} {
		t.Run(tc.name, func(t *testing.T) {
			tc.first()
			if st, err := SetAutostart(root, true); err != nil || !st.Enabled || st.Method != tc.method {
				t.Fatalf("on: %+v, %v", st, err)
			}
			tc.second()
			if st, err := SetAutostart(root, true); err != nil || !st.Enabled || st.Method != tc.method || entries() != 1 {
				t.Fatalf("seen from the other login: %+v, %v, %d entries", st, err, entries())
			}
			if st, err := SetAutostart(root, false); err != nil || st.Enabled || entries() != 0 {
				t.Fatalf("off: %+v, %v, %d entries", st, err, entries())
			}
		})
	}
	// an older version looked only at the login and could register both
	atDesktop()
	for _, dir := range []string{"autostart", filepath.Join("systemd", "user")} {
		name := map[string]string{"autostart": ".desktop"}[dir]
		if name == "" {
			name = ".service"
		}
		path := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), dir, "masamong-"+instanceID(root)+name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if st, err := SetAutostart(root, false); err != nil || st.Enabled || entries() != 0 {
		t.Fatalf("both off: %+v, %v, %d entries", st, err, entries())
	}
}

// On a server the bot must also run while nobody is logged in. Switching it on sees to that, once; where only an
// administrator may, the status says so and the command names the user.
func TestSystemdAutostartOutlivesTheLogin(t *testing.T) {
	root, _ := linuxSystemdTest(t)
	u, err := user.Current()
	if err != nil {
		t.Skip(err)
	}
	unit, logPath := AutostartStatus(root).Path, filepath.Join(t.TempDir(), "log")
	withFakeSystemctl(t, "ok", unit, systemdLink(unit), logPath)
	if st, err := SetAutostart(root, true); err != nil || !st.Enabled || st.Linger != "off" {
		t.Fatalf("refused: %+v, %v", st, err)
	}
	if want := "sudo loginctl enable-linger " + u.Username; LingerCommand() != want {
		t.Errorf("the command is %q, want %q", LingerCommand(), want)
	}
	t.Setenv("FAKE_LINGER", lingerDir)
	for i := 0; i < 2; i++ {
		if st, err := SetAutostart(root, true); err != nil || !st.Enabled || st.Linger != "on" {
			t.Fatalf("allowed: %+v, %v", st, err)
		}
	}
	raw, _ := os.ReadFile(logPath)
	if ask := "loginctl --no-ask-password enable-linger " + u.Username + "\n"; strings.Count(string(raw), ask) != 2 {
		t.Errorf("want two questions, one refused and one allowed:\n%s", raw)
	}
}

// systemd failures are errors that say what to do; a registration that already worked stays on with a note.
func TestSystemdAutostartReportsWhatFailed(t *testing.T) {
	root, bin := linuxSystemdTest(t)
	unit := AutostartStatus(root).Path
	link := systemdLink(unit)
	line := filepath.Join(bin, "masamong") + ` --data-root "` + root + `" start`

	t.Run("no systemctl on PATH", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		st, err := SetAutostart(root, true)
		var ae *AutostartError
		if !errors.As(err, &ae) || ae.Reason != "no_systemd" || ae.Command != line {
			t.Fatalf("status %+v, err %v, want no_systemd with command %q", st, err, line)
		}
		if _, err := os.Stat(unit); !os.IsNotExist(err) {
			t.Fatalf("the unit file is left behind: %v", err)
		}
		if AutostartStatus(root).Enabled {
			t.Fatal("status must be off after the failure")
		}
	})

	t.Run("systemd is not running", func(t *testing.T) {
		old := systemdSystemDir
		systemdSystemDir = filepath.Join(t.TempDir(), "missing")
		t.Cleanup(func() { systemdSystemDir = old })
		logPath := filepath.Join(t.TempDir(), "log")
		withFakeSystemctl(t, "ok", unit, link, logPath)
		_, err := SetAutostart(root, true)
		var ae *AutostartError
		if !errors.As(err, &ae) || ae.Reason != "no_systemd" {
			t.Fatalf("err %v, want no_systemd", err)
		}
		if _, err := os.Stat(unit); !os.IsNotExist(err) {
			t.Fatalf("the unit file is left behind: %v", err)
		}
	})

	t.Run("enable needs a session", func(t *testing.T) {
		logPath := filepath.Join(t.TempDir(), "log")
		withFakeSystemctl(t, "bus", unit, link, logPath)
		_, err := SetAutostart(root, true)
		var ae *AutostartError
		if !errors.As(err, &ae) || ae.Reason != "no_session" || !strings.Contains(ae.Detail, "Failed to connect to bus") {
			t.Fatalf("err %v, want no_session with the bus sentence", err)
		}
		if _, err := os.Stat(unit); !os.IsNotExist(err) {
			t.Fatalf("the unit file is left behind: %v", err)
		}
		if AutostartStatus(root).Enabled {
			t.Fatal("status must be off after the failure")
		}
	})

	t.Run("the second try uses the user's runtime folder", func(t *testing.T) {
		logPath := filepath.Join(t.TempDir(), "log")
		withFakeSystemctl(t, "bus-until-runtime", unit, link, logPath)
		uidDir := filepath.Join(runUserRoot, strconv.Itoa(os.Geteuid()))
		if err := os.MkdirAll(uidDir, 0o755); err != nil {
			t.Fatal(err)
		}
		st, err := SetAutostart(root, true)
		if err != nil || !st.Enabled {
			t.Fatalf("set %+v, err %v", st, err)
		}
		raw, _ := os.ReadFile(logPath)
		if strings.Count(string(raw), "enable") < 2 || !strings.Contains(string(raw), "XDG="+uidDir+" ") {
			t.Fatalf("the second try did not set XDG_RUNTIME_DIR:\n%s", raw)
		}
	})

	t.Run("success creates the link and disable removes it", func(t *testing.T) {
		// clear a leftover link from the previous try
		_ = os.Remove(link)
		_ = os.Remove(unit)
		logPath := filepath.Join(t.TempDir(), "log")
		withFakeSystemctl(t, "ok", unit, link, logPath)
		st, err := SetAutostart(root, true)
		if err != nil || !st.Enabled {
			t.Fatalf("set %+v, err %v", st, err)
		}
		if _, err := os.Lstat(link); err != nil {
			t.Fatalf("the link was not made: %v", err)
		}
		if st, err := SetAutostart(root, false); err != nil || st.Enabled {
			t.Fatalf("off %+v, err %v", st, err)
		}
		if _, err := os.Lstat(link); !os.IsNotExist(err) {
			t.Fatalf("the link is left behind: %v", err)
		}
		if _, err := os.Stat(unit); !os.IsNotExist(err) {
			t.Fatalf("the unit file is left behind: %v", err)
		}
	})

	t.Run("an already enabled registration survives a failing enable", func(t *testing.T) {
		logPath := filepath.Join(t.TempDir(), "log")
		withFakeSystemctl(t, "ok", unit, link, logPath)
		if st, err := SetAutostart(root, true); err != nil || !st.Enabled {
			t.Fatalf("first enable: %+v %v", st, err)
		}
		withFakeSystemctl(t, "fail", unit, link, logPath)
		st, err := SetAutostart(root, true)
		if err != nil || !st.Enabled {
			t.Fatalf("re-enable must keep it on: %+v %v", st, err)
		}
		if !strings.Contains(st.Note, "systemctl enable refused the unit") {
			t.Fatalf("the failure output is not in the note: %q", st.Note)
		}
		if _, err := os.Stat(unit); err != nil {
			t.Fatalf("the unit file was removed: %v", err)
		}
	})

	t.Run("a failing daemon-reload is handled like a failing enable", func(t *testing.T) {
		_ = os.Remove(link)
		_ = os.Remove(unit)
		logPath := filepath.Join(t.TempDir(), "log")
		withFakeSystemctl(t, "reload-fail", unit, link, logPath)
		_, err := SetAutostart(root, true)
		var ae *AutostartError
		if !errors.As(err, &ae) || ae.Reason != "failed" || !strings.Contains(ae.Detail, "Failed to reload units") {
			t.Fatalf("err %v, want failed with the reload output", err)
		}
		if _, err := os.Stat(unit); !os.IsNotExist(err) {
			t.Fatalf("the unit file is left behind: %v", err)
		}
		if _, err := os.Lstat(link); !os.IsNotExist(err) {
			t.Fatalf("the link is left behind: %v", err)
		}
		// already on: stays on with the output in the note
		withFakeSystemctl(t, "ok", unit, link, logPath)
		if st, err := SetAutostart(root, true); err != nil || !st.Enabled {
			t.Fatalf("first enable: %+v %v", st, err)
		}
		withFakeSystemctl(t, "reload-fail", unit, link, logPath)
		st, err := SetAutostart(root, true)
		if err != nil || !st.Enabled || !strings.Contains(st.Note, "Failed to reload units") {
			t.Fatalf("an already enabled registration: %+v %v", st, err)
		}
	})

	t.Run("no-exec counts the unit file alone", func(t *testing.T) {
		_ = os.Remove(link)
		_ = os.Remove(unit)
		t.Setenv("MASAMONG_AUTOSTART_NO_EXEC", "1")
		if st, err := SetAutostart(root, true); err != nil || !st.Enabled {
			t.Fatalf("set: %+v %v", st, err)
		}
		if _, err := os.Lstat(link); !os.IsNotExist(err) {
			t.Fatal("no-exec must not create a link")
		}
		t.Setenv("MASAMONG_AUTOSTART_NO_EXEC", "")
		if AutostartStatus(root).Enabled {
			t.Fatal("without no-exec the unit file alone must not count")
		}
	})
}
