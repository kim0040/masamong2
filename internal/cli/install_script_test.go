//go:build !windows

package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"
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

// Removing the programs of a service that goes on would leave a bot that nobody can stop with a command. The script
// then removes nothing and says what to do; a service that stopped, or one it can learn nothing about, is no reason.
func TestInstallScriptRemovesNothingWhileTheServiceRuns(t *testing.T) {
	script := filepath.Join("..", "..", "install.sh")
	for name, tc := range map[string]struct {
		status string // the program's answer once it was asked to stop
		stays  bool
	}{
		"stopped":                      {`"running":false,"starting":false`, false},
		"an older version, stopped":    {`"running":false`, false},
		"no answer":                    {``, false},
		"it did not stop":              {`"running":true,"starting":false`, true},
		"it is still starting":         {`"running":false,"starting":true`, true},
		"it runs without its console":  {`"console":false,"running":true,"starting":false`, true},
		"an older version, still runs": {`"running":true`, true},
	} {
		t.Run(name, func(t *testing.T) {
			home, prefix := t.TempDir(), t.TempDir()
			bin, asked := filepath.Join(prefix, "bin"), filepath.Join(t.TempDir(), "asked")
			if err := os.Mkdir(bin, 0o755); err != nil {
				t.Fatal(err)
			}
			program := "#!/bin/sh\necho \"$*\" >>'" + asked + "'\n" + `echo '{"ok":true,"output":{"version":"9.9.9",` + tc.status + "}}'\n"
			if tc.status == "" {
				program = "#!/bin/sh\nexit 1\n"
			}
			for _, file := range []string{"masamong", "masamongd"} {
				if err := os.WriteFile(filepath.Join(bin, file), []byte(program), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command("sh", script, "--uninstall", "--prefix", prefix)
			cmd.Env = append(os.Environ(), "HOME="+home, "MASAMONG_DATA_ROOT="+filepath.Join(home, "data"))
			out, err := cmd.CombinedOutput()
			if (err != nil) != tc.stays {
				t.Errorf("install.sh --uninstall: %v\n%s", err, out)
			}
			for _, file := range []string{"masamong", "masamongd"} {
				if _, err := os.Stat(filepath.Join(bin, file)); (err == nil) != tc.stays {
					t.Errorf("%s: %v, want it to stay: %v", file, err, tc.stays)
				}
			}
			if says := strings.Contains(string(out), "still running, so nothing was removed"); says != tc.stays {
				t.Errorf("the script says:\n%s", out)
			}
			if calls, _ := os.ReadFile(asked); tc.status != "" && !strings.Contains(string(calls), "stop --output json\nstatus") {
				t.Errorf("the script asked:\n%s", calls)
			}
		})
	}
}

// Two installations with one data folder: the service of the other one is not stopped, restarted or taken out of what
// starts at login.
func TestInstallScriptLeavesTheServiceOfAnotherFolderAlone(t *testing.T) {
	program := "#!/bin/sh\nprintf '%s\\n' \"$*\" >>\"$FAKE_LOG\"\n" + `printf '{"ok":true,"output":{"version":"9.9.9","running":true,"starting":false,"pid":4711%s}}\n' "${FAKE_MORE:-}"` + "\n"
	archive := makeInstallArchive(t, installScriptTestText(t), map[string]string{"masamong": program, "masamongd": program})
	for _, args := range [][]string{{"--uninstall"}, {"--no-modify-path", "--no-app"}} {
		for _, mine := range []bool{false, true} {
			home, tools, log := t.TempDir(), newInstallPATH(t), filepath.Join(t.TempDir(), "asked")
			here, there := filepath.Join(home, "one", "bin"), filepath.Join(home, "the other", "bin")
			writeFileWithMode(t, filepath.Join(there, "masamongd"), "#!/bin/sh\n", 0o755)
			for _, name := range []string{"masamong", "masamongd"} {
				writeFileWithMode(t, filepath.Join(here, name), program, 0o755)
			}
			runs := there
			if mine {
				runs = here
			}
			writeFakeUname(t, tools, "FreeBSD", "amd64") // Linux looks into /proc, where a script goes by the name of its shell
			writeInstallTool(t, tools, "ps", `[ "$*" = "-ww -o args= -p 4711" ] && printf '%s\n' '`+runs+`/masamongd --data-root /srv/masamongd'`+"\n")
			env := testInstallEnv(t, home, tools, map[string]string{"FAKE_LOG": log})
			said, err := runInstallScript(t, env, filepath.Join(archive, "install.sh"), append(args, "--prefix", filepath.Dir(here))...)
			raw, _ := os.ReadFile(log)
			calls := string(raw)
			touched := strings.Contains(calls, "stop") || strings.Contains(calls, "restart") || strings.Contains(calls, "autostart")
			if touched != mine || strings.Contains(said, "goes on running from "+there+".") == mine || (err != nil) != (mine && args[0] == "--uninstall") {
				t.Errorf("%v, its own service %v: %v\n%s\nasked:\n%s", args, mine, err, said, calls)
			}
			if mine {
				continue
			}
			env = testInstallEnv(t, home, tools, map[string]string{"FAKE_LOG": log, "FAKE_MORE": `,"console":false`})
			said, err = runInstallScript(t, env, filepath.Join(archive, "install.sh"), append(args, "--prefix", filepath.Dir(here))...)
			if err != nil || strings.Contains(said, "old version") || args[0] != "--uninstall" && !strings.Contains(said, "goes on running from "+there+".") {
				t.Errorf("%v, the other service has its console turned off: %v\n%s", args, err, said)
			}
		}
	}
}

// secondBot is a program for the script's tests that knows two bots: the usual one, stopped, and the one of
// $FAKE_SECOND, which runs until it is told to stop. With $FAKE_DEAF it takes neither stop nor restart.
const secondBot = `#!/bin/sh
printf '%s\n' "$*" >>"$FAKE_LOG"
[ "$1" = --data-root ] || { printf '%s\n' '{"ok":true,"output":{"version":"9.9.9","running":false,"starting":false,"data_root":"/home/alice/usual"}}'; exit 0; }
case "$3" in
stop | restart) [ -z "${FAKE_DEAF:-}" ] || exit 1 ;;
esac
[ "$3" != stop ] || : >"$FAKE_LOG.stopped"
if [ -e "$FAKE_LOG.stopped" ]; then up=false; else up=true; fi
printf '{"ok":true,"output":{"running":%s,"starting":false}}\n' "$up"
`

// A second bot (masamong --data-root DIR) runs from the same programs. An update restarts it too; removing the programs
// stops it first, and removes nothing when that does not work.
func TestInstallScriptKnowsASecondBot(t *testing.T) {
	second, gone := filepath.Join(t.TempDir(), "내 friends"), filepath.Join(t.TempDir(), "gone")
	if err := os.Mkdir(second, 0o700); err != nil {
		t.Fatal(err)
	}
	update, uninstall := []string{"--no-modify-path", "--no-app"}, []string{"--uninstall"}
	archive := makeInstallArchive(t, installScriptTestText(t), map[string]string{"masamong": secondBot, "masamongd": secondBot})
	for name, tc := range map[string]struct {
		args      []string
		root      string // what the running bot was started with
		deaf      bool
		says      string
		calls     []string
		fails     bool
		installed bool
	}{
		"update":                      {update, second, false, "restarted the bot whose data is in " + second, []string{"--data-root " + second + " restart --output json"}, false, true},
		"update, it does not restart": {update, second, true, "is still running the old version: run 'masamong --data-root \"" + second + "\" restart'", nil, false, true},
		"uninstall":                   {uninstall, second, false, "stopped the bot whose data is in " + second, []string{"--data-root " + second + " autostart off --output json", "--data-root " + second + " stop --output json"}, false, false},
		"uninstall, it does not stop": {uninstall, second, true, "the service of " + second + " is still running, so nothing was removed", nil, true, true},
		// from here those names mean another folder, or none: a command would make a new, empty bot in it
		"update, started with a relative path":    {update, "./friends", false, "with --data-root ./friends is still running the old version: restart it in the folder where you started it", nil, false, true},
		"uninstall, started with a relative path": {uninstall, "./friends", false, "with --data-root ./friends is still running, so nothing was removed", nil, true, true},
		"update, the folder is gone":              {update, gone, false, "with --data-root " + gone + " is still running the old version", nil, false, true},
	} {
		t.Run(name, func(t *testing.T) {
			home, tools, prefix, log := t.TempDir(), newInstallPATH(t), filepath.Join(t.TempDir(), "pre fix"), filepath.Join(t.TempDir(), "asked")
			bin := filepath.Join(prefix, "bin")
			for _, name := range []string{"masamong", "masamongd"} {
				writeFileWithMode(t, filepath.Join(bin, name), secondBot, 0o755)
			}
			writeFakeUname(t, tools, "Darwin", "arm64")
			writeInstallTool(t, tools, "ps", `case "${LC_ALL:-}" in *UTF-8) name='`+tc.root+`' ;; *) name=$(printf '%s' '`+tc.root+`' | sed 's/내/M-kM-^BM-4/') ;; esac
[ "$*" = "-A -ww -o args=" ] && printf '%s\n' '/sbin/launchd' '`+bin+`/masamongd --supervise --data-root /home/alice/usual --web' \
	'/elsewhere/masamongd --data-root /srv/not here --web' 'vi `+bin+`/masamongd --data-root /srv/a file' \
	"`+bin+`/masamongd --supervise --data-root $name --web" "`+bin+`/masamongd --data-root $name"`+"\n")
			extra := map[string]string{"FAKE_LOG": log, "LC_ALL": "C"}
			if tc.deaf {
				extra["FAKE_DEAF"] = "1"
			}
			out, err := runInstallScript(t, testInstallEnv(t, home, tools, extra), filepath.Join(archive, "install.sh"), append(tc.args, "--prefix", prefix)...)
			raw, _ := os.ReadFile(log)
			if (err != nil) != tc.fails || !strings.Contains(out, tc.says) {
				t.Errorf("%v, want %q in:\n%s", err, tc.says, out)
			}
			for _, call := range tc.calls {
				if strings.Count(string(raw), call+"\n") != 1 {
					t.Errorf("not asked once: %q\n%s", call, raw)
				}
			}
			if tc.root != second && strings.Contains(string(raw), tc.root) {
				t.Errorf("a command for a folder that is not there:\n%s", raw)
			}
			if strings.Contains(string(raw), "not here") || strings.Contains(string(raw), "a file") {
				t.Errorf("a program that is not ours was taken for a bot:\n%s", raw)
			}
			if _, err := os.Stat(filepath.Join(bin, "masamongd")); (err == nil) != tc.installed {
				t.Errorf("the programs: %v, want installed %v", err, tc.installed)
			}
		})
	}
}

// On Linux the running programs are found in /proc, also when an update has replaced the file since.
func TestInstallScriptFindsASecondBotInProc(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	home, tools, prefix, log := t.TempDir(), newInstallPATH(t), filepath.Join(t.TempDir(), "pre fix"), filepath.Join(t.TempDir(), "asked")
	bin, parent := filepath.Join(prefix, "bin"), t.TempDir()
	second := filepath.Join(parent, "my friends")
	if err := os.Mkdir(second, 0o700); err != nil {
		t.Fatal(err)
	}
	sh, err := os.ReadFile("/bin/sh")
	if err != nil {
		t.Fatal(err)
	}
	writeFileWithMode(t, filepath.Join(bin, "masamongd"), string(sh), 0o755)
	writeFileWithMode(t, filepath.Join(bin, "masamong"), secondBot, 0o755)
	fromParent := "./my friends" // the folder of a bot that was started with a relative path
	for _, option := range [][]string{{"--data-root", second}, {"--data-root=" + second}, {"--data-root", fromParent}, {"--data-root", "/home/alice/usual"}} {
		cmd := exec.Command(filepath.Join(bin, "masamongd"), append([]string{"-c", "read wait", "--web"}, option...)...)
		cmd.Dir = parent
		hold, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = hold.Close(); _ = cmd.Wait() })
	}
	archive := makeInstallArchive(t, installScriptTestText(t), map[string]string{"masamong": secondBot, "masamongd": secondBot})
	env := testInstallEnv(t, home, tools, map[string]string{"FAKE_LOG": log})
	for i := 1; i <= 2; i++ { // the second time the running program is a deleted file
		out, err := runInstallScript(t, env, filepath.Join(archive, "install.sh"), "--prefix", prefix, "--no-modify-path")
		raw, _ := os.ReadFile(log)
		if err != nil || strings.Count(string(raw), "--data-root "+second+" restart") != i || strings.Count(string(raw), "--data-root "+parent+"/"+fromParent+" restart") != i ||
			strings.Contains(string(raw), "usual restart") {
			t.Fatalf("update %d: %v\n%s\nasked:\n%s", i, err, out, raw)
		}
	}
}

// ./install.sh --app builds an app that holds programs of its own, and the bot may run from them. A plain installation
// leaves it, and so does removing the programs of $bindir while the bot runs from it.
func TestInstallScriptKeepsTheFullMacApp(t *testing.T) {
	program := "#!/bin/sh\nprintf '%s\\n' \"$*\" >>\"$FAKE_LOG\"\n" + `printf '{"ok":true,"output":{"version":"9.9.9","running":%s,"starting":false%s}}\n' "${FAKE_UP:-false}" "${FAKE_PID:-}"` + "\n"
	archive := makeInstallArchive(t, installScriptTestText(t), map[string]string{"masamong": program, "masamongd": program})
	home, tools, prefix, log := t.TempDir(), newInstallPATH(t), t.TempDir(), filepath.Join(t.TempDir(), "asked")
	writeFakeUname(t, tools, "Darwin", "arm64")
	app := filepath.Join(home, "Applications", "Masamong.app")
	programs := filepath.Join(app, "Contents", "MacOS")
	for path, body := range map[string]string{filepath.Join(app, "Contents", "Info.plist"): "<string>app.masamong.launcher</string>",
		filepath.Join(programs, "launch"): "#!/bin/sh\n", filepath.Join(programs, "masamong"): program, filepath.Join(programs, "masamongd"): program} {
		writeFileWithMode(t, path, body, 0o755)
	}
	entry := filepath.Join(home, "Library", "LaunchAgents", "app.masamong.0a1b2c3d.plist")
	writeFileWithMode(t, entry, "<string>"+programs+"/masamong</string>", 0o644)
	gone := filepath.Join(home, "Library", "LaunchAgents", "app.masamong.4e5f6a7b.plist")
	writeFileWithMode(t, gone, "<string>"+filepath.Join(prefix, "bin", "masamong")+"</string>", 0o644)
	writeInstallTool(t, tools, "ps", `printf '%s\n' '`+programs+`/masamongd --data-root /srv/usual --web'`+"\n")
	runs := map[string]string{"FAKE_LOG": log, "FAKE_UP": "true", "FAKE_PID": `,"pid":4711`}
	out, err := runInstallScript(t, testInstallEnv(t, home, tools, runs), filepath.Join(archive, "install.sh"), "--prefix", prefix, "--no-modify-path")
	if err != nil || !strings.Contains(out, app+" holds programs of its own and was left as it is.") {
		t.Fatalf("install: %v\n%s", err, out)
	}
	if got, err := os.ReadFile(filepath.Join(programs, "masamongd")); err != nil || string(got) != program {
		t.Fatalf("the program the bot runs from: %v", err)
	}
	out, err = runInstallScript(t, testInstallEnv(t, home, tools, runs), filepath.Join(archive, "install.sh"), "--uninstall", "--prefix", prefix)
	if err != nil || !strings.Contains(out, app+" was kept for it.") || !strings.Contains(out, `"`+programs+`/masamong" stop`) {
		t.Fatalf("uninstall: %v\n%s", err, out)
	}
	raw, _ := os.ReadFile(log)
	if _, err := os.Stat(filepath.Join(programs, "masamongd")); err != nil || strings.Contains(string(raw), "stop") || strings.Contains(string(raw), "autostart") {
		t.Fatalf("the running bot was touched: %v\n%s", err, raw)
	}
	if _, err := os.Stat(entry); err != nil {
		t.Errorf("the running bot no longer starts at login: %v", err)
	}
	if _, err := os.Stat(gone); !os.IsNotExist(err) {
		t.Errorf("an entry at login names a program that is gone: %v", err)
	}
	// once the bot has ended, the same line removes the app
	out, err = runInstallScript(t, testInstallEnv(t, home, tools, map[string]string{"FAKE_LOG": log}), filepath.Join(archive, "install.sh"), "--uninstall", "--prefix", prefix)
	if _, gone := os.Stat(app); err != nil || !os.IsNotExist(gone) {
		t.Fatalf("the app is still there: %v, %v\n%s", err, gone, out)
	}
}

func installScriptTestText(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func writeFileWithMode(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func writeInstallTool(t *testing.T, dir, name, body string) {
	t.Helper()
	path := filepath.Join(dir, name)
	_ = os.Remove(path)
	writeFileWithMode(t, path, "#!/bin/sh\n"+body, 0o755)
}

// A temporary PATH with the basic tools but without curl, wget, systemctl or loginctl:
// a test adds the fakes it needs.
func newInstallPATH(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	names := []string{
		"basename", "dirname", "pwd", "uname", "tr", "mktemp", "rm", "find", "head", "awk", "sed",
		"grep", "cp", "chmod", "mv", "mkdir", "cat", "cmp", "xattr", "id", "hostname", "sysctl", "ls", "readlink",
		"tar", "gzip", "gunzip", "shasum", "sha256sum", "sha256", "sort", "cut", "perl",
	}
	for _, name := range names {
		path, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
		if err := os.Symlink(path, filepath.Join(dir, name)); err != nil && !os.IsExist(err) {
			t.Fatal(err)
		}
	}
	// Keep the real system dialog and open commands out of reach: the launch script must find these first.
	writeInstallTool(t, dir, "osascript", `printf 'osascript %s\n' "$*" >>"${FAKE_UI_LOG:-/dev/null}"`+"\n")
	writeInstallTool(t, dir, "open", `printf 'open %s\n' "$*" >>"${FAKE_UI_LOG:-/dev/null}"`+"\n")
	return dir
}

func writeFakeUname(t *testing.T, dir, osName, machine string) {
	t.Helper()
	writeInstallTool(t, dir, "uname", fmt.Sprintf(`case "$1" in
-s) printf '%%s\n' '%s' ;;
-m) printf '%%s\n' '%s' ;;
*) printf '%%s\n' '%s' ;;
esac
`, osName, machine, osName))
}

func writeFakeID(t *testing.T, dir, uid, user string) {
	t.Helper()
	writeInstallTool(t, dir, "id", fmt.Sprintf(`case "$1" in
-u) printf '%%s\n' '%s' ;;
-un) printf '%%s\n' '%s' ;;
*) printf '%%s\n' '%s' ;;
esac
`, uid, user, uid))
}

const fakeMasamongBody = `case "$0" in "${FAKE_NOEXEC:-/none}"/*) echo "$0: Permission denied" >&2; exit 126 ;; esac
printf '%s\n' "$*" >>"$FAKE_LOG"
case "$1" in
version)
	if [ -n "${FAKE_VERSION_ERROR:-}" ]; then
		printf '%s\n' "$FAKE_VERSION_ERROR" >&2
		exit 1
	fi
	printf '%s\n' '{"ok":true,"output":{"version":"9.9.9","running":false,"starting":false}}'
	;;
status)
	printf '{"ok":true,"output":{"version":"9.9.9","running":false,"starting":false,"data_root":"%s"}}\n' "${FAKE_DATA_ROOT:-}"
	;;
open)
	if [ -t 0 ]; then printf '%s\n' 'stdin-tty' >>"$FAKE_LOG"; else printf '%s\n' 'stdin-not-tty' >>"$FAKE_LOG"; fi
	if data=$(cat); then printf 'stdin-read:%s\n' "$data" >>"$FAKE_LOG"; else printf '%s\n' 'stdin-read-failed' >>"$FAKE_LOG"; fi
	exit "${FAKE_OPEN_EXIT:-0}"
	;;
*)
	printf '%s\n' '{"ok":true,"output":{"version":"9.9.9","running":false,"starting":false}}'
	;;
esac
`

func fakeMasamongScript() string {
	return "#!/bin/sh\n" + fakeMasamongBody
}

func makeInstallArchive(t *testing.T, script string, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	writeFileWithMode(t, filepath.Join(dir, "install.sh"), script, 0o755)
	writeFileWithMode(t, filepath.Join(dir, "masamong"), fakeMasamongScript(), 0o755)
	writeFileWithMode(t, filepath.Join(dir, "masamongd"), fakeMasamongScript(), 0o755)
	for name, body := range files {
		writeFileWithMode(t, filepath.Join(dir, name), body, 0o755)
	}
	return dir
}

func testInstallEnv(t *testing.T, home, path string, extra map[string]string) []string {
	t.Helper()
	values := map[string]string{
		"HOME":                  home,
		"PATH":                  path,
		"TMPDIR":                t.TempDir(),
		"LANG":                  "en_US.UTF-8", // as on people's computers: a shell reads a name such as $arch… differently there
		"MASAMONG_SECRET_STORE": "file",
		"MASAMONG_NO_BROWSER":   "",
	}
	for key, value := range extra {
		values[key] = value
	}
	env := make([]string, 0, len(values))
	for key, value := range values {
		env = append(env, key+"="+value)
	}
	return env
}

func runInstallScript(t *testing.T, env []string, script string, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", append([]string{script}, args...)...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("install.sh timed out\n%s", out)
	}
	return string(out), err
}

func runPipedInstallScript(t *testing.T, env []string, body string, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", append([]string{"-s", "--"}, args...)...)
	cmd.Env = env
	cmd.Stdin = strings.NewReader(body)
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("install.sh timed out\n%s", out)
	}
	return string(out), err
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

// runInstallScriptTTY runs the script with its standard output on a terminal,
// using the system `script` command; skips where that is not possible.
func runInstallScriptTTY(t *testing.T, env []string, script string, args ...string) (string, error) {
	t.Helper()
	scriptBin, err := exec.LookPath("script")
	if err != nil {
		t.Skip("script is not available for a terminal test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	if runtime.GOOS == "linux" {
		parts := []string{"/bin/sh", script}
		parts = append(parts, args...)
		quoted := make([]string, len(parts))
		for i, part := range parts {
			quoted[i] = shellQuote(part)
		}
		cmd = exec.CommandContext(ctx, scriptBin, "-q", "-e", "-c", strings.Join(quoted, " "), "/dev/null")
	} else {
		argv := append([]string{"-q", "/dev/null", "/bin/sh", script}, args...)
		cmd = exec.CommandContext(ctx, scriptBin, argv...)
	}
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("install.sh timed out\n%s", out)
	}
	if err != nil && strings.Contains(string(out), "illegal option") {
		t.Skipf("script cannot run a command here: %s", out)
	}
	return string(out), err
}

func makeTarGz(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		body := []byte(files[name])
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func writeFakeDownloader(t *testing.T, dir, name string) {
	t.Helper()
	writeInstallTool(t, dir, name, fmt.Sprintf(`printf '%%s %%s\n' '%s' "$*" >>"$FAKE_DL_LOG"
if [ "${FAKE_DL_EXIT:-0}" != 0 ]; then exit "$FAKE_DL_EXIT"; fi
out=""
url=""
while [ $# -gt 0 ]; do
	case "$1" in
	-o|-O) out=$2; shift 2 ;;
	-*) shift ;;
	*) url=$1; shift ;;
	esac
done
case "$url" in
*/SHA256SUMS) cp "$FAKE_SHA_FILE" "$out" || exit 1 ;;
*) cp "$FAKE_ARCHIVE_FILE" "$out" || exit 1 ;;
esac
`, name))
}

func downloadFixture(t *testing.T, files map[string]string, sums string) (archive, sumsPath string) {
	t.Helper()
	data := makeTarGz(t, files)
	archive = filepath.Join(t.TempDir(), "archive.tar.gz")
	writeFileWithMode(t, archive, string(data), 0o644)
	if sums == "" {
		sum := sha256.Sum256(data)
		sums = fmt.Sprintf("%x  masamong_linux_amd64.tar.gz\n", sum)
	}
	sumsPath = filepath.Join(t.TempDir(), "SHA256SUMS")
	writeFileWithMode(t, sumsPath, sums, 0o644)
	return archive, sumsPath
}

func TestInstallScriptRunsNothingWhenTheDownloadBreaksOff(t *testing.T) {
	script := installScriptTestText(t)
	home, prefix := t.TempDir(), t.TempDir()
	bin := newInstallPATH(t)
	writeFakeUname(t, bin, "Linux", "x86_64")
	writeFakeID(t, bin, "1000", "alice")
	writeFakeDownloader(t, bin, "curl")
	archive, sums := downloadFixture(t, map[string]string{
		"masamong_linux_amd64/masamong":  fakeMasamongScript(),
		"masamong_linux_amd64/masamongd": fakeMasamongScript(),
	}, "")
	env := testInstallEnv(t, home, bin, map[string]string{
		"FAKE_LOG":          filepath.Join(home, "calls"),
		"FAKE_DL_LOG":       filepath.Join(home, "downloads"),
		"FAKE_ARCHIVE_FILE": archive,
		"FAKE_SHA_FILE":     sums,
	})
	cut := len(script) * 60 / 100
	out, _ := runPipedInstallScript(t, env, script[:cut], "--prefix", prefix, "--no-modify-path", "--no-app")
	for _, name := range []string{"masamong", "masamongd"} {
		if _, err := os.Stat(filepath.Join(prefix, "bin", name)); !os.IsNotExist(err) {
			t.Errorf("a cut-off script installed %s\n%s", name, out)
		}
	}
}

func TestInstallScriptFirstInstallationOnADesktopShowsTheFullPath(t *testing.T) {
	script := installScriptTestText(t)
	home, prefix := t.TempDir(), t.TempDir()
	bin := newInstallPATH(t)
	writeFakeUname(t, bin, "Linux", "x86_64")
	writeFakeID(t, bin, "1000", "alice")
	archive := makeInstallArchive(t, script, nil)
	log := filepath.Join(home, "calls")
	env := testInstallEnv(t, home, bin, map[string]string{
		"DISPLAY":  ":1",
		"FAKE_LOG": log,
	})
	out, err := runInstallScript(t, env, filepath.Join(archive, "install.sh"), "--prefix", prefix, "--no-modify-path")
	if err != nil {
		t.Fatalf("install.sh: %v\n%s", err, out)
	}
	full := filepath.Join(prefix, "bin", "masamong")
	for _, want := range []string{
		"Masamong is installed.",
		"Next:",
		"  Open the setup page:       " + full + " open",
		"  In a new terminal window:  masamong open",
		"  Start it when you log in:  " + full + " autostart on",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output has no %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "The setup page opens in your browser now.") {
		t.Errorf("a pipe was treated as a terminal:\n%s", out)
	}
	if strings.Contains(out, "1. Start it:") {
		t.Errorf("a desktop got server steps:\n%s", out)
	}
	if calls, _ := os.ReadFile(log); strings.Contains(string(calls), "\nopen\n") {
		t.Errorf("open ran without a terminal:\n%s", calls)
	}
}

func TestInstallScriptFirstInstallationOnAServerShowsNextSteps(t *testing.T) {
	script := installScriptTestText(t)
	home, prefix := t.TempDir(), t.TempDir()
	bin := newInstallPATH(t)
	writeFakeUname(t, bin, "Linux", "x86_64")
	writeFakeID(t, bin, "1000", "alice")
	writeInstallTool(t, bin, "systemctl", "exit 0\n")
	archive := makeInstallArchive(t, script, nil)
	env := testInstallEnv(t, home, bin, map[string]string{
		"DISPLAY":        ":1",
		"SSH_CONNECTION": "192.0.2.10 50000 192.0.2.20 22",
		"FAKE_LOG":       filepath.Join(home, "calls"),
	})
	out, err := runInstallScript(t, env, filepath.Join(archive, "install.sh"), "--prefix", prefix, "--no-modify-path")
	if err != nil {
		t.Fatalf("install.sh: %v\n%s", err, out)
	}
	full := filepath.Join(prefix, "bin", "masamong")
	for _, want := range []string{
		"Masamong is installed.",
		"  1. Start it:                              " + full + " start",
		"  2. Start it again after a restart:        " + full + " autostart on",
		"  3. On your own computer, with Masamong installed there too (after the @: the address you use for ssh):",
		"                                            masamong connect alice@192.0.2.20",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output has no %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Open the setup page:") {
		t.Errorf("a server got desktop steps:\n%s", out)
	}
}

func TestInstallScriptServerTextWithoutSystemctlUsesCron(t *testing.T) {
	script := installScriptTestText(t)
	home, prefix := t.TempDir(), t.TempDir()
	bin := newInstallPATH(t)
	writeFakeUname(t, bin, "Linux", "x86_64")
	writeFakeID(t, bin, "1000", "alice")
	archive := makeInstallArchive(t, script, nil)
	env := testInstallEnv(t, home, bin, map[string]string{
		"SSH_CONNECTION": "192.0.2.10 50000 203.0.113.9 22",
		"FAKE_LOG":       filepath.Join(home, "calls"),
	})
	out, err := runInstallScript(t, env, filepath.Join(archive, "install.sh"), "--prefix", prefix, "--no-modify-path")
	if err != nil {
		t.Fatalf("install.sh: %v\n%s", err, out)
	}
	full := filepath.Join(prefix, "bin", "masamong")
	for _, want := range []string{
		"  2. Start it again after a restart: run crontab -e and add the line  @reboot " + full + " start",
		"  3. On your own computer, with Masamong installed there too (after the @: the address you use for ssh):",
		"                                            masamong connect alice@203.0.113.9",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output has no %q:\n%s", want, out)
		}
	}
	for _, bad := range []string{"Keep it running after you log out", "autostart on", "4. On your own computer"} {
		if strings.Contains(out, bad) {
			t.Errorf("output has %q without systemctl:\n%s", bad, out)
		}
	}
}

// Over SSH a Mac has neither systemd nor a need for cron: Masamong starts when somebody logs in there.
func TestInstallScriptOnAMacOverSSH(t *testing.T) {
	home, prefix, bin := t.TempDir(), t.TempDir(), newInstallPATH(t)
	writeFakeUname(t, bin, "Darwin", "arm64")
	writeFakeID(t, bin, "501", "alice")
	archive := makeInstallArchive(t, installScriptTestText(t), nil)
	env := testInstallEnv(t, home, bin, map[string]string{"SSH_CONNECTION": "192.0.2.10 50000 192.0.2.20 2222", "FAKE_LOG": filepath.Join(home, "calls")})
	out, err := runInstallScript(t, env, filepath.Join(archive, "install.sh"), "--prefix", prefix, "--no-modify-path")
	if err != nil {
		t.Fatalf("install.sh: %v\n%s", err, out)
	}
	for _, want := range []string{
		"  2. Start it at every login to this Mac:   " + filepath.Join(prefix, "bin", "masamong") + " autostart on",
		"  3. On your own computer",
		"                                            masamong connect -p 2222 alice@192.0.2.20",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output has no %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "crontab") {
		t.Errorf("a Mac was sent to cron:\n%s", out)
	}
	if st, err := os.Stat(filepath.Join(home, "Applications", "Masamong.app")); err != nil || st.Mode().Perm() != 0o755 {
		t.Errorf("the app: %v, %v", st, err)
	}
}

// Some servers run nothing from the folder for temporary files. The new programs are then tried from the home folder,
// and nothing stays behind there.
func TestInstallScriptWhereTemporaryFilesDoNotRun(t *testing.T) {
	home, prefix, noexec, bin := t.TempDir(), t.TempDir(), t.TempDir(), newInstallPATH(t)
	writeFakeUname(t, bin, "Linux", "x86_64")
	writeFakeID(t, bin, "1000", "alice")
	chmod, err := exec.LookPath("chmod")
	if err != nil {
		t.Skip(err)
	}
	writeInstallTool(t, bin, "chmod", fmt.Sprintf("case \"$2\" in '%s'/*/try) exit 0 ;; esac\nexec '%s' \"$@\"\n", noexec, chmod))
	archive := makeInstallArchive(t, installScriptTestText(t), nil)
	env := testInstallEnv(t, home, bin, map[string]string{"TMPDIR": noexec, "FAKE_NOEXEC": noexec, "FAKE_LOG": filepath.Join(home, "calls")})
	out, err := runInstallScript(t, env, filepath.Join(archive, "install.sh"), "--prefix", prefix, "--no-modify-path")
	if err != nil {
		t.Fatalf("install.sh: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(prefix, "bin", "masamongd")); err != nil {
		t.Error(err)
	}
	for _, pattern := range []string{filepath.Join(home, ".masamong*"), filepath.Join(noexec, "*")} {
		if left, _ := filepath.Glob(pattern); len(left) > 0 {
			t.Errorf("left behind: %v", left)
		}
	}
}

func TestInstallScriptOpenRunsLastInATerminal(t *testing.T) {
	script := installScriptTestText(t)
	home, prefix := t.TempDir(), t.TempDir()
	bin := newInstallPATH(t)
	writeFakeUname(t, bin, "Linux", "x86_64")
	writeFakeID(t, bin, "1000", "alice")
	archive := makeInstallArchive(t, script, nil)
	log := filepath.Join(home, "calls")
	env := testInstallEnv(t, home, bin, map[string]string{
		"DISPLAY":  ":1",
		"FAKE_LOG": log,
	})
	env = setEnv(env, "MASAMONG_NO_BROWSER", "")
	out, err := runInstallScriptTTY(t, env, filepath.Join(archive, "install.sh"), "--prefix", prefix, "--no-modify-path")
	if err != nil {
		t.Fatalf("install.sh: %v\n%s", err, out)
	}
	if !strings.Contains(out, "The setup page opens in your browser now. You can close this window afterwards: the bot keeps running.") {
		t.Errorf("output does not say the setup page opens:\n%s", out)
	}
	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	opens := 0
	for i, line := range lines {
		if line == "open" {
			opens++
			if i+2 >= len(lines) || lines[i+1] != "stdin-not-tty" || lines[i+2] != "stdin-read:" {
				t.Errorf("open did not get an empty stdin at its end: %q", lines[i:])
			}
			if i+3 != len(lines) {
				t.Errorf("open was not the last program call: %q", lines)
			}
		}
	}
	if opens != 1 {
		t.Errorf("open ran %d times:\n%s", opens, raw)
	}
}

func setEnv(env []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	replaced := false
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			out = append(out, prefix+value)
			replaced = true
		} else {
			out = append(out, entry)
		}
	}
	if !replaced {
		out = append(out, prefix+value)
	}
	return out
}

func TestInstallScriptNoOpenFlagAndNoBrowserKeepTheBrowserClosed(t *testing.T) {
	script := installScriptTestText(t)
	for name, tc := range map[string]struct {
		args []string
		env  map[string]string
	}{
		"--no-open":     {args: []string{"--no-open"}},
		"no browser":    {env: map[string]string{"MASAMONG_NO_BROWSER": "1"}},
		"browser empty": {env: map[string]string{"MASAMONG_NO_BROWSER": ""}, args: []string{"--no-open"}},
	} {
		t.Run(name, func(t *testing.T) {
			home, prefix := t.TempDir(), t.TempDir()
			bin := newInstallPATH(t)
			writeFakeUname(t, bin, "Linux", "x86_64")
			writeFakeID(t, bin, "1000", "alice")
			archive := makeInstallArchive(t, script, nil)
			log := filepath.Join(home, "calls")
			extra := map[string]string{"DISPLAY": ":1", "FAKE_LOG": log}
			for key, value := range tc.env {
				extra[key] = value
			}
			env := testInstallEnv(t, home, bin, extra)
			out, err := runInstallScriptTTY(t, env, filepath.Join(archive, "install.sh"), append([]string{"--prefix", prefix, "--no-modify-path"}, tc.args...)...)
			if err != nil {
				t.Fatalf("install.sh: %v\n%s", err, out)
			}
			calls, _ := os.ReadFile(log)
			if strings.Contains(string(calls), "\nopen\n") {
				t.Errorf("open ran when it should not:\n%s", calls)
			}
			if strings.Contains(out, "The setup page opens in your browser now.") {
				t.Errorf("output promised a browser:\n%s", out)
			}
		})
	}
}

func TestInstallScriptOpenFailureStillSucceeds(t *testing.T) {
	script := installScriptTestText(t)
	home, prefix := t.TempDir(), t.TempDir()
	bin := newInstallPATH(t)
	writeFakeUname(t, bin, "Linux", "x86_64")
	writeFakeID(t, bin, "1000", "alice")
	archive := makeInstallArchive(t, script, nil)
	log := filepath.Join(home, "calls")
	env := testInstallEnv(t, home, bin, map[string]string{
		"DISPLAY":        ":1",
		"FAKE_LOG":       log,
		"FAKE_OPEN_EXIT": "1",
	})
	env = setEnv(env, "MASAMONG_NO_BROWSER", "")
	out, err := runInstallScriptTTY(t, env, filepath.Join(archive, "install.sh"), "--prefix", prefix, "--no-modify-path")
	if err != nil {
		t.Fatalf("a failed open should still exit 0: %v\n%s", err, out)
	}
	want := "The setup page did not open. Run: " + filepath.Join(prefix, "bin", "masamong") + " open"
	if !strings.Contains(out, want) {
		t.Errorf("output has no %q:\n%s", want, out)
	}
}

func TestInstallScriptUpdateNeverOpensTheConsole(t *testing.T) {
	script := installScriptTestText(t)
	home, prefix := t.TempDir(), t.TempDir()
	bin := newInstallPATH(t)
	writeFakeUname(t, bin, "Linux", "x86_64")
	writeFakeID(t, bin, "1000", "alice")
	archive := makeInstallArchive(t, script, nil)
	writeFileWithMode(t, filepath.Join(prefix, "bin", "masamong"), fakeMasamongScript(), 0o755)
	log := filepath.Join(home, "calls")
	env := testInstallEnv(t, home, bin, map[string]string{
		"DISPLAY":  ":1",
		"FAKE_LOG": log,
	})
	env = setEnv(env, "MASAMONG_NO_BROWSER", "")
	out, err := runInstallScriptTTY(t, env, filepath.Join(archive, "install.sh"), "--prefix", prefix, "--no-modify-path")
	if err != nil {
		t.Fatalf("install.sh: %v\n%s", err, out)
	}
	calls, _ := os.ReadFile(log)
	if strings.Contains(string(calls), "\nopen\n") {
		t.Errorf("an update opened the console:\n%s", calls)
	}
	full := filepath.Join(prefix, "bin", "masamong")
	for _, want := range []string{
		"Next:",
		"  Open the console:   " + full + " open",
		"  In a new terminal window, masamong open is enough.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("update output has no %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Masamong is installed.") || strings.Contains(out, "Open the setup page:") {
		t.Errorf("update output looks like a first installation:\n%s", out)
	}
}

func TestInstallScriptStopsUnderSudo(t *testing.T) {
	script := installScriptTestText(t)
	home, prefix := t.TempDir(), t.TempDir()
	bin := newInstallPATH(t)
	writeFakeUname(t, bin, "Linux", "x86_64")
	writeFakeID(t, bin, "0", "root")
	archive := makeInstallArchive(t, script, nil)
	log := filepath.Join(home, "calls")
	env := testInstallEnv(t, home, bin, map[string]string{
		"DISPLAY":   ":1",
		"SUDO_USER": "alice",
		"FAKE_LOG":  log,
	})
	out, err := runInstallScript(t, env, filepath.Join(archive, "install.sh"), "--prefix", prefix, "--no-modify-path")
	want := "Run this without sudo. Masamong goes into your own user folder and needs no administrator rights. (To install it for the root account on purpose: MASAMONG_ALLOW_ROOT=1)"
	if err == nil || !strings.Contains(out, want) {
		t.Fatalf("sudo was not stopped with %q: %v\n%s", want, err, out)
	}
	if _, err := os.Stat(filepath.Join(prefix, "bin", "masamong")); !os.IsNotExist(err) {
		t.Errorf("sudo installed files")
	}
}

func TestInstallScriptAllowsRootWithOverride(t *testing.T) {
	script := installScriptTestText(t)
	home, prefix := t.TempDir(), t.TempDir()
	bin := newInstallPATH(t)
	writeFakeUname(t, bin, "Linux", "x86_64")
	writeFakeID(t, bin, "0", "root")
	archive := makeInstallArchive(t, script, nil)
	env := testInstallEnv(t, home, bin, map[string]string{
		"DISPLAY":             ":1",
		"SUDO_USER":           "alice",
		"MASAMONG_ALLOW_ROOT": "1",
		"FAKE_LOG":            filepath.Join(home, "calls"),
	})
	out, err := runInstallScript(t, env, filepath.Join(archive, "install.sh"), "--prefix", prefix, "--no-modify-path")
	if err != nil {
		t.Fatalf("MASAMONG_ALLOW_ROOT=1 did not allow the installation: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(prefix, "bin", "masamong")); err != nil {
		t.Errorf("the installation did not happen: %v\n%s", err, out)
	}
}

func TestInstallScriptDoesNotStopRootOnUpdate(t *testing.T) {
	script := installScriptTestText(t)
	home, prefix := t.TempDir(), t.TempDir()
	bin := newInstallPATH(t)
	writeFakeUname(t, bin, "Linux", "x86_64")
	writeFakeID(t, bin, "0", "root")
	archive := makeInstallArchive(t, script, nil)
	writeFileWithMode(t, filepath.Join(prefix, "bin", "masamong"), fakeMasamongScript(), 0o755)
	env := testInstallEnv(t, home, bin, map[string]string{
		"DISPLAY":   ":1",
		"SUDO_USER": "alice",
		"FAKE_LOG":  filepath.Join(home, "calls"),
	})
	// sudo on a Mac keeps the home folder: there it meets the programs of the person, whose next update would fail
	if os.Geteuid() != 0 {
		out, err := runInstallScript(t, env, filepath.Join(archive, "install.sh"), "--prefix", prefix, "--no-modify-path")
		if err == nil || !strings.Contains(out, "Run this without sudo.") {
			t.Fatalf("an update of a person's own programs went on under sudo: %v\n%s", err, out)
		}
	}
	writeInstallTool(t, bin, "ls", `[ "$1" = -ldn ] && printf '%s\n' "-rwxr-xr-x 1 0 0 52 Dec 24 12:00 $2"`+"\n")
	out, err := runInstallScript(t, env, filepath.Join(archive, "install.sh"), "--prefix", prefix, "--no-modify-path")
	if err != nil {
		t.Fatalf("an update of what root installed was stopped: %v\n%s", err, out)
	}
}

func TestInstallScriptDownloadsWithWgetWhenCurlIsMissing(t *testing.T) {
	home, prefix := t.TempDir(), t.TempDir()
	bin := newInstallPATH(t)
	writeFakeUname(t, bin, "Linux", "x86_64")
	writeFakeID(t, bin, "1000", "alice")
	writeFakeDownloader(t, bin, "wget")
	archive, sums := downloadFixture(t, map[string]string{
		"masamong_linux_amd64/masamong":  fakeMasamongScript(),
		"masamong_linux_amd64/masamongd": fakeMasamongScript(),
	}, "")
	dlLog := filepath.Join(home, "downloads")
	env := testInstallEnv(t, home, bin, map[string]string{
		"FAKE_LOG":          filepath.Join(home, "calls"),
		"FAKE_DL_LOG":       dlLog,
		"FAKE_ARCHIVE_FILE": archive,
		"FAKE_SHA_FILE":     sums,
	})
	out, err := runInstallScript(t, env, filepath.Join("..", "..", "install.sh"), "--prefix", prefix, "--no-modify-path")
	if err != nil {
		dl, _ := os.ReadFile(dlLog)
		t.Fatalf("install.sh: %v\n%s\ndl:\n%s", err, out, dl)
	}
	for _, want := range []string{"Downloading Masamong for linux/amd64…", "The download is complete and unchanged."} {
		if !strings.Contains(out, want) {
			t.Errorf("output has no %q:\n%s", want, out)
		}
	}
	if _, err := os.Stat(filepath.Join(prefix, "bin", "masamong")); err != nil {
		t.Errorf("the downloaded program was not installed: %v\n%s", err, out)
	}
	log, _ := os.ReadFile(dlLog)
	if !strings.Contains(string(log), "wget ") || strings.Contains(string(log), "curl") {
		t.Errorf("the download went through:\n%s", log)
	}
	if strings.Count(string(log), "\n") != 2 {
		t.Errorf("expected the archive and its checksum to be fetched:\n%s", log)
	}
}

func TestInstallScriptNeedsADownloader(t *testing.T) {
	home, prefix := t.TempDir(), t.TempDir()
	bin := newInstallPATH(t)
	writeFakeUname(t, bin, "Linux", "x86_64")
	writeFakeID(t, bin, "1000", "alice")
	env := testInstallEnv(t, home, bin, map[string]string{
		"FAKE_LOG": filepath.Join(home, "calls"),
	})
	out, err := runInstallScript(t, env, filepath.Join("..", "..", "install.sh"), "--prefix", prefix, "--no-modify-path")
	want := "This needs curl or wget. On Debian, Ubuntu and Raspberry Pi OS: sudo apt install curl"
	if err == nil || !strings.Contains(out, want) {
		t.Fatalf("output has no %q: %v\n%s", want, err, out)
	}
	if _, err := os.Stat(filepath.Join(prefix, "bin", "masamong")); !os.IsNotExist(err) {
		t.Errorf("files were installed without a downloader")
	}
}

func TestInstallScriptSaysWhenTheDownloadFails(t *testing.T) {
	home, prefix := t.TempDir(), t.TempDir()
	bin := newInstallPATH(t)
	writeFakeUname(t, bin, "Linux", "x86_64")
	writeFakeID(t, bin, "1000", "alice")
	writeFakeDownloader(t, bin, "curl")
	env := testInstallEnv(t, home, bin, map[string]string{
		"FAKE_LOG":          filepath.Join(home, "calls"),
		"FAKE_DL_LOG":       filepath.Join(home, "downloads"),
		"FAKE_ARCHIVE_FILE": filepath.Join(home, "missing"),
		"FAKE_SHA_FILE":     filepath.Join(home, "missing"),
		"FAKE_DL_EXIT":      "1",
	})
	out, err := runInstallScript(t, env, filepath.Join("..", "..", "install.sh"), "--prefix", prefix, "--no-modify-path")
	want := "The download did not work. Check the internet connection and run the same line again. If it keeps failing, see https://github.com/kim0040/masamong2/releases"
	if err == nil || !strings.Contains(out, want) {
		t.Fatalf("output has no %q: %v\n%s", want, err, out)
	}
	if strings.Contains(out, "Install Go") || strings.Contains(out, "install Go") {
		t.Errorf("a failed download advises installing Go:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(prefix, "bin", "masamong")); !os.IsNotExist(err) {
		t.Errorf("files were installed after a failed download")
	}
}

func TestInstallScriptRejectsAWrongChecksum(t *testing.T) {
	home, prefix := t.TempDir(), t.TempDir()
	bin := newInstallPATH(t)
	writeFakeUname(t, bin, "Linux", "x86_64")
	writeFakeID(t, bin, "1000", "alice")
	writeFakeDownloader(t, bin, "curl")
	wrong := strings.Repeat("0", 64) + "  masamong_linux_amd64.tar.gz\n"
	archive, sums := downloadFixture(t, map[string]string{
		"masamong_linux_amd64/masamong":  fakeMasamongScript(),
		"masamong_linux_amd64/masamongd": fakeMasamongScript(),
	}, wrong)
	env := testInstallEnv(t, home, bin, map[string]string{
		"FAKE_LOG":          filepath.Join(home, "calls"),
		"FAKE_DL_LOG":       filepath.Join(home, "downloads"),
		"FAKE_ARCHIVE_FILE": archive,
		"FAKE_SHA_FILE":     sums,
	})
	out, err := runInstallScript(t, env, filepath.Join("..", "..", "install.sh"), "--prefix", prefix, "--no-modify-path")
	if err == nil || !strings.Contains(out, "checksum mismatch for masamong_linux_amd64.tar.gz") {
		t.Fatalf("a wrong checksum was not rejected: %v\n%s", err, out)
	}
	if strings.Contains(out, "The download is complete and unchanged.") {
		t.Errorf("a wrong checksum was called complete:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(prefix, "bin", "masamong")); !os.IsNotExist(err) {
		t.Errorf("files were installed after a wrong checksum")
	}
}

func TestInstallScriptShowsTheFirstVersionErrorLine(t *testing.T) {
	script := installScriptTestText(t)
	for name, tc := range map[string]struct {
		errText string
		wants   []string
	}{
		"first line only": {
			errText: "cannot start: first line\nsecond line details",
			wants:   []string{"the new masamong does not run on this computer", "cannot start: first line"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			home, prefix := t.TempDir(), t.TempDir()
			bin := newInstallPATH(t)
			writeFakeUname(t, bin, "Linux", "x86_64")
			writeFakeID(t, bin, "1000", "alice")
			archive := makeInstallArchive(t, script, nil)
			env := testInstallEnv(t, home, bin, map[string]string{
				"DISPLAY":            ":1",
				"FAKE_LOG":           filepath.Join(home, "calls"),
				"FAKE_VERSION_ERROR": tc.errText,
			})
			out, err := runInstallScript(t, env, filepath.Join(archive, "install.sh"), "--prefix", prefix, "--no-modify-path")
			if err == nil {
				t.Fatalf("a broken new program installed itself:\n%s", out)
			}
			for _, want := range tc.wants {
				if !strings.Contains(out, want) {
					t.Errorf("output has no %q:\n%s", want, out)
				}
			}
			if strings.Contains(out, "second line details") {
				t.Errorf("more than the first error line was shown:\n%s", out)
			}
			if _, err := os.Stat(filepath.Join(prefix, "bin", "masamong")); !os.IsNotExist(err) {
				t.Errorf("a broken new program was installed")
			}
		})
	}
}

func TestInstallScriptAddsLinuxMenuEntryFromDownloadedArchive(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home with space $x & y 100%")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	bin := newInstallPATH(t)
	writeFakeUname(t, bin, "Linux", "x86_64")
	writeFakeID(t, bin, "1000", "alice")
	writeFakeDownloader(t, bin, "curl")
	desktopTemplate, err := os.ReadFile(filepath.Join("..", "..", "packaging", "linux", "masamong.desktop"))
	if err != nil {
		t.Fatal(err)
	}
	icon, err := os.ReadFile(filepath.Join("..", "..", "assets", "brand", "app", "app-icon-linux-512.png"))
	if err != nil {
		t.Fatal(err)
	}
	archive, sums := downloadFixture(t, map[string]string{
		"masamong_linux_amd64/masamong":                                fakeMasamongScript(),
		"masamong_linux_amd64/masamongd":                               fakeMasamongScript(),
		"masamong_linux_amd64/packaging/linux/masamong.desktop":        string(desktopTemplate),
		"masamong_linux_amd64/assets/brand/app/app-icon-linux-512.png": string(icon),
	}, "")
	dataRoot := filepath.Join(home, "data")
	env := testInstallEnv(t, home, bin, map[string]string{
		"DISPLAY":           ":1",
		"FAKE_LOG":          filepath.Join(home, "calls"),
		"FAKE_DL_LOG":       filepath.Join(home, "downloads"),
		"FAKE_ARCHIVE_FILE": archive,
		"FAKE_SHA_FILE":     sums,
		"FAKE_DATA_ROOT":    dataRoot,
	})
	out, err := runInstallScript(t, env, filepath.Join("..", "..", "install.sh"))
	if err != nil {
		t.Fatalf("install.sh: %v\n%s", err, out)
	}
	if !strings.Contains(out, "Masamong is in your applications menu.") {
		t.Errorf("output does not mention the menu entry:\n%s", out)
	}
	bindir := filepath.Join(home, ".local", "bin")
	execPath := filepath.Join(bindir, "masamong")
	// the menu reads the line twice: \\$ is a $ inside quotes, %% a percent sign
	escaped := strings.NewReplacer("$", `\\$`, "%", "%%").Replace(execPath)
	desktopPath := filepath.Join(home, ".local", "share", "applications", "masamong.desktop")
	entry, err := os.ReadFile(desktopPath)
	if err != nil {
		t.Fatalf("no desktop entry: %v\n%s", err, out)
	}
	if !strings.Contains(string(entry), `Exec="`+escaped+`" open`) {
		t.Errorf("desktop entry has the wrong Exec line:\n%s", entry)
	}
	if strings.Contains(string(entry), "\nExec=masamong") {
		t.Errorf("desktop entry still calls bare masamong:\n%s", entry)
	}
	iconPath := filepath.Join(home, ".local", "share", "icons", "hicolor", "512x512", "apps", "masamong.png")
	if copied, err := os.ReadFile(iconPath); err != nil || string(copied) != string(icon) {
		t.Errorf("icon was not installed: %v", err)
	}
	out, err = runInstallScript(t, env, filepath.Join("..", "..", "install.sh"), "--uninstall")
	if err != nil {
		t.Fatalf("uninstall: %v\n%s", err, out)
	}
	if _, err := os.Stat(desktopPath); !os.IsNotExist(err) {
		t.Errorf("uninstall left the desktop entry")
	}
	if _, err := os.Stat(iconPath); !os.IsNotExist(err) {
		t.Errorf("uninstall left the menu icon")
	}
}

func TestInstallScriptWritesSmallMacAppWithQuotedPaths(t *testing.T) {
	script := installScriptTestText(t)
	home := t.TempDir()
	prefix := filepath.Join(t.TempDir(), "my app's & bin")
	bin := newInstallPATH(t)
	writeFakeUname(t, bin, "Darwin", "arm64")
	writeFakeID(t, bin, "1000", "alice")
	archive := makeInstallArchive(t, script, map[string]string{
		"assets/brand/app/app-icon.icns": "ICNS-DATA",
	})
	log := filepath.Join(home, "calls")
	uiLog := filepath.Join(home, "ui")
	env := testInstallEnv(t, home, bin, map[string]string{"FAKE_LOG": log, "FAKE_UI_LOG": uiLog})
	out, err := runInstallScript(t, env, filepath.Join(archive, "install.sh"), "--prefix", prefix, "--no-modify-path")
	if err != nil {
		t.Fatalf("install.sh: %v\n%s", err, out)
	}
	want := "Masamong is in the Applications folder of your home folder. Click it to open the console."
	if !strings.Contains(out, want) {
		t.Errorf("output has no %q:\n%s", want, out)
	}
	app := filepath.Join(home, "Applications", "Masamong.app")
	plist, err := os.ReadFile(filepath.Join(app, "Contents", "Info.plist"))
	if err != nil {
		t.Fatalf("no Info.plist: %v\n%s", err, out)
	}
	for _, want := range []string{
		"<string>app.masamong.launcher</string>",
		"<key>CFBundleExecutable</key><string>launch</string>",
		"<key>LSMinimumSystemVersion</key><string>13.0</string>",
		"<key>LSUIElement</key><true/>",
	} {
		if !strings.Contains(string(plist), want) {
			t.Errorf("Info.plist has no %q:\n%s", want, plist)
		}
	}
	icon, err := os.ReadFile(filepath.Join(app, "Contents", "Resources", "app-icon.icns"))
	if err != nil || string(icon) != "ICNS-DATA" {
		t.Errorf("app icon was not copied: %v %q", err, icon)
	}
	launch := filepath.Join(app, "Contents", "MacOS", "launch")
	info, err := os.Stat(launch)
	if err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("launch is missing or not 755: %v %v", err, info)
	}
	if launchBody, err := os.ReadFile(launch); err != nil || strings.Contains(string(launchBody), "masamong-launcher.log") {
		t.Fatalf("launch still writes a log file: %v\n%s", err, launchBody)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", launch)
	cmd.Env = env
	if runOut, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("launch failed: %v\n%s", err, runOut)
	}
	calls, err := os.ReadFile(log)
	if err != nil || !strings.Contains(string(calls), "\nopen --output json\n") {
		t.Errorf("launch did not call the installed program: %v\n%s", err, calls)
	}
	if raw, err := os.ReadFile(uiLog); err == nil && len(raw) > 0 {
		t.Errorf("a successful launch showed a window: %s", raw)
	}
}

func TestInstallScriptNoAppSkipsSmallMacApp(t *testing.T) {
	script := installScriptTestText(t)
	home, prefix := t.TempDir(), t.TempDir()
	bin := newInstallPATH(t)
	writeFakeUname(t, bin, "Darwin", "arm64")
	writeFakeID(t, bin, "1000", "alice")
	archive := makeInstallArchive(t, script, nil)
	env := testInstallEnv(t, home, bin, map[string]string{"FAKE_LOG": filepath.Join(home, "calls")})
	out, err := runInstallScript(t, env, filepath.Join(archive, "install.sh"), "--prefix", prefix, "--no-modify-path", "--no-app")
	if err != nil {
		t.Fatalf("install.sh: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(home, "Applications", "Masamong.app")); !os.IsNotExist(err) {
		t.Errorf("--no-app still wrote the app")
	}
	if strings.Contains(out, "Applications folder of your home folder") {
		t.Errorf("--no-app said it wrote the app:\n%s", out)
	}
}

func TestInstallScriptKeepsForeignMacApp(t *testing.T) {
	script := installScriptTestText(t)
	home, prefix := t.TempDir(), t.TempDir()
	bin := newInstallPATH(t)
	writeFakeUname(t, bin, "Darwin", "arm64")
	writeFakeID(t, bin, "1000", "alice")
	archive := makeInstallArchive(t, script, nil)
	app := filepath.Join(home, "Applications", "Masamong.app")
	foreignPlist := `<plist><dict><key>CFBundleIdentifier</key><string>com.example.other</string></dict></plist>`
	writeFileWithMode(t, filepath.Join(app, "Contents", "Info.plist"), foreignPlist, 0o644)
	writeFileWithMode(t, filepath.Join(app, "keep.txt"), "mine", 0o644)
	env := testInstallEnv(t, home, bin, map[string]string{"FAKE_LOG": filepath.Join(home, "calls")})
	out, err := runInstallScript(t, env, filepath.Join(archive, "install.sh"), "--prefix", prefix, "--no-modify-path")
	if err != nil {
		t.Fatalf("install.sh: %v\n%s", err, out)
	}
	if !strings.Contains(out, "left untouched") {
		t.Errorf("foreign app was not mentioned:\n%s", out)
	}
	if got, err := os.ReadFile(filepath.Join(app, "Contents", "Info.plist")); err != nil || string(got) != foreignPlist {
		t.Errorf("foreign Info.plist changed: %v %q", err, got)
	}
	if got, err := os.ReadFile(filepath.Join(app, "keep.txt")); err != nil || string(got) != "mine" {
		t.Errorf("foreign app file changed: %v %q", err, got)
	}
	if _, err := os.Stat(filepath.Join(app, "Contents", "MacOS", "launch")); !os.IsNotExist(err) {
		t.Errorf("a launcher was added to the foreign app")
	}
	out, err = runInstallScript(t, env, filepath.Join(archive, "install.sh"), "--uninstall", "--prefix", prefix, "--no-modify-path")
	if err != nil {
		t.Fatalf("uninstall: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(app, "keep.txt")); err != nil {
		t.Errorf("uninstall removed the foreign app: %v", err)
	}
}

func TestInstallScriptUninstallRemovesSmallMacApp(t *testing.T) {
	script := installScriptTestText(t)
	home, prefix := t.TempDir(), t.TempDir()
	bin := newInstallPATH(t)
	writeFakeUname(t, bin, "Darwin", "arm64")
	writeFakeID(t, bin, "1000", "alice")
	archive := makeInstallArchive(t, script, nil)
	env := testInstallEnv(t, home, bin, map[string]string{"FAKE_LOG": filepath.Join(home, "calls")})
	out, err := runInstallScript(t, env, filepath.Join(archive, "install.sh"), "--prefix", prefix, "--no-modify-path")
	if err != nil {
		t.Fatalf("install.sh: %v\n%s", err, out)
	}
	app := filepath.Join(home, "Applications", "Masamong.app")
	if _, err := os.Stat(app); err != nil {
		t.Fatalf("app was not written: %v\n%s", err, out)
	}
	out, err = runInstallScript(t, env, filepath.Join(archive, "install.sh"), "--uninstall", "--prefix", prefix, "--no-modify-path")
	if err != nil {
		t.Fatalf("uninstall: %v\n%s", err, out)
	}
	if _, err := os.Stat(app); !os.IsNotExist(err) {
		t.Errorf("uninstall left the Masamong app")
	}
}

func TestSmallMacAppShowsADialogWhenTheProgramCannotOpen(t *testing.T) {
	script := installScriptTestText(t)
	home := t.TempDir()
	prefix := filepath.Join(t.TempDir(), "my app's & bin")
	bin := newInstallPATH(t)
	writeFakeUname(t, bin, "Darwin", "arm64")
	writeFakeID(t, bin, "1000", "alice")
	archive := makeInstallArchive(t, script, nil)
	env := testInstallEnv(t, home, bin, map[string]string{"FAKE_LOG": filepath.Join(home, "calls")})
	out, err := runInstallScript(t, env, filepath.Join(archive, "install.sh"), "--prefix", prefix, "--no-modify-path")
	if err != nil {
		t.Fatalf("install.sh: %v\n%s", err, out)
	}
	launch := filepath.Join(home, "Applications", "Masamong.app", "Contents", "MacOS", "launch")
	osascriptLog := filepath.Join(home, "osascript")
	writeInstallTool(t, bin, "osascript", fmt.Sprintf("printf '%%s\\n' \"$*\" >%s\n", shellQuote(osascriptLog)))
	program := filepath.Join(prefix, "bin", "masamong")
	shows := func(want string) {
		t.Helper()
		cmd := exec.Command("/bin/sh", launch)
		cmd.Env = append(env, "FAKE_OPEN_EXIT=1")
		if runOut, err := cmd.CombinedOutput(); err == nil {
			t.Fatalf("the launcher did not fail: %s", runOut)
		}
		if raw, err := os.ReadFile(osascriptLog); err != nil || !strings.Contains(string(raw), want) {
			t.Errorf("%v, the dialog has no %q:\n%s", err, want, raw)
		}
	}
	shows("Masamong could not open its console. In Terminal, run: " + program + " doctor")
	if err := os.Remove(program); err != nil {
		t.Fatal(err)
	}
	shows("Masamong is no longer in " + filepath.Dir(program) + ". Install it again: https://")
}

// The sh of a Mac (bash 3.2) takes the first byte of … or of a Korean letter for a part of the name before it when the
// language is a UTF-8 one: "$arch…" is then an unset variable, and the installation ends there. "${arch}…" is safe.
func TestShellScriptsEndANameBeforeSpecialCharacters(t *testing.T) {
	name := regexp.MustCompile(`\$[A-Za-z_][A-Za-z0-9_]*[^\x00-\x7f]`)
	seen := 0
	err := filepath.WalkDir(filepath.Join("..", ".."), func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == "node_modules" || strings.HasPrefix(d.Name(), ".") && len(d.Name()) > 2) {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".sh") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		seen++
		for i, line := range strings.Split(string(raw), "\n") {
			if found := name.FindString(line); found != "" {
				t.Errorf("%s:%d: write ${name} in %q", path, i+1, found)
			}
		}
		return nil
	})
	if err != nil || seen < 5 {
		t.Fatalf("%d scripts read: %v", seen, err)
	}
}

func TestSmallMacAppRunsWithoutAWritableTemporaryFolder(t *testing.T) {
	script := installScriptTestText(t)
	home := t.TempDir()
	prefix := filepath.Join(t.TempDir(), "prefix")
	bin := newInstallPATH(t)
	writeFakeUname(t, bin, "Darwin", "arm64")
	writeFakeID(t, bin, "1000", "alice")
	archive := makeInstallArchive(t, script, nil)
	log := filepath.Join(home, "calls")
	env := testInstallEnv(t, home, bin, map[string]string{"FAKE_LOG": log})
	out, err := runInstallScript(t, env, filepath.Join(archive, "install.sh"), "--prefix", prefix, "--no-modify-path")
	if err != nil {
		t.Fatalf("install.sh: %v\n%s", err, out)
	}
	launch := filepath.Join(home, "Applications", "Masamong.app", "Contents", "MacOS", "launch")
	notADir := filepath.Join(t.TempDir(), "not-a-directory")
	writeFileWithMode(t, notADir, "a file, not a folder", 0o644)
	for name, badTmp := range map[string]string{
		"missing":    filepath.Join(t.TempDir(), "missing", "deeper"),
		"unwritable": notADir,
	} {
		t.Run(name, func(t *testing.T) {
			if err := os.Remove(log); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			uiLog := filepath.Join(home, "ui-"+name)
			launchEnv := setEnv(setEnv(env, "TMPDIR", badTmp), "FAKE_UI_LOG", uiLog)
			cmd := exec.Command("/bin/sh", launch)
			cmd.Env = launchEnv
			if runOut, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("launch failed with TMPDIR=%s: %v\n%s", badTmp, err, runOut)
			}
			calls, err := os.ReadFile(log)
			if err != nil || !strings.Contains(string(calls), "open --output json") {
				t.Errorf("launch did not run the program with TMPDIR=%s: %v\n%s", badTmp, err, calls)
			}
			if raw, err := os.ReadFile(uiLog); err == nil && len(raw) > 0 {
				t.Errorf("launch showed a window with TMPDIR=%s: %s", badTmp, raw)
			}
		})
	}
}

func TestInstallScriptUninstallKeepsTheDataFolderAndOnlyItsPathLine(t *testing.T) {
	home, prefix := t.TempDir(), t.TempDir()
	bin := newInstallPATH(t)
	writeFakeUname(t, bin, "Linux", "x86_64")
	writeFakeID(t, bin, "1000", "alice")
	writeFileWithMode(t, filepath.Join(prefix, "bin", "masamong"), fakeMasamongScript(), 0o755)
	writeFileWithMode(t, filepath.Join(prefix, "bin", "masamongd"), fakeMasamongScript(), 0o755)
	dataRoot := filepath.Join(home, "data")
	log := filepath.Join(home, "calls")
	marker := "  # added by masamong install.sh"
	other := `export PATH="/somewhere/else/bin:$PATH"  # added by masamong install.sh`
	noMarker := fmt.Sprintf("export PATH=\"%s:$PATH\"", filepath.Join(prefix, "bin"))
	alone := "# added by masamong install.sh"
	keep := []string{"# user line", other, noMarker, alone, "keep this"}
	content := strings.Join([]string{
		"# user line",
		`export PATH="` + filepath.Join(prefix, "bin") + `:$PATH"` + marker,
		other,
		noMarker,
		alone,
		"keep this",
	}, "\n") + "\n"
	want := strings.Join(keep, "\n") + "\n"
	for _, name := range []string{".zshrc", ".bash_profile", ".bashrc", ".profile"} {
		path := filepath.Join(home, name)
		if name == ".bashrc" {
			target := filepath.Join(home, "dot-bashrc-target")
			writeFileWithMode(t, target, content, 0o600)
			if err := os.Symlink(target, path); err != nil {
				t.Fatal(err)
			}
			continue
		}
		writeFileWithMode(t, path, content, 0o644)
	}
	env := testInstallEnv(t, home, bin, map[string]string{
		"FAKE_LOG":       log,
		"FAKE_DATA_ROOT": dataRoot,
	})
	out, err := runInstallScript(t, env, filepath.Join("..", "..", "install.sh"), "--uninstall", "--prefix", prefix)
	if err != nil {
		t.Fatalf("uninstall: %v\n%s", err, out)
	}
	if !strings.Contains(out, "Your data folder was kept: "+dataRoot) ||
		!strings.Contains(out, "  Your backups are inside it. Delete it only when you do not need them any more.") {
		t.Errorf("output does not name the kept data folder:\n%s", out)
	}
	for _, name := range []string{".zshrc", ".bash_profile", ".profile"} {
		raw, err := os.ReadFile(filepath.Join(home, name))
		if err != nil || string(raw) != want {
			t.Errorf("%s after uninstall: %v\n%q\nwant %q", name, err, raw, want)
		}
	}
	link := filepath.Join(home, ".bashrc")
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf(".bashrc symlink was replaced: %v %v", err, info)
	}
	target := filepath.Join(home, "dot-bashrc-target")
	if raw, err := os.ReadFile(target); err != nil || string(raw) != want {
		t.Errorf("symlink target after uninstall: %v\n%q", err, raw)
	}
	if info, err := os.Stat(target); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("symlink target mode changed: %v %v", err, info)
	}
	calls, _ := os.ReadFile(log)
	firstStatus := strings.Index(string(calls), "status --output json")
	firstStop := strings.Index(string(calls), "stop --output json")
	if firstStatus < 0 || firstStop < 0 || firstStatus > firstStop {
		t.Errorf("the data folder was not asked for before stopping:\n%s", calls)
	}
	for _, name := range []string{"masamong", "masamongd"} {
		if _, err := os.Stat(filepath.Join(prefix, "bin", name)); !os.IsNotExist(err) {
			t.Errorf("uninstall left %s", name)
		}
	}
}

func TestInstallScriptUninstallWithNoProgramsSaysNothingToRemove(t *testing.T) {
	home, prefix := t.TempDir(), t.TempDir()
	bin := newInstallPATH(t)
	writeFakeUname(t, bin, "Linux", "x86_64")
	writeFakeID(t, bin, "1000", "alice")
	markerLine := `export PATH="` + filepath.Join(prefix, "bin") + `:$PATH"  # added by masamong install.sh`
	profile := filepath.Join(home, ".profile")
	writeFileWithMode(t, profile, "# keep\n"+markerLine+"\n", 0o644)
	desktop := filepath.Join(home, ".local", "share", "applications", "masamong.desktop")
	env := testInstallEnv(t, home, bin, nil)
	// a menu entry of a Masamong in another folder stays
	writeFileWithMode(t, desktop, "[Desktop Entry]\nExec=\"/elsewhere/bin/masamong\" open\n", 0o644)
	if out, err := runInstallScript(t, env, filepath.Join("..", "..", "install.sh"), "--uninstall", "--prefix", prefix+"/x"); err != nil {
		t.Fatalf("uninstall: %v\n%s", err, out)
	}
	if _, err := os.Stat(desktop); err != nil {
		t.Errorf("the menu entry of another installation was removed: %v", err)
	}
	writeFileWithMode(t, desktop, "[Desktop Entry]\nExec=\""+filepath.Join(prefix, "bin", "masamong")+"\" open\n", 0o644)
	out, err := runInstallScript(t, env, filepath.Join("..", "..", "install.sh"), "--uninstall", "--prefix", prefix)
	if err != nil {
		t.Fatalf("uninstall: %v\n%s", err, out)
	}
	for _, want := range []string{
		"Nothing to remove in " + prefix + "/bin.",
		"Your data folder and the backups inside it were kept.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output has no %q:\n%s", want, out)
		}
	}
	if raw, err := os.ReadFile(profile); err != nil || string(raw) != "# keep\n" {
		t.Errorf("the other steps did not remove the path line: %v %q", err, raw)
	}
	if _, err := os.Stat(desktop); !os.IsNotExist(err) {
		t.Errorf("the other steps left the desktop entry")
	}
}

func TestInstallScriptPathMessageOnlyWhenTheLineWasWritten(t *testing.T) {
	script := installScriptTestText(t)
	home, prefix := t.TempDir(), t.TempDir()
	bin := newInstallPATH(t)
	writeFakeUname(t, bin, "Linux", "x86_64")
	writeFakeID(t, bin, "1000", "alice")
	archive := makeInstallArchive(t, script, nil)
	env := testInstallEnv(t, home, bin, map[string]string{
		"DISPLAY":  ":1",
		"SHELL":    "/bin/zsh",
		"FAKE_LOG": filepath.Join(home, "calls"),
	})
	rc := filepath.Join(home, ".zshrc")
	line := `export PATH="` + filepath.Join(prefix, "bin") + `:$PATH"  # added by masamong install.sh`
	out, err := runInstallScript(t, env, filepath.Join(archive, "install.sh"), "--prefix", prefix)
	if err != nil {
		t.Fatalf("install.sh: %v\n%s", err, out)
	}
	if !strings.Contains(out, "added "+filepath.Join(prefix, "bin")+" to PATH in "+rc) {
		t.Errorf("the new line was not reported:\n%s", out)
	}
	if raw, err := os.ReadFile(rc); err != nil || strings.Count(string(raw), line) != 1 {
		t.Errorf("the PATH line was not written once: %v\n%q", err, raw)
	}
	out, err = runInstallScript(t, env, filepath.Join(archive, "install.sh"), "--prefix", prefix)
	if err != nil {
		t.Fatalf("update: %v\n%s", err, out)
	}
	if strings.Contains(out, "added "+filepath.Join(prefix, "bin")+" to PATH") {
		t.Errorf("an existing PATH line was reported as added:\n%s", out)
	}
	if !strings.Contains(out, filepath.Join(prefix, "bin")+" is on your PATH in new terminal windows.") {
		t.Errorf("output does not say the folder is on PATH in new windows:\n%s", out)
	}
	if raw, _ := os.ReadFile(rc); strings.Count(string(raw), line) != 1 {
		t.Errorf("the PATH line was written twice:\n%s", raw)
	}
	env = setEnv(env, "PATH", bin+string(os.PathListSeparator)+filepath.Join(prefix, "bin"))
	out, err = runInstallScript(t, env, filepath.Join(archive, "install.sh"), "--prefix", prefix)
	if err != nil {
		t.Fatalf("update with PATH: %v\n%s", err, out)
	}
	if !strings.Contains(out, "  Open the console:   masamong open") {
		t.Errorf("an on-PATH install did not use masamong:\n%s", out)
	}
	if strings.Contains(out, "In a new terminal window, masamong open is enough.") {
		t.Errorf("an on-PATH install added the new-window line:\n%s", out)
	}
}

// zsh reads its profile from ZDOTDIR when that is set.
func TestInstallScriptFollowsZDOTDIR(t *testing.T) {
	home, prefix, zsh, bin := t.TempDir(), t.TempDir(), t.TempDir(), newInstallPATH(t)
	writeFakeUname(t, bin, "Linux", "x86_64")
	archive := makeInstallArchive(t, installScriptTestText(t), nil)
	env := testInstallEnv(t, home, bin, map[string]string{"DISPLAY": ":1", "SHELL": "/bin/zsh", "ZDOTDIR": zsh, "FAKE_LOG": filepath.Join(home, "calls")})
	out, err := runInstallScript(t, env, filepath.Join(archive, "install.sh"), "--prefix", prefix)
	raw, _ := os.ReadFile(filepath.Join(zsh, ".zshrc"))
	if err != nil || !strings.Contains(string(raw), filepath.Join(prefix, "bin")) || !strings.Contains(out, "to PATH in "+zsh+"/.zshrc") {
		t.Fatalf("%v\n%s\n.zshrc: %q", err, out, raw)
	}
	if _, err := os.Stat(filepath.Join(home, ".zshrc")); !os.IsNotExist(err) {
		t.Errorf("a profile that zsh does not read was written: %v", err)
	}
	out, err = runInstallScript(t, env, filepath.Join(archive, "install.sh"), "--uninstall", "--prefix", prefix)
	if raw, _ := os.ReadFile(filepath.Join(zsh, ".zshrc")); err != nil || strings.Contains(string(raw), prefix) {
		t.Fatalf("uninstall: %v\n%s\n.zshrc: %q", err, out, raw)
	}
}

func TestInstallScriptStopsBadAppFlagBeforeInstalling(t *testing.T) {
	script := installScriptTestText(t)
	for name, tc := range map[string]struct {
		osName  string
		machine string
		want    string
	}{
		"not macOS":       {osName: "Linux", machine: "x86_64", want: "--app is for macOS"},
		"no source clone": {osName: "Darwin", machine: "arm64", want: "--app needs a source checkout"},
	} {
		t.Run(name, func(t *testing.T) {
			home, prefix := t.TempDir(), t.TempDir()
			bin := newInstallPATH(t)
			writeFakeUname(t, bin, tc.osName, tc.machine)
			writeFakeID(t, bin, "1000", "alice")
			archive := makeInstallArchive(t, script, nil)
			env := testInstallEnv(t, home, bin, map[string]string{
				"FAKE_LOG": filepath.Join(home, "calls"),
			})
			out, err := runInstallScript(t, env, filepath.Join(archive, "install.sh"), "--prefix", prefix, "--app")
			if err == nil || !strings.Contains(out, tc.want) {
				t.Fatalf("--app was not stopped with %q: %v\n%s", tc.want, err, out)
			}
			if _, err := os.Stat(filepath.Join(prefix, "bin", "masamong")); !os.IsNotExist(err) {
				t.Errorf("--app installed files before stopping")
			}
		})
	}
}

func TestInstallScriptRejectsOldARMv6(t *testing.T) {
	script := installScriptTestText(t)
	home, prefix := t.TempDir(), t.TempDir()
	bin := newInstallPATH(t)
	writeFakeUname(t, bin, "Linux", "armv6l")
	writeFakeID(t, bin, "1000", "alice")
	archive := makeInstallArchive(t, script, nil)
	env := testInstallEnv(t, home, bin, map[string]string{
		"FAKE_LOG": filepath.Join(home, "calls"),
	})
	out, err := runInstallScript(t, env, filepath.Join(archive, "install.sh"), "--prefix", prefix, "--no-modify-path")
	want := "This computer's processor is too old for Masamong (Raspberry Pi 1, Zero and Zero W). A Raspberry Pi 2 or newer, or a Zero 2 W, works."
	if err == nil || !strings.Contains(out, want) {
		t.Fatalf("armv6l was not rejected with %q: %v\n%s", want, err, out)
	}
	if _, err := os.Stat(filepath.Join(prefix, "bin", "masamong")); !os.IsNotExist(err) {
		t.Errorf("armv6l installed files")
	}
}

func TestInstallScriptUsesArm64UnderRosetta(t *testing.T) {
	for name, tc := range map[string]struct {
		sysctl string
		arch   string
	}{
		"Rosetta says arm64": {sysctl: "printf '1\\n'\n", arch: "arm64"},
		"sysctl fails":       {sysctl: "exit 1\n", arch: "amd64"},
	} {
		t.Run(name, func(t *testing.T) {
			home, prefix := t.TempDir(), t.TempDir()
			bin := newInstallPATH(t)
			writeFakeUname(t, bin, "Darwin", "x86_64")
			writeInstallTool(t, bin, "sysctl", tc.sysctl)
			writeFakeID(t, bin, "1000", "alice")
			writeFakeDownloader(t, bin, "curl")
			dlLog := filepath.Join(home, "downloads")
			env := testInstallEnv(t, home, bin, map[string]string{
				"FAKE_LOG":          filepath.Join(home, "calls"),
				"FAKE_DL_LOG":       dlLog,
				"FAKE_ARCHIVE_FILE": filepath.Join(home, "none"),
				"FAKE_SHA_FILE":     filepath.Join(home, "none"),
				"FAKE_DL_EXIT":      "1",
			})
			_, _ = runInstallScript(t, env, filepath.Join("..", "..", "install.sh"), "--prefix", prefix, "--no-modify-path", "--no-app")
			log, err := os.ReadFile(dlLog)
			if err != nil {
				t.Fatal(err)
			}
			want := "masamong_darwin_" + tc.arch + ".tar.gz"
			if !strings.Contains(string(log), want) {
				t.Errorf("downloaded %q, want %s", log, want)
			}
		})
	}
}

func TestInstallScriptHelpListsNewOptions(t *testing.T) {
	script, err := filepath.Abs(filepath.Join("..", "..", "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("/bin/sh", script, "--help").CombinedOutput()
	if err != nil {
		t.Fatalf("--help: %v\n%s", err, out)
	}
	for _, want := range []string{"--no-open", "--no-app", "MASAMONG_ALLOW_ROOT", "MASAMONG_VERSION=vX.Y.Z"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("--help has no %q:\n%s", want, out)
		}
	}
	if strings.Contains(string(out), "v1.0.0") || strings.Contains(string(out), "set -eu") {
		t.Errorf("--help printed something that is not a header line:\n%s", out)
	}
}

// Some people's shell profiles are read-only (a link into a managed folder): the installation still ends with what to do next.
func TestInstallScriptGoesOnWhenTheProfileCannotBeWritten(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes everything")
	}
	home, prefix := t.TempDir(), t.TempDir()
	bin := newInstallPATH(t)
	writeFakeUname(t, bin, "Linux", "x86_64")
	writeFakeID(t, bin, "1000", "alice")
	archive := makeInstallArchive(t, installScriptTestText(t), nil)
	profile := filepath.Join(home, ".bashrc")
	line := `export PATH="` + filepath.Join(prefix, "bin") + `:$PATH"`
	env := testInstallEnv(t, home, bin, map[string]string{"DISPLAY": ":1", "SHELL": "/bin/bash", "FAKE_LOG": filepath.Join(home, "calls")})
	writeFileWithMode(t, profile, "# mine\n", 0o444)
	out, err := runInstallScript(t, env, filepath.Join(archive, "install.sh"), "--prefix", prefix)
	if err != nil || !strings.Contains(out, "add this line to it: "+line) || !strings.Contains(out, "Next:") {
		t.Errorf("installation with a read-only profile: %v\n%s", err, out)
	}
	writeFileWithMode(t, filepath.Join(home, ".zshrc"), "# mine\n"+line+"  # added by masamong install.sh\n", 0o444)
	out, err = runInstallScript(t, env, filepath.Join(archive, "install.sh"), "--uninstall", "--prefix", prefix)
	if err != nil || !strings.Contains(out, ".zshrc still has a line that ends with: # added by masamong install.sh") || !strings.Contains(out, "Your data folder") {
		t.Errorf("removal with a read-only profile: %v\n%s", err, out)
	}
}
