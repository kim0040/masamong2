package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"masamong/internal/launcher"
	"masamong/internal/storage"
)

// A daemon that cannot open its database ends each time it is started again. What is wrong stays behind for
// `masamong status`, and a damaged file is told from one that only cannot be opened: a backup helps with the first.
func TestADaemonThatCannotOpenItsDatabaseLeavesTheCause(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(realMainEnv, "1")
	t.Setenv("MASAMONG_OFFLINE", "1")
	for _, tc := range []struct {
		name    string
		harm    func(path string) error
		damaged bool
		why     string
	}{
		{"damaged", func(path string) error {
			return os.WriteFile(path, bytes.Repeat([]byte("this is no database\n"), 1000), 0o600)
		}, true, "the database is damaged"},
		{"a folder in its place", func(path string) error {
			if err := os.Rename(path, path+".away"); err != nil {
				return err
			}
			return os.Mkdir(path, 0o700)
		}, false, "open: "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			db := filepath.Join(root, "masamong.db")
			s, err := storage.Open(db)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			if err := tc.harm(db); err != nil {
				t.Fatal(err)
			}
			log := &lockedBuffer{}
			sv := &supervisor{self: self, dataRoot: root, log: log, now: time.Now, sleep: func(time.Duration, <-chan os.Signal) bool { return true }}
			if code := sv.run(make(chan os.Signal)); code != 1 {
				t.Errorf("the supervisor ends with %d\n%s", code, log)
			}
			note, ok := launcher.ReadCrashNote(root)
			if !ok || !note.GaveUp || note.Restarts != crashLimit || note.Damaged != tc.damaged || !strings.HasPrefix(note.Detail, tc.why) {
				t.Errorf("%+v\n%s", note, log)
			}
			if said := strings.Contains(log.String(), "backup list"); said != tc.damaged {
				t.Errorf("the log names the backups: %v\n%s", said, log)
			}
		})
	}
}

// Only a daemon that gave up by itself wrote the cause down last. Before another end, an error in its log can be
// about anything.
func TestTheLastErrorInTheLog(t *testing.T) {
	lines := []string{
		`{"time":"2026-12-24T00:00:00Z","level":"ERROR","msg":"an older one","err":"x"}`,
		`{"time":"2026-12-24T00:00:01Z","level":"ERROR","msg":"open","err":"disk I/O error (522)"}`,
		`{"time":"2026-12-24T00:00:02Z","level":"INFO","msg":"stopped","err":"no error"}`,
		`{"level":"ERROR","msg":"cut sho`,
		`null`, `7`, ``,
	}
	tail := &tailBuffer{max: 8 << 10}
	if got := tail.lastError(); got != "" {
		t.Errorf("an empty log says %q", got)
	}
	_, _ = tail.Write([]byte(strings.Join(lines, "\n")))
	if got := tail.lastError(); got != "open: disk I/O error (522)" {
		t.Errorf("got %q", got)
	}
	_, _ = tail.Write([]byte("\n" + `{"level":"ERROR","msg":"` + strings.Repeat("가", 300) + `"}` + "\n"))
	if got := []rune(tail.lastError()); len(got) != 201 {
		t.Errorf("a long one has %d characters", len(got))
	}
}
