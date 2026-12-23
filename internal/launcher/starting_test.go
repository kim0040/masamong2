package launcher

import (
	"bufio"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// holdFolder takes dir's daemon lock the way a daemon does that is still starting: nothing is on record until its
// console listens.
func holdFolder(t *testing.T, dir string) *Lock {
	t.Helper()
	lock, err := AcquireLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lock.Release)
	if !Running(dir, "daemon.lock") {
		t.Skip("this system cannot see its own process's lock as held")
	}
	return lock
}

// A restore, a migration or a slow disk can keep a daemon busy for minutes before its console listens. Open waits
// for it, however long its usual wait is, and starts no second daemon beside it: that one could only fail.
func TestOpenWaitsForAServiceThatIsStillStarting(t *testing.T) {
	fresh := provenConsole(t)
	dir := t.TempDir()
	holdFolder(t, dir)
	written := make(chan error, 1)
	go func() {
		time.Sleep(1200 * time.Millisecond)
		written <- WriteInfo(dir, DaemonInfo{PID: 2, Bind: fresh})
	}()
	var links linkRecorder
	res, err := Open(context.Background(), Options{DataRoot: dir, NoBrowser: true, Daemon: "/nonexistent/masamongd", Wait: 300 * time.Millisecond,
		OnceURL: links.once, Token: openToken})
	if err != nil {
		t.Fatal(err)
	}
	if werr := <-written; werr != nil {
		t.Fatal(werr)
	}
	if res.Started || res.Bind != fresh || len(links.binds) != 1 || links.binds[0] != fresh {
		t.Fatalf("result %+v, links built for %v", res, links.binds)
	}
}

// countingDaemon is a stand-in masamongd that leaves one line per start in the file it returns and exits.
func countingDaemon(t *testing.T) (daemon, starts string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in daemon is a shell script")
	}
	dir := t.TempDir()
	daemon, starts = filepath.Join(dir, "masamongd"), filepath.Join(dir, "starts")
	if err := os.WriteFile(daemon, []byte("#!/bin/sh\necho started >>'"+starts+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return daemon, starts
}

// waitForFile waits until path has content and returns it.
func waitForFile(path string, limit time.Duration) string {
	for until := time.Now().Add(limit); time.Now().Before(until); time.Sleep(10 * time.Millisecond) {
		if raw, _ := os.ReadFile(path); len(raw) > 0 {
			return string(raw)
		}
	}
	return ""
}

// The folder can also be held by a service that is ending, or by a command that runs without one. The service is
// started as soon as the folder is free, not before.
func TestOpenStartsTheServiceOnceTheFolderIsFree(t *testing.T) {
	daemon, starts := countingDaemon(t)
	fresh := provenConsole(t)
	dir := t.TempDir()
	lock := holdFolder(t, dir)
	early := make(chan string, 1)
	go func() {
		early <- waitForFile(starts, 700*time.Millisecond)
		lock.Release()
		if waitForFile(starts, 5*time.Second) != "" {
			_ = WriteInfo(dir, DaemonInfo{PID: 2, Bind: fresh})
		}
	}()
	var links linkRecorder
	res, err := Open(context.Background(), Options{DataRoot: dir, NoBrowser: true, Daemon: daemon, Wait: 5 * time.Second, OnceURL: links.once, Token: openToken})
	if got := <-early; got != "" {
		t.Errorf("a daemon was started while the folder was held: %q", got)
	}
	if err != nil {
		t.Fatal(err)
	}
	if !res.Started || res.Bind != fresh {
		t.Fatalf("result %+v", res)
	}
	if raw, _ := os.ReadFile(starts); string(raw) != "started\n" {
		t.Fatalf("starts: %q, want one", raw)
	}
}

// A restart hands the folder from one daemon to the next and leaves it free for an instant. A daemon started in
// that instant would push the restarted one aside, and with it whatever runs it (systemd, a container).
func TestOpenStartsNothingBetweenTheTwoDaemonsOfARestart(t *testing.T) {
	daemon, starts := countingDaemon(t)
	fresh := provenConsole(t)
	dir := t.TempDir()
	lock := holdFolder(t, dir)
	next := make(chan *Lock, 1)
	go func() {
		time.Sleep(300 * time.Millisecond)
		lock.Release()
		time.Sleep(600 * time.Millisecond) // longer than Open's look at the folder is apart
		l, _ := AcquireLock(dir)
		next <- l
		time.Sleep(300 * time.Millisecond)
		_ = WriteInfo(dir, DaemonInfo{PID: 2, Bind: fresh})
	}()
	var links linkRecorder
	res, err := Open(context.Background(), Options{DataRoot: dir, NoBrowser: true, Daemon: daemon, Wait: 5 * time.Second, OnceURL: links.once, Token: openToken})
	defer (<-next).Release()
	if err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(starts); res.Started || res.Bind != fresh || len(raw) != 0 {
		t.Fatalf("result %+v, starts %q", res, raw)
	}
}

// The daemon Open starts may itself need longer than the usual wait. As long as it holds the folder it is starting,
// not failed.
func TestOpenWaitsForTheDaemonItStartedWhileItHoldsTheFolder(t *testing.T) {
	daemon, starts := countingDaemon(t)
	fresh := provenConsole(t)
	dir := t.TempDir()
	probe := holdFolder(t, dir) // only to learn whether this system sees its own lock
	probe.Release()
	go func() {
		if waitForFile(starts, 5*time.Second) == "" {
			return
		}
		lock, err := AcquireLock(dir)
		if err != nil {
			return
		}
		time.Sleep(2500 * time.Millisecond)
		_ = WriteInfo(dir, DaemonInfo{PID: 2, Bind: fresh})
		time.Sleep(500 * time.Millisecond)
		lock.Release()
	}()
	var links linkRecorder
	res, err := Open(context.Background(), Options{DataRoot: dir, NoBrowser: true, Daemon: daemon, Wait: 2 * time.Second, OnceURL: links.once, Token: openToken})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Started || res.Bind != fresh {
		t.Fatalf("result %+v", res)
	}
	if raw, _ := os.ReadFile(starts); string(raw) != "started\n" {
		t.Fatalf("starts: %q, want one", raw)
	}
}

// Without an address record there is no console to ask yet. "Was not running" would be a lie: the service goes on
// starting after it.
func TestStopDoesNotCallAStartingServiceStopped(t *testing.T) {
	dir := t.TempDir()
	lock := holdFolder(t, dir)
	if stopped, err := Stop(context.Background(), dir, "synthetic-token", "cli"); stopped || err == nil {
		t.Fatalf("a service that is starting: stopped %v, err %v", stopped, err)
	}
	lock.Release()
	if stopped, err := Stop(context.Background(), dir, "synthetic-token", "cli"); stopped || err != nil {
		t.Fatalf("no service: stopped %v, err %v", stopped, err)
	}
}

// After minutes of starting, the console may still need a moment to answer. It gets the usual time from when it is on
// record, not from when Open began to wait.
func TestOpenGivesAConsoleThatJustCameUpItsUsualTime(t *testing.T) {
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if asked.Add(1) == 1 {
			return // nothing a health check could read
		}
		writeProvenHealth(w, r, "synthetic-token", map[string]any{"ready": true})
	}))
	defer srv.Close()
	fresh := strings.TrimPrefix(srv.URL, "http://")
	dir := t.TempDir()
	holdFolder(t, dir)
	written := make(chan error, 1)
	go func() {
		time.Sleep(1800 * time.Millisecond)
		written <- WriteInfo(dir, DaemonInfo{PID: 2, Bind: fresh})
	}()
	var links linkRecorder
	res, err := Open(context.Background(), Options{DataRoot: dir, NoBrowser: true, Daemon: "/nonexistent/masamongd", Wait: 1500 * time.Millisecond,
		OnceURL: links.once, Token: openToken})
	if werr := <-written; werr != nil {
		t.Fatal(werr)
	}
	if err != nil || res.Bind != fresh {
		t.Fatalf("result %+v, err %v", res, err)
	}
}

// A service can run with its console turned off. Its record says so, and nobody waits for a console that never comes.
func TestAServiceWithoutAConsoleIsNotStarting(t *testing.T) {
	dir := t.TempDir()
	holdFolder(t, dir)
	if !MayBeStarting(dir) {
		t.Fatal("a held folder without a record is not taken for a service that starts")
	}
	if err := WriteInfo(dir, DaemonInfo{PID: 2}); err != nil {
		t.Fatal(err)
	}
	if MayBeStarting(dir) {
		t.Fatal("a service without a console is taken for one that starts")
	}
	// ErrStarting asks for another try in a moment, which would fail the same way for as long as the service runs
	if stopped, err := Stop(context.Background(), dir, "synthetic-token", "cli"); stopped || err == nil || errors.Is(err, ErrStarting) {
		t.Errorf("stop: stopped %v, err %v, want a refusal that asks nobody to wait: it runs", stopped, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, noStart := range []bool{true, false} {
		res, err := Open(ctx, Options{DataRoot: dir, NoBrowser: true, NoStart: noStart, Daemon: "/nonexistent/masamongd", Wait: 300 * time.Millisecond})
		if err == nil || errors.Is(err, ErrStarting) || res.Started || ctx.Err() != nil {
			t.Errorf("open (only a running one: %v): result %+v, err %v, want an end after the usual wait that asks nobody to wait longer", noStart, res, err)
		}
	}
}

// The service on a server can be starting for minutes as well. What the remote command says while it waits is shown
// at once, not kept until the end.
func TestConnectShowsWhatTheRemoteCommandSaysWhileItWaits(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in ssh is a shell script")
	}
	dir := t.TempDir()
	goOn := filepath.Join(dir, "go-on")
	script := "#!/bin/sh\necho 'the service is still starting' >&2\nwhile [ ! -e '" + goOn + "' ]; do sleep 0.05; done\nexit 1\n"
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	done := make(chan error, 1)
	go func() {
		done <- Connect(context.Background(), ConnectOptions{Host: "operator@server.example", Log: w})
		_ = w.Close()
	}()
	said := make(chan string, 1)
	go func() {
		for lines := bufio.NewScanner(r); lines.Scan(); {
			if strings.Contains(lines.Text(), "still starting") {
				said <- lines.Text()
			}
		}
		close(said)
	}()
	select {
	case line := <-said:
		if line == "" {
			t.Error("the remote command's words were not shown")
		}
	case <-time.After(5 * time.Second):
		t.Error("the remote command's words were kept back")
	}
	if err := os.WriteFile(goOn, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil || strings.Contains(err.Error(), "still starting") {
		t.Errorf("err %v, want a failure that does not repeat what was shown", err)
	}
}
