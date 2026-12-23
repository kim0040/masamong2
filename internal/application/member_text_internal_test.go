package application

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"masamong/internal/action"
	"masamong/internal/config"
	"masamong/internal/errcode"
	"masamong/internal/lang"
	"masamong/internal/tools"
)

var internalName = regexp.MustCompile(`[a-z]+\.[a-z_]+`)

// asMember runs an action the way a member's command does.
func asMember(s *Service, act, locale string, in map[string]any, slash bool) action.Result {
	raw, _ := json.Marshal(in)
	return s.Execute(context.Background(), action.Request{Action: act, Locale: locale, Input: raw,
		Invoker: &action.Invoker{Via: "command", GuildID: "500000000000000009", ChannelID: "500000000000000008", UserID: "500000000000000007", Slash: slash}})
}

// openServers serves every server and lets typed commands run.
func openServers(t *testing.T, s *Service, edit func(*config.Document)) {
	t.Helper()
	if r := s.mutateConfig(action.Request{}, func(d *config.Document) error {
		off := false
		d.Access.ServerApproval, d.Discord.MessageContent = &off, true
		if edit != nil {
			edit(d)
		}
		return nil
	}); !r.OK {
		t.Fatalf("%+v", r.Error)
	}
}

// Every sentence about a tool calls it what people call it, in every language, never by its id.
func TestSentencesNameToolsInWords(t *testing.T) {
	t.Parallel()
	s := privacyService(t)
	registry := s.toolRegistry()
	if len(registry) < 10 {
		t.Fatalf("%d tools", len(registry))
	}
	for _, locale := range lang.Available() {
		for _, r := range registry {
			name := s.toolName(locale, r.ID)
			for _, key := range []string{"tool.limited", "tool.cooldown", "tool.disabled", "tool.channel_off", "tool.not_for_surface", "tool.http_failed", "tool.missing_params", "tool.key_too_short"} {
				if text := s.I18n.T(locale, key, "tool", name, "used", 3, "limit", 3, "seconds", 20, "params", "city"); internalName.MatchString(text) || strings.Contains(text, "{") {
					t.Errorf("%s %s of %s: %q", locale, key, r.ID, text)
				}
			}
		}
	}
}

// The result carries the name for the sentence and the id beside it.
func TestALimitedToolIsNamedInTheResult(t *testing.T) {
	t.Parallel()
	s := privacyService(t)
	openServers(t, s, func(d *config.Document) {
		d.Tools = map[string]tools.Settings{"help.version": {Limits: tools.Limits{PerDay: 1}},
			"city.data": {Aliases: []string{"버스"}, Description: "bus", Params: []tools.Param{{Name: "stop", Required: true, Description: "정류장 번호"}}, HTTP: &tools.HTTP{URL: "https://example.com/{stop}"}}}
	})
	if r := asMember(s, "help.version", "ko", nil, false); !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	r := asMember(s, "help.version", "ko", nil, false)
	if r.OK || r.Error.MessageKey != "tool.limited" || r.Error.Args["tool_id"] != "help.version" || r.Error.Args["tool"] != s.toolName("ko", "help.version") || internalName.MatchString(r.Error.Message) {
		t.Errorf("limited: %+v", r.Error)
	}
	// an operator's own tool goes by its command word, and its inputs by the operator's words for them
	r = asMember(s, "city.data", "ko", nil, false)
	if r.OK || r.Error.MessageKey != "tool.missing_params" || r.Error.Args["tool"] != "버스" || r.Error.Args["params"] != "정류장 번호" || !IsInputError(r) {
		t.Errorf("missing input: %+v", r.Error)
	}
}

// A command is written the way the person can send it: typed with the prefix, or as a slash command.
func TestCommandsAreWrittenAsThePersonCanSendThem(t *testing.T) {
	t.Parallel()
	s := privacyService(t)
	s.SetCommandMenu([]CommandHint{{Name: "search", Action: "search.web"}, {Name: "fortune", Action: "fortune.query"}, {Name: "zodiac", Action: "fortune.query"}})
	typed, slash := &action.Invoker{Via: "command", GuildID: "1", ChannelID: "2", UserID: "3"}, &action.Invoker{Via: "command", GuildID: "1", ChannelID: "2", UserID: "3", Slash: true}
	word := func(inv *action.Invoker, locale, name string) string {
		return s.commandWord(action.Request{Locale: locale, Invoker: inv}, name)
	}
	openServers(t, s, nil)
	for _, c := range []struct{ got, want, what string }{
		{word(typed, "ko", "search"), "!검색", "typed"},
		{word(slash, "ko", "search"), "/검색", "slash"},
		{word(nil, "ko", "search"), "!검색", "the console"},
		{word(typed, "en", "search"), "!search", "typed in English"},
	} {
		if c.got != c.want {
			t.Errorf("%s: %q, want %q", c.what, c.got, c.want)
		}
	}
	openServers(t, s, func(d *config.Document) {
		d.Discord.CommandPrefix = "?"
		d.Tools = map[string]tools.Settings{"search.web": {Aliases: []string{"찾아"}}, "fortune.query": {Aliases: []string{"점"}}}
	})
	if got := word(typed, "ko", "search"); got != "?찾아" {
		t.Errorf("the operator's word: %q", got)
	}
	// the operator's words replace those of the first command on a tool only
	if first, second := word(typed, "ko", "fortune"), word(typed, "ko", "zodiac"); first != "?점" || second == "?점" {
		t.Errorf("fortune %q zodiac %q", first, second)
	}
	openServers(t, s, func(d *config.Document) { d.Discord.MessageContent = false })
	if got := word(&action.Invoker{Via: "chat", GuildID: "1", ChannelID: "2", UserID: "3"}, "ko", "search"); got != "/검색" {
		t.Errorf("typed commands are not read here: %q", got)
	}
	if got := word(typed, "ko", "search"); got != "?찾아" {
		t.Errorf("one was just read: %q", got)
	}
	if got := word(&action.Invoker{Via: "command", ChannelID: "2", UserID: "3"}, "ko", "search"); got != "?찾아" {
		t.Errorf("a DM is read without the intent: %q", got)
	}
}

// A command sent without its words is answered with how to write it: nothing is looked up, counted or asked of a
// model.
func TestACommandWithoutItsWordsShowsHowToWriteIt(t *testing.T) {
	t.Parallel()
	s := privacyServiceEnv(t, map[string]string{"MASAMONG_OPENROUTER_KEY": "fixture-only"})
	openServers(t, s, func(d *config.Document) {
		d.Tools = map[string]tools.Settings{}
		for id := range wordsNeeded {
			d.Tools[id] = tools.Settings{Limits: tools.Limits{PerDay: 1}}
		}
	})
	for id, need := range wordsNeeded {
		for _, locale := range lang.Available() {
			for try := 0; try < 2; try++ { // twice: the first did not use the day's only call
				r := asMember(s, id, locale, map[string]any{need.input: "  "}, false)
				if r.OK || r.Error.MessageKey != need.key || !strings.Contains(r.Error.Message, "`"+s.commandWord(action.Request{Locale: locale}, need.command)+" ") {
					t.Fatalf("%s %s: %+v", locale, id, r.Error)
				}
				if !IsInputError(r) || Unanswered(r) {
					t.Errorf("%s: the sentence is the answer", id)
				}
			}
		}
	}
	// what the console or the conversation sends is told as before
	if r := s.Execute(t.Context(), action.Request{Action: "search.web", Input: []byte(`{"query":""}`)}); r.OK || r.Error.MessageKey == "usage.search" {
		t.Errorf("console: %+v", r.Error)
	}
}

// Only who can change the settings is told where.
func TestSetupAdviceIsForOperators(t *testing.T) {
	t.Parallel()
	s := privacyService(t)
	openServers(t, s, func(d *config.Document) { d.Access.Operators = []string{"500000000000000001"} })
	card := func(user string) string {
		req := action.Request{Action: "images.generate", Locale: "ko", Input: []byte(`{"prompt":"고양이"}`)}
		if user != "" {
			req.Invoker = &action.Invoker{Via: "command", GuildID: "1", ChannelID: "2", UserID: user}
		}
		c, _ := s.images(t.Context(), req).Output["card"].(action.Card)
		return c.Text
	}
	if got := card("500000000000000002"); got != s.I18n.T("ko", "tool.not_ready") {
		t.Errorf("member: %q", got)
	}
	for _, who := range []string{"", "500000000000000001"} {
		if got := card(who); got != s.I18n.T("ko", "image.unconfigured") {
			t.Errorf("%q: %q", who, got)
		}
	}
}

// What is wrong with a profile or a setting is said, with the values that were sent.
func TestWrongValuesAreNamed(t *testing.T) {
	t.Parallel()
	s := privacyService(t)
	for in, want := range map[string]string{"1990-13-40": "fortune.bad_date", "1990-01-01 25:00": "", "": "fortune.bad_date"} {
		if _, bad := s.parseProfile(map[string]any{"text": in}); bad != want {
			t.Errorf("%q: %q, want %q", in, bad, want)
		}
	}
	if _, bad := s.parseProfile(map[string]any{"birth_date": "1990-01-01", "birth_time": "25:00"}); bad != "fortune.bad_birth_time" {
		t.Errorf("birth time: %q", bad)
	}
	if _, bad := s.parseProfile(map[string]any{"birth_date": "1990-01-01", "gender": "?"}); bad != "fortune.bad_gender" {
		t.Errorf("gender: %q", bad)
	}
	for _, c := range []struct {
		in        map[string]any
		key, says string
	}{
		{map[string]any{"timezone": "Asia/Soul"}, "prefs.bad_timezone", "Asia/Soul"},
		{map[string]any{"locale": "xx"}, "prefs.bad_language", "Español"},
		{map[string]any{"quiet_start": "25:00", "quiet_end": "07:00"}, "fortune.bad_time", "07:30"},
		{map[string]any{"quiet_start": "23:00"}, "prefs.quiet_pair", "23:00-07:00"},
		{map[string]any{"weather_region": strings.Repeat("가", 41)}, "prefs.region_long", "40"},
	} {
		c.in["user_id"] = "500000000000000007"
		raw, _ := json.Marshal(c.in)
		r := s.Execute(t.Context(), action.Request{Action: "preferences.set", Locale: "ko", Input: raw})
		if r.OK || r.Error.Code != errcode.InvalidInput || r.Error.MessageKey != c.key || !strings.Contains(r.Error.Message, c.says) || !IsInputError(r) {
			t.Errorf("%v: %+v", c.in, r.Error)
		}
	}
}

// A room that saves nothing cannot be summarized. A member reads who can change that, and with which command; an
// operator reads what to switch on in the console.
func TestARoomThatSavesNothingSaysWhoCanChangeThat(t *testing.T) {
	t.Parallel()
	s := privacyServiceEnv(t, map[string]string{"MASAMONG_OPENROUTER_KEY": "fixture-only"})
	text := func(act string, slash bool) string {
		t.Helper()
		r := asMember(s, act, "ko", nil, slash)
		card, ok := r.Output["card"].(action.Card)
		if !r.OK || !ok {
			t.Fatalf("%+v %v", r.Error, r.Output)
		}
		return card.Text
	}
	openServers(t, s, func(d *config.Document) { d.Memory.Capture = true })
	if r := s.Execute(t.Context(), action.Request{Action: "channels.configure",
		Input: []byte(`{"guild_id":"500000000000000009","channel_id":"500000000000000008","capture":false}`)}); !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	if got := text("summaries.channel", true); !strings.Contains(got, "/관리") || strings.Contains(got, "콘솔") {
		t.Errorf("after a slash command: %q", got)
	}
	if got := text("summaries.channel", false); !strings.Contains(got, "!관리") {
		t.Errorf("after a typed command: %q", got)
	}
	openServers(t, s, func(d *config.Document) { d.Memory.Capture = false })
	if got := text("summaries.channel", true); strings.Contains(got, "/관리") || strings.Contains(got, "콘솔") || !strings.Contains(got, "봇 운영자") {
		t.Errorf("a server manager cannot change it: %q", got)
	}
	openServers(t, s, func(d *config.Document) {
		d.Memory.Capture, d.Access.Operators = true, []string{"500000000000000007"}
	})
	if got := text("summaries.channel", true); !strings.Contains(got, "콘솔") {
		t.Errorf("an operator: %q", got)
	}
}
