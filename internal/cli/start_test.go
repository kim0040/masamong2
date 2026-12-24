package cli

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

// Every command sets up all packages of the program first: what one of them reads there, everybody waits for, also
// somebody who only asks for the version. The texts of five languages took longer than the rest of a small command.
func TestNothingLargeIsReadBeforeACommandAsksForIt(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "GODEBUG=inittrace=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%.2000s", err, out)
	}
	seen := 0
	for _, line := range strings.Split(string(out), "\n") { // init <package> @3.1 ms, 0.42 ms clock, 263104 bytes, 1234 allocs
		f := strings.Fields(line)
		if len(f) < 9 || f[0] != "init" || !strings.HasPrefix(f[1], "masamong/") {
			continue
		}
		seen++
		if n, err := strconv.Atoi(f[7]); err != nil || n > 1<<20 {
			t.Errorf("%s: more than 1 MB (%v)", line, err)
		}
	}
	if seen < 10 {
		t.Errorf("%d packages seen:\n%.2000s", seen, out)
	}
}
