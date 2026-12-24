package launcher

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"masamong/internal/fsutil"
	"masamong/internal/i18n"
)

// A second click must reuse the running console instead of starting another daemon.
func TestOpenReusesRunningDaemon(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeProvenHealth(w, r, "synthetic-token", map[string]any{"ready": true})
	}))
	defer srv.Close()
	dir := t.TempDir()
	bind := strings.TrimPrefix(srv.URL, "http://")
	if err := WriteInfo(dir, DaemonInfo{PID: 1, Bind: bind}); err != nil {
		t.Fatal(err)
	}
	res, err := Open(context.Background(), Options{DataRoot: dir, NoBrowser: true, Daemon: "/nonexistent/masamongd",
		OnceURL: func(b string) (string, error) { return "http://" + b + "/login?once=x", nil }, Token: openToken})
	if err != nil {
		t.Fatal(err)
	}
	if res.Started || res.Bind != bind || !strings.Contains(res.URL, "once=") {
		t.Fatalf("reuse: %+v", res)
	}
}

func TestWriteInfoUsesPrivateStorage(t *testing.T) {
	dir := t.TempDir()
	if err := WriteInfo(dir, DaemonInfo{PID: 1, Bind: "127.0.0.1:8787"}); err != nil {
		t.Fatal(err)
	}
	if err := fsutil.VerifyPrivateDir(dir); err != nil {
		t.Fatalf("daemon root is not private: %v", err)
	}
	if err := fsutil.VerifyPrivateFile(infoPath(dir)); err != nil {
		t.Fatalf("daemon info is not private: %v", err)
	}
}

func TestWriteCrashNoteUsesPrivateStorage(t *testing.T) {
	dir := t.TempDir()
	if err := WriteCrashNote(dir, CrashNote{Reason: "test"}); err != nil {
		t.Fatal(err)
	}
	if err := fsutil.VerifyPrivateDir(dir); err != nil {
		t.Fatalf("crash-note root is not private: %v", err)
	}
	if err := fsutil.VerifyPrivateDir(filepath.Join(dir, "logs")); err != nil {
		t.Fatalf("crash-note folder is not private: %v", err)
	}
	if err := fsutil.VerifyPrivateFile(crashPath(dir)); err != nil {
		t.Fatalf("crash note is not private: %v", err)
	}
}

// A stale daemon.json (process gone) must not be trusted: Open tries to start a daemon.
func TestOpenIgnoresStaleInfo(t *testing.T) {
	dir := t.TempDir()
	_ = WriteInfo(dir, DaemonInfo{PID: 1, Bind: "127.0.0.1:1"})
	_, err := Open(context.Background(), Options{DataRoot: dir, NoBrowser: true, Daemon: "/nonexistent/masamongd"})
	if err == nil || !strings.Contains(err.Error(), "start") {
		t.Fatalf("expected a start attempt, got %v", err)
	}
}

func TestHostPortForWildcardBind(t *testing.T) {
	if got := hostPort("0.0.0.0:8787"); got != "127.0.0.1:8787" {
		t.Fatal(got)
	}
}

func TestConnectRefusesAnOptionAsHost(t *testing.T) {
	for _, h := range []string{"-oProxyCommand=touch /tmp/x", "a b"} {
		if err := Connect(context.Background(), ConnectOptions{Host: h}); err == nil || !strings.Contains(err.Error(), "not a host") {
			t.Fatalf("%q: %v", h, err)
		}
	}
}

// A missing masamongd names the folder it was looked for in and how to put it back, in the reader's language.
func TestMissingDaemonSaysFolderAndHowToInstall(t *testing.T) {
	bin := t.TempDir()
	old := executable
	executable = func() (string, error) { return filepath.Join(bin, "masamong"), nil }
	defer func() { executable = old }()
	t.Setenv("PATH", t.TempDir())
	key := "daemon.masamongd_missing"
	if runtime.GOOS == "windows" {
		key = "daemon.masamongd_missing_windows"
	}
	for _, lang := range []string{"en", "ko", "ja", "es", "zh-Hans"} {
		_, err := findDaemon("", lang)
		want := i18n.New().T(lang, key, "folder", bin)
		if err == nil || err.Error() != want {
			t.Errorf("%s: err %v, want %q", lang, err, want)
		}
	}
}

// A browser that cannot be opened leaves one plain sentence in the log, not the browser program's error.
func TestOpenWithoutABrowserSaysOnePlainSentence(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeProvenHealth(w, r, "synthetic-token", map[string]any{"ready": true})
	}))
	defer srv.Close()
	dir := t.TempDir()
	bind := strings.TrimPrefix(srv.URL, "http://")
	if err := WriteInfo(dir, DaemonInfo{PID: 1, Bind: bind}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MASAMONG_NO_BROWSER", "1")
	var log bytes.Buffer
	res, err := Open(context.Background(), Options{DataRoot: dir, Locale: "ko", Log: &log,
		OnceURL: func(string) (string, error) { return "http://" + bind + "/login?once=x", nil }, Token: openToken})
	if err != nil {
		t.Fatal(err)
	}
	want := i18n.New().T("ko", "daemon.no_browser", "url", res.URL)
	if !strings.Contains(log.String(), want) || strings.Contains(log.String(), "MASAMONG_NO_BROWSER") || res.Browser {
		t.Fatalf("log %q, want the plain sentence %q", log.String(), want)
	}
}

// The folder of --data-root is one folder for good: the service runs on, and what starts it at login runs, after the
// folder it was typed in was left.
func TestADataFolderIsNamedInFull(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	want, err := filepath.Abs("friends")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MASAMONG_DATA_ROOT", "./friends")
	for option, got := range map[string]string{"friends": DataRoot("friends"), "./friends/": DataRoot("./friends/"), "nothing": DataRoot(""), "a full path": DataRoot(want)} {
		if got != want {
			t.Errorf("%s: %q, want %q", option, got, want)
		}
	}
	if got := CommandFor(DataRoot("friends"), "stop"); got != "masamong stop" {
		t.Errorf("the usual folder needs no option: %s", got)
	}
}
