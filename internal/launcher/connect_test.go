package launcher

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// lockedBuffer is a log a Connect goroutine writes to while the test reads it.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// TestFakeSSHProcess plays ssh for Connect tests; it runs only when the fake ssh script starts this binary.
func TestFakeSSHProcess(t *testing.T) {
	if os.Getenv("FAKE_SSH_HELPER") == "" {
		return
	}
	raw, err := os.ReadFile(os.Getenv("FAKE_SSH_ARGS"))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	args := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	if msg := os.Getenv("FAKE_SSH_OPEN_STDERR"); !strings.Contains(strings.Join(args, " "), "-N") && msg != "" {
		fmt.Fprint(os.Stderr, msg)
	}
	if !strings.Contains(strings.Join(args, " "), "-N") {
		if code := os.Getenv("FAKE_SSH_OPEN_EXIT"); code != "" {
			n, _ := strconv.Atoi(code)
			os.Exit(n)
		}
		fmt.Print(os.Getenv("FAKE_SSH_OPEN_REPLY"))
		os.Exit(0)
	}
	if msg := os.Getenv("FAKE_SSH_TUNNEL_STDERR"); msg != "" {
		fmt.Fprint(os.Stderr, msg)
	}
	switch os.Getenv("FAKE_SSH_TUNNEL_MODE") {
	case "exit":
		os.Exit(1)
	case "hang":
		for {
			time.Sleep(time.Hour)
		}
	case "serve":
		laddr := ""
		for i := 0; i+1 < len(args); i++ {
			if args[i] == "-L" {
				parts := strings.Split(args[i+1], ":")
				if len(parts) >= 2 {
					laddr = net.JoinHostPort(parts[0], parts[1])
				}
			}
		}
		delay, _ := strconv.Atoi(os.Getenv("FAKE_SSH_READY_MS"))
		if delay > 0 {
			time.Sleep(time.Duration(delay) * time.Millisecond)
		}
		ln, err := net.Listen("tcp", laddr)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"ready":true}`))
		})}
		go func() { _ = srv.Serve(ln) }()
		if after := os.Getenv("FAKE_SSH_EXIT_AFTER_MS"); after != "" {
			ms, _ := strconv.Atoi(after)
			time.Sleep(time.Duration(ms) * time.Millisecond)
			os.Exit(0)
		}
		for {
			time.Sleep(time.Hour)
		}
	}
	os.Exit(0)
}

// fakeSSH puts a stand-in ssh on PATH that runs TestFakeSSHProcess with the given environment.
func fakeSSH(t *testing.T, env map[string]string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in ssh is a shell script")
	}
	bin := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$FAKE_SSH_ARGS\"\nexec \"$FAKE_SSH_BIN\" -test.run='^TestFakeSSHProcess$'\n"
	if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_SSH_HELPER", "1")
	t.Setenv("FAKE_SSH_BIN", self)
	t.Setenv("FAKE_SSH_ARGS", filepath.Join(t.TempDir(), "args"))
	t.Setenv("FAKE_SSH_OPEN_REPLY", `{"ok":true,"output":{"url":"http://127.0.0.1:54321/login?once=abc","bind":"127.0.0.1:54321"}}`)
	for k, v := range env {
		t.Setenv(k, v)
	}
}

func shortConnectTimes(t *testing.T, poll, wait time.Duration) {
	t.Helper()
	oldPoll, oldWait := connectPoll, connectWait
	connectPoll, connectWait = poll, wait
	t.Cleanup(func() { connectPoll, connectWait = oldPoll, oldWait })
}

func waitForLog(t *testing.T, log *lockedBuffer, want string, limit time.Duration) {
	t.Helper()
	until := time.Now().Add(limit)
	for time.Now().Before(until) {
		if strings.Contains(log.String(), want) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("the log never said %q:\n%s", want, log.String())
}

// The old loop stopped after ten seconds. A tunnel that comes up after twelve seconds is still within
// the two-minute life of a sign-in link; the times are shortened here so the test runs in under a second.
func TestConnectWaitsForASlowTunnelThenStopsOnCancel(t *testing.T) {
	shortConnectTimes(t, 10*time.Millisecond, 10*time.Second)
	fakeSSH(t, map[string]string{
		"FAKE_SSH_TUNNEL_MODE": "serve",
		"FAKE_SSH_READY_MS":    strconv.Itoa(48 * 10), // 48 polls: 12 s at the real 250 ms poll
	})
	t.Setenv("MASAMONG_NO_BROWSER", "1")
	var log lockedBuffer
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Connect(ctx, ConnectOptions{Host: "u@h", Log: &log, Locale: "en"}) }()
	waitForLog(t, &log, "No browser could be opened here", 10*time.Second)
	if got := log.String(); !strings.Contains(got, "asking u@h to start masamong…") || !strings.Contains(got, "Connecting once more for the console.") {
		t.Fatalf("log:\n%s", got)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("after cancel: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Connect did not stop after cancel")
	}
}

// When the second ssh ends before the console answers, Connect stops at once and says why.
func TestConnectTunnelEndsBeforeHealthy(t *testing.T) {
	shortConnectTimes(t, 10*time.Millisecond, 10*time.Second)
	fakeSSH(t, map[string]string{
		"FAKE_SSH_TUNNEL_MODE":   "exit",
		"FAKE_SSH_TUNNEL_STDERR": "Permission denied (publickey).",
	})
	var log lockedBuffer
	start := time.Now()
	err := Connect(context.Background(), ConnectOptions{Host: "u@h", Log: &log, Locale: "en"})
	if err == nil || err.Error() != "The SSH connection for the console was not made (the reason is above). Run the same command again." {
		t.Fatalf("err %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("Connect waited %s for an ssh that had ended", time.Since(start))
	}
	if got := log.String(); !strings.Contains(got, "Permission denied (publickey).") {
		t.Fatalf("the ssh error was not shown:\n%s", got)
	}
}

// A tunnel that stays up but never answers is reported after the wait, not as a connection failure.
func TestConnectTunnelNeverAnswers(t *testing.T) {
	shortConnectTimes(t, 10*time.Millisecond, 150*time.Millisecond)
	fakeSSH(t, map[string]string{"FAKE_SSH_TUNNEL_MODE": "hang"})
	var log lockedBuffer
	start := time.Now()
	err := Connect(context.Background(), ConnectOptions{Host: "u@h", Log: &log, Locale: "en"})
	if err == nil || err.Error() != "The console on u@h did not answer in time. If SSH was still asking for your password, run the same command again." {
		t.Fatalf("err %v", err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Fatalf("took %s", took)
	}
}

// A tunnel that closes later says that the bot keeps running and the command can be run again.
func TestConnectTunnelEndsLater(t *testing.T) {
	shortConnectTimes(t, 10*time.Millisecond, 3*time.Second)
	fakeSSH(t, map[string]string{
		"FAKE_SSH_TUNNEL_MODE":   "serve",
		"FAKE_SSH_EXIT_AFTER_MS": "150",
	})
	t.Setenv("MASAMONG_NO_BROWSER", "1")
	var log lockedBuffer
	err := Connect(context.Background(), ConnectOptions{Host: "u@h", Log: &log, Locale: "en"})
	want := "The connection to u@h has ended. The bot keeps running there. Run the same command again to open the console."
	if err == nil || err.Error() != want {
		t.Fatalf("err %v, want %q", err, want)
	}
}

// The remote command missing Masamong on the server, and an ssh connection that failed, each get their own sentence.
func TestConnectRemoteExitCodes(t *testing.T) {
	for _, tc := range []struct {
		code int
		want string
	}{
		{127, "Masamong was not found on u@h. Install it there first: https://github.com/kim0040/masamong2#quick-install"},
		{255, "The SSH connection to u@h did not work (the reason is above)."},
	} {
		t.Run(strconv.Itoa(tc.code), func(t *testing.T) {
			fakeSSH(t, map[string]string{"FAKE_SSH_OPEN_EXIT": strconv.Itoa(tc.code)})
			var log lockedBuffer
			err := Connect(context.Background(), ConnectOptions{Host: "u@h", Log: &log, Locale: "en"})
			if err == nil || err.Error() != tc.want {
				t.Fatalf("err %v, want %q", err, tc.want)
			}
		})
	}
}

// A key file and a port reach both ssh calls as arguments of their own: a path may hold spaces.
func TestConnectGivesSSHItsKeyAndPort(t *testing.T) {
	o := ConnectOptions{Host: "u@h", Key: "/keys/my key", SSHPort: 2222, Log: &lockedBuffer{}, Locale: "en"}
	for name, env := range map[string]map[string]string{
		"asking the server": {"FAKE_SSH_OPEN_EXIT": "255"},
		"the tunnel":        {"FAKE_SSH_TUNNEL_MODE": "exit"},
	} {
		t.Run(name, func(t *testing.T) {
			fakeSSH(t, env)
			if err := Connect(context.Background(), o); err == nil {
				t.Fatal("the stand-in ssh failed, Connect did not")
			}
			args, err := os.ReadFile(os.Getenv("FAKE_SSH_ARGS"))
			if err != nil || !strings.Contains(string(args), "-i\n/keys/my key\n-p\n2222\nu@h\n") {
				t.Fatalf("ssh got %q, %v", args, err)
			}
		})
	}
}

// A console of this computer on the wanted port would be taken for the server's: Connect says so before it asks ssh.
func TestConnectRefusesAPortInUse(t *testing.T) {
	fakeSSH(t, map[string]string{"FAKE_SSH_TUNNEL_MODE": "hang"})
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	port := l.Addr().(*net.TCPAddr).Port
	err = Connect(context.Background(), ConnectOptions{Host: "u@h", LocalPort: port, Log: &lockedBuffer{}, Locale: "en"})
	if err == nil || !strings.HasPrefix(err.Error(), "Port "+strconv.Itoa(port)+" is already in use on this computer") {
		t.Fatalf("err %v", err)
	}
	err = Connect(context.Background(), ConnectOptions{Host: "u@h", LocalPort: 70000, Log: &lockedBuffer{}, Locale: "en"})
	if err == nil || !strings.HasPrefix(err.Error(), "Port 70000 cannot be used on this computer") {
		t.Fatalf("no such port: %v", err)
	}
	if _, err := os.Stat(os.Getenv("FAKE_SSH_ARGS")); !os.IsNotExist(err) {
		t.Fatalf("ssh was called: %v", err)
	}
}

func TestConnectWithoutSSHInstalled(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in ssh is a shell script")
	}
	t.Setenv("PATH", t.TempDir())
	var log lockedBuffer
	err := Connect(context.Background(), ConnectOptions{Host: "u@h", Log: &log, Locale: "en"})
	if err == nil || !strings.Contains(err.Error(), "SSH is not installed here") {
		t.Fatalf("err %v", err)
	}
}
