package application

import (
	"strings"
	"testing"

	"masamong/internal/action"
	"masamong/internal/config"
)

// settledGateway works with the settings and the token it was made with.
type settledGateway struct {
	DiscordInfo
	runs  config.Discord
	token string
	bot   string
}

func (g settledGateway) Connected() bool { return true }

func (g settledGateway) BotUser() (string, string) { return g.bot, "" }

func (g settledGateway) RunsWith(d config.Discord, token string) bool {
	return d.MessageContent == g.runs.MessageContent && token == g.token
}

// The gateway takes up its settings when the service starts: a change saved since then asks for a restart, on the
// home page and on the connections page, until the gateway works with it.
func TestAChangedDiscordSettingWaitsForARestart(t *testing.T) {
	t.Parallel()
	s := privacyServiceEnv(t, map[string]string{"MASAMONG_OPENROUTER_KEY": "fixture-only"})
	s.Daemon = true
	set := func(edit func(*config.Discord)) {
		t.Helper()
		awayConfig(t, s, func(d *config.Document) { edit(&d.Discord) })
	}
	set(func(d *config.Discord) { d.Enabled = false })
	if s.discordRestartPending() {
		t.Fatal("a bot that is off waits for nothing")
	}
	set(func(d *config.Discord) { d.Enabled, d.MessageContent = true, false })
	if s.discordRestartPending() {
		t.Fatal("without a token the next start would not connect either")
	}
	s.SetEnvForTest(t, "MASAMONG_DISCORD_TOKEN", "fixture-one")
	if !s.discordRestartPending() || !s.restartPending() {
		t.Fatal("the first token starts the gateway only at the next start")
	}
	s.SetDiscord(settledGateway{DiscordInfo: roomGateway{perms: permAdministrator}, runs: s.Doc().Discord, token: "fixture-one"})
	if s.discordRestartPending() {
		t.Fatal("the gateway works with what is saved")
	}
	set(func(d *config.Discord) { d.MessageContent = true })
	if !s.discordRestartPending() || s.storageRestartPending() {
		t.Fatal("a changed setting goes unnoticed, or counts as one of the storage")
	}
	set(func(d *config.Discord) { d.MessageContent = false })
	if s.discordRestartPending() {
		t.Fatal("the setting is back to what the gateway works with")
	}
	s.SetEnvForTest(t, "MASAMONG_DISCORD_TOKEN", "fixture-two")
	if !s.discordRestartPending() {
		t.Fatal("another token goes unnoticed")
	}
	s.SetEnvForTest(t, "MASAMONG_DISCORD_TOKEN", "fixture-one")
	set(func(d *config.Discord) { d.Enabled, d.MessageContent = false, false })
	if !s.discordRestartPending() {
		t.Fatal("a bot that was turned off stays online until the restart")
	}
	s.Daemon = false
	if s.restartPending() {
		t.Fatal("a command line has no gateway to compare with")
	}
}

// Somebody changed the token to another bot's. Until the restart the old bot is still connected, and an invite for it
// would bring the wrong bot into the server.
func TestTheInviteIsForTheBotOfTheSavedToken(t *testing.T) {
	t.Parallel()
	const old, next = "900000000000000009", "900000000000000010"
	s := privacyServiceEnv(t, map[string]string{"MASAMONG_OPENROUTER_KEY": "fixture-only"})
	s.Daemon = true
	awayConfig(t, s, func(d *config.Document) { d.Discord.Enabled = true })
	connected := func(bot, token string) {
		s.SetDiscord(settledGateway{DiscordInfo: roomGateway{perms: permAdministrator}, runs: s.Doc().Discord, token: token, bot: bot})
	}
	invited := func(want string) {
		t.Helper()
		r := s.channelsInvite(action.Request{})
		if url, _ := r.Output["url"].(string); !r.OK || !strings.Contains(url, "client_id="+want+"&") {
			t.Fatalf("invite for %s: %v %v", want, r.Output, r.Error)
		}
	}
	s.SetEnvForTest(t, "MASAMONG_DISCORD_TOKEN", "fixture-one")
	connected(old, "fixture-one")
	invited(old) // nobody has asked Discord about the token yet: the connected bot knows who it is
	s.SetEnvForTest(t, "MASAMONG_DISCORD_TOKEN", "fixture-two")
	awayConfig(t, s, func(d *config.Document) { d.Instance.ExpectedBotID = next }) // what discord.check writes
	invited(next)
	connected(next, "fixture-two")
	invited(next)
	connected("", "fixture-two") // connected, but Discord has not said yet who it is
	invited(next)
}

// The bot is to answer in a room and remember it, but may not read messages: the home page says so. Where the operator
// wants commands only, or no memory, reading nothing is a choice.
func TestAMemoryThatMayNotReadSaysSo(t *testing.T) {
	t.Parallel()
	const room = "100100000000000401"
	for _, c := range []struct {
		name            string
		respond         string
		content, memory bool
		want            bool
	}{
		{"answers when called", "mention", false, true, true},
		{"answers everything", "always", false, true, true},
		{"may read", "mention", true, true, false},
		{"commands only", "command", false, true, false},
		{"no memory", "mention", false, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := privacyServiceEnv(t, map[string]string{"MASAMONG_OPENROUTER_KEY": "fixture-only"})
			awayConfig(t, s, func(d *config.Document) {
				d.Discord.Enabled, d.Discord.MessageContent, d.Memory.Capture = true, c.content, c.memory
				d.Guilds = map[string]config.GuildSettings{awayGuild: {Channels: map[string]config.ChannelPolicy{room: {Respond: c.respond}}}}
			})
			s.SetDiscord(roomGateway{perms: permAdministrator})
			if got := hasAttention(bothAttention(t, s), "content_off", "warn"); got != c.want {
				t.Fatalf("the home page says so: %v, want %v", got, c.want)
			}
		})
	}
}
