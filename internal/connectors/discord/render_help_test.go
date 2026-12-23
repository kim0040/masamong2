package discord

import (
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"masamong/internal/action"
	"masamong/internal/application"
	"masamong/internal/config"
	"masamong/internal/tools"
)

// everythingOn is a bot with a (made-up) key for every service, a model for every role and no server waiting for
// approval. It answers mentions in every room.
func everythingOn(t *testing.T) *application.Service {
	t.Helper()
	for _, name := range []string{"KMA", "KAKAO", "FINNHUB", "EXCHANGERATE", "TAVILY", "OPENROUTER"} {
		t.Setenv("MASAMONG_"+name+"_KEY", "fixture-only")
	}
	svc := svcForTest(t)
	changeConfig(t, svc, func(d *config.Document) {
		off := false
		d.Access.ServerApproval, d.Discord.MessageContent = &off, true
		d.Models["image"] = config.Model{Provider: d.Models["response"].Provider, Model: "shared/picture"}
		for name := range d.Features {
			d.Features[name] = true
		}
	})
	return svc
}

func changeConfig(t *testing.T, svc *application.Service, edit func(*config.Document)) {
	t.Helper()
	raw, err := config.Marshal(svc.Doc())
	if err != nil {
		t.Fatal(err)
	}
	doc, err := config.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	edit(&doc)
	if raw, err = config.Marshal(doc); err != nil {
		t.Fatal(err)
	}
	if res := svc.Execute(t.Context(), action.Request{Action: "config.apply", Input: mustJSON(map[string]any{
		"yaml": string(raw), "base_revision": svc.Revision()})}); !res.OK {
		t.Fatalf("%+v", res.Error)
	}
}

var bothSurfaces = config.Discord{CommandPrefix: "!", MessageContent: true, RegisterCommands: true}

func helpCard(svc *application.Service, cfg config.Discord, ictx InvokeContext) Rendered {
	g := &Gateway{svc: svc, cfg: cfg}
	return g.renderInvoked(action.Result{OK: true, Action: "help.version"}, Command{Name: "help", Action: "help.version"}, ictx)
}

func helpText(svc *application.Service, cfg config.Discord, ictx InvokeContext) string {
	var parts []string
	for _, e := range helpCard(svc, cfg, ictx).Embeds() {
		parts = append(parts, e.Description)
	}
	return strings.Join(parts, "\n")
}

func memberIn(locale string) InvokeContext {
	return InvokeContext{Locale: locale, GuildID: "500000000000000009", ChannelID: "500000000000000008", UserID: "500000000000000007"}
}

// Every command a person can run is listed once, on one line, in every language, and the card always fits a message.
func TestHelpListsEachCommandOnce(t *testing.T) {
	svc := everythingOn(t)
	line := regexp.MustCompile("(?m)^`[/!]")
	for _, locale := range []string{"ko", "en", "ja", "es", "zh-Hans"} {
		for _, manager := range []bool{false, true} {
			ictx := memberIn(locale)
			ictx.Manager = manager
			card, text := helpCard(svc, bothSurfaces, ictx), helpText(svc, bothSurfaces, ictx)
			want := 0
			for _, c := range Commands() {
				if c.PrefixOnly || c.Name == "help" {
					continue
				}
				listed := strings.Count(text, "\n`/"+LocalName(svc.I18n, c, locale)+"`")
				if visible := !c.ManagersOnly || manager; visible {
					want++
					if listed != 1 || !strings.Contains(text, " — "+LocalDesc(svc.I18n, c, locale)) {
						t.Errorf("%s manager=%v: /%s is listed %d times", locale, manager, c.Name, listed)
					}
				} else if listed != 0 {
					t.Errorf("%s: a member is shown /%s", locale, c.Name)
				}
			}
			if got := len(line.FindAllString(text, -1)); got != want {
				t.Errorf("%s manager=%v: %d command lines, want %d", locale, manager, got, want)
			}
			if strings.Contains(text, "discord.") || strings.Contains(text, "{") {
				t.Errorf("%s: a text is missing: %s", locale, text)
			}
			total := utf8.RuneCountInString(card.Embed.Title)
			for _, e := range card.Embeds() {
				if n := utf8.RuneCountInString(e.Description); n > embedDescMax {
					t.Errorf("%s: %d characters in one embed", locale, n)
				} else {
					total += n
				}
			}
			if total > embedTotalMax {
				t.Errorf("%s: %d characters in one message", locale, total)
			}
		}
	}
	for _, c := range Commands() {
		n := 0
		for _, group := range helpGroups {
			if slices.Contains(group.names, c.Name) {
				n++
			}
		}
		if want := !c.PrefixOnly && c.Name != "help"; n > 1 || (n == 1) != want {
			t.Errorf("%s is in %d subjects of the help", c.Name, n)
		}
	}
}

// The first lines say how to talk to the bot, and only where that works.
func TestHelpSaysHowToTalkToTheBot(t *testing.T) {
	svc := everythingOn(t)
	name := svc.Doc().BotNames()[0]
	call, named, free := svc.I18n.T("ko", "discord.help.talk_call"), svc.I18n.T("ko", "discord.help.talk_name", "name", name), svc.I18n.T("ko", "discord.help.talk_free")
	room := func(edit func(*config.ChannelPolicy)) {
		changeConfig(t, svc, func(d *config.Document) {
			pol := config.DefaultChannelPolicy()
			edit(&pol)
			d.Guilds = map[string]config.GuildSettings{"500000000000000009": {Channels: map[string]config.ChannelPolicy{"500000000000000008": pol}}}
		})
	}
	for _, c := range []struct {
		name string
		edit func(*config.ChannelPolicy)
		want string
	}{
		{"mentions and the name", func(p *config.ChannelPolicy) { p.Respond, p.NameCall = "mention", "addressed" }, named},
		{"mentions only", func(p *config.ChannelPolicy) { p.Respond, p.NameCall = "mention", "off" }, call},
		{"everything", func(p *config.ChannelPolicy) { p.Respond = "always" }, free},
		{"commands only", func(p *config.ChannelPolicy) { p.Respond = "command" }, ""},
		{"nothing", func(p *config.ChannelPolicy) { p.Respond = "off" }, ""},
		{"no chat here", func(p *config.ChannelPolicy) { p.Respond, p.Tools = "mention", map[string]bool{"chat.respond": false} }, ""},
	} {
		room(c.edit)
		text := helpText(svc, bothSurfaces, memberIn("ko"))
		for _, sentence := range []string{call, named, free} {
			if got := strings.Contains(text, sentence); got != (sentence == c.want) {
				t.Errorf("%s: %q is there: %v", c.name, sentence, got)
			}
		}
		if asks := strings.Contains(text, svc.I18n.T("ko", "discord.help.ask.weather")); asks != (c.want != "") {
			t.Errorf("%s: examples of what to ask for: %v", c.name, asks)
		}
	}

	room(func(p *config.ChannelPolicy) {
		p.Respond, p.Tools = "mention", map[string]bool{"search.web": false}
	})
	text := helpText(svc, bothSurfaces, memberIn("ko"))
	if strings.Contains(text, svc.I18n.T("ko", "discord.help.ask.search")) || strings.Contains(text, "`/검색`") || !strings.Contains(text, svc.I18n.T("ko", "discord.help.ask.image")) {
		t.Errorf("a tool this room does not have is offered: %s", text)
	}

	// a bot without a model does not talk
	if text := helpText(svcForTest(t), bothSurfaces, memberIn("ko")); strings.Contains(text, svc.I18n.T("ko", "discord.help.ask.weather")) || strings.Contains(text, named) {
		t.Errorf("without a model: %s", text)
	}
}

// Without slash commands, without the intent for messages, or in a DM, the help offers what works there.
func TestHelpOffersOnlyWhatCanRun(t *testing.T) {
	svc := svcForTest(t)
	withoutWorldWeather(t, svc)
	help := func(cfg config.Discord) string { return helpText(svc, cfg, memberIn("ko")) }
	both := help(bothSurfaces)
	if !strings.Contains(both, "`/투표`") || strings.Contains(both, "!투표") || !strings.Contains(both, "`!`") || strings.Contains(both, "날씨` —") {
		t.Errorf("both ways, and no weather without a service: %s", both)
	}
	if text := help(config.Discord{CommandPrefix: "!", RegisterCommands: true}); strings.Contains(text, "!") || !strings.Contains(text, "`/투표`") {
		t.Errorf("without the message-content intent \"!\" commands cannot run and must not be offered: %s", text)
	}
	if text := help(config.Discord{CommandPrefix: "!", MessageContent: true}); strings.Contains(text, "/") || !strings.Contains(text, "`!투표`") {
		t.Errorf("slash commands that are not registered must not be offered: %s", text)
	}
	if text := help(config.Discord{MessageContent: true, RegisterCommands: true}); strings.Contains(text, "`!") {
		t.Errorf("an empty prefix turns typed commands off: %s", text)
	}

	dm := InvokeContext{Locale: "ko", ChannelID: "500000000000000001", UserID: "500000000000000007", Private: true}
	text := helpText(svc, config.Discord{CommandPrefix: "!", RegisterCommands: true}, dm)
	if !strings.Contains(text, "`!`") {
		t.Errorf("a DM needs no intent: %s", text)
	}
	for _, absent := range []string{"/랭킹", "/요약", "/내기억", "/잊어줘", "/관리"} {
		if strings.Contains(text, absent) {
			t.Errorf("%s works only in a server: %s", absent, text)
		}
	}
	if !strings.Contains(text, "`/개인정보`") || !strings.Contains(text, "`/알림`") {
		t.Errorf("a DM: %s", text)
	}
}

// A typed word that is not the command's name, and the operator's own commands, are written as they work.
func TestHelpShowsTheOperatorsWords(t *testing.T) {
	svc := svcForTest(t)
	changeConfig(t, svc, func(d *config.Document) {
		d.Tools = map[string]tools.Settings{
			"polls.create": {Aliases: []string{"골라"}},
			"bus.arrival": {Aliases: []string{"버스", "정류장"}, Description: "Arrival times of a stop.", HTTP: &tools.HTTP{URL: "https://bus.example.com/{stop}"},
				Params: []tools.Param{{Name: "stop", Description: "정류장 이름", Required: true}}},
		}
	})
	text := helpText(svc, bothSurfaces, memberIn("ko"))
	for _, want := range []string{"`/투표` (`!골라`) — ", "\n`!버스 <정류장 이름>`"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q is missing: %s", want, text)
		}
	}
	for _, absent := range []string{"bus.arrival", "Arrival times", "정류장`"} {
		if strings.Contains(text, absent) {
			t.Errorf("%q is shown: %s", absent, text)
		}
	}
	if text := helpText(svc, config.Discord{RegisterCommands: true}, memberIn("ko")); strings.Contains(text, "버스") {
		t.Errorf("no typed commands here: %s", text)
	}
}

// Those who run the bot see every part of the check with its name and its state in words, in every language.
func TestTheFullStatusHasNamesAndStates(t *testing.T) {
	svc := everythingOn(t)
	for _, locale := range []string{"ko", "en", "ja", "es", "zh-Hans"} {
		in := memberIn(locale)
		res := svc.Execute(t.Context(), action.Request{Action: "runtime.doctor", Locale: locale,
			Invoker: &action.Invoker{Via: "command", GuildID: in.GuildID, ChannelID: in.ChannelID, UserID: in.UserID, Manager: true, Private: true}})
		card := Render(svc.I18n, res, Command{Name: "status", Action: "runtime.doctor", Ephemeral: true}, locale)
		lines := strings.Split(card.Embed.Description, "\n")
		if len(lines) < 20 || !card.Ephemeral {
			t.Errorf("%s: %d lines, only for them: %v", locale, len(lines), card.Ephemeral)
		}
		line := regexp.MustCompile(`^[🟢🟡🔴⚫] [^:]+: \S`)
		for _, l := range lines {
			name, _, _ := strings.Cut(l, ": ")
			if !line.MatchString(l) || strings.Contains(name, "_") {
				t.Errorf("%s: %q", locale, l)
			}
		}
	}
}

// The name to call the bot by is one the reader can type: the Korean one only where the text is Korean.
func TestHelpNamesTheBotInLettersTheReaderHas(t *testing.T) {
	svc := everythingOn(t)
	pol := config.DefaultChannelPolicy()
	pol.Respond, pol.NameCall = "mention", "addressed"
	changeConfig(t, svc, func(d *config.Document) {
		d.Instance.BotNames = []string{"마사몽", "まさもん", "masamong"}
		d.Guilds = map[string]config.GuildSettings{"500000000000000009": {Channels: map[string]config.ChannelPolicy{"500000000000000008": pol}}}
	})
	for locale, want := range map[string]string{"ko": "‘마사몽’", "en": "“masamong”", "ja": "「まさもん」", "es": "«masamong»", "zh-Hans": "“masamong”"} {
		if text := helpText(svc, bothSurfaces, memberIn(locale)); !strings.Contains(text, want) {
			t.Errorf("%s: %s is not in: %s", locale, want, strings.SplitN(text, "\n", 2)[0])
		}
	}
	// a name nobody else could type is still better than none
	changeConfig(t, svc, func(d *config.Document) { d.Instance.BotNames = []string{"마사몽"} })
	if text := helpText(svc, bothSurfaces, memberIn("en")); !strings.Contains(text, "“마사몽”") {
		t.Errorf("the only name is missing: %s", strings.SplitN(text, "\n", 2)[0])
	}
}
