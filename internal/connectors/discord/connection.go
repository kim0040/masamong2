package discord

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/gorilla/websocket"

	"masamong/internal/application"
	"masamong/internal/crash"
)

const (
	// connectionHolds is how long a connection has to last until it counts as back. One that ends sooner belongs to the
	// same outage, and the waits between the attempts go on growing.
	connectionHolds = time.Minute
	// sessionRetryMax is the longest wait after a connection that Discord took and ended again: each of them may cost a new
	// session, and a bot that starts more than 1,000 in a day loses its token. With one wait of one to two minutes for each
	// of them there are fewer, whatever happens in between.
	sessionRetryMax = 2 * time.Minute
	// refusalAnswer is how long Discord may take to say whether it refuses the bot.
	refusalAnswer = 10 * time.Second
	// messageContentOn are the application flags of a bot whose Message Content intent is switched on in the Developer
	// Portal: the first for a bot in 100 or more servers, the second for the others.
	messageContentOn = 1<<18 | 1<<19
)

// errNotHeld is what the doctor says while Discord ends each connection soon after it was opened.
var errNotHeld = errors.New("discord: the connection ended again soon after it was opened")

// connection is who keeps the gateway connected: one goroutine at a time, which opens the connection and stays with it
// until it holds. DiscordGo's own way back doubles its waits up to ten minutes, so the bot stayed away long after
// Discord was back.
type connection struct {
	mu      sync.Mutex
	lost    chan struct{}      // tells the goroutine that the connection was lost (again); nil when none runs
	cancel  context.CancelFunc // ends the goroutine
	refused bool               // Discord refused the bot for good
	back    time.Time          // when the newest session began or went on
	holdFor time.Duration      // tests; zero = connectionHolds
	// lookEvery is how often watchSession looks, stopFor how long it waits at the end. Tests; zero = stuckLook, stuckStop.
	lookEvery, stopFor time.Duration
}

// sessionAt is when the newest session began or went on.
func (c *connection) sessionAt() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.back
}

// tries are the attempts to connect since the connection was lost.
type tries struct {
	n     int
	began time.Time     // when the last one began
	wait  time.Duration // the most the next one waits; 0 = it does not wait
	taken time.Duration // the longest wait there was after a connection that Discord had taken
	err   error         // why the last one failed; nil before the first
}

// failed notes why the last attempt was not enough and doubles the next wait. taken says that Discord had taken the
// connection. An attempt it refuses in between does not make the wait after the next one it takes any shorter.
func (t *tries) failed(err error, taken bool) {
	t.err = err
	if !taken {
		t.wait = min(max(2*t.wait, startupRetryInitial), startupRetryMax)
		return
	}
	t.taken = min(2*max(t.wait, t.taken, startupRetryInitial/2), sessionRetryMax)
	t.wait = t.taken
}

// startConnect begins the first connection attempt in the background. The attempt is counted, so
// shutdown waits for a handshake in progress before the database closes, and doctor reports
// "connecting" instead of a disconnect until the first attempt has an outcome.
func (g *Gateway) startConnect() {
	g.setStartupStatus(application.DiscordStartupStatus{Connecting: true})
	lost := g.session.drop(time.Now())
	g.keepConnected(lost, func(ctx context.Context) {
		// before the connection opens: after it, the newest stored message may be a live one
		g.svc.MarkDiscordGap(ctx, lost)
		// and nobody may be answered from a message whose edit or deletion was put aside at the last stop
		g.recon.awaitFirstPass(ctx)
	})
}

// keepConnected brings the connection up in the background and stays until it holds. The event loop calls it for every
// lost connection and does not wait: a connection that is lost while the goroutine runs is that goroutine's business,
// so there is never more than one attempt at a time. since is when the bot's absence began. before runs ahead of the
// first connection, whose first attempt does not wait. Nothing starts while the bot stops.
func (g *Gateway) keepConnected(since time.Time, before func(ctx context.Context)) {
	if g.open == nil {
		return // a gateway without a connection of its own (tests)
	}
	c := &g.conn
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.refused {
		return // DiscordGo can report the end of one connection twice, and the second report comes after that
	}
	if c.lost != nil {
		select {
		case c.lost <- struct{}{}:
		default: // the goroutine has not looked at the last one yet
		}
		return
	}
	work, ok := g.beginWork()
	if !ok {
		return
	}
	ctx, cancel := context.WithCancel(g.runCtx())
	lost := make(chan struct{}, 1)
	c.lost, c.cancel = lost, cancel
	leave := sync.OnceFunc(g.inflight.Done)
	if g.sess != nil {
		go g.watchSession(ctx, leave)
	}
	go func() {
		defer leave()
		defer cancel()
		defer c.done(lost)
		defer crash.Recover(g.log, "discord connection")
		t := tries{wait: startupRetryInitial}
		if before != nil {
			t.wait = 0
			before(work)
		}
		for g.connect(ctx, lost, &t) {
			if g.holds(ctx, lost) {
				g.noteOutage(since)
				return
			}
			if c.sessionAt().Before(t.began) {
				// No session came. When the old one had ended, DiscordGo has asked for a new one on the open connection,
				// and it does not tell why Discord closed that.
				if refused := g.refusal(ctx); refused != nil {
					g.giveUp(&t, refused)
					return
				}
			}
			t.failed(errNotHeld, true)
		}
	}()
}

// done is the end of the goroutine that lost belongs to: the next lost connection starts another one.
func (c *connection) done(lost chan struct{}) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lost == lost {
		c.lost = nil
	}
}

// halt ends the waits of the goroutine, if one runs: the bot stops. An attempt that is under way ends by itself.
func (c *connection) halt() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cancel != nil {
		c.cancel()
	}
}

// connect opens the connection and tries again until it is open. It returns false when ctx ended, or when Discord
// refused for good. DiscordGo keeps the session's ID and its place in it, so a session that can go on does.
func (g *Gateway) connect(ctx context.Context, lost <-chan struct{}, t *tries) bool {
	for g.waitForTry(ctx, t) {
		select {
		case <-lost: // what was lost until now is what this attempt brings back
		default:
		}
		t.n++
		t.began = time.Now()
		err := g.open()
		if err == nil {
			if ctx.Err() != nil {
				g.closeSession()
				return false
			}
			// READY may land just before or just after Open returns; whichever comes second clears it
			g.startupMu.Lock()
			g.startup = application.DiscordStartupStatus{Attempts: t.n, Connecting: !g.connected.Load()}
			g.startupMu.Unlock()
			g.svc.DiscordChanged()
			return true
		}
		if errors.Is(err, discordgo.ErrWSAlreadyOpen) {
			// The loss was reported late, after the connection was back. What was said on it until then is not known
			// any more: it ends, and its session goes on with the next one.
			g.closeConnection()
		}
		err = fmt.Errorf("discord open: %w", redactToken(err, g.token))
		if refused := g.refusedForGood(ctx, err); refused != nil {
			g.giveUp(t, refused)
			return false
		}
		// After Discord's hello the connection was taken. On a clock that ticks slowly (Windows) both can have the same time.
		t.failed(err, !lastAck(g.sess).Before(t.began))
	}
	return false
}

// waitForTry waits before the next attempt, if there is something to wait for, and says so to the doctor. It returns
// false when ctx ends first.
func (g *Gateway) waitForTry(ctx context.Context, t *tries) bool {
	if t.wait == 0 {
		return ctx.Err() == nil
	}
	jitter, pause := g.retryJitter, g.retryWait
	if jitter == nil {
		jitter = jittered
	}
	if pause == nil {
		pause = waitContext
	}
	wait := max(jitter(t.wait), startupRetryInitial)
	status := application.DiscordStartupStatus{Attempts: t.n, Connecting: t.err == nil}
	if t.err != nil {
		next := time.Now().Add(wait).UTC().Format(time.RFC3339Nano)
		status.LastError, status.NextRetry = t.err.Error(), next
		if t.n <= 10 || t.n%20 == 0 { // in a long outage one line about every eight minutes is enough
			g.log.Warn("discord: gateway open failed; retrying", "attempt", t.n, "next_retry", next, "err", t.err)
		}
	}
	g.setStartupStatus(status)
	if pause(ctx, wait) {
		return true
	}
	status.NextRetry = ""
	g.setStartupStatus(status)
	return false
}

// refusedForGood returns why trying again is no use, or nil: what permanentOpenError says, with one exception. A 401 or 403
// in place of the gateway's address can be about the token, which goes along with that request. But once a session has
// begun, it can as well come from something in between (the login page of a network, a proxy), so Discord is asked about the
// bot itself.
func (g *Gateway) refusedForGood(ctx context.Context, err error) error {
	if !permanentOpenError(err) {
		return nil
	}
	var rest *discordgo.RESTError
	if since, _ := g.Session(); since.IsZero() || !errors.As(err, &rest) {
		return err
	}
	return g.refusal(ctx)
}

// refusal asks Discord whether it refuses the bot, and returns that as its gateway would say it: the token is not valid any
// more, or the Message Content intent is switched off in the Developer Portal. It is nil when Discord does not say so. A
// login page or a proxy in between can say "unauthorized", too; that counts only in Discord's own words.
func (g *Gateway) refusal(ctx context.Context) error {
	if g.sess == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, refusalAnswer)
	defer cancel()
	endpoint := discordgo.EndpointApplication("@me")
	body, err := g.sess.RequestWithBucketID(http.MethodGet, endpoint, nil, endpoint, discordgo.WithContext(ctx), discordgo.WithRetryOnRatelimit(false))
	var rest *discordgo.RESTError
	if errors.As(err, &rest) && rest.Response.StatusCode == http.StatusUnauthorized && rest.Message != nil && rest.Message.Message == "401: Unauthorized" {
		return fmt.Errorf("discord open: %w", redactToken(err, g.token))
	}
	var app struct {
		Flags *int `json:"flags"`
	}
	if err != nil || json.Unmarshal(body, &app) != nil || app.Flags == nil || *app.Flags&messageContentOn != 0 || g.sess.Identify.Intents&discordgo.IntentMessageContent == 0 {
		return nil
	}
	return fmt.Errorf("discord open: %w", &websocket.CloseError{Code: 4014, Text: "Disallowed intent(s)."})
}

// giveUp leaves the bot disconnected and tells the doctor why: Discord refuses it, and trying again does not change that.
func (g *Gateway) giveUp(t *tries, err error) {
	g.conn.mu.Lock()
	g.conn.refused = true
	g.conn.mu.Unlock()
	what, _ := refusedWhat(err)
	g.setStartupStatus(application.DiscordStartupStatus{Attempts: t.n, LastError: err.Error(), Refused: what})
	g.log.Error("discord: the gateway refused the bot; not trying again", "attempt", t.n, "err", err)
}

// holds waits until the connection has lasted long enough to count as back, or the bot stops. It returns false when the
// connection was lost before. An open connection on which Discord has not begun a session by then is ended as well.
func (g *Gateway) holds(ctx context.Context, lost <-chan struct{}) bool {
	c := &g.conn
	long := time.NewTimer(durationOr(c.holdFor, connectionHolds))
	defer long.Stop()
	select {
	case <-lost:
		return false
	case <-ctx.Done():
	case <-long.C:
		if !g.connected.Load() {
			g.closeConnection()
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	select {
	case <-lost:
		return false
	default:
		c.lost = nil // from here on a lost connection starts the next goroutine
		return true
	}
}

// noteOutage writes down that the bot was away since then, now that it is back.
func (g *Gateway) noteOutage(since time.Time) {
	if !g.connected.Load() {
		return
	}
	back := g.conn.sessionAt()
	// the time that passed is what counts: a clock that was set right meanwhile (at the start of a small board) is no outage
	g.svc.NoteDiscordOutage(back.Add(-back.Sub(since)), back)
}

// closeSession ends the connection for good, and Discord ends the session with it.
func (g *Gateway) closeSession() {
	if g.sess != nil {
		_ = g.sess.Close()
	}
}

// closeConnection makes room for the next connection. With this close code Discord keeps the session for it.
func (g *Gateway) closeConnection() {
	if g.sess != nil {
		_ = g.sess.CloseWithCode(websocket.CloseServiceRestart)
	}
}
