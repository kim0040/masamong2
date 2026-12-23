package application_test

import (
	"context"
	"strings"
	"testing"

	"masamong/internal/application"
	"masamong/internal/config"
	"masamong/internal/lang"
)

// A room set to short replies tells the answer model so, after everything else its rules say; every other room
// sends exactly the prompt it sent before the setting existed, and a remark of the bot's own keeps its own rule.
func TestShortRepliesAreOneMoreRuleOfTheRoom(t *testing.T) {
	t.Parallel()
	svc, f := chatSvc(t, `{"memory_requirement":"none","question_kind":"other","tool_plan":[]}`)
	serveAnyServer(t, svc)
	rule := lang.For("ko").Conversation.ReplyShort
	if rule == "" {
		t.Fatal("the pack has no rule for short replies")
	}
	room := func(length string) {
		applyDoc(t, svc, func(d *config.Document) {
			d.Guilds = map[string]config.GuildSettings{"g": {Channels: map[string]config.ChannelPolicy{"c": {Respond: "mention", PersonaRef: "friendly_ko",
				Rules: "존댓말로 답한다", Conversation: config.ChannelConversation{ReplyLength: length}}}}}
		})
	}
	ask := func(in application.ChatInput) string {
		in.GuildID, in.ChannelID, in.Message, in.Speaker, in.SpeakerID = "g", "c", "오늘 뭐 했어?", "영희", "u1"
		if _, err := svc.ChatTurn(context.Background(), in); err != nil {
			t.Fatal(err)
		}
		return f.prompt("fake/response")
	}
	room("")
	unset := ask(application.ChatInput{DryRun: true})
	room("persona")
	if named := ask(application.ChatInput{DryRun: true}); named != unset || strings.Contains(unset, rule) {
		t.Fatalf("the default changed the prompt:\n%s\n---- unset ----\n%s", named, unset)
	}
	room("short")
	short := ask(application.ChatInput{DryRun: true})
	if strings.Count(short, rule) != 1 || strings.Index(short, rule) < strings.Index(short, "존댓말로 답한다") {
		t.Fatalf("the rule must stand once, after the room's own rules:\n%s", short)
	}
	if strings.Replace(short, "\n\n"+rule, "", 1) != unset {
		t.Fatalf("more than the rule changed:\n%s\n---- unset ----\n%s", short, unset)
	}
	if own := ask(application.ChatInput{DryRun: true, Proactive: true}); strings.Contains(own, rule) {
		t.Fatalf("a remark of the bot's own has its own rule about length:\n%s", own)
	}
}
