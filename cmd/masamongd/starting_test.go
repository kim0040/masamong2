package main

import (
	"bytes"
	"context"
	"encoding/json"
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

	"masamong/internal/action"
	"masamong/internal/cli"
	"masamong/internal/launcher"
	"masamong/internal/transport/web"
)

// Between taking its data folder and listening, a daemon can work for minutes (an unfinished restore, a migration, a
// slow disk). The commands must know that state from "not running", and `start` must end up with that daemon.
func TestTheCommandsKnowADaemonThatIsStillStarting(t *testing.T) {
	if !web.Embedded() {
		t.Skip("built without the console: nothing listens")
	}
	root := t.TempDir()
	// a folder without an instance: the daemon says so after it opened the folder and before its console listens
	slow := &stoppingLog{Handler: slog.NewTextHandler(io.Discard, nil), lines: []string{"instance not initialised; finish setup in the console"},
		reached: make(chan struct{}), release: make(chan struct{})}
	released := sync.OnceFunc(func() { close(slow.release) })
	defer released()
	lock, err := takeDataRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, _, err := run(root, true, "127.0.0.1:0", 0, slog.New(slow))
		lock.Release()
		done <- err
	}()
	select {
	case <-slow.reached:
	case <-time.After(time.Minute):
		t.Fatal("the daemon did not start")
	}
	if !launcher.Running(root, "daemon.lock") {
		t.Skip("this system cannot see its own process's lock as held")
	}
	command := func(args ...string) (int, action.Result) {
		t.Helper()
		var out, errb bytes.Buffer
		code := cli.Run(context.Background(), append([]string{"--data-root", root, "--no-tray", "--output", "json"}, args...), &out, &errb, true)
		var res action.Result
		if err := json.Unmarshal(out.Bytes(), &res); err != nil {
			t.Fatalf("%v: %v: %s %s", args, err, out.String(), errb.String())
		}
		return code, res
	}
	if code, res := command("status"); code != 0 || res.Output["running"] != false || res.Output["starting"] != true {
		t.Errorf("status while it starts: exit %d, %+v", code, res)
	}
	if code, res := command("stop"); code == 0 || res.OK {
		t.Errorf("stop claims success while it starts: %+v", res)
	}
	type answer struct {
		code int
		res  action.Result
	}
	started := make(chan answer, 1)
	go func() {
		var a answer
		a.code, a.res = command("start")
		started <- a
	}()
	select {
	case a := <-started:
		t.Errorf("start did not wait for the console: exit %d, %+v", a.code, a.res)
		released()
	case <-time.After(700 * time.Millisecond):
		released()
		a := <-started
		if a.code != 0 || !a.res.OK || a.res.Output["started"] != false || a.res.Output["bind"] == "" {
			t.Errorf("start after the console listens: exit %d, %+v %+v", a.code, a.res, a.res.Error)
		}
	}
	until := time.Now().Add(20 * time.Second)
	for { // the daemon runs in either case: end it like an operator does
		if code, _ := command("stop"); code == 0 || time.Now().After(until) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Minute):
		t.Fatal("the daemon did not end")
	}
	if code, res := command("status"); code != 0 || res.Output["running"] != false || res.Output["starting"] != false {
		t.Errorf("status after it ended: exit %d, %+v", code, res)
	}
}

// A service whose console is turned off runs on without ever listening. It is not one that is still starting: nobody
// is told to wait for it, and stop says that it runs and where it can be ended.
func TestAServiceWithoutItsConsoleIsNotCalledStarting(t *testing.T) {
	if !web.Embedded() {
		t.Skip("built without the console")
	}
	if runtime.GOOS == "windows" {
		t.Skip("the test ends the daemon with a signal")
	}
	root := t.TempDir()
	setUp := func(args ...string) {
		t.Helper()
		var out, errb bytes.Buffer
		if code := cli.Run(context.Background(), append([]string{"--data-root", root}, args...), &out, &errb, false); code != 0 {
			t.Fatalf("%v: exit %d: %s %s", args, code, out.String(), errb.String())
		}
	}
	setUp("setup", "--instance", "gate")
	raw, err := os.ReadFile(filepath.Join(root, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	off := strings.Replace(string(raw), "    web:\n        enabled: true\n", "    web:\n        enabled: false\n", 1)
	if off == string(raw) {
		t.Fatalf("no console switch in %s", raw)
	}
	next := filepath.Join(t.TempDir(), "next.yaml")
	if err := os.WriteFile(next, []byte(off), 0o600); err != nil {
		t.Fatal(err)
	}
	setUp("config", "apply", "--file", next, "--base_revision", "1")
	lock, err := takeDataRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	if !launcher.Running(root, "daemon.lock") {
		lock.Release()
		t.Skip("this system cannot see its own process's lock as held")
	}
	done := make(chan error, 1)
	go func() {
		_, _, err := run(root, false, "", 0, slog.New(slog.NewTextHandler(io.Discard, nil)))
		lock.Release()
		done <- err
	}()
	command := func(args ...string) (int, action.Result) {
		t.Helper()
		var out, errb bytes.Buffer
		code := cli.Run(context.Background(), append([]string{"--data-root", root, "--output", "json"}, args...), &out, &errb, true)
		var res action.Result
		if err := json.Unmarshal(out.Bytes(), &res); err != nil {
			t.Fatalf("%v: %v: %s %s", args, err, out.String(), errb.String())
		}
		return code, res
	}
	var res action.Result
	for until := time.Now().Add(20 * time.Second); time.Now().Before(until); time.Sleep(50 * time.Millisecond) {
		if _, res = command("status"); res.Output["starting"] == false {
			break
		}
	}
	if res.Output["starting"] != false {
		t.Errorf("status calls it starting for good: %+v", res.Output)
	}
	if code, res := command("status"); code != 0 || res.Output["running"] != true || res.Output["console"] != false || res.Output["bind"] != nil || res.Output["pid"] != float64(os.Getpid()) {
		t.Errorf("status of a service that runs: exit %d, %+v", code, res.Output)
	}
	select {
	case err := <-done:
		t.Fatalf("the daemon ended by itself: %v", err)
	default:
	}
	if code, res := command("stop"); code == 0 || res.Output["stopped"] == true || res.Output["starting"] != false || res.Error == nil || res.Error.MessageKey != "daemon.no_console" {
		t.Errorf("stop: exit %d, %+v %+v", code, res, res.Error)
	}
	if self, err := os.FindProcess(os.Getpid()); err != nil {
		t.Fatal(err)
	} else if err := self.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Minute):
		t.Fatal("the daemon did not end")
	}
}
