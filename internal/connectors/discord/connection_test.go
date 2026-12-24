package discord

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/gorilla/websocket"

	"masamong/internal/application"
	"masamong/internal/testutil"
)

// localGateway is Discord's gateway on this machine. It begins the session "one" for whoever identifies, goes on with
// it for whoever resumes, and answers heartbeats. A session whose connection the bot closed with the codes for "done" is
// over, as at Discord. A test takes the gateway down, cuts connections or has it end each one.
type localGateway struct {
	url string

	mu       sync.Mutex
	refuse   int               // how many of the next connections are refused
	end      map[string]string // what is sent instead of READY and RESUMED: a packet, or "close <code>"
	conns    []*websocket.Conn
	sessions []string // each identify and each "resume <session> <sequence>" that came
	over     bool     // the session cannot be resumed any more
}

const (
	// invalidSession is what Discord answers who resumes a session that is over; DiscordGo then identifies.
	invalidSession = `{"op":9,"d":false}`
	// unauthorizedBody is what Discord's API says to a token that is not valid.
	unauthorizedBody = `{"message": "401: Unauthorized", "code": 0}`
)

func startLocalGateway(t *testing.T, fake *fakeDiscord) *localGateway {
	t.Helper()
	gw := &localGateway{end: map[string]string{}}
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gw.mu.Lock()
		down := gw.refuse > 0
		if down {
			gw.refuse--
		}
		gw.mu.Unlock()
		if down {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		gw.serve(c)
	}))
	t.Cleanup(srv.Close)
	gw.url = "ws" + strings.TrimPrefix(srv.URL, "http")
	fake.setResponse("/gateway", http.StatusOK, `{"url":"`+gw.url+`"}`)
	return gw
}

func (gw *localGateway) serve(c *websocket.Conn) {
	hello(c, 45*time.Second)
	for {
		var p struct {
			Op int             `json:"op"`
			D  json.RawMessage `json:"d"`
		}
		if err := c.ReadJSON(&p); err != nil {
			if websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
				gw.mu.Lock()
				gw.over = true
				gw.mu.Unlock()
			}
			return
		}
		switch p.Op {
		case 1:
			if c.WriteMessage(websocket.TextMessage, []byte(`{"op":11}`)) != nil {
				return
			}
		case 2, 6:
			if !gw.begin(c, p.Op, p.D) {
				return
			}
		}
	}
}

// begin answers an identify (2) or a resume (6). It returns false when that was the end of the connection.
func (gw *localGateway) begin(c *websocket.Conn, op int, data []byte) bool {
	began, answer := "identify", readyEvent("one")
	gw.mu.Lock()
	if op == 6 {
		var d struct {
			Session  string `json:"session_id"`
			Sequence int    `json:"seq"`
		}
		_ = json.Unmarshal(data, &d)
		began, answer = fmt.Sprintf("resume %s %d", d.Session, d.Sequence), dispatchEvent(d.Sequence+1, "RESUMED", `{}`)
		if gw.over {
			answer = invalidSession
		}
	} else {
		gw.over = false
	}
	gw.conns = append(gw.conns, c)
	gw.sessions = append(gw.sessions, began)
	if instead, ok := gw.end[strings.Fields(began)[0]]; ok {
		answer = instead
	}
	gw.mu.Unlock()
	if code, ok := strings.CutPrefix(answer, "close "); ok {
		var n int
		_, _ = fmt.Sscan(code, &n)
		_ = c.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(n, "ended"), time.Now().Add(time.Second))
		return false
	}
	for _, packet := range strings.Split(answer, "\n") {
		if packet == "cut" || c.WriteMessage(websocket.TextMessage, []byte(packet)) != nil {
			return false
		}
	}
	return true
}

// goDown refuses the next n connections and cuts the ones that are open.
func (gw *localGateway) goDown(n int) {
	gw.mu.Lock()
	defer gw.mu.Unlock()
	gw.refuse = n
	for _, c := range gw.conns {
		_ = c.Close()
	}
	gw.conns = nil
}

// answer sends packet to whoever begins with identify or resume, instead of READY or RESUMED ("" = as usual again).
func (gw *localGateway) answer(begins, packet string) {
	gw.mu.Lock()
	defer gw.mu.Unlock()
	if gw.end[begins] = packet; packet == "" {
		delete(gw.end, begins)
	}
}

func (gw *localGateway) began() []string {
	gw.mu.Lock()
	defer gw.mu.Unlock()
	return slices.Clone(gw.sessions)
}

// waits is how long a gateway would have waited before each attempt. It waits a moment only, but it does wait: DiscordGo
// may still be ending the lost connection, and it ends whatever connection there is by then.
type waits struct {
	mu   sync.Mutex
	took []time.Duration
	stop int                                             // the wait with this number ends the attempts (0 = none does)
	own  func(ctx context.Context, d time.Duration) bool // what a test does instead of the short wait
}

func (w *waits) next(ctx context.Context, d time.Duration) bool {
	w.mu.Lock()
	if w.stop > 0 && len(w.took) >= w.stop {
		w.mu.Unlock()
		return false
	}
	w.took = append(w.took, d)
	own := w.own
	w.mu.Unlock()
	if own != nil {
		return own(ctx, d)
	}
	return waitContext(ctx, 300*time.Millisecond)
}

// instead makes the waits that begin from now on do what a test wants.
func (w *waits) instead(own func(ctx context.Context, d time.Duration) bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.own = own
}

func (w *waits) seconds() []float64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []float64
	for _, d := range w.took {
		out = append(out, d.Seconds())
	}
	return out
}

// reconnectingGateway is a gateway with a real session on a local Discord. A connection counts as back after holds.
func reconnectingGateway(t *testing.T, holds time.Duration) (*Gateway, *localGateway, *fakeDiscord, *waits) {
	t.Helper()
	g, fake := privateCardGateway(t)
	g.registerHandlers(g.sess)
	g.open, g.token = g.sess.Open, "test"
	w := &waits{}
	g.retryWait, g.retryJitter = w.next, func(d time.Duration) time.Duration { return d }
	g.conn.holdFor = holds
	gw := startLocalGateway(t, fake)
	t.Cleanup(func() {
		if !g.Wait(20 * time.Second) {
			t.Error("the gateway did not stop")
		}
	})
	return g, gw, fake, w
}

func connectAndWait(t *testing.T, g *Gateway) {
	t.Helper()
	g.startConnect()
	testutil.WaitFor(t, 20*time.Second, "the first connection", g.Connected)
}

func outagesNoted(t *testing.T, svc *application.Service) []application.DiscordOutage {
	t.Helper()
	var raw string
	if err := svc.Store.Reader().QueryRow(`SELECT COALESCE((SELECT v FROM admin_state WHERE k='discord:outages'),'[]')`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var out []application.DiscordOutage
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// Discord is gone for a while and refuses the first attempts. DiscordGo doubled its own waits up to ten minutes; the
// gateway tries again after half a minute at most, and goes on with its session, so nothing is missed.
func TestALostConnectionIsBroughtBackAndResumed(t *testing.T) {
	t.Parallel()
	g, gw, _, w := reconnectingGateway(t, time.Hour)
	connectAndWait(t, g)
	gw.goDown(5)
	testutil.WaitFor(t, 30*time.Second, "the connection to be back", func() bool { return g.Connected() && len(gw.began()) == 2 })
	if got, want := w.seconds(), []float64{1, 2, 4, 8, 16, 30}; !slices.Equal(got, want) {
		t.Errorf("waited %v seconds, want %v", got, want)
	}
	if began := gw.began(); !slices.Equal(began, []string{"identify", "resume one 1"}) {
		t.Errorf("the sessions began with %v", began)
	}
	if s := g.StartupStatus(); s.LastError != "" || s.NextRetry != "" || s.Connecting {
		t.Errorf("connected again, but the status says %+v", s)
	}
}

// While the attempts fail the doctor says why and when the next one comes, as at the first connection.
func TestTheStatusOfALostConnection(t *testing.T) {
	t.Parallel()
	g, gw, _, w := reconnectingGateway(t, 10*time.Millisecond)
	connectAndWait(t, g)
	testutil.WaitFor(t, 5*time.Second, "the connection to hold", func() bool { return !g.conn.busy() })
	first, second := make(chan struct{}), make(chan struct{})
	w.instead(func(ctx context.Context, d time.Duration) bool {
		switch d {
		case time.Second:
			close(first)
			return waitContext(ctx, 300*time.Millisecond)
		case 2 * time.Second:
			close(second)
		}
		return waitContext(ctx, time.Hour)
	})
	gw.goDown(100)
	<-first
	if s := g.StartupStatus(); !s.Connecting || s.Attempts != 0 || s.LastError != "" {
		t.Errorf("before the first attempt the status is %+v", s)
	}
	<-second
	if s := g.StartupStatus(); s.Connecting || s.Attempts != 1 || s.NextRetry == "" || !strings.Contains(s.LastError, "bad handshake") {
		t.Errorf("after a refused attempt the status is %+v", s)
	}
}

// Discord takes a bot's token away when it starts more than 1,000 sessions in a day. A gateway that takes every
// connection and ends it at once must not cost more than one attempt per wait, and the waits have to grow, also when
// the session had begun for a moment.
func TestAGatewayThatEndsEachConnectionIsNotHammered(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		answer string
		tries  int
		want   []float64
	}{
		"before the session began": {"cut", 11, []float64{1, 2, 4, 8, 16, 32, 64, 120, 120, 120}},
		"right after it began":     {readyEvent("one") + "\ncut", 4, []float64{1, 2, 4}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g, gw, _, w := reconnectingGateway(t, time.Hour)
			gw.answer("identify", c.answer)
			gw.answer("resume", dispatchEvent(9, "RESUMED", `{}`)+"\ncut")
			w.stop = c.tries - 1
			g.startConnect()
			testutil.WaitFor(t, 40*time.Second, "the attempts", func() bool { return len(gw.began()) == c.tries })
			time.Sleep(200 * time.Millisecond)
			if n := len(gw.began()); n != c.tries {
				t.Errorf("%d connections for %d waits", n, c.tries-1)
			}
			if got := w.seconds(); !slices.Equal(got, c.want) {
				t.Errorf("waited %v seconds, want %v", got, c.want)
			}
		})
	}
}

// However the attempts end, in a day there are fewer than 1,000 that Discord takes and that may begin a session. The waits
// are as short here as they get on average.
func TestAttemptsStayBelowTheSessionsOfADay(t *testing.T) {
	t.Parallel()
	for name, refused := range map[string]int{"each is taken": 0, "every other one is refused": 1, "a few are refused in between": 5} {
		var day time.Duration
		n, a := 0, tries{wait: startupRetryInitial}
		wait := func() { day += a.wait * 3 / 4 }
		for wait(); day < 24*time.Hour; n++ {
			a.failed(errNotHeld, true)
			wait()
			for range refused {
				a.failed(errors.New("refused"), false)
				wait()
			}
		}
		if n >= 1000 {
			t.Errorf("%s: %d sessions in a day", name, n)
		}
	}
	var a tries
	var waits []float64
	for _, taken := range []bool{false, false, true, true, false, true, true, true, true, false, false, true} {
		a.failed(errNotHeld, taken)
		waits = append(waits, a.wait.Seconds())
	}
	if want := []float64{1, 2, 4, 8, 16, 32, 64, 120, 120, 30, 30, 120}; !slices.Equal(waits, want) {
		t.Errorf("the waits are %v seconds, want %v", waits, want)
	}
}

// A wrong token and an intent that is not allowed do not get better by trying again: the state is the one the first
// connection has for it.
func TestARefusedReconnectStops(t *testing.T) {
	t.Parallel()
	for code, what := range map[int]string{4004: application.RefusedToken, 4014: application.RefusedIntents} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			t.Parallel()
			g, gw, _, w := reconnectingGateway(t, time.Hour)
			connectAndWait(t, g)
			gw.answer("resume", fmt.Sprintf("close %d", code))
			gw.goDown(0)
			testutil.WaitFor(t, 20*time.Second, "the refusal", func() bool { return strings.Contains(g.StartupStatus().LastError, fmt.Sprint(code)) })
			testutil.WaitFor(t, 20*time.Second, "the attempts to end", func() bool { return !g.conn.busy() })
			g.keepConnected(time.Now(), nil) // DiscordGo reports the same end once more
			time.Sleep(500 * time.Millisecond)
			if s := g.StartupStatus(); s.NextRetry != "" || s.Connecting || !strings.Contains(s.LastError, fmt.Sprint(code)) || s.Refused != what {
				t.Errorf("status %+v", s)
			}
			if n, waited := len(gw.began()), w.seconds(); n != 2 || len(waited) != 1 {
				t.Errorf("%d connections, waits %v: the refusal was not the end", n, waited)
			}
		})
	}
}

// A session can end while the bot is away. DiscordGo then begins a new one on the connection it wanted to resume on, and
// keeps to itself that Discord refuses it. The attempts stop all the same, with the state of any other refusal.
func TestARefusalInsteadOfANewSessionStops(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		code, status     int
		body, says, what string
	}{
		"the intent was switched off": {4014, http.StatusOK, `{"id":"1","flags":0}`, "4014", application.RefusedIntents},
		"the token was reset":         {4004, http.StatusUnauthorized, unauthorizedBody, "401", application.RefusedToken},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g, gw, fake, w := reconnectingGateway(t, time.Hour)
			g.sess.Identify.Intents |= discordgo.IntentMessageContent
			connectAndWait(t, g)
			fake.setResponse("/applications/@me", tc.status, tc.body)
			gw.answer("resume", invalidSession)
			gw.answer("identify", fmt.Sprintf("close %d", tc.code))
			gw.goDown(0)
			testutil.WaitFor(t, 20*time.Second, "the refusal", func() bool { return strings.Contains(g.StartupStatus().LastError, tc.says) })
			time.Sleep(500 * time.Millisecond)
			if s := g.StartupStatus(); s.NextRetry != "" || s.Connecting || s.Attempts != 2 || !strings.Contains(s.LastError, tc.says) || s.Refused != tc.what {
				t.Errorf("status %+v", s)
			}
			if began, waited := gw.began(), w.seconds(); !slices.Equal(began, []string{"identify", "resume one 1", "identify"}) || len(waited) != 1 {
				t.Errorf("the sessions began with %v, waits %v: the refusal was not the end", began, waited)
			}
		})
	}
}

// A session that does not begin is no refusal by itself: during an outage Discord ends connections for no reason of the bot's.
func TestASessionThatDoesNotBeginIsTriedAgain(t *testing.T) {
	t.Parallel()
	g, gw, fake, w := reconnectingGateway(t, time.Hour)
	g.sess.Identify.Intents |= discordgo.IntentMessageContent
	connectAndWait(t, g)
	fake.setResponse("/applications/@me", http.StatusOK, `{"id":"1","flags":524288}`)
	gw.answer("resume", invalidSession)
	gw.answer("identify", "close 4000")
	gw.goDown(0)
	testutil.WaitFor(t, 30*time.Second, "three attempts", func() bool { return len(gw.began()) >= 7 })
	gw.answer("identify", "")
	testutil.WaitFor(t, 30*time.Second, "the connection to be back", g.Connected)
	if got := w.seconds(); len(got) < 3 || !slices.Equal(got[:3], []float64{1, 2, 4}) {
		t.Errorf("waited %v seconds, want the waits to grow", got)
	}
}

// Only Discord's own word about the token or the intent counts, not what stands between the bot and Discord.
func TestWhatDiscordSaysAboutTheBot(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		content bool // the bot asks for the texts of messages
		status  int
		body    string
		refused string
	}{
		{"the intent is on", true, http.StatusOK, `{"flags":524288}`, ""},
		{"it is on for a bot in many servers", true, http.StatusOK, `{"flags":262144}`, ""},
		{"it is off, others are on", true, http.StatusOK, `{"flags":40960}`, "close 4014"},
		{"it is off, but not asked for", false, http.StatusOK, `{"flags":0}`, ""},
		{"not a word about intents", true, http.StatusOK, `{"id":"1"}`, ""},
		{"no JSON", true, http.StatusOK, `<html>`, ""},
		{"the token is not valid", true, http.StatusUnauthorized, unauthorizedBody, "401: Unauthorized"},
		{"a login page", true, http.StatusUnauthorized, `<html>`, ""},
		{"a proxy", true, http.StatusUnauthorized, `{"message":"sign in"}`, ""},
		{"a proxy that forbids it", true, http.StatusForbidden, `{"message":"blocked"}`, ""},
		{"Discord is down", true, http.StatusServiceUnavailable, `{"message":"down"}`, ""},
	} {
		g, fake := privateCardGateway(t)
		if tc.content {
			g.sess.Identify.Intents |= discordgo.IntentMessageContent
		} else {
			g.sess.Identify.Intents &^= discordgo.IntentMessageContent
		}
		fake.setResponse("/applications/@me", tc.status, tc.body)
		err := g.refusal(context.Background())
		if (err != nil) != (tc.refused != "") || err != nil && (!strings.Contains(err.Error(), tc.refused) || !permanentOpenError(err)) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.refused)
		}
	}
	stopped, stop := context.WithCancel(context.Background())
	stop()
	g, _ := privateCardGateway(t)
	if err := g.refusal(stopped); err != nil {
		t.Errorf("the bot stops: %v", err)
	}
}

// Once the bot was connected, a "forbidden" or "unauthorized" in place of the gateway's address can come from something in
// between (the login page of a network, a proxy), and says nothing about this bot.
func TestAForbiddenAddressIsAskedForAgain(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		status     int
		body       string
		everywhere bool // it answers every request
	}{
		"forbidden":    {http.StatusForbidden, `{"message":"blocked"}`, true},
		"a login page": {http.StatusUnauthorized, `<html>`, true},
		"unauthorized, while Discord knows the token": {http.StatusUnauthorized, unauthorizedBody, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g, gw, fake, w := reconnectingGateway(t, time.Hour)
			connectAndWait(t, g)
			if tc.everywhere {
				fake.setResponse("/applications/@me", tc.status, tc.body)
			}
			fake.setResponse("/gateway", tc.status, tc.body)
			gw.goDown(1)
			testutil.WaitFor(t, 20*time.Second, "some attempts without an address", func() bool { return len(w.seconds()) > 3 })
			fake.setResponse("/gateway", http.StatusOK, `{"url":"`+gw.url+`"}`)
			testutil.WaitFor(t, 20*time.Second, "the connection to be back", g.Connected)
		})
	}
}

// The request for the gateway's address carries the token, so Discord can refuse one that was reset right there. When it
// says the same about the bot itself, the attempts stop.
func TestATokenRefusedWithTheAddressStops(t *testing.T) {
	t.Parallel()
	g, gw, fake, w := reconnectingGateway(t, time.Hour)
	connectAndWait(t, g)
	fake.setResponse("/applications/@me", http.StatusUnauthorized, unauthorizedBody)
	fake.setResponse("/gateway", http.StatusUnauthorized, unauthorizedBody)
	gw.goDown(1) // a failed connection makes DiscordGo ask for the address again
	testutil.WaitFor(t, 20*time.Second, "the refusal", func() bool { return strings.Contains(g.StartupStatus().LastError, "401: Unauthorized") })
	time.Sleep(500 * time.Millisecond)
	if s := g.StartupStatus(); s.NextRetry != "" || s.Connecting || s.Attempts != 3 { // the first connection counts, too
		t.Errorf("status %+v", s)
	}
	if began, waited := gw.began(), w.seconds(); len(began) != 1 || len(waited) != 2 {
		t.Errorf("the sessions began with %v, waits %v: the refusal was not the end", began, waited)
	}
}

// Closing the session reports a lost connection even when there was none any more, so one loss can be reported twice.
func TestTwoReportsOfALossStartOneAttempt(t *testing.T) {
	t.Parallel()
	g, _ := privateCardGateway(t)
	waiting, release := make(chan struct{}, 4), make(chan struct{})
	g.retryWait = func(context.Context, time.Duration) bool { waiting <- struct{}{}; <-release; return true }
	var opened, open atomic.Int32
	g.open = func() error {
		opened.Add(1)
		if open.Add(1) > 1 {
			t.Error("two attempts at once")
		}
		defer open.Add(-1)
		g.sessionResumed(g.sess, &discordgo.Resumed{})
		return nil
	}
	g.conn.holdFor = 10 * time.Millisecond
	g.connectionLost(g.sess, &discordgo.Disconnect{})
	g.connectionLost(g.sess, &discordgo.Disconnect{})
	<-waiting
	g.connectionLost(g.sess, &discordgo.Disconnect{})
	close(release)
	testutil.WaitFor(t, 10*time.Second, "the connection", g.Connected)
	time.Sleep(200 * time.Millisecond)
	if n := opened.Load(); n != 1 || len(waiting) != 0 {
		t.Errorf("%d attempts, %d more waiting", n, len(waiting))
	}
	if !g.Wait(5 * time.Second) {
		t.Error("something still runs")
	}
}

// The report of a loss can come late, when the connection is back already. What the new connection has said until then
// is unknown, so it starts over and its session goes on.
func TestALateReportOfALossDoesNotLeaveTheBotDisconnected(t *testing.T) {
	t.Parallel()
	g, gw, _, _ := reconnectingGateway(t, 10*time.Millisecond)
	connectAndWait(t, g)
	testutil.WaitFor(t, 5*time.Second, "the connection to hold", func() bool { return !g.conn.busy() })
	g.connectionLost(g.sess, &discordgo.Disconnect{})
	testutil.WaitFor(t, 20*time.Second, "the bot to be connected", g.Connected)
	if began := gw.began(); !slices.Equal(began, []string{"identify", "resume one 1"}) {
		t.Errorf("the sessions began with %v", began)
	}
}

// Nothing is connected again once the bot stops, and an attempt that waits does not hold the stop up.
func TestNoReconnectWhileTheBotStops(t *testing.T) {
	t.Parallel()
	g, gw, _, w := reconnectingGateway(t, time.Hour)
	connectAndWait(t, g)
	waiting := make(chan struct{})
	w.instead(func(ctx context.Context, _ time.Duration) bool {
		close(waiting)
		return waitContext(ctx, time.Hour)
	})
	gw.goDown(0)
	<-waiting
	stopped := time.Now()
	if !g.Wait(10*time.Second) || time.Since(stopped) > 5*time.Second {
		t.Errorf("the stop took %v", time.Since(stopped))
	}
	g.connectionLost(g.sess, &discordgo.Disconnect{}) // reported while the session closes
	time.Sleep(300 * time.Millisecond)
	if g.conn.busy() || len(gw.began()) != 1 {
		t.Errorf("connected again after the stop: %v", gw.began())
	}
}

// An open connection on which Discord never begins a session (it happens during its own outages) is no connection for the bot.
func TestAConnectionWithoutASessionIsTriedAgain(t *testing.T) {
	t.Parallel()
	g, gw, _, _ := reconnectingGateway(t, 300*time.Millisecond)
	gw.answer("identify", dispatchEvent(0, "NOTHING_WE_KNOW", `{}`))
	g.startConnect()
	testutil.WaitFor(t, 10*time.Second, "the first attempt", func() bool { return len(gw.began()) == 1 })
	gw.answer("identify", "")
	testutil.WaitFor(t, 20*time.Second, "a session", g.Connected)
}

// Discord may not answer a resume (it happens during its own outages, too). The connection is ended after a while, but not
// the session: the next connection goes on with it.
func TestAResumeWithoutAnAnswerKeepsTheSession(t *testing.T) {
	t.Parallel()
	g, gw, _, _ := reconnectingGateway(t, 300*time.Millisecond)
	connectAndWait(t, g)
	testutil.WaitFor(t, 5*time.Second, "the connection to hold", func() bool { return !g.conn.busy() })
	gw.answer("resume", dispatchEvent(1, "NOTHING_WE_KNOW", `{}`))
	gw.goDown(0)
	testutil.WaitFor(t, 20*time.Second, "the resume", func() bool { return len(gw.began()) == 2 })
	gw.answer("resume", "")
	testutil.WaitFor(t, 20*time.Second, "the bot to be connected", g.Connected)
	if began := gw.began(); !slices.Equal(began, []string{"identify", "resume one 1", "resume one 1"}) {
		t.Errorf("the sessions began with %v", began)
	}
}

// An outage is over once the connection holds. One that comes back for a moment only is still the same outage.
func TestAnOutageIsWrittenDownOnceItIsOver(t *testing.T) {
	t.Parallel()
	g, gw, _, _ := reconnectingGateway(t, 1500*time.Millisecond)
	connectAndWait(t, g)
	testutil.WaitFor(t, 10*time.Second, "the connection to hold", func() bool { return !g.conn.busy() })
	if noted := outagesNoted(t, g.svc); len(noted) != 0 {
		t.Fatalf("a normal start counts as an outage: %v", noted)
	}
	began := time.Now().Add(-10 * time.Minute)
	g.session.drop(began)
	gw.answer("resume", dispatchEvent(9, "RESUMED", `{}`)+"\ncut") // back for a moment
	gw.goDown(1)
	testutil.WaitFor(t, 20*time.Second, "two short connections", func() bool { return len(gw.began()) >= 3 })
	gw.answer("resume", "")
	testutil.WaitFor(t, 20*time.Second, "the outage", func() bool { return len(outagesNoted(t, g.svc)) > 0 })
	noted := outagesNoted(t, g.svc)
	if len(noted) != 1 || noted[0].From.Sub(began).Abs() > 2*time.Second || time.Since(noted[0].To) > 30*time.Second {
		t.Errorf("noted %v, want one from %v until now", noted, began)
	}
	if !g.Connected() {
		t.Error("the outage is over, but the bot is not connected")
	}
}

func TestARefusalOnlyCountsAsFinalWhenItIsAboutTheBot(t *testing.T) {
	g, fake := privateCardGateway(t)
	var blocked, closed error = &discordgo.RESTError{Response: &http.Response{StatusCode: http.StatusForbidden}}, &websocket.CloseError{Code: 4004}
	forbidden, token := fmt.Errorf("discord open: %w", blocked), fmt.Errorf("discord open: %w", closed)
	final := func(err error) bool { return g.refusedForGood(context.Background(), err) != nil }
	if !final(forbidden) || !final(token) || final(errors.New("no route to host")) {
		t.Error("the first connection judges as before")
	}
	g.session.begin(time.Now())
	if final(forbidden) || !final(token) {
		t.Error("after a session only Discord's own refusal of the bot is final")
	}
	fake.setResponse("/applications/@me", http.StatusUnauthorized, unauthorizedBody)
	if !final(forbidden) || final(errors.New("no route to host")) {
		t.Error("Discord refuses the bot itself, too")
	}
}

// busy says whether somebody is bringing the connection up or watches whether it holds.
func (c *connection) busy() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lost != nil
}
