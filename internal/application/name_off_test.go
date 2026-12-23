package application_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"masamong/internal/application"
	"masamong/internal/config"
	"masamong/internal/testutil"
)

// A message that says the bot's name in a room where the name alone does not call it gets no answer and leaves no turn.
// It is counted, without a word of it, so that the operator can see how often people try.
func TestAnUnansweredNameIsCounted(t *testing.T) {
	t.Parallel()
	svc := routedSvc(t, "http://127.0.0.1:9", "http://127.0.0.1:9") // no model is asked
	applyDoc(t, svc, func(d *config.Document) {
		d.Guilds = map[string]config.GuildSettings{"g": {Channels: map[string]config.ChannelPolicy{
			"off": {Respond: "mention", NameCall: "off"}, "judged": {Respond: "mention", NameCall: "addressed"},
			"all": {Respond: "always", NameCall: "off"}, "paused": {Respond: "mention", NameCall: "off"}}}}
	})
	if r := exec(svc, "runtime.pause", map[string]any{"scope": "channel", "guild_id": "g", "channel_id": "paused"}); !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	said := func(id, channel string, change func(*application.ObservedMessage)) {
		m := application.ObservedMessage{GuildID: "g", ChannelID: channel, MessageID: id, AuthorID: "u1", AuthorName: "철수", Content: "마사몽 어디 갔어", BotCall: "name", At: time.Now()}
		if change != nil {
			change(&m)
		}
		svc.Observe(m)
	}
	said("plain", "off", nil)
	said("no-name", "off", func(m *application.ObservedMessage) { m.BotCall = "" })
	said("tagged", "off", func(m *application.ObservedMessage) { m.BotCall, m.Addressed = "mention", true })
	said("to-a-friend", "off", func(m *application.ObservedMessage) { m.ToSomeone = true })
	said("own", "off", func(m *application.ObservedMessage) { m.FromBot = true })
	said("judged", "judged", nil) // the check itself records what it decided
	said("answered", "all", func(m *application.ObservedMessage) { m.Addressed = true })
	said("quiet", "paused", nil)
	said("again", "off", nil)

	testutil.WaitFor(t, 5*time.Second, "the two rows", func() bool { return len(svc.ConversationLogForTest("name_call")) >= 2 })
	if got := svc.ConversationLogForTest("name_call"); !slices.Equal(got, []string{"off", "off"}) {
		t.Fatalf("recorded %v, want the two messages that only said the name", got)
	}
	var ids, features string
	if err := svc.Store.DB.QueryRow(`SELECT GROUP_CONCAT(message_id), GROUP_CONCAT(features) FROM conversation_log WHERE channel_id='off'`).Scan(&ids, &features); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ids, "plain") || !strings.Contains(ids, "again") || strings.Contains(features, "마사몽") || !strings.Contains(features, `"runes":9`) {
		t.Fatalf("messages %s with %s", ids, features)
	}
}
