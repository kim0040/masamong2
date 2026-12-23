package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"masamong/internal/application"
	"masamong/internal/cli"
	"masamong/internal/launcher"
	"masamong/internal/transport/web"
)

// stoppingLog holds whoever logs one of the lines until release is closed, the way a slow disk holds the
// backup that logs them.
type stoppingLog struct {
	slog.Handler
	lines   []string
	once    sync.Once
	reached chan struct{}
	release chan struct{}
}

func (h *stoppingLog) Handle(_ context.Context, r slog.Record) error {
	for _, l := range h.lines {
		if r.Message == l {
			h.once.Do(func() { close(h.reached) })
			<-h.release
		}
	}
	return nil
}

func (h *stoppingLog) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *stoppingLog) WithGroup(string) slog.Handler      { return h }

func upgradeFolders(t *testing.T, root string) (made, staging int) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(root, "backups"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	for _, e := range entries {
		switch {
		case strings.HasSuffix(e.Name(), "-upgrade"):
			made++
		case strings.HasPrefix(e.Name(), ".backup-staging-"):
			staging++
		}
	}
	return made, staging
}

// The backup of a new version's first start used to run before anything listened: on a large database on a
// slow disk nobody reached the bot or the console for minutes, and a stop request in that time killed the
// process in the middle of the copy.
func TestANewVersionAnswersWhileItsFirstBackupRuns(t *testing.T) {
	if !web.Embedded() {
		t.Skip("built without the console: nothing listens")
	}
	was := application.Version
	t.Cleanup(func() { application.Version = was })
	root := t.TempDir()
	application.Version = "0.1.0"
	var out, errb bytes.Buffer
	if code := cli.Run(context.Background(), []string{"--data-root", root, "setup", "--instance", "gate"}, &out, &errb, false); code != 0 {
		t.Fatalf("setup %d: %s", code, errb.String())
	}
	application.Version = "0.2.0"
	start := func(h slog.Handler) chan error {
		done := make(chan error, 1)
		go func() {
			_, _, err := run(root, true, "127.0.0.1:0", 0, slog.New(h))
			done <- err
		}()
		return done
	}
	ended := func(done chan error) {
		t.Helper()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(time.Minute):
			t.Fatal("the service did not end")
		}
	}

	stop := func() {
		t.Helper()
		token, err := web.ReadToken(root)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := launcher.Stop(context.Background(), root, token, "cli"); err != nil {
			t.Fatalf("stop: %v", err)
		}
	}

	slow := &stoppingLog{Handler: slog.NewTextHandler(io.Discard, nil), lines: []string{"backup copied", "backup on upgrade"},
		reached: make(chan struct{}), release: make(chan struct{})}
	released := sync.OnceFunc(func() { close(slow.release) })
	defer released()
	done := start(slow)
	select {
	case <-slow.reached:
	case <-time.After(time.Minute):
		t.Fatal("the first start of a new version began no backup")
	}
	var health map[string]any
	for until := time.Now().Add(20 * time.Second); health == nil && time.Now().Before(until); time.Sleep(20 * time.Millisecond) {
		if info, ok := launcher.ReadInfo(root); ok {
			health, _ = launcher.Health(context.Background(), info.Bind)
		}
	}
	if health == nil {
		t.Fatal("nobody can reach the service while its first backup runs")
	}
	if made, _ := upgradeFolders(t, root); made != 0 {
		t.Fatalf("%d backups are listed before their check is over", made)
	}
	// a stop request is heard in the middle of it, and leaves nothing half made
	if runtime.GOOS == "windows" { // no such signal there
		stop()
	} else if self, err := os.FindProcess(os.Getpid()); err != nil {
		t.Fatal(err)
	} else if err := self.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(500*time.Millisecond, released)
	ended(done)
	if made, staging := upgradeFolders(t, root); made != 0 || staging != 0 {
		t.Fatalf("after the stop: %d backups, %d half made", made, staging)
	}

	// the next start owes it still
	done = start(slog.NewTextHandler(io.Discard, nil))
	for until := time.Now().Add(time.Minute); time.Now().Before(until); time.Sleep(20 * time.Millisecond) {
		if made, staging := upgradeFolders(t, root); made == 1 && staging == 0 {
			break
		}
	}
	stop()
	ended(done)
	if made, staging := upgradeFolders(t, root); made != 1 || staging != 0 {
		t.Fatalf("after the next start: %d backups, %d half made", made, staging)
	}
}
