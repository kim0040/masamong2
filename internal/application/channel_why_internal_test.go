package application

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"masamong/internal/action"
	"masamong/internal/config"
	"masamong/internal/tools"
)

// roomGateway is a connected bot with these permissions in every room.
type roomGateway struct {
	offlineGateway
	perms int64
}

func (roomGateway) Connected() bool                            { return true }
func (g roomGateway) Permissions(string, string) (int64, bool) { return g.perms, true }

// "Why no answer?": every state that keeps the bot silent in a room names itself, and only it; a room that answers has
// no such reason. What a message goes through (AnswersHere) says the same.
func TestWhyNoAnswerNamesWhatBlocks(t *testing.T) {
	t.Parallel()
	const room = "100100000000000401"
	respond := func(d *config.Document, edit func(*config.ChannelPolicy)) {
		pol := d.Guilds[awayGuild].Channels[room]
		edit(&pol)
		d.Guilds[awayGuild].Channels[room] = pol
	}
	limit := func(perDay, perRoom int) func(*config.Document) {
		return func(d *config.Document) {
			if d.Tools == nil {
				d.Tools = map[string]tools.Settings{}
			}
			d.Tools["chat.respond"] = tools.Settings{Limits: tools.Limits{PerDay: perDay, PerChannelPerDay: perRoom}}
		}
	}
	for _, c := range []struct {
		name   string
		config func(*config.Document)
		do     func(*testing.T, *Service)
		want   string // the reasons in order; "-" before a note
		closed bool   // a call of the bot is refused by the turn's own gate
	}{
		{name: "an answering room", want: "-mention -name_judged"},
		{name: "not connected", do: func(_ *testing.T, s *Service) { s.SetDiscord(offlineGateway{}) }, want: "discord_down -mention -name_judged"},
		{name: "Discord off", config: func(d *config.Document) { d.Discord.Enabled = false }, want: "discord_off -mention -name_judged"},
		{name: "content off", config: func(d *config.Document) { d.Discord.MessageContent = false }, want: "content_off -mention -name_judged"},
		{name: "no permission", do: func(_ *testing.T, s *Service) { s.SetDiscord(roomGateway{perms: 1 << 10}) }, want: "perms -mention -name_judged"},
		{name: "embeds only", do: func(_ *testing.T, s *Service) { s.SetDiscord(roomGateway{perms: 1<<10 | 1<<11 | 1<<16}) }, want: "-perms -mention -name_judged"},
		{name: "answers off", config: func(d *config.Document) { respond(d, func(p *config.ChannelPolicy) { p.Respond = "off" }) }, want: "respond_off"},
		{name: "commands only", config: func(d *config.Document) { respond(d, func(p *config.ChannelPolicy) { p.Respond = "command" }) }, want: "respond_command"},
		{name: "everything", config: func(d *config.Document) { respond(d, func(p *config.ChannelPolicy) { p.Respond = "always" }) }, want: "-to_someone"},
		{name: "name off", config: func(d *config.Document) { respond(d, func(p *config.ChannelPolicy) { p.NameCall = "off" }) }, want: "-mention -name_off"},
		{name: "name always", config: func(d *config.Document) { respond(d, func(p *config.ChannelPolicy) { p.NameCall = "always" }) }, want: "-mention"},
		{name: "paused here", do: pauseRoom(`{"scope":"channel","guild_id":"` + awayGuild + `","channel_id":"` + room + `"}`), want: "paused_channel -mention -name_judged", closed: true},
		{name: "paused server", do: pauseRoom(`{"scope":"guild","guild_id":"` + awayGuild + `"}`), want: "paused_guild -mention -name_judged", closed: true},
		{name: "paused everywhere", do: pauseRoom(`{}`), want: "paused_all -mention -name_judged", closed: true},
		{name: "tool off here", config: func(d *config.Document) {
			respond(d, func(p *config.ChannelPolicy) { p.Tools = map[string]bool{"chat.respond": false} })
		}, want: "chat_off -mention -name_judged", closed: true},
		{name: "budget spent", config: func(d *config.Document) { d.Limits.MonthlyBudgetUSD = "1" }, do: func(t *testing.T, s *Service) {
			eng, err := s.MemoryEngine()
			if err != nil {
				t.Fatal(err)
			}
			if err := eng.Store.AddSpend("chat", 2, 1); err != nil {
				t.Fatal(err)
			}
		}, want: "budget -mention -name_judged", closed: true},
		{name: "day's limit", config: limit(1, 0), do: oneReply(room), want: "limit_per_day -mention -name_judged"},
		{name: "room's limit", config: limit(0, 1), do: oneReply(room), want: "limit_per_channel_per_day -mention -name_judged"},
		{name: "another room's limit", config: limit(0, 1), do: oneReply("100100000000000402"), want: "-mention -name_judged"},
		{name: "a blocked person", config: func(d *config.Document) { d.Access.BlockedUsers = []string{"100100000000000999"} }, want: "-mention -name_judged -blocked_people"},
		{name: "last turn failed", do: func(t *testing.T, s *Service) {
			for i, outcome := range []string{"answered", "error"} {
				if _, err := s.Store.DB.Exec(`INSERT INTO turn_log(id, at, day, hour, guild_id, channel_id, outcome, body) VALUES(?,?,'2026-10-11',9,?,?,?,'{}')`,
					fmt.Sprint("t", i), fmt.Sprintf("2026-10-11T09:00:0%dZ", i), awayGuild, room, outcome); err != nil {
					t.Fatal(err)
				}
			}
		}, want: "-mention -name_judged -last_failed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := privacyServiceEnv(t, map[string]string{"MASAMONG_OPENROUTER_KEY": "fixture-only"})
			awayConfig(t, s, func(d *config.Document) {
				d.Discord.Enabled, d.Discord.MessageContent = true, true
				d.Guilds[awayGuild].Channels[room] = config.ChannelPolicy{Respond: "mention"}
				if c.config != nil {
					c.config(d)
				}
			})
			s.SetDiscord(roomGateway{perms: permAdministrator})
			if c.do != nil {
				c.do(t, s)
			}
			out := s.Execute(context.Background(), action.Request{Action: "channels.why", Locale: "ko", Input: mustRaw(t, map[string]any{"guild_id": awayGuild, "channel_id": room})})
			if !out.OK {
				t.Fatalf("channels.why: %+v", out.Error)
			}
			var got []string
			blocked := false
			for _, w := range out.Output["gates"].([]map[string]any) {
				key := w["key"].(string)
				if w["blocks"] == true {
					blocked = true
				} else {
					key = "-" + key
				}
				got = append(got, key)
				if text := w["text"].(string); text == "" || strings.HasPrefix(text, "why.") || strings.Contains(text, "{") || w["route"] == "" {
					t.Errorf("%s: text %q, route %q", key, text, w["route"])
				}
			}
			if s := strings.Join(got, " "); s != c.want || out.Output["silent"] != blocked {
				t.Errorf("reasons %q, silent %v, want %q", s, out.Output["silent"], c.want)
			}
			if open := s.AnswersHere(awayGuild, room, "100100000000000001"); open == c.closed {
				t.Errorf("the turn's own gate says open=%v", open)
			}
		})
	}
}

func pauseRoom(input string) func(*testing.T, *Service) {
	return func(t *testing.T, s *Service) {
		if r := s.Execute(context.Background(), action.Request{Action: "runtime.pause", Input: json.RawMessage(input)}); !r.OK {
			t.Fatal(r.Error)
		}
	}
}

// oneReply takes one reply in a room from the limits, as a turn does.
func oneReply(room string) func(*testing.T, *Service) {
	return func(t *testing.T, s *Service) {
		if err := s.chatGate(ChatInput{GuildID: awayGuild, ChannelID: room, SpeakerID: "100100000000000001"}); err != nil {
			t.Fatal(err)
		}
	}
}

func mustRaw(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
