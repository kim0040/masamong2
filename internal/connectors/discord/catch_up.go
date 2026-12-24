package discord

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"

	"masamong/internal/application"
	"masamong/internal/crash"
	"masamong/internal/errclass"
	"masamong/internal/memory/store"
)

// guildSettle is how long a new session waits before it reads missed messages back: the guild state fills in first.
const guildSettle = 5 * time.Second

// gatewaySession is which session delivers the messages (application.DiscordSession). It changes on the event loop,
// in the order things happen: the handlers run in goroutines of their own, and what they do about a lost connection
// takes a while.
type gatewaySession struct {
	mu          sync.Mutex
	since, lost time.Time
	noted       chan struct{} // closed when the newest note has ended (Gateway.note); nil when there was none
}

// begin is READY: a new session delivers every message from now on, and none that was posted before. It returns the
// loss of a session that ended without a lost connection, when Discord declared it invalid: nobody noted that one.
func (s *gatewaySession) begin(at time.Time) (lost time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.since.IsZero() && s.lost.IsZero() {
		lost = at.Add(-time.Nanosecond)
	}
	s.since, s.lost = at, time.Time{}
	return lost
}

// drop is a lost connection. It returns when messages stopped coming in: a connection lost again before the session
// was back adds to the same loss.
func (s *gatewaySession) drop(at time.Time) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lost.IsZero() {
		s.lost = at
	}
	return s.lost
}

// resume is RESUMED: the session goes on, and Discord has sent everything since the loss, which it returns.
func (s *gatewaySession) resume() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	lost := s.lost
	s.lost = time.Time{}
	return lost
}

// settled waits until everything noted so far about the session is written, or ctx ends.
func (s *gatewaySession) settled(ctx context.Context) bool {
	s.mu.Lock()
	noted := s.noted
	s.mu.Unlock()
	return waitNoted(ctx, noted)
}

func waitNoted(ctx context.Context, noted <-chan struct{}) bool {
	if noted == nil {
		return true
	}
	select {
	case <-noted:
		return true
	case <-ctx.Done():
		return false
	}
}

// note writes something down about the session in the background, once everything noted before it is written: what a
// resumed session takes back is the loss before it, never the next one. The event loop calls it and does not wait. At
// shutdown nothing more is noted.
func (g *Gateway) note(write func(ctx context.Context)) {
	ctx, ok := g.beginWork()
	if !ok {
		return
	}
	written := make(chan struct{})
	g.session.mu.Lock()
	before := g.session.noted
	g.session.noted = written
	g.session.mu.Unlock()
	go func() {
		defer g.inflight.Done()
		defer close(written)
		defer crash.Recover(g.log, "discord session note")
		if waitNoted(ctx, before) {
			write(ctx)
		}
	}()
}

// lossNoted lets a live message wait until the losses before its session are noted. Where the catch-up reads on from is
// the newest message stored at the loss, and a live message that is stored first can pass for it: the clocks that tell
// them apart are Discord's and this computer's. The wait is over at once unless a connection was lost just now.
func (g *Gateway) lossNoted() {
	ctx, cancel := context.WithTimeout(g.runCtx(), store.ChangeWait)
	defer cancel()
	g.session.settled(ctx)
}

// Session implements application.DiscordSession.
func (g *Gateway) Session() (since, lost time.Time) {
	g.session.mu.Lock()
	defer g.session.mu.Unlock()
	return g.session.since, g.session.lost
}

func (g *Gateway) sessionBegun(s *discordgo.Session, r *discordgo.Ready) {
	defer crash.Recover(g.log, "discord ready")
	if lost := g.session.begin(time.Now()); !lost.IsZero() {
		g.note(func(ctx context.Context) { g.svc.MarkDiscordGap(ctx, lost) })
	}
	id, name := r.User.ID, r.User.Username
	g.botID.Store(&id)
	g.botName.Store(&name)
	g.noteConnected()
	go g.onReady(s, r)
}

// connectionLost notes, before the next session can deliver anything, from where every channel may miss messages, and
// has the connection brought back. At shutdown neither happens (no work is taken on): the next start does it.
func (g *Gateway) connectionLost(s *discordgo.Session, d *discordgo.Disconnect) {
	lost := g.session.drop(time.Now())
	g.connected.Store(false)
	go g.onDisconnect(s, d)
	g.note(func(ctx context.Context) { g.svc.MarkDiscordGap(ctx, lost) })
	g.keepConnected(lost, nil)
}

func (g *Gateway) sessionResumed(s *discordgo.Session, r *discordgo.Resumed) {
	lost := g.session.resume()
	g.noteConnected()
	go g.onResumed(s, r)
	g.note(func(ctx context.Context) { g.svc.DiscordResumed(ctx, lost) })
}

// historyFailure is a refused history request with its class, for the application's log.
type historyFailure struct {
	error
	class errclass.Class
}

func (e historyFailure) Unwrap() error            { return e.error }
func (e historyFailure) ErrClass() errclass.Class { return e.class }

// historyError classifies a refused history request, and tells a channel Discord no longer has from one the bot
// cannot read now.
func historyError(err error) error {
	var rest *discordgo.RESTError
	if errors.As(err, &rest) && rest != nil && rest.Message != nil && rest.Message.Code == codeUnknownChannel {
		return fmt.Errorf("%w: %w", application.ErrChannelGone, err)
	}
	return historyFailure{err, classifyREST(err)}
}
