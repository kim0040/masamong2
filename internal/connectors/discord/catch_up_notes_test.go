package discord

import (
	"context"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"

	"masamong/internal/testutil"
)

// The catch-up of a new session reads on from the marks of the losses before it, so it waits until they are written.
func TestTheCatchUpWaitsForTheNotesBeforeIt(t *testing.T) {
	t.Parallel()
	g, _, history := awayRoom(t, 3)
	g.catchUpWait = time.Millisecond
	g.session.begin(time.Now().Add(-time.Hour))
	hold := make(chan struct{})
	g.note(func(context.Context) { <-hold })
	g.connectionLost(g.sess, &discordgo.Disconnect{})
	history.postAfter(disconnected(t, g, 1))
	g.sessionBegun(g.sess, readyBot())
	time.Sleep(50 * time.Millisecond)
	if asked := history.asked(); len(asked) != 0 {
		t.Errorf("the history was read on from %v before it was known what is missing", asked)
	}
	close(hold)
	testutil.WaitFor(t, 20*time.Second, "all 3 messages", func() bool { return storedLines(t, g.svc) == 3 })
}

// A note that takes long, or that fails, holds up the ones after it and nothing else. They keep their order.
func TestSessionNotesKeepTheirOrder(t *testing.T) {
	t.Parallel()
	g, _ := privateCardGateway(t)
	hold := make(chan struct{})
	var got, want []int // one note at a time
	g.note(func(context.Context) { <-hold; got = append(got, 0) })
	g.note(func(context.Context) { panic("a note that fails") })
	want = append(want, 0)
	for i := 1; i <= 20; i++ {
		g.note(func(context.Context) { got = append(got, i) })
		want = append(want, i)
	}
	close(hold) // the event loop had to wait for none of them
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if !g.session.settled(ctx) || !slices.Equal(got, want) {
		t.Errorf("noted %v, want %v", got, want)
	}
}

// At shutdown a note that hangs ends with the other work, those that wait for it too, and nothing more is noted.
func TestSessionNotesEndAtShutdown(t *testing.T) {
	t.Parallel()
	g, _ := privateCardGateway(t)
	g.workCtx, g.cancelWork = context.WithCancel(context.Background())
	g.grace = shutdownGrace{turn: 10 * time.Millisecond, after: 10 * time.Second}
	g.note(func(ctx context.Context) { <-ctx.Done() })
	g.note(func(context.Context) {})
	started := time.Now()
	g.shutdown(g.sess)
	if took := time.Since(started); took > 5*time.Second {
		t.Errorf("the shutdown took %v", took)
	}
	g.note(func(context.Context) { t.Error("a note was taken on after the shutdown") })
	if !g.Wait(5 * time.Second) {
		t.Error("something is still running after the shutdown")
	}
}

// The handlers of the connection's events run in goroutines of their own, and may come late. What the gateway says about
// the connection is what the newest event said, from that event on.
func TestALateHandlerDoesNotUndoANewerEvent(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1)) // no handler runs before the events are over
	g, _ := gatewayWithFakeDiscord(t)
	g.sessionBegun(g.sess, readyBot())
	g.connectionLost(g.sess, &discordgo.Disconnect{})
	if g.Connected() {
		t.Error("connected after the connection was lost")
	}
	g.sessionBegun(g.sess, readyBot())
	if id, _ := g.BotUser(); !g.Connected() || id != readyBot().User.ID {
		t.Errorf("after a new session: connected %v, bot %q", g.Connected(), id)
	}
	disconnected(t, g, 1)
	if !g.Connected() {
		t.Error("a late handler of the lost connection hides the new session")
	}
	g.connectionLost(g.sess, &discordgo.Disconnect{})
	g.Wait(10 * time.Second)
	if g.sessionBegun(g.sess, readyBot()); g.Connected() {
		t.Error("connected after the shutdown")
	}
}
