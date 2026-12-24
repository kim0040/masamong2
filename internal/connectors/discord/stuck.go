package discord

import (
	"context"
	"time"

	"masamong/internal/crash"
)

const (
	// The session is looked at so often, and is stuck when so many looks in a row find it held: after ten minutes. An
	// attempt to connect that ends by itself holds it for a few minutes at most (gatewayDialer).
	stuckLook  = time.Minute
	stuckLooks = 10
	// stuckStop is how long the bot, when it stops, waits for an attempt to connect that is under way.
	stuckStop = 5 * time.Second
)

// watchSession has the service restarted when DiscordGo does not give its session back. It holds the session's lock while
// it opens a connection, and when the first thing Discord says there is "reconnect", it waits for that same lock (v0.29.0):
// from then on nothing in this process can open or close a connection. An attempt that fails gives the lock back.
// leave ends the wait for the attempt when the bot stops: this one never comes back. It returns soon after ctx ends.
func (g *Gateway) watchSession(ctx context.Context, leave func()) {
	defer crash.Recover(g.log, "discord session watch")
	free := make(chan struct{}, 1)
	look := func() {
		g.sess.RLock() // whoever holds the lock hands it on to those who wait before anybody can take it again
		defer g.sess.RUnlock()
		free <- struct{}{}
	}
	go look()
	for held := 0; waitContext(ctx, durationOr(g.conn.lookEvery, stuckLook)); {
		select {
		case <-free:
			held = 0
			go look()
		default:
			if held++; held%stuckLooks == 0 {
				leave()
				g.svc.RestartStuckDiscord()
			}
		}
	}
	// The bot stops, and the session may be stuck already although nobody has noticed it yet.
	select {
	case <-free: // that was so at the last look
		go look()
	default:
	}
	select {
	case <-free:
	case <-time.After(durationOr(g.conn.stopFor, stuckStop)):
		leave()
	}
}
