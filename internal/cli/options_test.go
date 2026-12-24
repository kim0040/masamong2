package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"masamong/internal/action"
	"masamong/internal/application"
	"masamong/internal/catalog"
	"masamong/internal/config"
	"masamong/internal/testutil"
)

// typed runs one command line the way the program does.
func typed(args ...string) (code int, stdout, stderr string) {
	var out, errb bytes.Buffer
	code = Run(context.Background(), args, &out, &errb, false)
	return code, out.String(), errb.String()
}

// words are the words of a catalog entry's command.
func words(d catalog.Descriptor) []string {
	var pos []string
	for _, w := range strings.Fields(d.CLI) {
		if !strings.HasPrefix(w, "-") {
			pos = append(pos, w)
		}
	}
	return pos
}

// nowhere is a data folder that does not exist, also as the default one. The returned check fails the test when a
// command made it: opening a data folder is the first thing a command that runs does.
func nowhere(t *testing.T) (root string, untouched func(what any)) {
	t.Helper()
	root = filepath.Join(t.TempDir(), "never-made")
	other := filepath.Join(t.TempDir(), "never-made-either")
	t.Setenv("MASAMONG_DATA_ROOT", other)
	return root, func(what any) {
		t.Helper()
		for _, dir := range []string{root, other} {
			if _, err := os.Lstat(dir); !os.IsNotExist(err) {
				t.Fatalf("%v opened the data folder %s (%v)", what, dir, err)
			}
		}
	}
}

// A command that costs money or changes something never runs with an option it does not know: the option was
// meant to change what happens, and without it the command would do something else.
func TestAChangingCommandRefusesAnOptionItDoesNotKnow(t *testing.T) {
	root, untouched := nowhere(t)
	for _, d := range catalog.All() {
		if d.Effects == "read" {
			continue
		}
		for _, wrong := range [][]string{{"--no_such_option", "1"}, {"--no-such-option=1"}, {"--no-such-option"}, {"-no_such_option"}} {
			args := append(append([]string{"--data-root", root, "--output", "json"}, words(d)...), wrong...)
			code, out, errs := typed(args...)
			if code != 2 || out != "" || !strings.Contains(strings.ReplaceAll(errs, "-", "_"), "no_such_option") {
				t.Errorf("%v: exit %d, stdout %q, stderr %q", args[4:], code, out, errs)
			}
		}
		untouched(d.ID)
	}
}

// paidRoom is a data folder with one imported room whose models all live on a local server; calls are the
// requests that reached it and would have cost money.
func paidRoom(t *testing.T) (root string, calls func() []string) {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			mu.Lock()
			seen = append(seen, r.URL.Path)
			mu.Unlock()
		}
		http.Error(w, `{"error":{"message":"this service answers nothing"}}`, http.StatusBadRequest)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("MASAMONG_TEST_PAID_KEY", "synthetic")
	root = t.TempDir()
	svc, err := application.Open(root, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	exec := func(act string, in map[string]any) action.Result {
		t.Helper()
		res := svc.Execute(context.Background(), action.Request{Action: act, Input: testutil.MustJSON(t, in), Locale: "en"})
		if !res.OK {
			t.Fatalf("%s: %+v", act, res.Error)
		}
		return res
	}
	exec("setup.resume", map[string]any{"instance": "gate", "timezone": "Asia/Seoul"})
	raw, err := config.Marshal(svc.Doc())
	if err != nil {
		t.Fatal(err)
	}
	doc, err := config.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	doc.Providers["paid"] = config.Provider{Kind: config.KindOpenAI, BaseURL: srv.URL, CredentialRef: "env:MASAMONG_TEST_PAID_KEY"}
	for _, role := range []string{"embed", "summary", "response", "planner"} {
		doc.Models[role] = config.Model{Provider: "paid", Model: "paid/" + role}
	}
	doc.Memory.Embed, doc.Memory.Summaries = true, true
	if raw, err = config.Marshal(doc); err != nil {
		t.Fatal(err)
	}
	exec("config.apply", map[string]any{"yaml": string(raw), "base_revision": svc.Revision()})
	var rows strings.Builder
	rows.WriteString("Date,User,Message\n")
	for i := range 60 {
		fmt.Fprintf(&rows, "2025-03-%02d %02d:%02d:00,speaker%d,\"message %d about the hiking trip\"\n", 1+i/30, 9+i%30/10, i%10*5, i%3, i)
	}
	file := filepath.Join(t.TempDir(), "club.csv")
	if err := os.WriteFile(file, []byte(rows.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	exec("imports.start", map[string]any{"source": "kakao_csv", "path": file, "room": "kakao:club"})
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	return root, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), seen...)
	}
}

// A run that was meant as a dry run is never carried out, however the option is written, and a mistake in the
// options of a paid run stops it before anything is asked of a paid service.
func TestAPaidRunNeedsItsOptionsUnderstood(t *testing.T) {
	root, calls := paidRoom(t)
	run := func(cmd []string, opts ...string) (int, string, string) {
		t.Helper()
		code, out, errs := typed(append(append([]string{"--data-root", root, "--output", "json"}, cmd...), opts...)...)
		if got := calls(); len(got) != 0 {
			t.Fatalf("%v %v was carried out: %v", cmd, opts, got)
		}
		return code, out, errs
	}
	for _, cmd := range [][]string{
		{"memory", "reindex"},
		{"memory", "blocks", "prepare", "--source_room", "kakao:club"},
		{"memory", "episodes", "extract", "--source_room", "kakao:club"},
	} {
		for _, dry := range dryRuns {
			for _, more := range [][]string{nil, {"--budget-usd=0.10"}} {
				if code, out, errs := run(cmd, append(slices.Clone(dry), more...)...); code != 0 || !strings.Contains(out, `"ok":true`) {
					t.Errorf("%v %v %v: exit %d, %s %s", cmd, dry, more, code, out, errs)
				}
			}
		}
	}
	for _, d := range catalog.All() {
		if !strings.HasPrefix(d.Effects, "external_") { // they ask a service outside
			continue
		}
		for _, wrong := range [][]string{
			{"--dry_rum", "true"}, {"--dryrun"}, {"--dry"}, {"-dry_run"}, {"--dry_run", "ture"}, {"--dry_run="}, {"--dry_run", "false", "--dry_run"},
			{"--budget_usd"}, {"--budget_usd="}, {"--budget_usd", "ten"}, {"--budget_usd=0,10"}, {"--budget_usd=-1"}, {"--budget", "0.10"}, {"--budget_usd=nan"},
			{"--limit", "few"}, {"--limit=1.5"}, {"--limit"}, {"—dry-run"}, {"dry-run"},
		} {
			if code, out, errs := run(words(d), wrong...); code != 2 || out != "" || errs == "" {
				t.Errorf("%s %v: exit %d, stdout %s, stderr %s", d.CLI, wrong, code, out, errs)
			}
		}
	}
	// the services above are really asked when the run is meant
	if code, out, errs := typed("--data-root", root, "--output", "json", "memory", "reindex", "--rooms", "kakao:club", "--budget-usd", "0.10"); len(calls()) == 0 {
		t.Fatalf("a real run asked for nothing, so this test would not notice one: exit %d, %s %s", code, out, errs)
	}
}

// dryRuns are the ways to ask for a dry run.
var dryRuns = [][]string{
	{"--dry_run", "true"}, {"--dry_run"}, {"--dry-run", "true"}, {"--dry-run"}, {"--dry_run=true"}, {"--dry-run=true"},
	{"--dry_run", "yes"}, {"--dry-run", "on"}, {"--dry_run=1"}, {"--Dry-Run=True"},
}

// Each of them reaches every Action that has a dry run, and one that has none refuses them all.
func TestEveryWayToAskForADryRunIsUnderstood(t *testing.T) {
	for _, d := range catalog.All() {
		has := slices.ContainsFunc(catalog.Inputs(d.ID), func(in catalog.Input) bool { return in.Name == "dry_run" })
		if !has && d.Effects == "read" {
			continue
		}
		for _, dry := range dryRuns {
			_, act, raw, err := ParseArgs(append(words(d), dry...))
			switch {
			case has && (err != nil || act != d.ID || string(raw) != `{"dry_run":true}`):
				t.Errorf("%s %v: %s %s %v", d.CLI, dry, act, raw, err)
			case !has && err == nil:
				t.Errorf("%s has no dry run, so %v means something else: %s", d.CLI, dry, raw)
			}
		}
	}
}

// Another folder, output or language than the one that was asked for is never used: a slip in an option of the
// program itself ends every command, also one that only reads, before anything is opened.
func TestASlipInAProgramOptionEndsEveryCommand(t *testing.T) {
	root, untouched := nowhere(t)
	for _, cmd := range [][]string{{"stop"}, {"status"}, {"doctor"}, {"backup"}, {"channels", "list"}, {"admin", "token"}, {"admin", "token", "rotate"}, {"reset"}, {"start"}} {
		for _, tc := range []struct {
			opts []string
			want string // in the message
		}{
			{[]string{"--dataroot", root}, "--data-root"},
			{[]string{"--data_root", root}, "--data-root"},
			{[]string{"--dataroot=" + root}, "--data-root"},
			{[]string{"--data-rot", root}, "--data-root"},
			{[]string{"--data-dir", root}, "--data-dir"},
			{[]string{"--data-root"}, "--data-root"},
			{[]string{"--data-root="}, "--data-root"},
			{[]string{"--data-root", ""}, "--data-root"},
			{[]string{"--data-root", "--output", "json"}, "--data-root"},
			{[]string{"--output", "yaml"}, "json"},
			{[]string{"--output", "JSON"}, "json"},
			{[]string{"--output"}, "--output"},
			{[]string{"--outptu", "json"}, "--output"},
			{[]string{"--locale"}, "--locale"},
			{[]string{"--locale="}, "--locale"},
		} {
			for _, args := range [][]string{append(append([]string{}, cmd...), tc.opts...), append(append([]string{}, tc.opts...), cmd...)} {
				if len(tc.opts) == 1 && !strings.Contains(tc.opts[0], "=") && args[0] == tc.opts[0] {
					continue // the command would be the value
				}
				code, out, errs := typed(args...)
				if tc.want == "--data-dir" { // not near enough to a program option: only commands that change something stop
					if (cmd[0] == "status" || cmd[0] == "doctor" || cmd[0] == "channels") != (code != 2) || !strings.Contains(errs, tc.want) {
						t.Errorf("%v: exit %d, stdout %s, stderr %s", args, code, out, errs)
					}
					if code != 2 {
						_ = os.RemoveAll(os.Getenv("MASAMONG_DATA_ROOT")) // a command that only reads goes on
					}
					continue
				}
				if code != 2 || out != "" || !strings.Contains(errs, tc.want) {
					t.Errorf("%v: exit %d, stdout %s, stderr %s", args, code, out, errs)
				}
			}
		}
		untouched(cmd)
	}
}

// The inputs of a command are written with - or _, and every value may follow a = sign.
func TestOptionSpellings(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{
		{"--data-root", dir, "--output", "json", "--locale", "ko", "backup", "verify", "--name", "x", "--wait"},
		{"--data-root", dir, "--output=json", "--locale=ko", "backup", "verify", "--name=x", "--wait=true"},
		{"--data-root=" + dir, "--output=json", "--locale=ko", "backup", "verify", "--wait", "--name=x"},
		{"--data-root=" + dir, "backup", "verify", "--wait", "yes", "--name", "x", "--output", "json", "--locale", "ko"},
	} {
		opt, act, raw, err := ParseArgs(args)
		if err != nil || act != "backup.verify" || string(raw) != `{"name":"x","wait":true}` || opt.DataRoot != dir || opt.Output != "json" || opt.Locale != "ko" {
			t.Errorf("%v: %s %s %+v %v", args, act, raw, opt, err)
		}
	}
	// a value keeps everything behind the first = sign, and reaches the Action as it was typed
	for _, tc := range []struct{ option, want string }{
		{"--note=a=b=c", `{"note":"a=b=c","source_room":"r"}`},
		{"--note= 2026 ", `{"note":" 2026 ","source_room":"r"}`},
		{"--note=true", `{"note":"true","source_room":"r"}`},
		{"--note=", `{"note":"","source_room":"r"}`},
		{"--budget-usd=0.50", `{"budget_usd":"0.50","source_room":"r"}`},
		{"--budget-usd=", `{"budget_usd":"","source_room":"r"}`}, // clears the block's own budget
		{"--auto-update=off", `{"auto_update":false,"source_room":"r"}`},
	} {
		_, act, raw, err := ParseArgs([]string{"memory", "blocks", "update", "--source-room", "r", tc.option})
		if err != nil || act != "memory.blocks.update" || string(raw) != tc.want {
			t.Errorf("%s: %s %s %v, want %s", tc.option, act, raw, err, tc.want)
		}
	}
}

// A command that only reads warns about an option it does not know and goes on, so a script that gives one too
// many keeps getting its answer.
func TestAReadingCommandOnlyWarns(t *testing.T) {
	dir := t.TempDir()
	if code, out, errs := typed("--data-root", dir, "setup", "--instance", "gate"); code != 0 {
		t.Fatal(out, errs)
	}
	for _, args := range [][]string{
		{"jobs", "list", "--colour", "blue"}, {"jobs", "list", "--colour=blue"}, {"jobs", "list", "--colour"}, {"jobs", "list", "-c"},
	} {
		code, out, errs := typed(append([]string{"--data-root", dir, "--output", "json"}, args...)...)
		if code != 0 || !strings.Contains(out, `"ok":true`) || !strings.Contains(errs, args[2][:2]) {
			t.Errorf("%v: exit %d, stdout %s, stderr %s", args, code, out, errs)
		}
	}
	code, out, errs := typed("--data-root", dir, "--output", "json", "backup", "verify", "--nmae", "x")
	if code == 2 || out == "" || !strings.Contains(errs, "--name") {
		t.Errorf("the nearest name is offered: exit %d, stdout %s, stderr %s", code, out, errs)
	}
}

// A word that no command takes is a mistake too: "admin token rotat" must not print the permanent token.
func TestAWordTooManyRunsNothing(t *testing.T) {
	root, untouched := nowhere(t)
	for _, tc := range []struct{ args, want string }{
		{"admin token rotat", "admin token rotate"}, {"admin token rotate now", "now"}, {"admin open it", "it"},
		{"backup list all", "all"}, {"backup create now", "now"}, {"status now", "now"}, {"stop now", "now"}, {"doctor me", "me"},
		{"finance quot", "finance quote"}, {"autostart onn", "autostart on"}, {"autostart set on now", "on"}, {"version 2", "2"},
		{"memory blocks list all", "all"}, {"config show me", "me"}, {"connect host one", "one"}, {"reset everything", "everything"},
		{"usage rest", "usage reset"}, {"fortune subscibe", "fortune subscribe"},
	} {
		for _, output := range []string{"json", "rich"} {
			args := append([]string{"--data-root", root, "--output", output}, strings.Fields(tc.args)...)
			code, out, errs := typed(args...)
			if code != 2 || out != "" || !strings.Contains(errs, tc.want) {
				t.Errorf("%s: exit %d, stdout %s, stderr %s", tc.args, code, out, errs)
			}
		}
		untouched(tc.args)
	}
}

// Yes/no options of the program stand anywhere and never take the next word as their value.
func TestProgramSwitchesNeverTakeTheNextWord(t *testing.T) {
	for _, sw := range []string{"--no-tray", "--no_tray", "--no-browser", "--no-color", "--no-interactive", "-i", "--interactive", "--no-tray=true"} {
		for _, args := range [][]string{{sw, "status"}, {"status", sw}, {sw, "status", sw}} {
			_, act, _, err := ParseArgs(args)
			if err != nil || act != "launcher.status" {
				t.Errorf("%v → %s %v", args, act, err)
			}
		}
	}
	root, untouched := nowhere(t)
	if code, out, errs := typed("--data-root", root, "--version", "status"); code != 2 || out != "" {
		t.Errorf("--version is a question of its own: exit %d, %s %s", code, out, errs)
	}
	untouched("--version status")
}

// The inputs the console sends as objects and lists can be written on the command line, as JSON.
// After connect, -i and -p are ssh's own: people type what they type after ssh. Elsewhere -i still asks for the prompts.
func TestConnectReadsTheOptionsOfSSH(t *testing.T) {
	for _, line := range [][]string{
		{"connect", "-i", "~/keys/my key", "-p", "2222", "u@h"},
		{"connect", "u@h", "-p", "2222", "-i", "~/keys/my key"},
		{"connect", "u@h", "--ssh-key", "~/keys/my key", "--ssh_port=2222"},
	} {
		opt, act, raw, err := ParseArgs(line)
		if want := `{"host":"u@h","ssh_key":"~/keys/my key","ssh_port":2222}`; err != nil || act != "launcher.connect" || string(raw) != want || opt.Interactive {
			t.Errorf("%q: %s %s, interactive %v, %v", line, act, raw, opt.Interactive, err)
		}
	}
	if _, _, _, err := ParseArgs([]string{"connect", "u@h", "-p", "22x"}); err == nil {
		t.Error("a port that is not a number was taken")
	}
	if opt, _, _, err := ParseArgs([]string{"-i", "status"}); err != nil || !opt.Interactive {
		t.Errorf("-i before a command: %+v, %v", opt, err)
	}
}

func TestObjectsAndListsAreWrittenAsJSON(t *testing.T) {
	for _, tc := range []struct{ args, want string }{
		{`channels configure --guild_id 100100000000000101 --id 100100000000000102 --watch_level {"목포시":4}`,
			`{"guild_id":"100100000000000101","id":"100100000000000102","watch_level":{"목포시":4}}`},
		{`access --operators ["100100000000000101","100100000000000102"]`, `{"operators":["100100000000000101","100100000000000102"]}`},
		{`access --operators [100100000000000101]`, `{"operators":["100100000000000101"]}`},
		{`access --blocked_users 12345`, `{"blocked_users":"12345"}`},
		{`access --operators 100100000000000101,100100000000000102`, `{"operators":"100100000000000101,100100000000000102"}`},
		{`memory reindex --rooms ["kakao:club"]`, `{"rooms":["kakao:club"]}`},
		{`config patch --ops [{"path":["chat","tool_mode"],"value":"loop"}]`, `{"ops":[{"path":["chat","tool_mode"],"value":"loop"}]}`},
		{`prefs set --prefs {"theme":"dark"}`, `{"prefs":{"theme":"dark"}}`},
		{`polls create --question q --options ["a","b"]`, `{"options":["a","b"],"question":"q"}`},
		{`polls create --question q --options a,b`, `{"options":"a,b","question":"q"}`},
		{`tools configure --id weather.query --defaults {"region":"Busan"}`, `{"defaults":"{\"region\":\"Busan\"}","id":"weather.query"}`},
		{`tools test --id weather.query --input {"region":"Busan"}`, `{"id":"weather.query","input":"{\"region\":\"Busan\"}"}`},
	} {
		_, _, raw, err := ParseArgs(strings.Fields(tc.args))
		var got, want any
		if err == nil {
			err = json.Unmarshal(raw, &got)
		}
		if err != nil || json.Unmarshal([]byte(tc.want), &want) != nil || fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s: %s %v, want %s", tc.args, raw, err, tc.want)
		}
	}
	root, untouched := nowhere(t)
	for _, args := range [][]string{
		{"channels", "configure", "--guild_id", "g", "--id", "c", "--watch_level", "{목포시:4}"},
		{"channels", "configure", "--guild_id", "g", "--id", "c", "--watch_level", "4"},
		{"config", "patch", "--ops", "[{"},
		{"access", "--operators", `["1"`},
	} {
		if code, out, errs := typed(append([]string{"--data-root", root}, args...)...); code != 2 || out != "" || !strings.Contains(errs, "JSON") {
			t.Errorf("%v: exit %d, %s %s", args, code, out, errs)
		}
	}
	untouched("a value that is no JSON")
}

// What a command says about its data folder, and what it starts for it, is right from every folder.
func TestARelativeDataFolderIsSaidInFull(t *testing.T) {
	t.Chdir(t.TempDir())
	want, err := filepath.Abs("friends")
	if err != nil {
		t.Fatal(err)
	}
	_, out, errs := typed("--data-root", "friends", "status", "--output", "json")
	var res action.Result
	if err := json.Unmarshal([]byte(out), &res); err != nil || res.Output["data_root"] != want {
		t.Fatalf("%v, want the folder %q in:\n%s\n%s", err, want, out, errs)
	}
}
