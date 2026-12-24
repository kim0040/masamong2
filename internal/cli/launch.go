package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"time"

	"masamong/internal/action"
	"masamong/internal/errcode"
	"masamong/internal/i18n"
	"masamong/internal/launcher"
	"masamong/internal/transport/web"
	"masamong/internal/tray"
)

// stopTray is replaced in tests.
var stopTray = launcher.StopTray

// openWait and openMaxWait are launcher.Options' waits for start and open; 0 = its defaults. Tests shorten them.
var openWait, openMaxWait time.Duration

// notReady is the answer of a command that needs the console of a service which holds its data folder but does
// not answer: it is still starting, or ending (launcher.ErrStarting), or it runs with its console turned off
// (launcher.ErrNoConsole). Nobody is told to wait where that does not help.
func notReady(act, key, dataRoot, locale string) action.Result {
	args := map[string]any{"starting": true}
	switch {
	case errors.Is(launcher.NoAnswer(dataRoot), launcher.ErrNoConsole):
		key, args = "daemon.no_console", nil
	case !web.Embedded() || !launcher.MayBeStarting(dataRoot):
		key, args = "features.reason.unavailable", nil
	}
	res := action.Fail(action.Request{Action: act, RequestID: "cli"}, errcode.IO, key,
		i18n.New().T(locale, key, "command", launcher.CommandFor(dataRoot, "stop")), args)
	res.Error.Retryable = args != nil
	return res
}

// lockedOut reports that this account may not read the data folder, or the record of the service in it. Whether a
// service runs there is not known then: "not running" would make somebody start a second one.
func lockedOut(dataRoot string) bool {
	for _, path := range []string{dataRoot, filepath.Join(dataRoot, "daemon.json")} {
		f, err := os.Open(path)
		if err == nil {
			_ = f.Close()
		} else if errors.Is(err, fs.ErrPermission) {
			return true
		}
	}
	return false
}

// gaveUp says why the service stopped for good, and which command helps.
func gaveUp(n launcher.CrashNote, dataRoot, locale string) string {
	args := []string{"count", strconv.Itoa(n.Restarts)}
	if n.Damaged {
		return fill(locale, complaint{"daemon.gave_up_damaged", append(args, "command", launcher.CommandFor(dataRoot, "backup list"))})
	}
	reason := n.Detail
	if reason == "" {
		reason = n.Reason
	}
	return fill(locale, complaint{"daemon.gave_up", append(args, "reason", reason, "command", launcher.CommandFor(dataRoot, "doctor"))})
}

// onceLink makes a link that signs in to the console at bind once, within two minutes.
func onceLink(dataRoot, bind string) (string, error) {
	code, err := web.CreateOnce(dataRoot)
	if err != nil {
		return "", err
	}
	return web.OnceURL(bind, code), nil
}

// launchCommand runs the commands that manage the service process rather than an instance Action:
//
//	open      start (or reuse) the service and open the console, signed in; shows the menu bar icon
//	start     start (or reuse) the service without a browser
//	stop      stop the service cleanly
//	restart   restart the service
//	status    is it running, where, paused?
//	tray      the menu bar / notification area icon (starts the service)
//	connect   manage a remote computer over SSH from this browser
func launchCommand(ctx context.Context, act string, opt Options, input json.RawMessage, stdout, stderr io.Writer, stdoutTTY bool) int {
	in := map[string]any{}
	_ = json.Unmarshal(input, &in)
	tr := func(key string, args ...any) string { return i18n.New().T(opt.Locale, key, args...) }
	flag := func(k string) bool { v, _ := in[k].(bool); return v }
	str := func(k string) string { v, _ := in[k].(string); return v }
	var progress io.Writer
	if stdoutTTY && opt.Output != "json" {
		progress = stderr
	}
	if act == "launcher.connect" {
		ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
		defer stop()
		number := func(k string) int { v, _ := in[k].(float64); return int(v) }
		if err := launcher.Connect(ctx, launcher.ConnectOptions{Host: str("host"), Key: str("ssh_key"), SSHPort: number("ssh_port"),
			RemoteDataRoot: str("remote_data_root"), RemoteCommand: str("remote_command"), LocalPort: number("port"),
			Log: stderr, Locale: opt.Locale}); err != nil && ctx.Err() == nil {
			fmt.Fprintln(stderr, "masamong connect:", err)
			return 1
		}
		return 0
	}
	root := opt.DataRoot
	if root == "" {
		root = launcher.DefaultDataRoot()
	}
	onceURL := func(bind string) (string, error) { return onceLink(root, bind) }
	token := func() (string, error) { return web.EnsureToken(root) }
	emit := func(res action.Result, human string) int {
		if opt.Output == "json" || !stdoutTTY {
			enc := json.NewEncoder(stdout)
			enc.SetEscapeHTML(false)
			_ = enc.Encode(res)
		} else if res.OK && human != "" {
			fmt.Fprintln(stdout, human)
		}
		if !res.OK {
			if res.Error != nil {
				fmt.Fprintf(stderr, "masamong %s: %s\n", act[len("launcher."):], res.Error.Message)
			}
			return 1
		}
		return 0
	}
	// a service that is still starting, or just ending, did not fail: the answer says so and sets starting
	starting := func(e *action.Error) bool { return e.Args["starting"] == true }
	startingKey := "daemon.starting"
	if act == "launcher.stop" {
		startingKey = "daemon.starting_stop"
	}
	fail := func(err error) action.Result {
		noConsole := errors.Is(err, launcher.ErrNoConsole)
		if noConsole || errors.Is(err, launcher.ErrStarting) {
			if res := notReady(act, startingKey, root, opt.Locale); noConsole || starting(res.Error) {
				return res
			}
		}
		return action.Result{OK: false, Action: act, Error: &action.Error{Code: "IO", Message: err.Error()}}
	}
	openOptions := func(noBrowser bool) launcher.Options {
		o := launcher.Options{DataRoot: root, Locale: opt.Locale, NoBrowser: noBrowser, Log: progress, OnceURL: onceURL, Token: token, Wait: openWait, MaxWait: openMaxWait,
			// on stderr for scripts too: `masamong connect` on another computer shows it from there
			Waiting: func() { fmt.Fprintln(stderr, i18n.New().T(opt.Locale, "daemon.starting_wait")) }}
		if !web.Embedded() {
			o.MaxWait, o.Waiting = 1, nil // no console will answer, however long it takes
		}
		return o
	}
	withTray := func() {
		// the icon comes with the console on a desktop; `--no-tray` skips it
		if !flag("no_tray") && tray.Supported() && !launcher.Running(root, "tray.lock") {
			_ = launcher.Spawn("--data-root", root, "tray")
		}
	}

	if (act == "launcher.stop" || act == "launcher.status") && lockedOut(root) {
		text := fill(opt.Locale, complaint{"daemon.no_access", []string{"folder", root}})
		return emit(action.Fail(action.Request{Action: act, RequestID: "cli"}, errcode.PermissionDenied, "daemon.no_access", text,
			map[string]any{"data_root": root}), "")
	}

	switch act {
	case "launcher.stop":
		if _, err := os.Lstat(root); errors.Is(err, fs.ErrNotExist) { // often a mistyped name: it must not become a folder
			text := fill(opt.Locale, complaint{"daemon.no_folder", []string{"folder", root}})
			return emit(action.Result{OK: true, Action: act, Output: map[string]any{"stopped": false, "data_root": root, "message": text}}, text)
		}
		notStopped := func(err error) action.Result {
			res := fail(err)
			res.Output = map[string]any{"stopped": false, "starting": starting(res.Error), "data_root": root}
			return res
		}
		_, recorded := launcher.ReadInfo(root)
		if !recorded && launcher.MayBeStarting(root) { // the icon stays as well
			return emit(notStopped(launcher.ErrStarting), "")
		}
		// the icon is a courtesy: the service is stopped even when the icon cannot be closed
		if err := stopTray(root); err != nil {
			fmt.Fprintf(stderr, "masamong stop: %s\n", tr("daemon.tray_not_closed", "error", err))
		}
		stopped := false
		if recorded || launcher.Running(root, "daemon.lock") { // else there is nobody to show a token to, and none is made
			tok, err := token()
			if err != nil {
				return emit(notStopped(err), "")
			}
			if stopped, err = launcher.Stop(ctx, root, tok, "cli"); err != nil {
				return emit(notStopped(err), "")
			}
		}
		msg := tr("daemon.was_not_running")
		if stopped {
			msg = tr("daemon.stopped")
		}
		return emit(action.Result{OK: true, Action: act, Output: map[string]any{"stopped": stopped, "data_root": root}}, msg)
	case "launcher.restart":
		if info, ok := launcher.ReadInfo(root); ok {
			if _, err := launcher.Health(ctx, info.Bind); err == nil {
				tok, err := token()
				if err != nil {
					return emit(fail(err), "")
				}
				c := launcher.NewClient(info.Bind, tok)
				_, err = c.Action(ctx, "runtime.restart", nil)
				c.Close(ctx) // kept across the restart otherwise; a no-op once the listener is gone
				if err != nil {
					return emit(fail(err), "")
				}
				return emit(action.Result{OK: true, Action: act, Output: map[string]any{"restarting": true, "bind": info.Bind}}, tr("daemon.restarting"))
			}
		}
		act = "launcher.start" // not running: start it
		fallthrough
	case "launcher.start", "launcher.open":
		res, err := launcher.Open(ctx, openOptions(act == "launcher.start" || flag("no_browser")))
		out := action.Result{OK: err == nil, Action: act, Output: map[string]any{"url": res.URL, "bind": res.Bind, "started": res.Started, "starting": false,
			"browser_opened": res.Browser, "data_root": res.DataRoot, "log_file": res.LogFile, "maintenance": res.Maintenance}}
		if res.Maintenance {
			out.Output["message"] = "masamong is stopped for maintenance"
		}
		if err != nil {
			out.Error = fail(err).Error
			out.Output["starting"] = starting(out.Error)
			return emit(out, "")
		}
		withTray()
		human := tr("daemon.running_at", "bind", res.Bind)
		if res.Maintenance {
			human = tr("daemon.maintenance_stopped")
		}
		if act == "launcher.open" {
			if !res.Maintenance {
				human = tr("daemon.opened_console", "bind", res.Bind)
				if !res.Browser {
					human = tr("daemon.open_this_address", "url", res.URL)
				}
			}
		}
		human += addressNotes(root, opt.Locale)
		return emit(out, human)
	case "launcher.status":
		info, ok := launcher.ReadInfo(root)
		out := map[string]any{"running": false, "starting": false, "data_root": root, "autostart": launcher.AutostartStatus(root).Enabled, "maintenance": false}
		if ok {
			if h, err := launcher.Health(ctx, info.Bind); err == nil {
				out["running"], out["bind"], out["pid"], out["version"], out["started"], out["ready"] = true, info.Bind, info.PID, info.Version, info.Started, h["ready"]
				out["maintenance"] = launcher.InMaintenance(h)
				if info.Supervisor > 0 {
					out["supervisor_pid"] = info.Supervisor
				}
				if tok, err := token(); err == nil && out["maintenance"] != true {
					c := launcher.NewClient(info.Bind, tok)
					st, err := c.Action(ctx, "runtime.status", nil)
					c.Close(ctx)
					if err == nil {
						if st["maintenance"] == true {
							out["maintenance"] = true
						}
						if p, ok := st["pause"].(map[string]any); ok {
							out["paused"] = p["all"]
						}
					}
				}
			}
		}
		human := tr("daemon.not_running")
		if out["running"] == true {
			if out["maintenance"] == true {
				human = tr("daemon.maintenance_stopped")
				out["message"] = "masamong is stopped for maintenance"
			} else {
				human = tr("daemon.running_status", "bind", out["bind"], "pid", out["pid"], "version", out["version"])
				if out["paused"] == true {
					human += " " + tr("daemon.replies_paused")
				}
				human += addressNotes(root, opt.Locale)
			}
		} else if info, off := launcher.WithoutConsole(root); off {
			// nothing answers for it, but it runs: "not running" would make somebody start a second one
			human = tr("daemon.no_console")
			out["running"], out["console"], out["pid"], out["version"], out["started"], out["message"] = true, false, info.PID, info.Version, info.Started, human
			if info.Supervisor > 0 {
				out["supervisor_pid"] = info.Supervisor
			}
		} else if web.Embedded() && launcher.MayBeStarting(root) {
			// "not running" would make somebody start it again, or end it in the middle of a migration
			human = tr("daemon.starting")
			out["starting"], out["message"] = true, human
		} else if note, ok := launcher.ReadCrashNote(root); ok && note.GaveUp && !note.Mended {
			human = gaveUp(note, root, opt.Locale)
			out["crash"], out["message"] = note, human
		}
		return emit(action.Result{OK: true, Action: act, Output: out}, human)
	case "launcher.tray":
		if leftWindow(consoleProcesses(), root, opt.Locale) {
			return 0
		}
		if !tray.Supported() {
			// no icon in this build or session: behave like start
			res, err := launcher.Open(ctx, openOptions(true))
			if err != nil {
				return emit(fail(err), "")
			}
			return emit(action.Result{OK: true, Action: act, Output: map[string]any{"bind": res.Bind, "icon": false}}, tr("daemon.no_tray_icon", "bind", res.Bind))
		}
		ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
		defer stop()
		if err := tray.Run(ctx, tray.Options{DataRoot: root, Lang: opt.Locale, Token: token, OnceURL: onceURL}); err != nil {
			if err == tray.ErrRunning {
				return 0
			}
			return emit(fail(err), "")
		}
		return 0
	}
	return emit(fail(fmt.Errorf("unknown command")), "")
}
