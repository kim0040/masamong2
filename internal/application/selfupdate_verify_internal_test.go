package application

import (
	"context"
	"os"
	"runtime"
	"testing"
)

// The programs an update just unpacked are asked for their version while this service runs on the default
// data folder. A command line that looks into that folder passes the question on to the running service and
// repeats its answer, the old version, so the staged program is pointed at a folder that does not exist.
func TestStagedProgramIsAskedAwayFromTheDataFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the staged programs are shell scripts")
	}
	const daemon = "#!/bin/sh\necho '{\"output\":{\"version\":\"0.3.0\"}}'\n"
	const cli = `#!/bin/sh
if [ -z "$MASAMONG_DATA_ROOT" ] || [ -e "$MASAMONG_DATA_ROOT" ]; then v=0.2.0; else v=0.3.0; fi
echo "{\"output\":{\"version\":\"$v\"}}"
`
	for name, live := range map[string]string{"the default folder": "", "a folder from the environment": t.TempDir()} {
		t.Setenv("MASAMONG_DATA_ROOT", live)
		dir := t.TempDir()
		staged, err := stageBinaries(context.Background(), dir, map[string][]byte{"masamong": []byte(cli), "masamongd": []byte(daemon)}, "0.3.0")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(staged) != 2 || len(entries) != 2 {
			t.Fatalf("%s: staged %v, folder %v", name, staged, entries)
		}
	}
}

// An update that stops here says what the new program answered: the log is all an operator has to go by.
func TestARefusedStagedProgramIsNamedWithItsVersion(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the staged programs are shell scripts")
	}
	const daemon = "#!/bin/sh\necho '{\"output\":{\"version\":\"0.3.0\"}}'\n"
	for cli, want := range map[string]string{
		`echo '{"output":{"version":"v0.2.9"}}'`: `the new masamong reports version "v0.2.9" (expected 0.3.0)`,
		"echo hello":                             "the new masamong does not say its version (expected 0.3.0)",
		"exit 3":                                 "the new masamong does not run: exit status 3",
	} {
		dir := t.TempDir()
		_, err := stageBinaries(context.Background(), dir, map[string][]byte{"masamong": []byte("#!/bin/sh\n" + cli + "\n"), "masamongd": []byte(daemon)}, "0.3.0")
		if err == nil || err.Error() != want {
			t.Errorf("%s: got %v, want %s", cli, err, want)
		}
		if left, _ := os.ReadDir(dir); len(left) != 0 {
			t.Errorf("%s: the refused programs stay: %v", cli, left)
		}
	}
}
