package application_test

import (
	"context"
	"strings"
	"testing"

	"masamong/internal/application"
	"masamong/internal/config"
	"masamong/internal/lang"
)

// Every reply to a message is told that this message is what it answers, once and after the room's own rules, in
// the language it is written in; a remark of the bot's own answers nobody and has a rule of its own.
func TestEveryReplyIsToldWhatItAnswers(t *testing.T) {
	t.Parallel()
	svc, f := chatSvc(t, `{"memory_requirement":"none","question_kind":"other","tool_plan":[]}`)
	serveAnyServer(t, svc)
	for tag, c := range map[string]struct{ persona, message string }{"ko": {"friendly_ko", "오늘 뭐 했어?"}, "en": {"friendly_en", "what did you do today?"},
		"ja": {"friendly_ja", "今日は何してたの？"}, "es": {"friendly_es", "¿Qué has hecho hoy, qué tal todo?"}, "zh-Hans": {"friendly_zh_hans", "你今天做了什么？"}} {
		applyDoc(t, svc, func(d *config.Document) {
			d.Guilds = map[string]config.GuildSettings{"g": {Locale: tag, Channels: map[string]config.ChannelPolicy{"c": {Respond: "mention", PersonaRef: c.persona, Rules: "house rules"}}}}
		})
		p, _ := lang.Get(tag)
		scope := p.Conversation.AnswerScope
		ask := func(own bool) string {
			if _, err := svc.ChatTurn(context.Background(), application.ChatInput{GuildID: "g", ChannelID: "c", Message: c.message, Speaker: "Mina", SpeakerID: "u1", DryRun: true, Proactive: own}); err != nil {
				t.Fatal(err)
			}
			return f.prompt("fake/response")
		}
		if got := ask(false); strings.Count(got, scope) != 1 || strings.Index(got, scope) < strings.Index(got, "house rules") || strings.Index(got, scope) > strings.Index(got, p.Chat.MemoryRules) {
			t.Errorf("%s: the scope must stand once, between the room's rules and the memory rules:\n%s", tag, got)
		}
		if got := ask(true); strings.Contains(got, scope) || !strings.Contains(got, p.Features.ProactiveRules) {
			t.Errorf("%s: a remark of the bot's own answers no message:\n%s", tag, got)
		}
	}
}

// A room set to short replies tells the answer model so, after everything else its rules say. In every other room
// nothing about it is sent, and a remark of the bot's own keeps its own rule.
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
