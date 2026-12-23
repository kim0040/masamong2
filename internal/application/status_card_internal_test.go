package application

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"masamong/internal/action"
	"masamong/internal/config"
	"masamong/internal/lang"
)

const statusGuild, statusChannel, statusUser = "500000000000000009", "500000000000000008", "500000000000000007"

func askStatus(s *Service, locale string, edit func(*action.Invoker)) map[string]any {
	inv := &action.Invoker{Via: "command", GuildID: statusGuild, ChannelID: statusChannel, UserID: statusUser}
	if edit != nil {
		edit(inv)
	}
	res := s.Execute(context.Background(), action.Request{Action: "runtime.doctor", Locale: locale, Invoker: inv})
	if !res.OK {
		return map[string]any{"refused": *res.Error}
	}
	return res.Output
}

func statusText(t *testing.T, out map[string]any) string {
	t.Helper()
	card, ok := out["card"].(action.Card)
	if !ok || out["features"] != nil || out["problems"] != nil {
		t.Fatalf("want only the short card: %+v", out)
	}
	return card.Text
}

// A member is told what works here in words, in every language, and nothing about the machine or the settings.
func TestAMembersStatusSaysWhatWorksHere(t *testing.T) {
	t.Parallel()
	s := privacyService(t)
	openServers(t, s, nil)
	for _, locale := range lang.Available() {
		text := statusText(t, askStatus(s, locale, nil))
		lines := strings.Split(text, "\n")
		if len(lines) != 2+len(botParts) {
			t.Errorf("%s: %d lines: %s", locale, len(lines), text)
		}
		for _, line := range lines {
			_, state, _ := strings.Cut(line, ": ")
			if state != s.I18n.T(locale, "discord.status.on") && state != s.I18n.T(locale, "discord.status.down") && state != s.I18n.T(locale, "discord.status.off") {
				t.Errorf("%s: no state in words: %q", locale, line)
			}
		}
		if internalName.MatchString(text) || strings.Contains(text, "`") {
			t.Errorf("%s: %s", locale, text)
		}
	}
}

// Those who run the bot get the full list where only they see it. In a room they get what everybody gets, and are
// told where the rest is.
func TestTheFullStatusStaysWithThoseWhoRunTheBot(t *testing.T) {
	t.Parallel()
	s := privacyService(t)
	openServers(t, s, func(d *config.Document) { d.Access.Operators = []string{"500000000000000001"} })
	operator := func(inv *action.Invoker) { inv.UserID = "500000000000000001" }
	manager := func(inv *action.Invoker) { inv.Manager = true }
	for name, c := range map[string]struct {
		who  func(*action.Invoker)
		runs bool
	}{"an operator": {operator, true}, "a server's manager": {manager, true}, "a member": {nil, false}} {
		for _, private := range []bool{true, false} {
			out := askStatus(s, "ko", func(inv *action.Invoker) {
				if c.who != nil {
					c.who(inv)
				}
				inv.Private = private
			})
			if full := out["features"] != nil; full != (c.runs && private) {
				t.Errorf("%s, private %v: the full list: %v", name, private, full)
			} else if !full {
				if hint := strings.Contains(statusText(t, out), "`/상태`"); hint != c.runs {
					t.Errorf("%s, private %v: told where the full list is: %v", name, private, hint)
				}
			}
		}
	}
	if s.Execute(context.Background(), action.Request{Action: "runtime.doctor"}).Output["features"] == nil {
		t.Error("the console and the command line get the full list")
	}
}

func TestStatusFollowsTheRoomTheKeysAndTheSwitches(t *testing.T) {
	t.Parallel()
	s := privacyServiceEnv(t, map[string]string{"MASAMONG_OPENROUTER_KEY": "fixture-only", "MASAMONG_TAVILY_KEY": "fixture-only"})
	room := func(edit func(*config.Document, *config.ChannelPolicy)) {
		t.Helper()
		openServers(t, s, func(d *config.Document) {
			pol := config.DefaultChannelPolicy()
			pol.Respond, pol.Capture = "mention", true
			d.Memory.Capture, d.Memory.Retrieve, d.Features["fortune"] = true, "auto", true
			if edit != nil {
				edit(d, &pol)
			}
			d.Guilds = map[string]config.GuildSettings{statusGuild: {Channels: map[string]config.ChannelPolicy{statusChannel: pol}}}
		})
	}
	want := func(what string, states map[string]string) {
		t.Helper()
		text := statusText(t, askStatus(s, "ko", nil)) + "\n"
		for part, state := range states {
			if !strings.Contains(text, " "+part+": "+s.I18n.T("ko", "discord.status."+state)+"\n") {
				t.Errorf("%s: %s is not %q:\n%s", what, part, state, text)
			}
		}
	}
	const chat, memory, search, images, fortune = "대화", "기억", "웹 검색", "이미지 생성", "운세"

	room(nil)
	want("all is well", map[string]string{chat: partOn, memory: partOn, search: partOn, fortune: partOn, "알림·약속": partOn})
	want("no key for finance, no model for pictures", map[string]string{"시세·환율": partDown, images: partDown})

	room(func(d *config.Document, p *config.ChannelPolicy) { p.Respond = "off" })
	want("it does not talk here", map[string]string{chat: partOff, search: partOn})
	room(func(d *config.Document, p *config.ChannelPolicy) { p.Capture = false })
	want("nothing is kept here", map[string]string{chat: partOn, memory: partOff})
	room(func(d *config.Document, p *config.ChannelPolicy) { d.Memory.Retrieve = "off" })
	want("nothing is looked up", map[string]string{memory: partOff})
	room(func(d *config.Document, p *config.ChannelPolicy) {
		d.Features["fortune"], p.Tools = false, map[string]bool{"search.web": false}
	})
	want("switched off, for everybody or for this room", map[string]string{fortune: partOff, search: partOff})

	room(nil)
	want("all is well again", map[string]string{chat: partOn, fortune: partOn})
	for _, provider := range []string{"openrouter", "tavily"} {
		if err := s.kvSet("provider:"+provider, ProviderHealth{Rejected: true}); err != nil {
			t.Fatal(err)
		}
	}
	want("the services refuse the keys", map[string]string{chat: partDown, memory: partDown, fortune: partDown, search: partDown, "알림·약속": partOn})

	dm := statusText(t, askStatus(s, "ko", func(inv *action.Invoker) { inv.GuildID, inv.Private = "", true }))
	if strings.Contains(dm, " "+memory+": ") {
		t.Errorf("a DM has no room to remember: %s", dm)
	}
}

// Every item the doctor can report has a name in every language, and so has every state.
func TestTheDoctorsItemsHaveNames(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	items, states := map[string]bool{}, map[string]bool{}
	put := regexp.MustCompile(`\br\.put\("([a-z_]+)", (?:"([a-z_]+)")?`)
	other := regexp.MustCompile(`\.(?:liveAny|checkTimezone)\("([a-z_]+)"`)
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range put.FindAllStringSubmatch(string(raw), -1) {
			if items[m[1]] = true; m[2] != "" {
				states[m[2]] = true
			}
		}
		for _, m := range other.FindAllStringSubmatch(string(raw), -1) {
			items[m[1]] = true
		}
	}
	for _, state := range []string{"empty", "pending_index", "unconfigured", "error"} { // memoryDoctor's
		states[state] = true
	}
	if len(items) < 25 || len(states) < 7 {
		t.Fatalf("%d items, %d states: does this test still read the doctor?", len(items), len(states))
	}
	for _, locale := range lang.Available() {
		for item := range items {
			if consoleWord(locale, "feature."+item) == "" {
				t.Errorf("%s: no name for %s", locale, item)
			}
		}
		for state := range states {
			if consoleWord(locale, "state."+state) == "" {
				t.Errorf("%s: no word for %s", locale, state)
			}
		}
	}
}

// A built-in persona is chosen by its name in the reader's language, a newer version of one as well.
func TestBuiltinPersonasHaveNames(t *testing.T) {
	t.Parallel()
	for id := range config.BuiltinPersonas() {
		for _, locale := range lang.Available() {
			if consoleWord(locale, "persona.name."+id) == "" {
				t.Errorf("%s: no name for %s", locale, id)
			}
		}
	}
}
