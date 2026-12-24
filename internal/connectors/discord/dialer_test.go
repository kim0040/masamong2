package discord

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/gorilla/websocket"

	"masamong/internal/testutil"
)

// sessionOn is a real DiscordGo session that connects to a local gateway and gives up on a silent one after a short time.
func sessionOn(t *testing.T, address string, silence time.Duration) *discordgo.Session {
	t.Helper()
	sess, err := discordgo.New("Bot test")
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeDiscord{}
	fake.setResponse("/gateway", http.StatusOK, `{"url":"`+address+`"}`)
	sess.Client = &http.Client{Transport: fake}
	sess.SyncEvents = true
	sess.ShouldReconnectOnError = false
	sess.Dialer = gatewayDialer(silence, silence)
	return sess
}

// gatewayPlaying is a local gateway: play gets every connection after its websocket handshake.
func gatewayPlaying(t *testing.T, play func(c *websocket.Conn)) string {
	t.Helper()
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		play(c)
	}))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

// listenOnly reads what the client sends and never answers.
func listenOnly(c *websocket.Conn) {
	for {
		if _, _, err := c.ReadMessage(); err != nil {
			return
		}
	}
}

func hello(c *websocket.Conn, heartbeat time.Duration) {
	_ = c.WriteMessage(websocket.TextMessage, []byte(`{"op":10,"d":{"heartbeat_interval":`+strconv.FormatInt(heartbeat.Milliseconds(), 10)+`}}`))
}

// A gateway that takes the connection and then says nothing held the first connection for good: the session waited for
// a packet without a limit, with its lock held, so nothing could close it either.
func TestASilentGatewayEndsTheAttempt(t *testing.T) {
	t.Parallel()
	dead, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dead.Close() })
	go func() {
		for {
			c, err := dead.Accept()
			if err != nil {
				return
			}
			go func() { _, _ = io.Copy(io.Discard, c) }() // takes the request, never answers it
		}
	}()
	for name, address := range map[string]string{
		"no websocket answer": "ws://" + dead.Addr().String(),
		"no hello":            gatewayPlaying(t, listenOnly),
		"nothing after hello": gatewayPlaying(t, func(c *websocket.Conn) { hello(c, 45*time.Second); listenOnly(c) }),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			sess := sessionOn(t, address, 300*time.Millisecond)
			opened := make(chan error, 1)
			go func() { opened <- sess.Open() }()
			select {
			case err := <-opened:
				if err == nil {
					t.Fatal("the silent gateway counts as connected")
				}
			case <-time.After(10 * time.Second):
				t.Fatal("Open still waits for the silent gateway")
			}
		})
	}
}

// The other end can be gone without a word (a router that forgot the connection, a frozen server): nothing arrives any
// more, not even the answers to the heartbeats. The connection counts as lost then.
func TestAConnectionThatFallsSilentIsLost(t *testing.T) {
	t.Parallel()
	sess := sessionOn(t, gatewayPlaying(t, func(c *websocket.Conn) {
		hello(c, 45*time.Second)
		_, _, _ = c.ReadMessage()
		_ = c.WriteMessage(websocket.TextMessage, []byte(readyEvent("one")))
		listenOnly(c)
	}), 300*time.Millisecond)
	lost := make(chan struct{}, 4)
	sess.AddHandler(func(*discordgo.Session, *discordgo.Disconnect) { lost <- struct{}{} })
	if err := sess.Open(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sess.Close() })
	select {
	case <-lost:
	case <-time.After(10 * time.Second):
		t.Fatal("a connection nothing arrives on any more still counts as up")
	}
}

// The other end may still hear the bot when nothing arrives from it any more. A goodbye would end the session there, and
// what people wrote meanwhile would not be sent again: the connection is cut, and the next one goes on with the session.
func TestASilentConnectionIsLeftWithoutAGoodbye(t *testing.T) {
	t.Parallel()
	type visit struct {
		op    int
		ended error
	}
	visits := make(chan visit, 4)
	sess := sessionOn(t, gatewayPlaying(t, func(c *websocket.Conn) {
		hello(c, 45*time.Second)
		var first struct {
			Op int `json:"op"`
		}
		_ = c.ReadJSON(&first)
		_ = c.WriteMessage(websocket.TextMessage, []byte(readyEvent("one")))
		var err error
		for err == nil {
			_, _, err = c.ReadMessage()
		}
		visits <- visit{first.Op, err}
	}), 300*time.Millisecond)
	for i, op := range []int{2, 6} { // identify, resume
		if err := sess.Open(); err != nil {
			t.Fatal(err)
		}
		select {
		case v := <-visits:
			if v.op != op {
				t.Errorf("connection %d began with op %d, want %d", i+1, v.op, op)
			}
			if websocket.IsCloseError(v.ended, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
				t.Errorf("connection %d ended with %v", i+1, v.ended)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the silent connection is still open")
		}
		testutil.WaitFor(t, 10*time.Second, "the session to let go of the connection", func() bool {
			sess.RLock()
			defer sess.RUnlock()
			return !sess.DataReady
		})
	}
}

// On a quiet server the answers to the heartbeats are all that arrives. They are enough.
func TestAConnectionWithOnlyHeartbeatsStays(t *testing.T) {
	t.Parallel()
	const interval, silence = 100 * time.Millisecond, time.Second
	var beats, lost atomic.Int32
	sess := sessionOn(t, gatewayPlaying(t, func(c *websocket.Conn) {
		hello(c, interval)
		_, _, _ = c.ReadMessage()
		_ = c.WriteMessage(websocket.TextMessage, []byte(readyEvent("one")))
		for {
			if _, _, err := c.ReadMessage(); err != nil {
				return
			}
			beats.Add(1)
			if c.WriteMessage(websocket.TextMessage, []byte(`{"op":11}`)) != nil {
				return
			}
		}
	}), silence)
	sess.AddHandler(func(*discordgo.Session, *discordgo.Disconnect) { lost.Add(1) })
	if err := sess.Open(); err != nil {
		t.Fatal(err)
	}
	up := time.Now()
	testutil.WaitFor(t, 20*time.Second, "heartbeats for three times the limit", func() bool {
		return lost.Load() > 0 || time.Since(up) > 3*silence && beats.Load() > 10
	})
	if lost.Load() > 0 {
		t.Fatalf("the quiet connection was cut after %v and %d heartbeats", time.Since(up), beats.Load())
	}
	_ = sess.Close()
}

// The gateway's limits are its own: the library's dialer is shared by everything in the process.
func TestTheGatewayHasItsOwnDialer(t *testing.T) {
	g, _ := gatewayWithFakeDiscord(t)
	g.registerHandlers(g.sess)
	if g.sess.Dialer == websocket.DefaultDialer || g.sess.Dialer.HandshakeTimeout != gatewayHandshake {
		t.Fatalf("the session dials with %+v", g.sess.Dialer)
	}
	if websocket.DefaultDialer.HandshakeTimeout != 45*time.Second || websocket.DefaultDialer.NetDialContext != nil {
		t.Fatalf("the shared dialer was changed: %+v", websocket.DefaultDialer)
	}
}
