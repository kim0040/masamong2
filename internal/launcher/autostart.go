package launcher

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Starting at login registers the Masamong command with the operating system for the current user
// only (no administrator rights):
//
//	macOS    ~/Library/LaunchAgents/app.masamong.<id>.plist (launchd, RunAtLoad; the icon is restarted after a crash)
//	Linux    ~/.config/autostart/masamong-<id>.desktop on a desktop session,
//	         otherwise a systemd user unit ~/.config/systemd/user/masamong-<id>.service
//	Windows  HKCU\Software\Microsoft\Windows\CurrentVersion\Run value Masamong-<id>
//
// <id> comes from the data folder, so two instances on one computer do not collide. On a desktop the
// registered command is `masamong tray` (menu bar icon, which starts the service under its supervisor,
// masamongd --supervise, so a crashed service comes back on every system); without one it is the
// service itself, which systemd restarts.

// Autostart is the current registration.
type Autostart struct {
	Supported bool     `json:"supported"`
	Enabled   bool     `json:"enabled"`
	Method    string   `json:"method"` // launchd | xdg | systemd | registry
	Path      string   `json:"path,omitempty"`
	Command   []string `json:"command,omitempty"`
	Note      string   `json:"note,omitempty"`
	// Linger, for systemd: "on" when this user's services run without a login, "off" when they stop at the last
	// logout and wait for the next login, "unknown" when it could not be read; empty where there is no such thing.
	Linger string `json:"linger,omitempty"`
}

// AutostartError says why starting at login could not be registered with systemd.
type AutostartError struct {
	Reason  string // no_systemd | no_session | failed
	Detail  string
	Command string // the command for a crontab line that starts Masamong
}

func (e *AutostartError) Error() string {
	if e.Detail != "" {
		return e.Detail
	}
	return "start at login could not be changed: " + e.Reason
}

func instanceID(dataRoot string) string {
	abs, err := filepath.Abs(dataRoot)
	if err != nil {
		abs = dataRoot
	}
	sum := sha256.Sum256([]byte(abs))
	return hex.EncodeToString(sum[:4])
}

// executable is os.Executable (tests point it at a fake install).
var executable = os.Executable

// Binaries returns the masamong CLI and masamongd paths installed next to the running program.
func Binaries() (cli, daemon string, err error) {
	self, err := executable()
	if err != nil {
		return "", "", err
	}
	if r, err := filepath.EvalSymlinks(self); err == nil {
		self = r
	}
	dir := filepath.Dir(self)
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	cli, daemon = filepath.Join(dir, "masamong"+ext), filepath.Join(dir, "masamongd"+ext)
	if _, err := os.Stat(cli); err != nil {
		return "", "", fmt.Errorf("masamong not found next to %s", self)
	}
	return cli, daemon, nil
}

func desktopSession() bool {
	return os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "" || os.Getenv("XDG_CURRENT_DESKTOP") != ""
}

// desktopLogin reports whether somebody logs in to a desktop here, so that what starts with the desktop will start.
// `ssh -X` sets DISPLAY on a server that has none.
func desktopLogin() bool {
	return desktopSession() && (os.Getenv("SSH_CONNECTION") == "" || os.Getenv("XDG_CURRENT_DESKTOP") != "")
}

// autostartCommand is what runs at login.
func autostartCommand(dataRoot string, desktop bool) ([]string, error) {
	cli, daemon, err := Binaries()
	if err != nil {
		return nil, err
	}
	if desktop {
		// `tray` shows the menu bar icon and starts the service; a build without the icon just starts it
		return []string{cli, "--data-root", dataRoot, "tray"}, nil
	}
	return []string{daemon, "--data-root", dataRoot, "--web"}, nil
}

func home() string {
	h, _ := os.UserHomeDir()
	return h
}

// autostartPath is the entry this instance is registered with, whatever kind of login asks: what was switched on at
// the desktop is seen, and can be switched off, over SSH. Without one it is the entry that fits this login.
func autostartPath(dataRoot string) (string, string) {
	id := instanceID(dataRoot)
	switch runtime.GOOS {
	case "darwin":
		return filepath.Join(home(), "Library", "LaunchAgents", "app.masamong."+id+".plist"), "launchd"
	case "windows":
		return `HKCU\Software\Microsoft\Windows\CurrentVersion\Run\Masamong-` + id, "registry"
	}
	cfg := os.Getenv("XDG_CONFIG_HOME")
	if cfg == "" {
		cfg = filepath.Join(home(), ".config")
	}
	entry := filepath.Join(cfg, "autostart", "masamong-"+id+".desktop")
	unit := filepath.Join(cfg, "systemd", "user", "masamong-"+id+".service")
	linux := runtime.GOOS == "linux" // a headless BSD has no systemd; use rc.d or cron @reboot
	switch {
	case registered(entry, "xdg"):
		return entry, "xdg"
	case linux && registered(unit, "systemd"):
		return unit, "systemd"
	case desktopLogin():
		return entry, "xdg"
	case linux:
		return unit, "systemd"
	}
	return "", "unsupported"
}

// registered reports whether the entry at path starts Masamong at login.
func registered(path, method string) bool {
	switch method {
	case "registry":
		name := filepath.Base(path)
		out, err := reg("query", filepath.Dir(path), "/v", name).CombinedOutput()
		return err == nil && strings.Contains(string(out), name)
	case "systemd":
		if os.Getenv("MASAMONG_AUTOSTART_NO_EXEC") == "" {
			path = systemdLink(path) // without the link the unit does not start
		}
	}
	_, err := os.Lstat(path)
	return err == nil
}

// unregister removes the entry at path.
func unregister(path, method string) error {
	switch method {
	case "registry":
		_ = reg("delete", filepath.Dir(path), "/v", filepath.Base(path), "/f").Run()
		return nil
	case "systemd":
		if os.Getenv("MASAMONG_AUTOSTART_NO_EXEC") == "" {
			_ = exec.Command("systemctl", "--user", "disable", filepath.Base(path)).Run()
		}
		if err := os.Remove(systemdLink(path)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// lingerDir has one file per user whose services run without a login (systemd-logind; tests point it elsewhere).
var lingerDir = "/var/lib/systemd/linger"

// systemdSystemDir is systemd's runtime folder; without it the system does not run systemd.
var systemdSystemDir = "/run/systemd/system"

// runUserRoot holds one runtime folder per user id.
var runUserRoot = "/run/user"

// systemdLink is the link that systemd's default.target wants: it exists only while the unit is enabled.
func systemdLink(unitPath string) string {
	return filepath.Join(filepath.Dir(unitPath), "default.target.wants", filepath.Base(unitPath))
}

// autostartCrontabLine is the command of the crontab line that starts Masamong on a system without systemd.
func autostartCrontabLine(dataRoot string) string {
	cli := "masamong"
	if c, _, err := Binaries(); err == nil {
		cli = c
	}
	if filepath.Clean(dataRoot) != filepath.Clean(DefaultDataRoot()) {
		return cli + ` --data-root "` + dataRoot + `" start`
	}
	return cli + " start"
}

func lingerState() string {
	const unknown = "unknown"
	u, err := user.Current()
	if err != nil {
		return unknown
	}
	if _, err := os.Stat(filepath.Join(lingerDir, u.Username)); err == nil {
		return "on"
	} else if !errors.Is(err, os.ErrNotExist) {
		return unknown
	}
	// logind makes the folder with the first such user, so without it nobody lingers
	if _, err := os.Stat(filepath.Dir(lingerDir)); err != nil {
		return unknown
	}
	return "off"
}

// letLinger asks systemd to run this user's services without a login: a server needs it, and nobody should have to know
// about it. Some servers leave that to an administrator (LingerCommand).
func letLinger() bool {
	u, err := user.Current()
	if err != nil || lingerState() == "on" {
		return err == nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "loginctl", "--no-ask-password", "enable-linger", u.Username).Run() == nil
}

// LingerCommand is what an administrator runs where this user may not switch it on.
func LingerCommand() string {
	name := "$USER"
	if u, err := user.Current(); err == nil {
		name = u.Username
	}
	return "sudo loginctl enable-linger " + name
}

// AutostartStatus reports whether this instance starts at login.
func AutostartStatus(dataRoot string) Autostart {
	path, method := autostartPath(dataRoot)
	if method == "unsupported" {
		return Autostart{Method: method, Note: "start at login needs a desktop session or systemd on " + runtime.GOOS + "; run `masamong start` from rc.d or cron @reboot"}
	}
	st := Autostart{Supported: true, Method: method, Path: path, Enabled: registered(path, method)}
	if method == "systemd" {
		st.Linger = lingerState()
	}
	if cmd, err := autostartCommand(dataRoot, method != "systemd"); err == nil {
		st.Command = cmd
	} else {
		st.Note = err.Error()
	}
	return st
}

// SetAutostart turns starting at login on or off.
func SetAutostart(dataRoot string, enabled bool) (Autostart, error) {
	path, method := autostartPath(dataRoot)
	if method == "unsupported" {
		st := AutostartStatus(dataRoot)
		if !enabled {
			return st, nil
		}
		return st, &AutostartError{Reason: "no_systemd", Detail: st.Note, Command: autostartCrontabLine(dataRoot)}
	}
	if !enabled {
		for {
			if err := unregister(path, method); err != nil {
				return AutostartStatus(dataRoot), err
			}
			// it may have been switched on once at the desktop and once over SSH
			next, nextMethod := autostartPath(dataRoot)
			if next == path || !registered(next, nextMethod) {
				return AutostartStatus(dataRoot), nil
			}
			path, method = next, nextMethod
		}
	}
	cmd, err := autostartCommand(dataRoot, method != "systemd")
	if err != nil {
		return AutostartStatus(dataRoot), err
	}
	var body string
	switch method {
	case "launchd":
		var args strings.Builder
		for _, a := range cmd {
			args.WriteString("    <string>" + xmlEscape(a) + "</string>\n")
		}
		body = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>app.masamong.` + instanceID(dataRoot) + `</string>
  <key>ProgramArguments</key>
  <array>
` + args.String() + `  </array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key>
  <dict>
    <key>SuccessfulExit</key><false/>
  </dict>
  <key>ProcessType</key><string>Interactive</string>
</dict>
</plist>
`
	case "xdg":
		body = "[Desktop Entry]\nType=Application\nName=Masamong\nComment=Start Masamong at login\nExec=" + desktopExec(cmd) +
			"\nIcon=masamong\nTerminal=false\nX-GNOME-Autostart-enabled=true\n"
	case "systemd":
		body = "[Unit]\nDescription=Masamong\nAfter=network-online.target\n\n[Service]\nExecStart=" + desktopExec(cmd) +
			"\nRestart=on-failure\nRestartSec=5\n\n[Install]\nWantedBy=default.target\n"
	case "registry":
		quoted := make([]string, len(cmd))
		for i, a := range cmd {
			quoted[i] = `"` + a + `"`
		}
		if out, err := reg("add", filepath.Dir(path), "/v", filepath.Base(path), "/t", "REG_SZ", "/d", strings.Join(quoted, " "), "/f").CombinedOutput(); err != nil {
			return AutostartStatus(dataRoot), fmt.Errorf("reg add: %v: %s", err, strings.TrimSpace(string(out)))
		}
		return AutostartStatus(dataRoot), nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return AutostartStatus(dataRoot), err
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		return AutostartStatus(dataRoot), err
	}
	if method == "systemd" && os.Getenv("MASAMONG_AUTOSTART_NO_EXEC") == "" {
		return enableSystemd(dataRoot, path)
	}
	return AutostartStatus(dataRoot), nil
}

// enableSystemd runs systemctl for the unit that was just written. A registration that was already enabled
// before the call keeps working even when systemctl fails now; a new one is removed again and reported.
func enableSystemd(dataRoot, unitPath string) (Autostart, error) {
	_, linkErr := os.Lstat(systemdLink(unitPath))
	wasEnabled := linkErr == nil
	fail := func(reason, detail string) (Autostart, error) {
		if wasEnabled {
			st := AutostartStatus(dataRoot)
			st.Note = detail
			return st, nil
		}
		_ = os.Remove(systemdLink(unitPath))
		_ = os.Remove(unitPath)
		return AutostartStatus(dataRoot), &AutostartError{Reason: reason, Detail: detail, Command: autostartCrontabLine(dataRoot)}
	}
	if _, err := exec.LookPath("systemctl"); err != nil {
		return fail("no_systemd", err.Error())
	}
	if st, err := os.Stat(systemdSystemDir); err != nil || !st.IsDir() {
		detail := "systemd is not running on this system"
		if err != nil {
			detail = err.Error()
		}
		return fail("no_systemd", detail)
	}
	run := func(env []string) (ok bool, reason, detail string) {
		reload := exec.Command("systemctl", "--user", "daemon-reload")
		reload.Env = env
		reloadOut, reloadErr := reload.CombinedOutput()
		enable := exec.Command("systemctl", "--user", "enable", filepath.Base(unitPath))
		enable.Env = env
		out, err := enable.CombinedOutput()
		if err == nil && reloadErr == nil {
			return true, "", ""
		}
		text := strings.TrimSpace(string(out))
		if text == "" {
			text = strings.TrimSpace(string(reloadOut))
		}
		detail = text
		if detail == "" {
			if err != nil {
				detail = err.Error()
			} else {
				detail = reloadErr.Error()
			}
		}
		all := string(out) + "\n" + string(reloadOut)
		if strings.Contains(all, "Failed to connect to bus") || strings.Contains(all, "XDG_RUNTIME_DIR") {
			return false, "no_session", detail
		}
		return false, "failed", detail
	}
	ok, reason, detail := run(os.Environ())
	if !ok && reason == "no_session" && os.Getenv("XDG_RUNTIME_DIR") == "" {
		// a shell opened with su or sudo -i lacks the runtime folder of a user whose services can run
		if dir := filepath.Join(runUserRoot, strconv.Itoa(os.Geteuid())); dirExists(dir) {
			ok, reason, detail = run(append(os.Environ(), "XDG_RUNTIME_DIR="+dir))
		}
	}
	if !ok {
		return fail(reason, detail)
	}
	lingers := letLinger()
	st := AutostartStatus(dataRoot)
	if lingers {
		st.Linger = "on" // also where the state cannot be read
	}
	return st, nil
}

func dirExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

func xmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace(s)
}

// desktopExec quotes arguments for Exec= lines (desktop entries and systemd units).
func desktopExec(cmd []string) string {
	out := make([]string, len(cmd))
	for i, a := range cmd {
		if strings.ContainsAny(a, " \t\"'\\$") {
			a = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "$", `\$`).Replace(a) + `"`
		}
		out[i] = a
	}
	return strings.Join(out, " ")
}
