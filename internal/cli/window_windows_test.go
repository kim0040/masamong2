package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// What a double click and the copy without a window rest on: Windows counts one program in a console window made for
// it, and none for a program that was started without a console.
func TestConsoleProcessesAreCounted(t *testing.T) {
	const answer = "MASAMONG_TEST_CONSOLE_COUNT"
	if path := os.Getenv(answer); path != "" { // the program that is started below
		if err := os.WriteFile(path, []byte(strconv.Itoa(countConsoleProcesses())), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	for name, tc := range map[string]struct {
		flags uint32
		want  string
	}{
		"a console window of its own": {0x00000010, "1"}, // CREATE_NEW_CONSOLE
		"no console":                  {0x00000008, "0"}, // DETACHED_PROCESS, as launcher.Spawn
	} {
		path := filepath.Join(t.TempDir(), "count")
		cmd := exec.Command(os.Args[0], "-test.run=^TestConsoleProcessesAreCounted$")
		cmd.Env = append(os.Environ(), answer+"="+path)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: tc.flags}
		if err := cmd.Run(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got, err := os.ReadFile(path); err != nil || strings.TrimSpace(string(got)) != tc.want {
			t.Errorf("%s: %q programs (%v), want %s", name, got, err, tc.want)
		}
	}
}

func TestWindowsNamesItsLanguage(t *testing.T) {
	if got := systemLocale(); got == "" {
		t.Error("the language of this Windows is not known")
	}
}
