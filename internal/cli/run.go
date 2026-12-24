// Package cli is the masamong command surface. JSON schema is independent of TTY/locale (ADR-15).
package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode/utf16"

	"masamong/internal/action"
	"masamong/internal/application"
	"masamong/internal/catalog"
	"masamong/internal/config"
	"masamong/internal/errcode"
	"masamong/internal/hostprofile"
	"masamong/internal/i18n"
	"masamong/internal/launcher"
	"masamong/internal/tools"
	"masamong/internal/transport/web"
	"masamong/internal/tray"
	"masamong/internal/tui"
)

// systemLang is the language of the computer a person runs the command on; tests replace it.
var systemLang = tray.SystemLang

type Options struct {
	DataRoot      string
	Output        string // json|rich
	NoColor       bool
	NoInteractive bool
	Interactive   bool // -i: live TUI for doctor / jobs watch when stdout is a TTY
	Locale        string
	WebBuild      bool
	Usage         bool   // no command, `help` or --help: the usage text, or help.version with --output json
	File          string // stats export --file: where the weekly statistics file is written
	All           bool   // doctor --all: the table of every check too

	about string        // the command --help was asked for
	notes []string      // what a command that only reads ignored
	words []string      // of a name that is in no catalog: the words after it, and
	typed []typedOption // its options
}

func readJSONInput(path string, stdin io.Reader) (string, error) {
	var raw []byte
	var err error
	if path == "-" {
		raw, err = io.ReadAll(stdin)
	} else if strings.TrimSpace(path) == "" {
		return "", fmt.Errorf("--input-file requires a path or - for standard input")
	} else {
		raw, err = os.ReadFile(path)
	}
	if err != nil {
		return "", fmt.Errorf("read JSON input: %w", err)
	}
	raw, err = decodeTextFile(raw)
	if err != nil {
		return "", fmt.Errorf("--input-file: %w", err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		return "", fmt.Errorf("--input-file must contain a JSON object: %w", err)
	}
	if object == nil {
		return "", fmt.Errorf("--input-file must contain a JSON object, not null")
	}
	return string(bytes.TrimSpace(raw)), nil
}

// decodeTextFile turns what Windows PowerShell 5.1 writes into UTF-8: Set-Content -Encoding UTF8 adds
// a byte-order mark, and Out-File or > write UTF-16 (little endian, with a mark). Big-endian UTF-16
// with a mark is accepted too. Anything else is taken as UTF-8.
func decodeTextFile(raw []byte) ([]byte, error) {
	switch {
	case bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}):
		return raw[3:], nil
	case bytes.HasPrefix(raw, []byte{0xFF, 0xFE}), bytes.HasPrefix(raw, []byte{0xFE, 0xFF}):
		body := raw[2:]
		if len(body)%2 != 0 {
			return nil, fmt.Errorf("the UTF-16 file has an odd number of bytes")
		}
		units := make([]uint16, len(body)/2)
		for i := range units {
			if raw[0] == 0xFF {
				units[i] = uint16(body[2*i]) | uint16(body[2*i+1])<<8
			} else {
				units[i] = uint16(body[2*i])<<8 | uint16(body[2*i+1])
			}
		}
		return []byte(string(utf16.Decode(units))), nil
	}
	return raw, nil
}

func coerce(s string) any {
	if s == "true" {
		return true
	}
	if s == "false" {
		return false
	}
	// Discord IDs are 17–19 digit snowflakes; keep those as strings so they never round-trip
	// through float64. Short integers stay numeric for count/limit style flags.
	if len(s) > 15 {
		return s
	}
	var n json.Number
	if err := json.Unmarshal([]byte(s), &n); err == nil {
		if i, err := n.Int64(); err == nil {
			return int(i)
		}
	}
	return s
}

// catalogRoutes maps the catalog's CLI token sequences ("channels ops-log", "backup restore")
// to Action IDs so every catalog entry is reachable from the CLI (ADR-15 parity with the GUI).
// Flags in Descriptor.CLI (e.g. --dry-run) are not part of the key.
func catalogRoutes() map[string]string {
	out := map[string]string{}
	for _, d := range catalog.All() {
		var toks []string
		for _, w := range strings.Fields(d.CLI) {
			if !strings.HasPrefix(w, "-") {
				toks = append(toks, w)
			}
		}
		if len(toks) == 0 {
			continue
		}
		out[strings.Join(toks, " ")] = d.ID
	}
	return out
}

// route finds the Action, or the program's own command, that the words of a command line name, and how many of
// the words are that name.
func route(pos []string) (act string, used int) {
	if len(pos) == 0 {
		return "help.version", 0
	}
	if pos[0] == "admin" {
		// local helpers, not Actions: resolved in run()
		if len(pos) > 2 && pos[1] == "token" && pos[2] == "rotate" {
			return "admin.token.rotate", 3
		}
		if len(pos) > 1 {
			return "admin." + pos[1], 2
		}
		return "admin.open", 1
	}
	if pos[0] == "version" {
		return "help.version", 1
	}
	switch pos[0] {
	case "open", "connect", "start", "stop", "restart", "status", "tray":
		return "launcher." + pos[0], 1
	}
	// Longest catalog match first: "channels attachments add" before "channels".
	routes := catalogRoutes()
	for n := min(len(pos), 3); n >= 1; n-- {
		if id, ok := routes[strings.Join(pos[:n], " ")]; ok {
			return id, n
		}
	}
	// Bare group verbs default to their list/show Action.
	switch pos[0] {
	case "autostart":
		return "runtime.autostart", 1
	case "finance":
		return "finance.quote", 1
	}
	if len(pos) > 1 {
		return pos[0] + "." + pos[1], 2
	}
	switch pos[0] {
	case "eval":
		return "eval.runs", 1
	case "config":
		return "config.show", 1
	case "polls":
		return "polls.result", 1
	case "notices":
		return "notices.status", 1
	case "backup":
		return "backup.create", 1
	case "admins", "schedules", "people", "jobs", "channels", "personas", "tools", "stats", "runtime", "providers", "models":
		return pos[0] + ".list", 1
	}
	return pos[0], 1
}

func stdoutIsTTY(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	st, err := f.Stat()
	if err != nil {
		return false
	}
	return st.Mode()&os.ModeCharDevice != 0
}

// DecideOutput is the ADR-15 output rule: TTY+color → rich; --output json,
// pipe, NO_COLOR, or CI → the same JSON Action schema (no ANSI).
func DecideOutput(opt Options, stdoutTTY bool) string {
	if opt.Output == "json" {
		return "json"
	}
	if opt.NoColor || !stdoutTTY {
		return "json"
	}
	if tui.UseRich(opt.Output, stdoutTTY, opt.NoColor) {
		return "rich"
	}
	return "json"
}

func Run(ctx context.Context, args []string, stdout, stderr io.Writer, webBuild bool) int {
	return run(ctx, args, stdout, stderr, webBuild, stdoutIsTTY(stdout))
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer, webBuild, stdoutTTY bool) int {
	if doubleClicked(args, consoleProcesses(), stdoutTTY) {
		return openFromDesktop(ctx, stdout, stderr, stdoutTTY)
	}
	opt, act, input, err := ParseArgs(args)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	// A person at a terminal reads the output in the language of their computer unless --locale says
	// otherwise. Pipes and JSON keep English, so scripts read the same texts everywhere.
	if opt.Locale == "" && DecideOutput(opt, stdoutTTY) == "rich" {
		opt.Locale = systemLang()
	}
	for _, note := range opt.notes {
		fmt.Fprintln(stderr, note)
	}
	if strings.HasPrefix(act, "launcher.") {
		return launchCommand(ctx, act, opt, input, stdout, stderr, stdoutTTY)
	}
	askedJSON := opt.Output == "json"
	opt.Output = DecideOutput(opt, stdoutTTY)
	if opt.DataRoot == "" {
		// the same folder `masamong open` uses, so every command reaches the instance the console shows
		opt.DataRoot = launcher.DefaultDataRoot()
	}
	if code, answered := selfAnswer(act, opt, askedJSON, webBuild, stdout, stderr); answered {
		return code
	}
	if strings.HasPrefix(act, "admin.") {
		return adminCommand(ctx, act, opt, stdout, stderr, webBuild)
	}
	if !knownAction(act) { // selfAnswer let it pass: a tool the operator defined
		tool, _ := operatorTool(opt.DataRoot, act)
		if input, err = operatorInput(act, tool, &opt); err != nil {
			fmt.Fprintln(stderr, err)
			return 2
		}
		for _, note := range opt.notes {
			fmt.Fprintln(stderr, note)
		}
	}
	input, err = configFileInput(act, input)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	input, err = commandPaths(act, input)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	// Taking the same lock as the daemon closes the startup race: an offline command and a daemon
	// can never both open the live database. A held lock always routes to the daemon, even if its
	// console is temporarily unavailable; falling back then would fork config and privacy state.
	if launcher.Running(opt.DataRoot, "daemon.lock") {
		return daemonCommand(ctx, act, input, opt, stdout, stderr)
	}
	lock, err := launcher.AcquireLock(opt.DataRoot)
	if err != nil {
		return daemonCommand(ctx, act, input, opt, stdout, stderr)
	}
	defer lock.Release()
	applyHostProfile()
	req := action.Request{Action: act, Input: input, Locale: opt.Locale, RequestID: "cli"}
	svc, err := application.Open(opt.DataRoot, nil, webBuild)
	if res, damaged := application.DamagedAnswer(ctx, opt.DataRoot, req, err); damaged {
		if maintenanceState(res) != nil {
			return writeMaintenance(stdout, opt, res, "")
		}
		return WriteResult(stdout, opt, res)
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer svc.Close()
	if opt.Interactive && opt.Output == "rich" {
		if mode, ok := interactiveMode(act); ok {
			if err := tui.RunInteractive(ctx, svc, mode, opt.Locale, os.Stdin, stdout); err != nil {
				fmt.Fprintln(stderr, err)
				return 1
			}
			return 0
		}
	}
	res := svc.Execute(ctx, req)
	if svc.Store == nil && maintenanceState(res) != nil {
		return writeMaintenance(stdout, opt, res, "")
	}
	if act == "runtime.doctor" {
		res = doctorOffline(opt, res)
	}
	return WriteResult(stdout, opt, res)
}

// maintenanceState is the part of an answer that describes a staged or unfinished operation which keeps the
// database closed; nil for every other answer.
func maintenanceState(res action.Result) map[string]any {
	state := res.Output
	if res.Error != nil {
		state = res.Error.Args
	}
	if state["recovery_requires_stopped_daemon"] == nil {
		return nil
	}
	return state
}

// writeMaintenance prints such an answer. Scripts get its fields; a person reads what happened and then, one
// per line, the commands that can work and what each does. stop is the command that ends a service which is
// stopped for maintenance (the others need the folder to themselves); empty when none runs.
func writeMaintenance(stdout io.Writer, opt Options, res action.Result, stop string) int {
	state, text := maintenanceState(res), i18n.New()
	waiting := state["waiting_for_start"] == true
	if res.OK && res.Action == "runtime.status" {
		if !waiting {
			state["message"] = "masamong is stopped for maintenance"
		}
		if opt.Output != "json" {
			fmt.Fprintln(stdout, state["message"])
			return 0
		}
	}
	if opt.Output == "json" {
		return WriteResult(stdout, opt, res)
	}
	steps, _ := state["recovery"].([]map[string]string)
	if waiting {
		fmt.Fprintln(stdout, state["message"])
		steps = slices.DeleteFunc(steps, func(s map[string]string) bool { return s["name"] == "retry" }) // the start does that
	} else {
		fmt.Fprintf(stdout, "%s\n%s\n", text.T(opt.Locale, "maintenance.page.title"), text.T(opt.Locale, fmt.Sprintf("maintenance.case.%v", state["case"])))
	}
	if len(steps) == 0 {
		fmt.Fprintln(stdout, text.T(opt.Locale, "maintenance.page.none"))
		stop = ""
	}
	if stop != "" {
		fmt.Fprintf(stdout, "%s\n  %s\n", text.T(opt.Locale, "maintenance.page.step_stop"), stop)
		run := "maintenance.page.step_run_one"
		if len(steps) > 1 {
			run = "maintenance.page.step_run_many"
		}
		fmt.Fprintln(stdout, text.T(opt.Locale, run))
	}
	for _, s := range steps {
		fmt.Fprintf(stdout, "  %s - %s\n", s["command"], s["effect"])
	}
	if stop != "" {
		fmt.Fprintln(stdout, text.T(opt.Locale, "maintenance.page.step_start"))
	}
	if !res.OK {
		return 1
	}
	return 0
}

// selfAnswer handles what this program knows without an instance: its usage text, its own version, and
// that it has no such command. It runs before anything opens or creates a data folder. An update asks the
// new program for its version while the old service runs on the default folder, and the installers ask
// before they install: routed to that folder, the old service would answer with its version, or a program
// that is not installed yet would migrate the live database.
func selfAnswer(act string, opt Options, askedJSON, webBuild bool, stdout, stderr io.Writer) (code int, answered bool) {
	req := action.Request{Action: act, RequestID: "cli"}
	if opt.Usage && !askedJSON {
		fmt.Fprint(stdout, usageText())
		if inputs, ok := commandInputs(opt.about); ok {
			fmt.Fprintf(stdout, "\n%s\n", optionsOf(commandWords(opt.about), inputs, opt.Locale))
		}
		return 0, true
	}
	if act == "help.version" {
		return WriteResult(stdout, opt, action.OK(req, map[string]any{"name": "masamong", "version": application.Version, "web_build": webBuild})), true
	}
	if strings.HasPrefix(act, "admin.") || knownAction(act) {
		return 0, false
	}
	if opt.Output != "json" {
		unknownCommand(stderr, act)
		return 2, true
	}
	if _, ok := operatorTool(opt.DataRoot, act); ok {
		return 0, false
	}
	return WriteResult(stdout, opt, action.Fail(req, errcode.ActionUnknown, "action.unknown",
		i18n.New().T(opt.Locale, "action.unknown"), map[string]any{"action": act})), true
}

// operatorTool finds act among the tools the operator defined (tools.<id>.http): Actions without a catalog
// entry, which scripts call by their name. Only the configuration file is read.
func operatorTool(dataRoot, act string) (tools.Settings, bool) {
	raw, err := os.ReadFile(filepath.Join(dataRoot, "config.yaml"))
	if err != nil {
		return tools.Settings{}, false
	}
	doc, _, err := config.ParseCommitted(raw)
	return doc.Tools[act], err == nil && doc.Tools[act].HTTP != nil
}

// configFileInput reads `config diff|validate|apply --file` here, in the invoking shell, and sends the
// document as yaml: the config Actions take no path, so neither the console nor this command makes the
// service open a file.
func configFileInput(act string, input json.RawMessage) (json.RawMessage, error) {
	if !strings.HasPrefix(act, "config.") {
		return input, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(input, &fields); err != nil {
		return nil, err
	}
	var path string
	if raw, ok := fields["file"]; !ok || json.Unmarshal(raw, &path) != nil || path == "" {
		return input, nil
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("--file: %w", err)
	}
	if body, err = decodeTextFile(body); err != nil {
		return nil, fmt.Errorf("--file: %w", err)
	}
	delete(fields, "file")
	fields["yaml"], _ = json.Marshal(string(body))
	return json.Marshal(fields)
}

// interactiveMode maps the Actions that have a live screen; everything else ignores -i.
func interactiveMode(act string) (tui.Mode, bool) {
	switch act {
	case "runtime.doctor":
		return tui.ModeDoctor, true
	case "jobs.watch", "jobs.list":
		return tui.ModeJobs, true
	}
	return "", false
}

// adminCommand prints a sign-in link or the console bootstrap token, or re-issues the token. The token is a
// local secret: it is only ever written to the operator's stdout, never to logs.
func adminCommand(ctx context.Context, act string, opt Options, stdout, stderr io.Writer, webBuild bool) int {
	switch act {
	case "admin.token", "admin.token.rotate", "admin.open", "admin.url":
	default: // before anything is opened
		fmt.Fprintln(stderr, "masamong admin: use `admin token`, `admin token rotate` or `admin open`")
		return 2
	}
	if act == "admin.token.rotate" {
		tok, err := rotateAdminToken(ctx, opt.DataRoot)
		if errors.Is(err, launcher.ErrStarting) {
			return refuse(opt, stdout, stderr, notReady(act, "daemon.starting", opt.DataRoot, opt.Locale))
		}
		if tok == "" {
			fmt.Fprintln(stderr, err)
			return 1
		}
		if err != nil {
			// the new token is in place; only a leftover code or session file was not removed
			fmt.Fprintf(stderr, "note: %v\n", err)
		}
		return writeAdminResult(act, map[string]any{"rotated": true, "token": tok}, opt, stdout, stderr)
	}
	if act != "admin.token" {
		return adminLink(ctx, act, opt, stdout, stderr, webBuild)
	}
	var bind string
	enabled := true
	if launcher.Running(opt.DataRoot, "daemon.lock") {
		info, ok := launcher.ReadInfo(opt.DataRoot)
		if !ok {
			return refuse(opt, stdout, stderr, notReady(act, "daemon.starting", opt.DataRoot, opt.Locale))
		}
		bind = info.Bind
	} else {
		lock, err := launcher.AcquireLock(opt.DataRoot)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		defer lock.Release()
		applyHostProfile()
		svc, err := application.Open(opt.DataRoot, nil, webBuild)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		bind, enabled = svc.Doc().Admin.Web.Bind, svc.Doc().Admin.Web.Enabled
		_ = svc.Close()
	}
	tok, err := web.EnsureToken(opt.DataRoot)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return writeAdminResult(act, map[string]any{"bind": bind, "web_enabled": enabled, "web_build": webBuild, "token": tok}, opt, stdout, stderr)
}

// adminLink prints a link that signs in to the running service's console once and expires after two
// minutes, like the one `masamong open` uses: unlike the token it is worthless in a terminal's scrollback, a
// screenshot or a pasted log. With no service there is nobody to take the link, so nothing is opened.
func adminLink(ctx context.Context, act string, opt Options, stdout, stderr io.Writer, webBuild bool) int {
	req, text := action.Request{Action: act, RequestID: "cli"}, i18n.New()
	var linkErr error
	res, err := launcher.Open(ctx, launcher.Options{DataRoot: opt.DataRoot, NoStart: true, NoBrowser: true,
		OnceURL: func(bind string) (string, error) {
			link, err := onceLink(opt.DataRoot, bind)
			linkErr = err
			return link, err
		},
		Token: func() (string, error) { return web.EnsureToken(opt.DataRoot) }})
	if err == nil {
		err = linkErr
	}
	if errors.Is(err, launcher.ErrNotRunning) {
		how := launcher.CommandFor(opt.DataRoot, "open")
		return refuse(opt, stdout, stderr, action.Fail(req, errcode.IO, "daemon.open_first",
			text.T(opt.Locale, "daemon.open_first", "command", how), map[string]any{"command": how}))
	}
	if errors.Is(err, launcher.ErrStarting) || errors.Is(err, launcher.ErrNoConsole) {
		return refuse(opt, stdout, stderr, notReady(act, "daemon.starting", opt.DataRoot, opt.Locale))
	}
	if err != nil {
		return refuse(opt, stdout, stderr, action.Fail(req, errcode.IO, "", err.Error(), nil))
	}
	out := map[string]any{"bind": res.Bind, "web_enabled": true, "web_build": webBuild, "url": res.URL,
		"note": text.T(opt.Locale, "daemon.link_once")}
	if res.Maintenance { // the page that says what to do; it has no sign-in
		out["maintenance"], out["note"] = true, text.T(opt.Locale, "maintenance.page.title")
	}
	return writeAdminResult(act, out, opt, stdout, stderr)
}

// refuse ends a command that could not run: the reason alone on a terminal, the whole result for a script.
func refuse(opt Options, stdout, stderr io.Writer, res action.Result) int {
	if opt.Output != "json" {
		fmt.Fprintln(stderr, res.Error.Message)
		return 1
	}
	return WriteResult(stdout, opt, res)
}

// rotateAdminToken re-issues the console sign-in token and returns the new one. A running service
// re-issues it itself, since it holds the sessions that must end with the old token; otherwise the
// token file is replaced while this command holds the data folder's lock.
func rotateAdminToken(ctx context.Context, dataRoot string) (string, error) {
	if launcher.Running(dataRoot, "daemon.lock") {
		info, ok := launcher.ReadInfo(dataRoot)
		if !ok {
			return "", launcher.ErrStarting
		}
		old, err := web.ReadToken(dataRoot)
		if err != nil {
			return "", err
		}
		c := launcher.NewClient(info.Bind, old)
		c.DataRoot = dataRoot
		if err := c.RotateToken(ctx); err != nil {
			return "", err
		}
		return web.ReadToken(dataRoot)
	}
	lock, err := launcher.AcquireLock(dataRoot)
	if err != nil {
		return "", err
	}
	defer lock.Release()
	return web.RotateToken(dataRoot)
}

func writeAdminResult(act string, out map[string]any, opt Options, stdout, stderr io.Writer) int {
	res := action.Result{OK: true, Action: act, Output: out}
	if opt.Output == "json" {
		enc := json.NewEncoder(stdout)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(res)
		return 0
	}
	if v, ok := out["url"]; ok {
		fmt.Fprintf(stdout, "%v\n", v)
	} else {
		fmt.Fprintf(stdout, "%v\n", out["token"])
	}
	if note, ok := out["note"]; ok {
		fmt.Fprintf(stderr, "note: %v\n", note)
	}
	return 0
}

func WriteResult(w io.Writer, opt Options, res action.Result) int {
	if opt.File != "" && res.OK && res.Action == "stats.export" {
		res = writeStatsExportFile(opt.File, opt.Locale, res)
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	if opt.Output == "json" {
		_ = enc.Encode(res)
		if !res.OK {
			return 1
		}
		return 0
	}
	if res.OK && res.Action == "runtime.doctor" {
		writeDoctor(w, opt, res)
		return 0
	}
	if opt.Output == "rich" {
		tui.Render(w, res, true)
		if !res.OK {
			return 1
		}
		return 0
	}
	// table/plain: no ANSI
	tui.Render(w, res, false)
	if !res.OK {
		return 1
	}
	return 0
}

var hostProfileOnce sync.Once

// applyHostProfile installs the machine's tier before the CLI opens the instance itself (no daemon
// running): an offline command on a 1-core, 512 MB box then uses the small limits and honors
// MASAMONG_PERF like masamongd does, and its doctor shows the detected tier instead of the medium
// default. It runs only on these in-process paths; a command routed to the daemon uses the daemon's.
func applyHostProfile() {
	hostProfileOnce.Do(func() { hostprofile.Apply(hostprofile.Detect()) })
}
