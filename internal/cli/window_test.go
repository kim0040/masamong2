package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"masamong/internal/launcher"
)

func TestADoubleClickIsAProgramAloneInItsWindow(t *testing.T) {
	for _, tc := range []struct {
		name      string
		args      []string
		processes int
		stdoutTTY bool
		want      bool
	}{
		{"a double click", nil, 1, true, true},
		{"a program that reads the output and gave it a console of its own", nil, 1, false, false},
		{"typed in a terminal", nil, 2, true, false},
		{"no window: a pipe, a service, another system", nil, 0, true, false},
		{"a shortcut with a command", []string{"open"}, 1, true, false},
		{"a shortcut with an option", []string{"--data-root", "x"}, 1, true, false},
	} {
		if got := doubleClicked(tc.args, tc.processes, tc.stdoutTTY); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

// inWindow lets the commands believe that so many programs share the console window. The answer to "press Enter" is
// what is left of input.
func inWindow(t *testing.T, processes int, beside bool) (input *strings.Reader) {
	t.Helper()
	count, in, service := consoleProcesses, windowInput, serviceBeside
	t.Cleanup(func() { consoleProcesses, windowInput, serviceBeside = count, in, service })
	input = strings.NewReader("\n")
	consoleProcesses = func() int { return processes }
	windowInput, serviceBeside = input, func() bool { return beside }
	return input
}

func TestADoubleClickInsideTheZIPSaysToUnpackItAndWaits(t *testing.T) {
	input := inWindow(t, 1, false)
	var out, errb strings.Builder
	if code := run(context.Background(), nil, &out, &errb, true, true); code != 1 {
		t.Errorf("exit code %d", code)
	}
	if got := errb.String(); out.Len() > 0 || !strings.Contains(got, "Unpack the ZIP file first") || !strings.Contains(got, "Press Enter") {
		t.Errorf("it says %q, %q", out.String(), got)
	}
	if input.Len() != 0 {
		t.Error("the window closes before anybody can read that")
	}
}

func TestADoubleClickThatCannotOpenSaysWhyAndWaits(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MASAMONG_DATA_ROOT", filepath.Join(file, "data")) // cannot be made
	t.Setenv("MASAMONG_NO_BROWSER", "1")
	input := inWindow(t, 1, true)
	var out, errb strings.Builder
	if code := run(context.Background(), nil, &out, &errb, true, true); code != 1 {
		t.Errorf("exit code %d", code)
	}
	if got := errb.String(); !strings.Contains(got, "masamong open: ") || !strings.Contains(got, "Press Enter") || input.Len() != 0 {
		t.Errorf("it says %q; %d bytes of the answer were not read", got, input.Len())
	}
}

func TestWithoutWordsATerminalAndAProgramGetTheUsage(t *testing.T) {
	for _, tc := range []struct {
		processes int
		stdoutTTY bool
	}{{0, true}, {2, true}, {1, false}} {
		input := inWindow(t, tc.processes, false)
		var out, errb strings.Builder
		if code := run(context.Background(), nil, &out, &errb, true, tc.stdoutTTY); code != 0 || !strings.Contains(out.String(), "masamong open") || errb.Len() > 0 {
			t.Errorf("%+v: exit code %d, %q, %q", tc, code, out.String(), errb.String())
		}
		if input.Len() == 0 {
			t.Errorf("%+v: nobody has to press Enter there", tc)
		}
	}
}

// The entry that runs at login has the data folder and the language on its command line.
func TestTheIconLeavesTheWindowItIsAloneIn(t *testing.T) {
	old := respawn
	t.Cleanup(func() { respawn = old })
	var started [][]string
	var fails error
	respawn = func(args ...string) error { started = append(started, args); return fails }

	for processes, want := range map[int]bool{0: false, 1: true, 2: false} {
		started = nil
		if got := leftWindow(processes, "D", ""); got != want || len(started) != map[bool]int{true: 1}[want] {
			t.Errorf("%d programs in the window: left %v, started %v", processes, got, started)
		}
	}

	inWindow(t, 1, true)
	root := filepath.Join(t.TempDir(), "데이터 폴더")
	started = nil
	var out, errb strings.Builder
	if code := run(context.Background(), []string{"--data-root", root, "--locale", "ko", "tray"}, &out, &errb, true, true); code != 0 || out.Len()+errb.Len() > 0 {
		t.Errorf("exit code %d, %q, %q", code, out.String(), errb.String())
	}
	if len(started) != 1 || !slices.Equal(started[0], []string{"--data-root", root, "--locale", "ko", "tray"}) {
		t.Fatalf("started %q", started)
	}
	opt, act, _, err := ParseArgs(started[0])
	if err != nil || act != "launcher.tray" || opt.DataRoot != root || opt.Locale != "ko" {
		t.Errorf("the copy reads its command line as %s, %+v, %v", act, opt, err)
	}

	fails = errors.New("no such program")
	if leftWindow(1, root, "ko") {
		t.Error("the icon went away although no copy started")
	}
}

func TestTheWindowTextsAreInEveryLanguage(t *testing.T) {
	for _, lang := range []string{"en", "ko", "ja", "es", "zh-Hans"} {
		raw, err := os.ReadFile(filepath.Join("..", "..", "locales", lang+".json"))
		if err != nil {
			t.Fatal(err)
		}
		texts := map[string]string{}
		if err := json.Unmarshal(raw, &texts); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(texts["daemon.unpack_first"], "ZIP") || !strings.Contains(texts["daemon.unpack_first"], "Install Masamong") || texts["daemon.press_enter"] == "" {
			t.Errorf("%s: %q, %q", lang, texts["daemon.unpack_first"], texts["daemon.press_enter"])
		}
	}
}

func TestTheServiceProgramIsLookedForNextToThisOne(t *testing.T) {
	if _, daemon, err := launcher.Binaries(); err == nil {
		t.Skipf("%s is next to the test program", daemon)
	}
	if daemonBeside() {
		t.Error("the test program has no service next to it")
	}
}
