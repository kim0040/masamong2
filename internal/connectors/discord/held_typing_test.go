package discord

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"

	"masamong/internal/action"
	"masamong/internal/testutil"
)

// While a message is held for the rest of the request, the person sees that the bot has it. A message that only says
// the bot's name shows nothing: the bot does not know yet that it was said to it.

// heldGateway is inboundGateway with a session, and with a wait no test sees the end of.
func heldGateway(t *testing.T, room map[string]any) (*Gateway, *turns, *fakeDiscord) {
	t.Helper()
	g, tr := inboundGateway(t)
	holdForEver()
	for key, value := range room {
		patch := testutil.MustJSON(t, map[string]any{"ops": []any{map[string]any{"path": []any{"guilds", "g", "channels", "c", key}, "value": value}}})
		if res := g.svc.Execute(context.Background(), action.Request{Action: "config.patch", Input: patch}); !res.OK {
			t.Fatalf("%s: %+v", key, res.Error)
		}
	}
	sess, err := discordgo.New("Bot test")
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeDiscord{}
	sess.Client = &http.Client{Transport: fake}
	g.sess = sess
	return g, tr, fake
}

// holdForEver undoes shortWindows, whose clean-up puts the usual times back.
func holdForEver() { mergeSettle, mergeCallWait, mergeMax = time.Hour, time.Hour, time.Hour }

func said(id, user, text string) *discordgo.MessageCreate {
	return &discordgo.MessageCreate{Message: &discordgo.Message{ID: id, GuildID: "g", ChannelID: "c", Content: text, Author: &discordgo.User{ID: user}}}
}

// shownFor is the indicator shown for the messages held for this person, nil for none.
func shownFor(t *testing.T, g *Gateway, m *discordgo.MessageCreate) *typingKeepalive {
	t.Helper()
	g.merge.mu.Lock()
	defer g.merge.mu.Unlock()
	p := g.merge.pending[mergeKey(m)]
	if p == nil {
		t.Fatal("the message is not held")
	}
	return p.typing
}

func waitTyping(t *testing.T, fake *fakeDiscord, channel string) {
	t.Helper()
	testutil.WaitFor(t, 5*time.Second, "the typing request", func() bool {
		_, sent := fake.find(http.MethodPost, "/channels/"+channel+"/typing")
		return sent
	})
}

func TestTypingWhileAMessageIsHeld(t *testing.T) {
	const name = "{name}"
	addressed := map[string]any{"name_call": "addressed"}
	for _, c := range []struct {
		what  string
		room  map[string]any
		msgs  []*discordgo.MessageCreate
		shown bool
	}{
		{"a mention", addressed, []*discordgo.MessageCreate{mention("m1", "u", "내일 날씨 어때?")}, true},
		{"the name alone", addressed, []*discordgo.MessageCreate{said("m1", "u", name+" 또 고장났네")}, false},
		{"the name and more of the same person's words", addressed, []*discordgo.MessageCreate{said("m1", "u", name), said("m2", "u", "내일 날씨 어때?")}, false},
		{"the name and then a mention", addressed, []*discordgo.MessageCreate{said("m1", "u", name), mention("m2", "u", "내일 날씨 어때?")}, true},
		{"the name where that is enough", map[string]any{"name_call": "always"}, []*discordgo.MessageCreate{said("m1", "u", name+" 내일 날씨 어때?")}, true},
		{"a room that answers everything", map[string]any{"respond": "always"}, []*discordgo.MessageCreate{said("m1", "u", "내일 날씨 어때?")}, true},
	} {
		t.Run(c.what, func(t *testing.T) {
			g, _, fake := heldGateway(t, c.room)
			for _, m := range c.msgs {
				m.Content = strings.ReplaceAll(m.Content, name, g.svc.Doc().BotNames()[0])
				g.onMessage(nil, m)
				g.inflight.Wait()
			}
			if shown := shownFor(t, g, c.msgs[0]) != nil; shown != c.shown {
				t.Fatalf("typing shown: %v, want %v", shown, c.shown)
			}
			if c.shown {
				waitTyping(t, fake, "c")
			}
		})
	}
}

// Where the bot does not answer at the moment, nothing says that an answer is coming.
func TestNoTypingWhereNothingIsAnswered(t *testing.T) {
	for what, off := range map[string]action.Request{
		"paused":               {Action: "runtime.pause", Input: testutil.MustJSON(t, map[string]any{"scope": "channel", "guild_id": "g", "channel_id": "c"})},
		"replies switched off": {Action: "config.patch", Input: testutil.MustJSON(t, map[string]any{"ops": []any{map[string]any{"path": []any{"tools", "chat.respond", "enabled"}, "value": false}}})},
	} {
		t.Run(what, func(t *testing.T) {
			g, _, _ := heldGateway(t, nil)
			if res := g.svc.Execute(context.Background(), off); !res.OK {
				t.Fatalf("%+v", res.Error)
			}
			m := mention("m1", "u", "내일 날씨 어때?")
			g.onMessage(nil, m)
			g.inflight.Wait()
			if shownFor(t, g, m) != nil {
				t.Fatal("typing for a message that gets no answer")
			}
		})
	}
}

// A follow-up the window chose is answered whatever it says, the bot's name included.
func TestTypingForAHeldFollowUp(t *testing.T) {
	g, _, fake := heldGateway(t, map[string]any{"name_call": "addressed"})
	m := said("m1", "u", g.svc.Doc().BotNames()[0]+" 그럼 모레는?")
	g.followIDs.Store(m.ID, true)
	g.merge.add(m, false)
	g.whileHeld(context.Background(), m)
	waitTyping(t, fake, "c")
	if _, left := g.followIDs.Load(m.ID); !left {
		t.Fatal("the turn no longer knows that the window chose the message")
	}
}

// The sign ends with the wait: the turn shows its own, and nothing comes after a message that was taken back.
func TestTypingEndsWithTheHold(t *testing.T) {
	for _, c := range []struct {
		what string
		end  func(g *Gateway, m *discordgo.MessageCreate)
	}{
		{"the turn starts", func(g *Gateway, m *discordgo.MessageCreate) {
			g.merge.mu.Lock()
			p := g.merge.pending[mergeKey(m)]
			generation := p.generation
			g.merge.mu.Unlock()
			g.merge.flush(mergeKey(m), p, generation)
		}},
		{"the message is deleted", func(g *Gateway, m *discordgo.MessageCreate) { g.merge.remove(m.ID) }},
		{"the person says stop", func(g *Gateway, m *discordgo.MessageCreate) { g.merge.cancel(m) }},
	} {
		t.Run(c.what, func(t *testing.T) {
			g, _, fake := heldGateway(t, nil)
			m := mention("m1", "u", "내일 날씨 어때?")
			g.onMessage(nil, m)
			waitTyping(t, fake, "c")
			shown := shownFor(t, g, m)
			c.end(g, m)
			select {
			case <-shown.doneCh:
			case <-time.After(5 * time.Second):
				t.Fatal("the indicator goes on")
			}
		})
	}
}

// Somebody the bot does not talk with in direct messages sees no sign that an answer is coming.
func TestTypingInADirectMessageNeedsPermission(t *testing.T) {
	g, _, _ := gatewayForDM(t)
	allowed, stranger := dmMessage("dm-1", "내일 날씨 어때?"), dmMessage("dm-2", "내일 날씨 어때?")
	stranger.Author = &discordgo.User{ID: "99999"}
	for _, m := range []*discordgo.MessageCreate{allowed, stranger} {
		g.onMessage(g.sess, m)
	}
	waitDMWork(g)
	if shownFor(t, g, allowed) == nil {
		t.Error("nothing shows that the message is being taken up")
	}
	if shownFor(t, g, stranger) != nil {
		t.Error("typing for somebody who will get no answer")
	}
}

func gatewayForDM(t *testing.T) (*Gateway, *turns, *fakeDiscord) {
	t.Helper()
	shortWindows(t)
	g, fake := dmGateway(t, false)
	holdForEver()
	tr := &turns{}
	g.merge.fire = tr.fire
	return g, tr, fake
}
