package discord

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/gorilla/websocket"

	"masamong/internal/testutil"
)

// stuckGateway is a gateway for the bot whose session is looked at every 20 ms; its log goes to logs.
func stuckGateway(t *testing.T) (*Gateway, *fakeDiscord, *bytes.Buffer) {
	t.Helper()
	g, fake := privateCardGateway(t)
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn}))
	g.log, g.svc.Log = log, log
	g.conn.lookEvery = 20 * time.Millisecond
	g.changes.closing = 200 * time.Millisecond
	g.registerHandlers(g.sess)
	return g, fake, &logs
}

// hang connects the bot, after a while, to a gateway that asks for a new connection with the first thing it says. That stops
// DiscordGo for good.
func hang(t *testing.T, g *Gateway, fake *fakeDiscord, after time.Duration) (asked <-chan struct{}) {
	t.Helper()
	up, said := websocket.Upgrader{}, make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.WriteMessage(websocket.TextMessage, []byte(`{"op":7,"d":null}`))
		said <- struct{}{}
		_, _, _ = c.ReadMessage()
	}))
	t.Cleanup(srv.Close)
	fake.setResponse("/gateway", http.StatusOK, `{"url":"ws`+strings.TrimPrefix(srv.URL, "http")+`"}`)
	g.open = func() error {
		time.Sleep(after)
		return g.sess.Open()
	}
	g.startConnect()
	return said
}

// The bot is stopped before anybody has noticed that its session hangs. It does not use up the time the stop may take.
func TestStoppingBeforeTheHangingSessionIsNoticed(t *testing.T) {
	t.Parallel()
	for name, later := range map[string]time.Duration{"right away": 0, "after the session was found free once": 100 * time.Millisecond} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g, fake, _ := stuckGateway(t)
			g.conn.lookEvery, g.conn.stopFor = time.Hour, 100*time.Millisecond
			<-hang(t, g, fake, later)
			time.Sleep(200 * time.Millisecond) // it has read that by now
			stopping := time.Now()
			if !g.Wait(10 * time.Second) {
				t.Errorf("stopping waited %s for the session", time.Since(stopping))
			}
		})
	}
}

// Only a new process gets out of a session that hangs: the service asks for one, says so once, and does not wait for the
// session when it stops.
func TestASessionThatHangsHasTheServiceRestarted(t *testing.T) {
	t.Parallel()
	g, fake, logs := stuckGateway(t)
	hang(t, g, fake, 0)
	select {
	case l := <-g.svc.LifecycleRequests():
		if l != "restart" {
			t.Fatalf("the service is asked to %s", l)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("nobody asked for a restart")
	}
	time.Sleep(30 * g.conn.lookEvery) // it goes on looking
	select {
	case <-g.svc.LifecycleRequests():
		t.Error("the restart was asked for twice")
	default:
	}
	stopping := time.Now()
	if !g.Wait(10 * time.Second) {
		t.Errorf("stopping waited %s for the session", time.Since(stopping))
	}
	var raw string
	if err := g.svc.Store.Reader().QueryRow(`SELECT v FROM admin_state WHERE k='alerts:queue'`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var queued []struct {
		Key  string         `json:"key"`
		Args map[string]any `json:"args"`
	}
	if err := json.Unmarshal([]byte(raw), &queued); err != nil || len(queued) != 1 || queued[0].Key != "discord_stuck" || queued[0].Args["at"] == "" {
		t.Errorf("the operators are told %s (%v)", raw, err)
	}
	if n := strings.Count(logs.String(), "the connection hangs"); n != 1 {
		t.Errorf("the log says it %d times:\n%s", n, logs)
	}
}

// Attempts that fail, however long they take and however often, leave the session free in between.
func TestAttemptsThatFailAskForNoRestart(t *testing.T) {
	t.Parallel()
	g, _, _ := stuckGateway(t)
	var tries atomic.Int32
	g.open = func() error { // it holds the session, as DiscordGo does
		g.sess.Lock()
		defer g.sess.Unlock()
		tries.Add(1)
		time.Sleep(4 * g.conn.lookEvery)
		return errors.New("no answer")
	}
	g.retryJitter = func(time.Duration) time.Duration { return 0 }
	g.retryWait = func(ctx context.Context, _ time.Duration) bool { return waitContext(ctx, time.Millisecond) }
	g.startConnect()
	testutil.WaitFor(t, 20*time.Second, "20 attempts", func() bool { return tries.Load() >= 20 }) // four times as long as it takes to be stuck
	select {
	case l := <-g.svc.LifecycleRequests():
		t.Errorf("the service is asked to %s", l)
	default:
	}
	if !g.Wait(10 * time.Second) {
		t.Error("the gateway does not stop")
	}
}

// A session nobody can close does not keep the bot from stopping.
func TestStoppingDoesNotWaitForAStuckSession(t *testing.T) {
	t.Parallel()
	c := changeHandlers{closing: 50 * time.Millisecond}
	sess, err := discordgo.New("Bot test")
	if err != nil {
		t.Fatal(err)
	}
	sess.Lock()
	defer sess.Unlock()
	stopped := make(chan struct{})
	go func() { c.stopDelivery(sess); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("stopping waits for the session")
	}
}
