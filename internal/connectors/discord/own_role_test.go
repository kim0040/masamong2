package discord

import (
	"context"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// withRoles gives the gateway a server where the bot holds the role Discord made for it ("own") and an ordinary one,
// and where another bot has its own role.
func withRoles(t *testing.T, g *Gateway, botID string) {
	t.Helper()
	if g.sess == nil {
		sess, err := discordgo.New("Bot test")
		if err != nil {
			t.Fatal(err)
		}
		sess.Client = &http.Client{Transport: &fakeDiscord{}}
		g.sess = sess
	}
	g.botID.Store(&botID)
	if err := g.sess.State.GuildAdd(&discordgo.Guild{ID: "g",
		Roles:    []*discordgo.Role{{ID: "g"}, {ID: "team"}, {ID: "own", Name: "Masamong", Managed: true}, {ID: "music", Managed: true}},
		Members:  []*discordgo.Member{{GuildID: "g", User: &discordgo.User{ID: botID}, Roles: []string{"team", "own"}}},
		Channels: []*discordgo.Channel{{ID: "c", GuildID: "g", Type: discordgo.ChannelTypeGuildText}}}); err != nil {
		t.Fatal(err)
	}
}

func roleMention(id, text string, roles ...string) *discordgo.MessageCreate {
	return &discordgo.MessageCreate{Message: &discordgo.Message{ID: id, GuildID: "g", ChannelID: "c", Content: text,
		Author: &discordgo.User{ID: "u"}, MentionRoles: roles}}
}

// Discord's list after "@" shows the bot and its role under one name: picking the role calls the bot as well.
func TestCallingTheBotByItsRoleIsAnswered(t *testing.T) {
	g, tr := inboundGateway(t)
	tr.fired = make(chan struct{}, 8)
	withRoles(t, g, "bot")
	call := roleMention("m1", "<@&own> 안녕", "own")
	g.onMessage(nil, call)
	awaitTurn(t, tr)
	if got := tr.list(); len(got) != 1 || got[0] != "<@bot> 안녕" {
		t.Fatalf("turns: %q", got)
	}
	if call.Content != "<@&own> 안녕" || len(call.Mentions) != 0 || !slices.Equal(call.MentionRoles, []string{"own"}) {
		t.Fatalf("the message the session keeps was changed: %q %v", call.Content, call.MentionRoles)
	}
	for id, m := range map[string]*discordgo.MessageCreate{
		"a role the bot was given": roleMention("m2", "<@&team> 모여라", "team"),
		"the role of another bot":  roleMention("m3", "<@&music> 틀어 줘", "music"),
		"a role of no server here": roleMention("m4", "<@&gone> 안녕", "gone"),
	} {
		if sure, byName := g.botCall(&discordgo.MessageCreate{Message: g.ownRoleCall(m.GuildID, m.Message)}); sure || byName {
			t.Errorf("%s calls the bot", id)
		}
	}
	both := g.ownRoleCall("g", roleMention("m5", "<@&own> <@&team> 회의 언제야?", "own", "team").Message)
	if !slices.Equal(both.MentionRoles, []string{"team"}) || both.Content != "<@bot> <@&team> 회의 언제야?" || len(both.Mentions) != 1 {
		t.Errorf("both roles: %q, roles %v, %d mentions", both.Content, both.MentionRoles, len(both.Mentions))
	}
}

// An edit and the history tell the same words as the new message did: otherwise the comparison after an outage would
// take every call by the role for a message that was changed.
func TestACallByTheRoleReadsTheSameEverywhere(t *testing.T) {
	g, _ := gatewayWithFakeDiscord(t)
	g.cfg.MessageContent = true
	withRoles(t, g, "bot")
	var edited []string
	g.messageEventApply = func(e messageReconciliation) error {
		edited = append(edited, e.Content)
		return nil
	}
	now := time.Now()
	change := roleMention("m1", "<@&own> 안녕하세요", "own").Message
	change.EditedTimestamp = &now
	g.onMessageUpdate(g.sess, &discordgo.MessageUpdate{Message: change})
	if !g.Wait(5*time.Second) || !slices.Equal(edited, []string{"<@bot> 안녕하세요"}) {
		t.Errorf("the edit says %q", edited)
	}
	g.sess.Client = &http.Client{Transport: &historyPage{body: "[" + rawMessage("100100000000006001", `"content":"<@&own> 안녕하세요","mention_roles":["own"]`) + "]"}}
	got, err := g.History(context.Background(), "c", "1", 100)
	if err != nil || len(got) != 1 || got[0].Content != "<@bot> 안녕하세요" {
		t.Errorf("the history says %+v, %v", got, err)
	}
}
