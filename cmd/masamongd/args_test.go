package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// With realMainEnv set the test binary is masamongd itself.
const realMainEnv = "MASAMONG_TEST_REAL_MAIN"

// A question or a typing mistake never starts the service on the default data folder: it is answered, or refused
// with exit code 2, before any folder is made.
func TestAQuestionOrAMistakeNeverStartsTheService(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args   string
		code   int
		answer string // on standard output for code 0, else on standard error
	}{
		{"help", 0, "-data-root"}, {"--help", 0, "-data-root"}, {"-h", 0, "-data-root"}, {"help me", 0, "-data-root"}, {"--data-root ROOT --help", 0, "-data-root"},
		{"version", 0, `{"output":{"version":`}, {"--version", 0, `{"output":{"version":`}, {"--data-root ROOT --version", 0, `{"output":{"version":`},
		{"start", 2, "masamong start"}, {"status", 2, `"status"`}, {"stop", 2, "masamong stop"}, {"--data-root ROOT retry", 2, `"retry"`},
		{"--web hlep", 2, `"hlep"`}, {"version 2", 2, `"2"`},
		{"--dataroot ROOT", 2, "dataroot"}, {"--web=maybe", 2, "maybe"}, {"--data-root", 2, "data-root"}, {"--data-root --web", 2, "--data-root needs a folder"},
	} {
		dir := t.TempDir()
		root, other := filepath.Join(dir, "asked"), filepath.Join(dir, "default")
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		cmd := exec.CommandContext(ctx, self, strings.Fields(strings.ReplaceAll(tc.args, "ROOT", root))...)
		cmd.Dir, cmd.WaitDelay = dir, 5*time.Second
		cmd.Env = append(os.Environ(), realMainEnv+"=1", "MASAMONG_OFFLINE=1", "MASAMONG_DATA_ROOT="+other)
		var out, errs strings.Builder
		cmd.Stdout, cmd.Stderr = &out, &errs
		_ = cmd.Run()
		cancel()
		said := out.String()
		if tc.code != 0 {
			said = errs.String()
		}
		if got := cmd.ProcessState.ExitCode(); got != tc.code || !strings.Contains(said, tc.answer) || tc.code != 0 && out.Len() > 0 {
			t.Errorf("masamongd %s: exit %d, stdout %s, stderr %.600s", tc.args, got, out.String(), errs.String())
		}
		if left, _ := os.ReadDir(dir); len(left) != 0 {
			t.Errorf("masamongd %s made %s", tc.args, left[0].Name())
		}
	}
}
