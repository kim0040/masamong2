//go:build (darwin && cgo) || windows || linux

package tray

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"masamong/internal/launcher"
)

// The icon's "Open console" builds a sign-in link only through launcher.Open, which proves the recorded
// address with the token: the options carry both, or Open refuses to build a link.
func TestOpenOptionsCarryTheTokenThatProvesTheConsole(t *testing.T) {
	app := &trayApp{ctx: context.Background(), o: Options{DataRoot: t.TempDir(),
		Token:   func() (string, error) { return "synthetic-token", nil },
		OnceURL: func(string) (string, error) { return "http://x/login?once=1", nil }}}
	for _, browser := range []bool{true, false} {
		o := app.openOptions(browser)
		if o.OnceURL == nil || o.Token == nil || o.NoBrowser == browser || o.DataRoot != app.o.DataRoot {
			t.Fatalf("browser=%v: %+v", browser, o)
		}
		if tok, err := o.Token(); err != nil || tok != "synthetic-token" {
			t.Fatalf("token %q %v", tok, err)
		}
	}
}

// A service that holds its data folder without answering is starting or ending, not stopped.
func TestASilentServiceThatHoldsItsFolderIsNotStopped(t *testing.T) {
	app := &trayApp{ctx: context.Background(), o: Options{DataRoot: t.TempDir()}}
	if got := app.silent(); got != stateDown {
		t.Fatalf("no service: state %d, want down", got)
	}
	lock, err := launcher.AcquireLock(app.o.DataRoot)
	if err != nil {
		t.Fatal(err)
	}
	if !launcher.Running(app.o.DataRoot, "daemon.lock") {
		t.Skip("this system cannot see its own process's lock as held")
	}
	if got := app.silent(); got != stateBusy {
		t.Fatalf("a held folder: state %d, want busy", got)
	}
	// with its console turned off it has no address, and it neither starts nor stops
	if err := launcher.WriteInfo(app.o.DataRoot, launcher.DaemonInfo{PID: 1}); err != nil {
		t.Fatal(err)
	}
	if got := app.silent(); got == stateDown || got == stateBusy {
		t.Fatalf("a service without its console: state %d, want one that runs", got)
	}
	lock.Release()
	if got := app.silent(); got != stateDown {
		t.Fatalf("after it ended: state %d, want down", got)
	}
}

// The icon closes itself only after the program file was missing at two looks at least ten seconds
// apart; seeing it again (an update by rename) starts over.
func TestGoneProgramNeedsTwoMissingLooksTenSecondsApart(t *testing.T) {
	t0 := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	gone, next := goneProgram(time.Time{}, t0, true)
	if gone || !next.IsZero() {
		t.Fatalf("present: gone=%v next=%v", gone, next)
	}
	gone, next = goneProgram(time.Time{}, t0, false)
	if gone || !next.Equal(t0) {
		t.Fatalf("first missing look: gone=%v next=%v", gone, next)
	}
	gone, next = goneProgram(next, t0.Add(9*time.Second), false)
	if gone || !next.Equal(t0) {
		t.Fatalf("9 s missing: gone=%v next=%v", gone, next)
	}
	if gone, next = goneProgram(next, t0.Add(10*time.Second), true); gone || !next.IsZero() {
		t.Fatalf("seen again: gone=%v next=%v", gone, next)
	}
	if gone, next = goneProgram(time.Time{}, t0.Add(11*time.Second), false); gone || !next.Equal(t0.Add(11*time.Second)) {
		t.Fatalf("missing again starts over: gone=%v next=%v", gone, next)
	}
	if gone, _ = goneProgram(next, t0.Add(21*time.Second), false); !gone {
		t.Fatal("missing at two looks ten seconds apart must close the icon")
	}
}

func TestRunningProgramIsAResolvedPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a running program cannot be deleted on Windows")
	}
	p := runningProgram()
	if p == "" || !filepath.IsAbs(p) {
		t.Fatalf("running program path %q", p)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("running program path %q: %v", p, err)
	}
}
