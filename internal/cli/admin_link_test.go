//go:build !noweb

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"masamong/internal/action"
	"masamong/internal/application"
	"masamong/internal/launcher"
	"masamong/internal/transport/web"
)

// `masamong admin` prints a link that signs in once and soon expires. The token itself would stay valid in
// a terminal's scrollback, a screenshot or a pasted log; only `admin token` prints it.
func TestAdminPrintsAOneTimeLinkNotTheToken(t *testing.T) {
	onTerminal(t)
	root := t.TempDir()
	var errb bytes.Buffer
	if code := Run(context.Background(), []string{"--data-root", root, "setup", "--instance", "live"}, ioDiscard(), &errb, true); code != 0 {
		t.Fatal(errb.String())
	}
	svc, err := application.Open(root, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	server := httptest.NewServer(web.New(svc).Handler())
	defer server.Close()
	bind := strings.TrimPrefix(server.URL, "http://")
	lock, err := launcher.AcquireLock(root)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	if err := launcher.WriteInfo(root, launcher.DaemonInfo{PID: 1, Bind: bind}); err != nil {
		t.Fatal(err)
	}
	token, err := web.ReadToken(root)
	if err != nil {
		t.Fatal(err)
	}
	signsIn := func(link string) bool {
		jar, _ := cookiejar.New(nil)
		c := &http.Client{Jar: jar}
		res, err := c.Get(link)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res, err = c.Get(server.URL + "/api/session"); err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return strings.Contains(string(body), `"authenticated":true`)
	}
	for _, args := range [][]string{{"admin"}, {"admin", "open"}, {"admin", "url"}} {
		for _, terminal := range []bool{true, false} {
			var out, errb bytes.Buffer
			if code := run(context.Background(), append([]string{"--data-root", root}, args...), &out, &errb, true, terminal); code != 0 {
				t.Fatalf("%v: exit %d: %s %s", args, code, out.String(), errb.String())
			}
			printed := out.String() + errb.String()
			if !strings.Contains(printed, "once=") || strings.Contains(printed, "token=") || strings.Contains(printed, token) {
				t.Fatalf("%v (terminal %v) printed %s", args, terminal, strings.ReplaceAll(printed, token, "<the token>"))
			}
			link := strings.TrimSpace(out.String())
			if !terminal {
				var res action.Result
				if err := json.Unmarshal(out.Bytes(), &res); err != nil {
					t.Fatal(err)
				}
				link, _ = res.Output["url"].(string)
			}
			if !signsIn(link) {
				t.Fatalf("%v: the link does not sign in", args)
			}
			if signsIn(link) {
				t.Fatalf("%v: the link signs in twice", args)
			}
		}
	}
}

// With no service there is nobody to take a one-time link, so the command says what starts it, and prints
// no token either.
func TestAdminWithoutAServiceSaysHowToOpenTheConsole(t *testing.T) {
	onTerminal(t)
	root := t.TempDir()
	var errb bytes.Buffer
	if code := Run(context.Background(), []string{"--data-root", root, "setup", "--instance", "gate"}, ioDiscard(), &errb, true); code != 0 {
		t.Fatal(errb.String())
	}
	token, err := web.EnsureToken(root)
	if err != nil {
		t.Fatal(err)
	}
	// a record left by a crash names a port that another program may hold by now
	if err := launcher.WriteInfo(root, launcher.DaemonInfo{PID: 1, Bind: "127.0.0.1:1"}); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(t.TempDir(), "never-made")
	for _, dir := range []string{root, missing} {
		for _, args := range [][]string{{"admin"}, {"admin", "open"}} {
			for _, terminal := range []bool{true, false} {
				var out, errb bytes.Buffer
				code := run(context.Background(), append([]string{"--data-root", dir}, args...), &out, &errb, true, terminal)
				printed := out.String() + errb.String()
				if strings.Contains(printed, token) || strings.Contains(printed, "token=") {
					t.Fatalf("%v printed the token", args)
				}
				said := errb.String()
				if !terminal {
					var res action.Result
					if err := json.Unmarshal(out.Bytes(), &res); err != nil || res.Error == nil {
						t.Fatalf("%v: a script gets a JSON answer: %s", args, out.String())
					}
					said = res.Error.Message
				}
				if want := `masamong --data-root "` + dir + `" open`; code != 1 || !strings.Contains(said, want) {
					t.Fatalf("%v: exit %d, said %q, want it to name %s", args, code, said, want)
				}
			}
		}
	}
	if _, err := os.Lstat(missing); !os.IsNotExist(err) {
		t.Fatalf("asking for a link created the data folder: %v", err)
	}
}
