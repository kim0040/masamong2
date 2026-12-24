package discord

import (
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/bwmarrin/discordgo"

	"masamong/internal/application"
)

// While messages are held, the turn that will answer them is made ready with the words it will be asked.

// madeReady collects what a gateway has made ready.
type madeReady struct {
	mu    sync.Mutex
	in    []application.ChatInput
	preps []*application.Preparation
}

func (r *madeReady) watch(g *Gateway) {
	g.prepareForTest = func(p *application.Preparation, in application.ChatInput) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.in, r.preps = append(r.in, in), append(r.preps, p)
	}
}

func TestATurnIsMadeReadyWhileItsMessagesAreHeld(t *testing.T) {
	const name = "{name}"
	picture := func(m *discordgo.MessageCreate) *discordgo.MessageCreate {
		m.Attachments = []*discordgo.MessageAttachment{{URL: "https://cdn.example/a.png", ContentType: "image/png", Filename: "a.png", Size: 10}}
		return m
	}
	reply := mention("102", "u", "이건 무슨 말이야?")
	reply.ReferencedMessage = &discordgo.Message{ID: "90", Content: "내일 봐", Author: &discordgo.User{ID: "x"}}
	toPicture := mention("102", "u", "이건 뭐야?")
	toPicture.ReferencedMessage = picture(said("90", "x", "")).Message
	for _, c := range []struct {
		what string
		room map[string]any
		msgs []*discordgo.MessageCreate
		want []string // the words each time
	}{
		{"a mention", nil, []*discordgo.MessageCreate{mention("101", "u", "내일 날씨 어때?")}, []string{"<@bot> 내일 날씨 어때?"}},
		{"the rest of it comes", nil, []*discordgo.MessageCreate{mention("101", "u", "내일"), said("102", "u", "날씨 어때?")}, []string{"<@bot> 내일", "<@bot> 내일\n날씨 어때?"}},
		{"only a call", nil, []*discordgo.MessageCreate{mention("101", "u", "")}, nil},
		{"a call and then the question", nil, []*discordgo.MessageCreate{mention("101", "u", ""), said("102", "u", "내일 날씨 어때?")}, []string{"<@bot> \n내일 날씨 어때?"}},
		{"the name alone, where a model decides", map[string]any{"name_call": "addressed"}, []*discordgo.MessageCreate{said("101", "u", name+" 또 고장났네")}, nil},
		{"a picture", nil, []*discordgo.MessageCreate{picture(mention("101", "u", "이거 뭐야?"))}, nil},
		{"a picture just before it", nil, []*discordgo.MessageCreate{picture(said("100", "u", "")), mention("101", "u", "이거 뭐야?")}, nil},
		{"a reply", nil, []*discordgo.MessageCreate{reply}, []string{"<@bot> 이건 무슨 말이야?"}},
		{"a reply to a picture", nil, []*discordgo.MessageCreate{toPicture}, nil},
	} {
		t.Run(c.what, func(t *testing.T) {
			g, _, _ := heldGateway(t, c.room)
			var got madeReady
			got.watch(g)
			for _, m := range c.msgs {
				m.Content = strings.TrimSpace(strings.ReplaceAll(m.Content, name, g.svc.Doc().BotNames()[0]))
				g.onMessage(nil, m)
				g.inflight.Wait()
			}
			var words []string
			for _, in := range got.in {
				words = append(words, in.Message)
			}
			want := slices.Clone(c.want)
			for i := range want {
				want[i] = strings.ReplaceAll(want[i], " \n", "\n") // as Discord trims it
			}
			if !slices.Equal(words, want) {
				t.Fatalf("made ready for %q, want %q", words, want)
			}
		})
	}
}

// What was made ready goes to the turn, and it was made for the very request the turn is asked.
func TestTheTurnGetsWhatWasMadeReady(t *testing.T) {
	g, tr, _ := heldGateway(t, nil)
	var got madeReady
	got.watch(g)
	var asked []*discordgo.MessageCreate
	g.merge.fire = func(msgs []*discordgo.MessageCreate, held application.Held) { asked = msgs; tr.fire(msgs, held) }
	for _, m := range []*discordgo.MessageCreate{mention("101", "u", "내일"), said("102", "u", "날씨 어때?")} {
		g.onMessage(nil, m)
		g.inflight.Wait()
	}
	flushDM(g, heldOf("u"))
	if len(tr.held) != 1 || len(got.preps) != 2 || got.preps[0] != got.preps[1] || tr.held[0].Prepared != got.preps[0] || tr.held[0].Prepared == nil {
		t.Fatalf("held %+v, made ready %v", tr.held, got.preps)
	}
	call := g.heldCall(asked)
	call.fragments = fragmentIDs(asked, call.continuedFrom)
	turn, before := turnInput(asked[1], mergedText(asked), call), got.in[1]
	if turn.GuildID != before.GuildID || turn.ChannelID != before.ChannelID || turn.MessageID != before.MessageID || turn.Message != before.Message ||
		turn.Speaker != before.Speaker || turn.SpeakerID != before.SpeakerID || turn.FollowUp != before.FollowUp || !slices.Equal(turn.Fragments, before.Fragments) {
		t.Fatalf("the turn is asked %+v, made ready was %+v", turn, before)
	}
	if msgs, p := g.merge.prepared("102"); msgs != nil || p != nil {
		t.Fatal("something is made ready for a turn that has begun")
	}
}

// heldOf names the person whose messages are held in the room of the tests.
func heldOf(user string) *discordgo.MessageCreate { return said("", user, "") }

// A picture that was only looked for is still there for the turn.
func TestMakingReadyTakesNoPicture(t *testing.T) {
	g, _, _ := heldGateway(t, nil)
	var got madeReady
	got.watch(g)
	first := said("100", "u", "")
	first.Attachments = []*discordgo.MessageAttachment{{URL: "https://cdn.example/a.png", ContentType: "image/png", Filename: "a.png", Size: 10}}
	call := mention("101", "u", "이거 뭐야?")
	for _, m := range []*discordgo.MessageCreate{first, call} {
		g.onMessage(nil, m)
		g.inflight.Wait()
	}
	if got.in != nil {
		t.Fatalf("made ready without the picture: %+v", got.in)
	}
	if c := g.heldCall([]*discordgo.MessageCreate{call}); len(c.images) != 1 {
		t.Fatalf("the turn does not find the picture: %+v", c)
	}
}

func TestMakingReadyInADirectMessageNeedsPermission(t *testing.T) {
	g, _, _ := gatewayForDM(t)
	var got madeReady
	got.watch(g)
	allowed, stranger := dmMessage("dm-1", "내일 날씨 어때?"), dmMessage("dm-2", "내일 날씨 어때?")
	stranger.Author = &discordgo.User{ID: "99999"}
	for _, m := range []*discordgo.MessageCreate{allowed, stranger} {
		g.onMessage(g.sess, m)
	}
	waitDMWork(g)
	if len(got.in) != 1 || got.in[0].MessageID != "dm-1" || got.in[0].GuildID != "" {
		t.Fatalf("made ready: %+v", got.in)
	}
}
