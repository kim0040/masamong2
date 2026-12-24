// Package launcher is what the Masamong icon runs: find the instance, reuse a running daemon or start
// one in the background, wait until the console answers, and open the default browser already signed
// in (one-time code, never the long-lived token in a URL). Closing the browser never stops the bot.
package launcher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"masamong/internal/fsutil"
	"masamong/internal/i18n"
)

// DefaultDataRoot is where a clicked launcher keeps its instance when none is given.
func DefaultDataRoot() string {
	if v := os.Getenv("MASAMONG_DATA_ROOT"); v != "" {
		return absolute(v)
	}
	return OSDataRoot()
}

// DataRoot is the data folder that --data-root names (nothing: the default one), as a full path. The service and what
// starts it at login keep the folder after the one it was typed in was left: `masamong --data-root friends autostart on`.
func DataRoot(option string) string {
	if option == "" {
		return DefaultDataRoot()
	}
	return absolute(option)
}

func absolute(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

// CommandFor spells a masamong command that reaches the same data folder when it is typed in this shell.
func CommandFor(dataRoot, command string) string {
	if filepath.Clean(dataRoot) == filepath.Clean(DefaultDataRoot()) {
		return "masamong " + command
	}
	return fmt.Sprintf(`masamong --data-root "%s" %s`, dataRoot, command)
}

// OSDataRoot is the platform's default data folder, ignoring MASAMONG_DATA_ROOT.
func OSDataRoot() string {
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "Masamong")
	case "windows":
		if v := os.Getenv("APPDATA"); v != "" {
			return filepath.Join(v, "Masamong")
		}
	}
	if v := os.Getenv("XDG_DATA_HOME"); v != "" {
		return filepath.Join(v, "masamong")
	}
	return filepath.Join(home, ".local", "share", "masamong")
}

// DaemonInfo is written by masamongd so launchers can find the running console.
type DaemonInfo struct {
	PID int `json:"pid"`
	// Supervisor is the masamongd --supervise process that restarts this one after a crash (0 = none).
	Supervisor int    `json:"supervisor,omitempty"`
	Bind       string `json:"bind"` // empty for a daemon that runs with its console turned off
	Started    string `json:"started"`
	Version    string `json:"version"`
	// PortTaken is the port the console is configured for, when another program holds it and Bind has another one.
	PortTaken string `json:"port_taken,omitempty"`
}

func infoPath(dataRoot string) string { return filepath.Join(dataRoot, "daemon.json") }

// WriteInfo records the running daemon (0600).
func WriteInfo(dataRoot string, info DaemonInfo) error {
	if err := fsutil.PrivateDir(dataRoot); err != nil {
		return err
	}
	raw, _ := json.Marshal(info)
	return fsutil.WriteAtomic(infoPath(dataRoot), raw, 0o600)
}

// RemoveInfo is called on clean shutdown.
func RemoveInfo(dataRoot string) { _ = os.Remove(infoPath(dataRoot)) }

// ReadInfo returns the recorded daemon, if any has a console.
func ReadInfo(dataRoot string) (DaemonInfo, bool) {
	raw, err := os.ReadFile(infoPath(dataRoot))
	if err != nil {
		return DaemonInfo{}, false
	}
	var info DaemonInfo
	return info, json.Unmarshal(raw, &info) == nil && info.Bind != ""
}

// InMaintenance reports whether a Health answer is from a daemon stopped for maintenance: it answers
// (so it is not "not ready"), its console is a plain instructions page, and the bot and schedulers are off.
func InMaintenance(health map[string]any) bool { return health["maintenance"] == true }

// Health asks a console whether it is up and which instance it serves.
func Health(ctx context.Context, bind string) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+hostPort(bind)+"/api/health", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&out); err != nil {
		return nil, err
	}
	if out["ok"] != true {
		return nil, errors.New("console not ready")
	}
	return out, nil
}

// hostPort turns a bind address into something a client can dial.
func hostPort(bind string) string {
	host, port, err := net.SplitHostPort(bind)
	if err != nil {
		return bind
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

// Options control Open.
type Options struct {
	DataRoot  string
	Locale    string // empty = English
	Daemon    string // masamongd path; empty = next to this executable, then $PATH
	NoBrowser bool
	// NoStart only looks for a running service: without one, Open returns ErrNotRunning and touches nothing.
	NoStart bool
	Wait    time.Duration // for the service Open starts, until it holds the data folder and answers; 0 = 25 s
	// MaxWait is for a service that holds the data folder and is still starting (0 = startPatience).
	MaxWait time.Duration
	Waiting func()                            // called once when Open waits for such a service; nil = silent
	Log     io.Writer                         // progress lines for a terminal; nil = silent
	OnceURL func(bind string) (string, error) // builds the one-time sign-in link
	// Token reads the console token. It is how Open proves that the recorded address is this data folder's
	// console before OnceURL builds a link for it; required whenever OnceURL is set.
	Token func() (string, error)
}

// Result says what Open did.
type Result struct {
	URL      string `json:"url"`
	Started  bool   `json:"started"` // false = an already running daemon was reused
	Bind     string `json:"bind"`
	LogFile  string `json:"log_file,omitempty"`
	Browser  bool   `json:"browser_opened"`
	DataRoot string `json:"data_root"`
	// Maintenance is true when the daemon is stopped for maintenance: URL is its instructions page (no
	// sign-in), not the console.
	Maintenance bool `json:"maintenance,omitempty"`
}

func (o Options) say(format string, args ...any) {
	if o.Log != nil {
		fmt.Fprintf(o.Log, format+"\n", args...)
	}
}

func (o Options) text(key string, args ...any) string { return i18n.New().T(o.Locale, key, args...) }

func (o Options) sayKey(key string, args ...any) {
	if o.Log != nil {
		fmt.Fprintln(o.Log, o.text(key, args...))
	}
}

// ErrNotRunning is Open's answer with NoStart when no service holds the data folder.
var ErrNotRunning = errors.New("masamong is not running")

// ErrStarting is a data folder in use whose console does not answer. A daemon removes the address record of the
// one before it when it takes the folder and writes its own once its console listens, so this is a service that
// is still starting (an unfinished restore, a migration or a slow disk can take minutes), or one that is ending:
// its record goes first. A masamong command that runs without a service holds the folder for a moment too.
var ErrStarting = errors.New("the service holds its data folder, but its console does not answer; it may still be starting or ending, so wait a moment and try again")

// ErrNoConsole is a service that runs with its console turned off. Commands reach a service only through its console,
// so nobody can ask this one anything, now or later: it is ended the way it was started.
var ErrNoConsole = errors.New("the service runs with its console turned off, so commands cannot reach it; stop or restart it where it was started: with its service manager, or with Ctrl+C in its terminal")

// NoAnswer is why no console answers for the service that holds dataRoot: ErrNoConsole when its record has no address,
// otherwise ErrStarting.
func NoAnswer(dataRoot string) error {
	if _, off := consoleOff(dataRoot); off {
		return ErrNoConsole
	}
	return ErrStarting
}

// WithoutConsole returns the record of the service that holds dataRoot, if it runs with its console turned off. It is
// not a stopped one, although nothing answers for it (ErrNoConsole).
func WithoutConsole(dataRoot string) (DaemonInfo, bool) {
	info, off := consoleOff(dataRoot)
	return info, off && lockHeld(dataRoot, "daemon.lock")
}

// consoleOff reads the record in dataRoot and reports whether it is of a service without a console: it has no address.
func consoleOff(dataRoot string) (DaemonInfo, bool) {
	var info DaemonInfo
	raw, err := os.ReadFile(infoPath(dataRoot))
	off := err == nil && json.Unmarshal(raw, &info) == nil && info.Bind == ""
	return info, off
}

// startPatience is how long Open waits for a service that is still starting. It only ends the wait for one that
// never gets a console.
const startPatience = 10 * time.Minute

// handover is how long a folder that was in use must stay free before Open starts a service in it. A restart
// leaves it free for an instant: a second daemon started then would push the restarted one aside, and with it
// what runs it (systemd, a container).
const handover = 2 * time.Second

// MayBeStarting reports whether waiting can help when the console of dataRoot's service does not answer or is not on
// record (see ErrStarting). It cannot when nobody holds the folder, when the service runs without a console, and in
// a folder this account cannot look into, which says nothing about its service.
func MayBeStarting(dataRoot string) bool {
	_, recorded := ReadInfo(dataRoot)
	return (recorded || unrecorded(dataRoot)) && lockHeld(dataRoot, "daemon.lock")
}

// unrecorded reports that no daemon has left a record, not even one without an address.
func unrecorded(dataRoot string) bool {
	_, err := os.Stat(infoPath(dataRoot))
	return errors.Is(err, fs.ErrNotExist)
}

// Open implements the icon click.
func Open(ctx context.Context, o Options) (Result, error) {
	res := Result{DataRoot: o.DataRoot}
	if o.NoStart && !lockHeld(o.DataRoot, "daemon.lock") {
		return res, ErrNotRunning
	}
	if err := fsutil.PrivateDir(o.DataRoot); err != nil {
		return res, fmt.Errorf("data folder %s: %w", o.DataRoot, err)
	}
	if o.Wait == 0 {
		o.Wait = 25 * time.Second
	}
	if o.MaxWait == 0 {
		o.MaxWait = startPatience
	}
	// A sign-in link is built only for a console that proved it belongs to this installation (see
	// verifyEndpoint); the maintenance page has no link, so it needs no proof and no token.
	var token string
	haveToken := false
	proofToken := func() (string, error) {
		if haveToken {
			return token, nil
		}
		if o.Token == nil {
			return "", errors.New("no token to prove the console with; the sign-in link was not built")
		}
		tok, err := o.Token()
		if err != nil {
			return "", fmt.Errorf("read the console token: %w", err)
		}
		token, haveToken = tok, true
		return tok, nil
	}
	bind := ""
	if info, ok := ReadInfo(o.DataRoot); ok {
		if h, err := Health(ctx, info.Bind); err == nil {
			found, maintenance := info.Bind, InMaintenance(h)
			if o.OnceURL != nil && !maintenance {
				// a record that does not prove itself is a stale one: while this folder's daemon holds its
				// lock it is starting and writes a fresh record, so provenBind waits for it; with no daemon
				// the record is dropped here and the daemon is started below
				tok, err := proofToken()
				if err != nil {
					return res, err
				}
				switch proven, err := provenBind(ctx, found, tok, o.DataRoot); {
				case err == nil:
					found = proven
				case ctx.Err() != nil || lockHeld(o.DataRoot, "daemon.lock"):
					return res, err
				default:
					found = ""
				}
			}
			if found != "" {
				bind, res.Maintenance = found, maintenance
				o.sayKey("daemon.already_running", "bind", hostPort(bind))
			}
		}
	}
	if bind == "" && o.NoStart {
		return res, NoAnswer(o.DataRoot)
	}
	if bind == "" {
		var err error
		if bind, err = o.await(ctx, &res, proofToken); err != nil {
			return res, err
		}
	}
	res.Bind = hostPort(bind)
	url := "http://" + res.Bind + "/"
	if res.Maintenance {
		o.sayKey("daemon.maintenance_opening")
	} else if o.OnceURL != nil {
		if u, err := o.OnceURL(bind); err == nil {
			url = u
		}
	}
	res.URL = url
	if !o.NoBrowser {
		if err := OpenBrowser(url); err == nil {
			res.Browser = true
		} else {
			o.sayKey("daemon.no_browser", "url", url)
		}
	}
	return res, nil
}

// await returns the console's address once it answers. It starts the service if nobody holds the data folder.
// While somebody does, a second daemon could only fail, so none is started before the folder is free.
func (o Options) await(ctx context.Context, res *Result, proofToken func() (string, error)) (string, error) {
	began := time.Now()
	deadline := began.Add(o.Wait)    // for a console that is on record, and for the service started here
	tell := began                    // from when on it is worth a word that this takes long
	lastHeld := began.Add(-handover) // nobody had the folder: a service is started at once
	for {
		held := lockHeld(o.DataRoot, "daemon.lock")
		if held {
			lastHeld = time.Now()
		} else if !res.Started && time.Since(lastHeld) >= handover {
			if err := o.start(res); err != nil {
				return "", err
			}
			deadline = time.Now().Add(o.Wait)
			tell = deadline
		}
		// The record may still be the stale one until the daemon replaces it: a console that answers but
		// does not prove itself is not used, and the record is read again.
		var unproven error
		if info, ok := ReadInfo(o.DataRoot); ok {
			if h, err := Health(ctx, info.Bind); err == nil {
				if res.Maintenance = InMaintenance(h); o.OnceURL == nil || res.Maintenance {
					return info.Bind, nil
				}
				tok, err := proofToken()
				if err != nil {
					return "", err
				}
				if unproven = verifyEndpoint(ctx, info.Bind, tok); unproven == nil {
					return info.Bind, nil
				}
			}
		}
		now := time.Now()
		switch {
		case held && unrecorded(o.DataRoot) && now.Sub(began) < o.MaxWait: // still starting: it takes the time it takes
			if o.Waiting != nil && !now.Before(tell) {
				o.Waiting()
				o.Waiting = nil
			}
			deadline = now.Add(o.Wait) // the console gets this long to answer once it is on record
		case !held && !res.Started: // it just got free: a service is started in a moment
		case !now.Before(deadline):
			why := unproven
			if why == nil && held {
				why = NoAnswer(o.DataRoot)
			}
			if !res.Started { // the one that holds the folder was started by somebody else
				return "", why
			}
			if why != nil {
				return "", fmt.Errorf("masamong did not become ready in %s; see %s: %w", o.Wait, res.LogFile, why)
			}
			return "", fmt.Errorf("masamong did not become ready in %s; see %s", o.Wait, res.LogFile)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// start runs the daemon in the background, under its supervisor.
func (o Options) start(res *Result) error {
	daemon, err := findDaemon(o.Daemon, o.Locale)
	if err != nil {
		return err
	}
	logDir := filepath.Join(o.DataRoot, "logs")
	if err := fsutil.PrivateDir(logDir); err != nil {
		return fmt.Errorf("log folder %s: %w", logDir, err)
	}
	// masamongd writes its own rotating logs/daemon.log; its stdout/stderr (a crash trace, if any)
	// go to daemon.out, started afresh once it passes 5 MiB so it stays bounded too
	res.LogFile = filepath.Join(logDir, "daemon.log")
	outPath := filepath.Join(logDir, "daemon.out")
	flags := os.O_CREATE | os.O_APPEND | os.O_WRONLY
	if st, err := os.Stat(outPath); err == nil && st.Size() > 5<<20 {
		flags = os.O_CREATE | os.O_TRUNC | os.O_WRONLY
	}
	lf, err := os.OpenFile(outPath, flags, 0o600)
	if err != nil {
		return err
	}
	if err := fsutil.PrivateFile(outPath); err != nil {
		_ = lf.Close()
		return fmt.Errorf("protect daemon output log %s: %w", outPath, err)
	}
	// --supervise: a crash is answered by starting the daemon again (see cmd/masamongd/supervise.go)
	cmd := exec.Command(daemon, "--supervise", "--data-root", o.DataRoot, "--web")
	cmd.Stdout, cmd.Stderr = lf, lf
	detach(cmd)
	o.sayKey("daemon.starting_background")
	if err := cmd.Start(); err != nil {
		_ = lf.Close()
		return fmt.Errorf("start %s: %w", daemon, err)
	}
	_ = lf.Close()
	_ = cmd.Process.Release()
	res.Started = true
	return nil
}

func findDaemon(explicit, locale string) (string, error) {
	if explicit != "" {
		return explicit, nil
	}
	name := "masamongd"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	folder := "."
	if self, err := executable(); err == nil {
		if r, err := filepath.EvalSymlinks(self); err == nil {
			self = r
		}
		folder = filepath.Dir(self)
		p := filepath.Join(folder, name)
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	key := "daemon.masamongd_missing"
	if runtime.GOOS == "windows" {
		key = "daemon.masamongd_missing_windows"
	}
	return "", errors.New(i18n.New().T(locale, key, "folder", folder))
}

// OpenBrowser opens url in the user's default browser.
func OpenBrowser(url string) error {
	if os.Getenv("MASAMONG_NO_BROWSER") != "" {
		return errors.New("MASAMONG_NO_BROWSER is set")
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	return cmd.Start()
}

// ConnectOptions control Connect.
type ConnectOptions struct {
	Host           string // user@host, as ssh understands it
	Key            string // the key file of ssh -i; empty = as ssh is set up
	SSHPort        int    // the port of ssh -p; 0 = as ssh is set up
	RemoteDataRoot string // empty = the remote default
	RemoteCommand  string // masamong on the remote side (default "masamong")
	LocalPort      int    // 0 = pick a free one
	Log            io.Writer
	Locale         string // empty = English
}

// connectPoll is how often Connect asks the forwarded console whether it answers.
var connectPoll = 250 * time.Millisecond

// connectWait is how long it does so (a sign-in link stays valid for two minutes).
var connectWait = 100 * time.Second

func noSSHError(locale string) error {
	key := "connect.no_ssh"
	if runtime.GOOS == "windows" {
		key = "connect.no_ssh_windows"
	}
	return errors.New(i18n.New().T(locale, key))
}

// Connect manages a remote instance from this computer's browser: it asks the remote launcher to
// start (or reuse) the daemon and mint a one-time link, forwards a local port to the remote console
// over SSH, opens the local browser, and keeps the tunnel until ctx ends. Nothing listens publicly.
func Connect(ctx context.Context, o ConnectOptions) error {
	if o.Host == "" {
		return errors.New("host required (user@host)")
	}
	if strings.HasPrefix(o.Host, "-") || strings.ContainsAny(o.Host, " \t\n") {
		// ssh would read "-oProxyCommand=…" as an option and run it
		return fmt.Errorf("%q is not a host (user@host)", o.Host)
	}
	if o.RemoteCommand == "" {
		// `ssh host cmd` runs a non-login shell, which usually lacks the per-user install folder
		o.RemoteCommand = `PATH="$HOME/.local/bin:/usr/local/bin:$PATH" masamong`
	}
	text := func(key string, args ...any) string { return i18n.New().T(o.Locale, key, args...) }
	sayText := func(key string, args ...any) {
		if o.Log != nil {
			fmt.Fprintln(o.Log, text(key, args...))
		}
	}
	if o.LocalPort != 0 {
		// whatever has the port would answer for the server: another Masamong here looks just like it
		l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", o.LocalPort))
		if err != nil {
			key := "connect.port_taken"
			if o.LocalPort < 1 || o.LocalPort > 65535 || (runtime.GOOS != "windows" && errors.Is(err, os.ErrPermission)) {
				key = "connect.port_refused" // Windows says "permission denied" of a port that a program holds
			}
			return errors.New(text(key, "port", o.LocalPort))
		}
		_ = l.Close()
	}
	var login []string
	if o.Key != "" {
		login = append(login, "-i", o.Key)
	}
	if o.SSHPort != 0 {
		login = append(login, "-p", strconv.Itoa(o.SSHPort))
	}
	login = append(login, o.Host)
	remote := []string{o.RemoteCommand}
	if o.RemoteDataRoot != "" {
		remote = append(remote, "--data-root", shellQuote(o.RemoteDataRoot))
	}
	remote = append(remote, "open", "--no-browser", "--output", "json")
	sayText("connect.asking", "host", o.Host)
	var errOut strings.Builder
	cmd := exec.CommandContext(ctx, "ssh", append(slices.Clone(login), strings.Join(remote, " "))...)
	cmd.Stderr = &errOut
	if o.Log != nil {
		cmd.Stderr = o.Log // at once: the remote command says there why it waits, and that can take minutes
	}
	out, err := cmd.Output()
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return noSSHError(o.Locale)
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			switch ee.ExitCode() {
			case 127:
				return errors.New(text("connect.not_found", "host", o.Host))
			case 255:
				return errors.New(text("connect.no_connection", "host", o.Host))
			}
		}
		if msg := strings.TrimSpace(errOut.String()); msg != "" {
			return fmt.Errorf("remote open failed: %w: %s", err, msg)
		}
		return fmt.Errorf("remote open failed: %w", err)
	}
	var r struct {
		OK     bool `json:"ok"`
		Output struct {
			URL  string `json:"url"`
			Bind string `json:"bind"`
		} `json:"output"`
	}
	if err := json.Unmarshal(out, &r); err != nil || r.Output.URL == "" {
		return fmt.Errorf("unexpected reply from remote masamong: %s", strings.TrimSpace(string(out)))
	}
	_, rport, err := net.SplitHostPort(r.Output.Bind)
	if err != nil {
		return err
	}
	lport := o.LocalPort
	if lport == 0 {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return err
		}
		lport = l.Addr().(*net.TCPAddr).Port
		_ = l.Close()
	}
	sayText("connect.again")
	tunnel := exec.CommandContext(ctx, "ssh", append([]string{"-N", "-o", "ExitOnForwardFailure=yes",
		"-L", fmt.Sprintf("127.0.0.1:%d:127.0.0.1:%s", lport, rport)}, login...)...)
	tunnel.Stderr = o.Log
	if err := tunnel.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return noSSHError(o.Locale)
		}
		return err
	}
	done := make(chan error, 1)
	go func() { done <- tunnel.Wait() }()
	local := fmt.Sprintf("127.0.0.1:%d", lport)
	healthy := false
	wait := time.NewTimer(connectWait)
	defer wait.Stop()
	poll := time.NewTicker(connectPoll)
	defer poll.Stop()
	for !healthy {
		select {
		case <-done:
			return errors.New(text("connect.tunnel_failed"))
		default:
		}
		if _, err := Health(ctx, local); err == nil {
			healthy = true
			break
		}
		select {
		case <-ctx.Done():
			_ = tunnel.Process.Kill()
			<-done
			return ctx.Err()
		case <-done:
			return errors.New(text("connect.tunnel_failed"))
		case <-wait.C:
			select {
			case <-done:
				return errors.New(text("connect.tunnel_failed"))
			default:
			}
			_ = tunnel.Process.Kill()
			<-done
			return errors.New(text("connect.console_timeout", "host", o.Host))
		case <-poll.C:
		}
	}
	url := strings.Replace(r.Output.URL, hostPort(r.Output.Bind), local, 1)
	if err := OpenBrowser(url); err != nil {
		sayText("daemon.no_browser", "url", url)
	} else {
		sayText("connect.opened", "bind", local)
	}
	select {
	case <-ctx.Done():
		_ = tunnel.Process.Kill()
		<-done
		return ctx.Err()
	case <-done:
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New(text("connect.ended", "host", o.Host))
	}
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// Running reports whether a named lock (tray.lock) is held by another process.
func Running(dataRoot, lockName string) bool { return lockHeld(dataRoot, lockName) }

// errLockHeld is a single-owner lock that another process holds.
var errLockHeld = errors.New("another masamong is already running")

// acquireRetrying retries a held lock for a moment: a Running check can hold it for an instant, and
// an owner starting just then must not exit thinking another copy runs.
func acquireRetrying(try func() (*Lock, error)) (*Lock, error) {
	var err error
	for i := 0; i < 10; i++ {
		var l *Lock
		if l, err = try(); err == nil || !errors.Is(err, errLockHeld) {
			return l, err
		}
		time.Sleep(20 * time.Millisecond)
	}
	return nil, err
}

// Spawn starts a detached copy of this program with args (the tray from `open`).
func Spawn(args ...string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(self, args...)
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// DesktopSession reports whether a graphical session is available for icons and browsers.
func DesktopSession() bool {
	switch runtime.GOOS {
	case "darwin", "windows":
		return os.Getenv("SSH_CONNECTION") == "" || os.Getenv("DISPLAY") != ""
	}
	return desktopSession()
}
