package discord

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"

	"masamong/internal/action"
)

// pressRig presses the buttons of cards the way Discord reports it and reads what goes back.
type pressRig struct {
	t    *testing.T
	g    *Gateway
	fake *fakeDiscord
}

// shownCard is a card as Discord holds it.
type shownCard struct {
	Embeds     []*discordgo.MessageEmbed `json:"embeds"`
	Components []struct {
		Components []struct {
			CustomID string `json:"custom_id"`
		} `json:"components"`
	} `json:"components"`
	Flags discordgo.MessageFlags `json:"flags"`
}

func (c shownCard) buttons() (ids []string) {
	for _, row := range c.Components {
		for _, b := range row.Components {
			ids = append(ids, b.CustomID)
		}
	}
	return ids
}

func (c shownCard) button(t *testing.T, prefix string) string {
	t.Helper()
	for _, id := range c.buttons() {
		if strings.HasPrefix(id, prefix) {
			return id
		}
	}
	t.Fatalf("no %s button in %v", prefix, c.buttons())
	return ""
}

func (c shownCard) text() string {
	if len(c.Embeds) == 0 {
		return ""
	}
	return embedText(Rendered{Embed: c.Embeds[0]})
}

func newPressRig(t *testing.T) pressRig {
	g, fake := gatewayWithFakeDiscord(t)
	g.ActionTimeout = 10 * time.Second
	if res := g.svc.Execute(context.Background(), action.Request{Action: "access.policy", Input: mustJSON(map[string]any{"server_approval": false})}); !res.OK {
		t.Fatalf("access policy: %+v", res)
	}
	return pressRig{t, g, fake}
}

// run is a command of 철수 as its card is shown: typed in a room, or as a slash command only they see.
func (r pressRig) run(name string, opts map[string]string, ictx InvokeContext) shownCard {
	r.t.Helper()
	cmd, _ := ByName(shippedCatalog(), name)
	ictx.UserID, ictx.UserName, ictx.Locale = "u1", "철수", "ko"
	res := r.g.svc.Execute(context.Background(), requestFor(cmd, opts, ictx, "dc:x"))
	if !res.OK {
		r.t.Fatalf("/%s: %+v", name, res.Error)
	}
	rendered := Render(shippedCatalog(), res, cmd, "ko")
	card := asShown(r.t, map[string]any{"embeds": rendered.Embeds(), "components": rendered.Components})
	if ictx.Private && ictx.GuildID != "" {
		card.Flags = discordgo.MessageFlagsEphemeral
	}
	return card
}

func asShown(t *testing.T, body any) (c shownCard) {
	t.Helper()
	raw, ok := body.(string)
	if !ok {
		raw = string(mustJSON(body))
	}
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		t.Fatal(err)
	}
	return c
}

// press is a press by user: the card afterwards (the same one when it was not changed) and what the person was told
// apart from it.
func (r pressRig) press(on shownCard, guild, user, customID string) (after shownCard, told *shownCard) {
	r.t.Helper()
	before := len(r.fake.calls)
	in := &discordgo.Interaction{ID: "i", AppID: "app", Token: "tok", Type: discordgo.InteractionMessageComponent, ChannelID: "c", GuildID: guild, Locale: discordgo.Korean,
		Message: &discordgo.Message{ID: "card", Embeds: on.Embeds, Flags: on.Flags},
		Data:    discordgo.MessageComponentInteractionData{CustomID: customID, ComponentType: discordgo.ButtonComponent}}
	who := &discordgo.User{ID: user, Username: user}
	if guild == "" {
		in.User = who
	} else {
		in.Member = &discordgo.Member{User: who}
	}
	r.g.handleComponent(r.g.sess, &discordgo.InteractionCreate{Interaction: in})
	r.g.inflight.Wait()
	r.fake.mu.Lock()
	defer r.fake.mu.Unlock()
	after = on
	for _, c := range r.fake.calls[before:] {
		switch {
		case strings.HasSuffix(c.path, "/callback"):
			var ack struct {
				Type discordgo.InteractionResponseType
			}
			want := discordgo.InteractionResponseDeferredChannelMessageWithSource
			if decisionButton(strings.Split(customID, ":")) {
				want = discordgo.InteractionResponseDeferredMessageUpdate
			}
			if json.Unmarshal([]byte(c.body), &ack); ack.Type != want {
				r.t.Errorf("%s: acknowledged with %d", customID, ack.Type)
			}
		case c.method == http.MethodPatch && strings.HasSuffix(c.path, "/messages/@original"):
			after = asShown(r.t, c.body)
			after.Flags = on.Flags
		case c.method == http.MethodPost && strings.HasSuffix(c.path, "/webhooks/app/tok"):
			card := asShown(r.t, c.body)
			if told = &card; card.Flags&discordgo.MessageFlagsEphemeral == 0 {
				r.t.Errorf("%s: the answer is for everybody to read: %s", customID, c.body)
			}
		}
	}
	return after, told
}

// A reminder's card in a room: it says whose it is, only that person's press changes it, and once it is decided
// nothing is left to press.
func TestAProposalInARoomIsOverOnceDecided(t *testing.T) {
	r := newPressRig(t)
	room := InvokeContext{GuildID: "g", ChannelID: "c", Typed: true}
	card := r.run("remind", map[string]string{"when": "내일 3시에 회의"}, room)
	if !strings.Contains(card.Embeds[0].Footer.Text, "철수님만") {
		t.Fatalf("the card does not say who may press: %s", card.Embeds[0].Footer.Text)
	}

	after, told := r.press(card, "g", "u2", card.button(t, "remind:pick:"))
	if !slices.Equal(after.buttons(), card.buttons()) || told == nil || !strings.Contains(told.text(), "만든 사람만") {
		t.Fatalf("another person's press: card %v, told %+v", after.buttons(), told)
	}

	// picking a time is a step: the same card goes on and still says whose it is
	next, told := r.press(card, "g", "u1", card.button(t, "remind:pick:"))
	if told != nil || !strings.Contains(next.text(), "회의") || !strings.Contains(next.Embeds[0].Footer.Text, "철수님만") {
		t.Fatalf("after picking a time: %s, told %+v", next.text(), told)
	}
	done, told := r.press(next, "g", "u1", next.button(t, "remind:dm:"))
	if len(done.buttons()) != 0 || !strings.Contains(done.text(), "알림을 예약했어요") || !strings.Contains(done.text(), "회의") || strings.Contains(done.text(), "DM") || done.Embeds[0].Footer != nil {
		t.Fatalf("the room's card after the yes: %s %v", done.text(), done.buttons())
	}
	if told == nil || !strings.Contains(told.text(), "개인 DM") {
		t.Fatalf("where it goes is told to the person: %+v", told)
	}
	// the person's own copy still cancels it, and says so
	if over, more := r.press(*told, "g", "u1", told.button(t, "remind:cancel:")); more != nil || len(over.buttons()) != 0 || !strings.Contains(over.text(), "취소했어요") {
		t.Fatalf("after cancelling: %s %v, told %+v", over.text(), over.buttons(), more)
	}
	// a second press on the old card (another device) ends it as well
	if over, _ := r.press(next, "g", "u1", next.button(t, "remind:dm:")); len(over.buttons()) != 0 || !strings.Contains(over.text(), "취소한 알림") {
		t.Fatalf("a press on an old card: %s %v", over.text(), over.buttons())
	}
}

// A card only its owner sees turns into the answer, and a slash command in a room can send the reminder to the room.
func TestACardForOnePersonTurnsIntoTheAnswer(t *testing.T) {
	r := newPressRig(t)
	card := r.run("remind", map[string]string{"when": "내일 오후 3시", "what": "회의"}, InvokeContext{GuildID: "g", ChannelID: "c", Private: true})
	if card.Embeds[0].Footer != nil {
		t.Errorf("a card nobody else sees says who may press: %s", card.Embeds[0].Footer.Text)
	}
	after, told := r.press(card, "g", "u1", card.button(t, "remind:here:"))
	if told != nil || !strings.Contains(after.text(), "이 채널") || len(after.buttons()) != 1 {
		t.Fatalf("after the yes: %s %v, told %+v", after.text(), after.buttons(), told)
	}
	// Discord did not take the change (the message is gone): the person still reads the answer
	r.fake.setResponse("/messages/@original", http.StatusNotFound, `{"message":"Unknown Message","code":10008}`)
	if _, told = r.press(after, "g", "u1", after.button(t, "remind:cancel:")); told == nil || !strings.Contains(told.text(), "취소했어요") {
		t.Fatalf("with the card gone: %+v", told)
	}
}

// The buttons of the list keep the list open: it shows what is still to come and what was just done.
func TestTheListOfRemindersGoesOnAfterAPress(t *testing.T) {
	r := newPressRig(t)
	for _, what := range []string{"빨래", "회의"} {
		card := r.run("remind", map[string]string{"when": "내일 오후 3시", "what": what}, InvokeContext{ChannelID: "dm", Private: true})
		r.press(card, "", "u1", card.button(t, "remind:dm:"))
	}
	list := r.run("reminders", nil, InvokeContext{ChannelID: "dm", Private: true})
	if len(list.buttons()) != 2 {
		t.Fatalf("list: %s %v", list.text(), list.buttons())
	}
	first := list.button(t, "remind:cancel:")
	list, told := r.press(list, "", "u1", first)
	if told != nil || len(list.buttons()) != 1 || len(list.Embeds[0].Fields) != 1 || !strings.Contains(list.Embeds[0].Description, "알림을 취소했어요 · ") {
		t.Fatalf("after one: %s %v, told %+v", list.text(), list.buttons(), told)
	}
	// pressed again on an old copy: the list as it is now
	again, _ := r.press(list, "", "u1", first)
	if len(again.buttons()) != 1 || !strings.Contains(again.Embeds[0].Description, "취소한 알림이에요 · ") {
		t.Fatalf("the same one again: %s %v", again.text(), again.buttons())
	}
	last, _ := r.press(again, "", "u1", again.button(t, "remind:cancel:"))
	if len(last.buttons()) != 0 || !strings.Contains(last.text(), "예약된 알림이 없어요") {
		t.Fatalf("after the last one: %s %v", last.text(), last.buttons())
	}
}

// A press that does not work is told by the name of the command the card came from, in the language the person has
// chosen, whatever the language of their Discord is.
func TestAFailedPressIsToldInThePersonsWords(t *testing.T) {
	r := newPressRig(t)
	fail := func(customID string) string {
		t.Helper()
		answer, _ := r.press(shownCard{}, "g", "u1", customID)
		if len(answer.Embeds) == 0 {
			t.Fatalf("%s: no answer", customID)
		}
		t.Logf("%s: %q", customID, answer.text())
		return answer.Embeds[0].Title
	}
	for customID, want := range map[string]string{"notice:pause:transfer": "편입", "notice:pause:school": "공지"} {
		if got := fail(customID); !strings.HasPrefix(got, want+" ") {
			t.Errorf("%s: %q, want the name %q", customID, got, want)
		}
	}
	if res := r.g.svc.Execute(context.Background(), action.Request{Action: "preferences.set", Input: mustJSON(map[string]any{"user_id": "u1", "locale": "ja"})}); !res.OK {
		t.Fatal(res.Error)
	}
	if got := fail("notice:pause:transfer"); !strings.HasPrefix(got, "編入") {
		t.Errorf("in Japanese: %q", got)
	}
}
