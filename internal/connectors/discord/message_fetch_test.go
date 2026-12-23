package discord

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"

	"masamong/internal/action"
	"masamong/internal/application"
	"masamong/internal/chat"
	"masamong/internal/config"
	"masamong/internal/errclass"
)

// The bot fetches one message now and then: its own reply, to change the buttons under it, and the message a thread is
// named after. Discord sends the message each of them answers along, and a component DiscordGo does not know on that one
// failed the whole fetch. The answer to an edit is the same message.

// quotesACard is a message in room c1 that answers a card with a component DiscordGo does not know.
func quotesACard(id, fields string) string {
	return strings.Replace(rawMessage(id, fields+`,"message_reference":{"message_id":"100100000000000900","channel_id":"c1"},
		"referenced_message":{"id":"100100000000000900","channel_id":"c1","timestamp":"2026-12-01T00:00:00Z","type":0,"content":"the card",
		"author":{"id":"100100000000000009","username":"cards","bot":true},"components":[{"type":18,"id":1,"label":"x"}]}`), `"channel_id":"room"`, `"channel_id":"c1"`, 1)
}

// buttonsOf lists the custom IDs of the buttons an edit leaves, row by row.
func buttonsOf(t *testing.T, call recordedCall) (rows [][]string, content string) {
	t.Helper()
	var edit struct {
		Content    string `json:"content"`
		Components []struct {
			Components []struct {
				CustomID string `json:"custom_id"`
			} `json:"components"`
		} `json:"components"`
	}
	if err := json.Unmarshal([]byte(call.body), &edit); err != nil {
		t.Fatalf("%v in %q", err, call.body)
	}
	for _, row := range edit.Components {
		var ids []string
		for _, b := range row.Components {
			ids = append(ids, b.CustomID)
		}
		rows = append(rows, ids)
	}
	return rows, edit.Content
}

func sameRows(a, b [][]string) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// notesTheComponent fails unless the log names the unknown type once and holds nothing of the messages.
func notesTheComponent(t *testing.T, log string) {
	t.Helper()
	if n := strings.Count(log, "level=WARN"); n != 1 || strings.Count(log, "component_type=18") < 1 {
		t.Errorf("want one warning that names the component type:\n%s", log)
	}
	for _, private := range []string{"the card", "an answer", "a question", "Member One", "100100000000000900"} {
		if strings.Contains(log, private) {
			t.Errorf("the log holds %q of a message:\n%s", private, log)
		}
	}
}

func debugLog(g *Gateway) *syncBuffer {
	logs := &syncBuffer{}
	g.log = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return logs
}

const (
	moreRow  = `{"type":1,"components":[{"type":2,"style":2,"label":"more","custom_id":"more:head"}]}`
	offerRow = `{"type":1,"components":[{"type":2,"style":1,"label":"open","custom_id":"thr:open:t:u"},{"type":2,"style":2,"label":"stay","custom_id":"thr:stay:t:u"}]}`
)

func TestThePressedMoreButtonGoesAlone(t *testing.T) {
	g, fake := gatewayWithFakeDiscord(t)
	g.ActionTimeout = 5 * time.Second
	logs := debugLog(g)
	fake.setResponse("/messages", http.StatusOK, `{"id":"rest"}`)
	fake.setResponse("/messages/head", http.StatusOK, quotesACard("head", `"content":"an answer","components":[`+moreRow+`,`+offerRow+`]`))
	g.svc.NoteReplyMessages("original", "g1", "c1", []string{"head"})
	g.more.put("head", "c1", "the rest", nil)
	g.handleMore(g.sess, &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{ID: "press", Token: "fixture", GuildID: "g1", ChannelID: "c1"}}, "head")
	if !g.Wait(5 * time.Second) {
		t.Fatal("the press did not finish")
	}
	edit, ok := fake.find(http.MethodPatch, "/messages/head")
	if !ok {
		t.Fatalf("the button was left under the reply:\n%s", logs)
	}
	if rows, _ := buttonsOf(t, edit); !sameRows(rows, [][]string{{"thr:open:t:u", "thr:stay:t:u"}}) {
		t.Fatalf("the reply is left with %v, want the thread offer and nothing else", rows)
	}
	if strings.Contains(logs.String(), "could not remove More button") {
		t.Errorf("an edit that was made is reported as failed:\n%s", logs)
	}
	notesTheComponent(t, logs.String())
}

// longConversation has six long turns with the bot, after which it offers a thread; it returns the last one's ID.
func longConversation(t *testing.T, g *Gateway) string {
	t.Helper()
	var long strings.Builder
	for i := range 20 {
		fmt.Fprintf(&long, "Step %d takes %d minutes and costs %d coins. ", i+1, i*7+3, i*i+11)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		answer := long.String()
		if strings.Contains(string(raw), "tool_plan") {
			answer = `{"memory_requirement":"none","tool_plan":[]}`
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": answer}, "finish_reason": "stop"}},
			"usage":   map[string]any{"prompt_tokens": 10, "completion_tokens": 5},
		})
	}))
	t.Cleanup(srv.Close)
	if res := g.svc.Execute(context.Background(), action.Request{Action: "access.policy", Input: mustJSON(map[string]any{"server_approval": false})}); !res.OK {
		t.Fatalf("%+v", res.Error)
	}
	t.Setenv("FAKE_THREAD_OFFER_KEY", "test")
	raw, err := config.Marshal(g.svc.Doc())
	if err != nil {
		t.Fatal(err)
	}
	doc, err := config.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	doc.Providers["thread-offer-test"] = config.Provider{Kind: config.KindOpenAI, BaseURL: srv.URL, CredentialRef: "env:FAKE_THREAD_OFFER_KEY"}
	doc.Models["planner"] = config.Model{Provider: "thread-offer-test", Model: "shared/model"}
	doc.Models["response"] = config.Model{Provider: "thread-offer-test", Model: "shared/model"}
	doc.Memory.Retrieve, doc.Chat.ToolMode = "off", "planner"
	doc.Guilds = map[string]config.GuildSettings{"g1": {Channels: map[string]config.ChannelPolicy{"c1": {Respond: "mention"}}}}
	applyDoc(t, g, doc)
	turn := ""
	for _, id := range []string{"1", "2", "3", "4", "5", "6"} {
		res, err := g.svc.ChatTurn(context.Background(), application.ChatInput{GuildID: "g1", ChannelID: "c1", MessageID: "ask" + id,
			Message: "a question " + id, Speaker: "member", SpeakerID: "u1", Deliver: func(_ context.Context, r chat.Result) string { return r.Answer }})
		if err != nil || res.Answer == "" {
			t.Fatalf("turn %s: %q, %v", id, res.Answer, err)
		}
		turn = res.TurnID
	}
	return turn
}

func TestAThreadIsOfferedUnderAReplyToACard(t *testing.T) {
	g, fake := gatewayWithFakeDiscord(t)
	turn := longConversation(t, g)
	bot := "100100000000000008"
	g.botID.Store(&bot)
	perms := int64(discordgo.PermissionViewChannel | discordgo.PermissionSendMessages | discordgo.PermissionCreatePublicThreads | discordgo.PermissionSendMessagesInThreads)
	if err := g.sess.State.GuildAdd(&discordgo.Guild{ID: "g1", Roles: []*discordgo.Role{{ID: "g1", Permissions: perms}},
		Channels: []*discordgo.Channel{{ID: "c1", GuildID: "g1", Type: discordgo.ChannelTypeGuildText}},
		Members:  []*discordgo.Member{{GuildID: "g1", User: &discordgo.User{ID: bot}}}}); err != nil {
		t.Fatal(err)
	}
	logs := debugLog(g)
	fake.setResponse("/messages/head", http.StatusOK, quotesACard("head", `"content":"an answer","components":[`+moreRow+`]`))
	m := &discordgo.MessageCreate{Message: &discordgo.Message{ID: "ask6", ChannelID: "c1", GuildID: "g1", Author: &discordgo.User{ID: "u1", Username: "member"}}}
	g.offerThread(context.Background(), g.sess, m, turn, []string{"head"})
	edit, ok := fake.find(http.MethodPatch, "/messages/head")
	if !ok {
		t.Fatalf("no thread was offered:\n%s", logs)
	}
	rows, content := buttonsOf(t, edit)
	if !sameRows(rows, [][]string{{"more:head"}, {"thr:open:" + turn + ":u1", "thr:stay:" + turn + ":u1"}}) || !strings.HasPrefix(content, "an answer\n-# ") {
		t.Fatalf("the reply says %q with %v, want the offer below it and the other button kept", content, rows)
	}
	var failed int
	if err := g.svc.Store.Reader().QueryRow(`SELECT COUNT(*) FROM conversation_log WHERE decision='skip_edit_failed'`).Scan(&failed); err != nil || failed != 0 {
		t.Errorf("an offer people can see is counted as one that was not shown (%d, %v)", failed, err)
	}
	notesTheComponent(t, logs.String())
}

func TestAThreadIsNamedAfterAMessageThatAnswersACard(t *testing.T) {
	g, fake := gatewayWithFakeDiscord(t)
	g.ActionTimeout = 5 * time.Second
	threadRoom(t, g, "")
	logs := debugLog(g)
	const caller = "100100000000000001" // who wrote the message (rawMessage); someone else presses
	fake.setResponse("/messages/asked", http.StatusOK, quotesACard("asked", `"content":"a question about it"`))
	g.handleThreadComponent(g.sess, &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{ID: "i1", AppID: "app", Token: "tok",
		Type: discordgo.InteractionMessageComponent, GuildID: "g1", ChannelID: "c1", Member: &discordgo.Member{User: &discordgo.User{ID: "other"}},
		Message: &discordgo.Message{ID: "m1", Content: "an answer", MessageReference: &discordgo.MessageReference{MessageID: "asked", ChannelID: "c1"}}}},
		[]string{"thr", "open", "turn1", caller})
	if !g.Wait(5 * time.Second) {
		t.Fatal("thread work did not finish")
	}
	call, ok := fake.find(http.MethodPost, "/messages/m1/threads")
	if !ok {
		t.Fatal("no thread was made")
	}
	var thread struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(call.body), &thread); err != nil || thread.Name != "Member One · a question about it" {
		t.Fatalf("the thread is called %q (%v)", thread.Name, err)
	}
	notesTheComponent(t, logs.String())
}

// Discord answers a send with the message, and the one it answers. The reply is there, so it counts as sent.
func TestAReplyToACardCountsAsSent(t *testing.T) {
	g, fake := gatewayWithFakeDiscord(t)
	logs := debugLog(g)
	fake.setResponse("/messages", http.StatusOK, quotesACard("sent", `"content":"an answer"`))
	said, ids, rep := g.sendReply(context.Background(), g.sess, "g1", "c1", &discordgo.MessageReference{MessageID: "asked", ChannelID: "c1"}, "an answer")
	if said != "an answer" || len(ids) != 1 || ids[0] != "sent" || rep.Sent != 1 || rep.Class != errclass.None {
		t.Fatalf("the reply that was posted counts as %q, %v, %+v:\n%s", said, ids, rep, logs)
	}
}
