//go:build (darwin && cgo) || windows || linux

package tray

import (
	"context"
	"testing"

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
