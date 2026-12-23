package discord

import (
	"context"
	"slices"
	"strings"
	"time"
	"unicode"

	"masamong/internal/action"
	"masamong/internal/application"
)

// The help card: how to talk to the bot, then the commands by subject, one to a line, in the reader's words. It
// offers only what works for this person in this place.

// helpGroups are the subjects and their commands in the order they are shown. The help command itself is not listed.
var helpGroups = []struct {
	key   string // discord.help.group.<key>
	names []string
}{
	{"look", []string{"weather", "alerts", "search", "places", "quote", "fx"}},
	{"together", []string{"summary", "ranking", "poll", "image"}},
	{"news", []string{"remind", "reminders", "notices", "notices-register", "transfer", "updates"}},
	{"fortune", []string{"fortune", "fortune-register", "zodiac"}},
	{"mine", []string{"mysettings", "mymemory", "forgetme", "privacy"}},
	{"bot", []string{"status", "admin"}},
}

// renderHelp is the help for the person who asked, where they asked.
func (g *Gateway) renderHelp(ictx InvokeContext) Rendered {
	ctx, cancel := context.WithTimeout(g.runCtx(), 3*time.Second) // a DM may ask Discord whether they share a server
	defer cancel()
	cat, locale := g.catalog(), ictx.Locale
	t := func(key string, args ...any) string { return cat.T(locale, "discord.help."+key, args...) }
	inv := action.Invoker{Via: "command", GuildID: ictx.GuildID, ChannelID: ictx.ChannelID, UserID: ictx.UserID, Manager: ictx.Manager}
	// "!" commands are read from the message text, which Discord hands over only with the intent, or in a DM
	typed := g.cfg.CommandPrefix != "" && (g.cfg.MessageContent || ictx.GuildID == "")

	h := helpWords{g: g, locale: locale, table: g.prefixTable(), slash: g.cfg.RegisterCommands, typed: typed}
	var parts []string
	add := func(lines ...string) {
		if text := strings.Join(slices.DeleteFunc(lines, func(l string) bool { return l == "" }), "\n"); text != "" {
			parts = append(parts, text)
		}
	}
	add(g.helpTalk(g.svc.Welcome(ctx, inv), t, h, inv)...)
	if h.slash && typed {
		add(t("typed", "prefix", g.cfg.CommandPrefix))
	}
	for _, group := range helpGroups {
		lines := []string{"**" + t("group."+group.key) + "**"}
		for _, name := range group.names {
			c, ok := ByName(cat, name)
			if !ok || c.ManagersOnly && !g.mayAdmin(ictx) || !g.svc.CommandHere(c.Action, inv) {
				continue
			}
			if how := h.how(c); how != "" {
				lines = append(lines, how+" — "+LocalDesc(cat, c, locale))
			}
		}
		if len(lines) > 1 {
			add(lines...)
		}
	}
	if typed {
		if own := g.ownTools(inv); len(own) > 0 {
			add("**"+t("group.more")+"**", strings.Join(own, "\n"))
		}
	}
	return renderCard(action.Card{Title: t("title"), Text: strings.Join(parts, "\n\n"), Tone: "neutral"}, true)
}

// helpTalk says how to talk to the bot here, what can be asked for that way, and how to say what an answer was like.
func (g *Gateway) helpTalk(w application.Welcome, t func(string, ...any) string, h helpWords, inv action.Invoker) []string {
	var lines []string
	switch {
	case w.Talk == application.TalkFree:
		lines = append(lines, t("talk_free"))
	case w.Talk == application.TalkCall && len(w.Names) > 0:
		lines = append(lines, t("talk_name", "name", nameToType(w.Names, t("talk_call"))))
	case w.Talk == application.TalkCall:
		lines = append(lines, t("talk_call"))
	}
	if len(w.Asks) > 0 {
		examples := make([]string, len(w.Asks))
		for i, ask := range w.Asks {
			examples[i] = t("ask." + ask)
		}
		lines = append(lines, t("asks", "examples", strings.Join(examples, " ")))
	}
	if show, forget := h.named("mymemory", inv), h.named("forgetme", inv); show != "" && forget != "" {
		lines = append(lines, t("remember", "show", show, "forget", forget))
	}
	if w.Rates {
		lines = append(lines, t("rate", "command", h.g.catalog().T(h.locale, "discord.feedback.command")))
	}
	return lines
}

// nameToType is the first of the bot's names in letters that the reader's keyboard has: Latin ones, or those of text,
// which is in their language. Without such a name it is the first.
func nameToType(names []string, text string) string {
	for _, name := range names {
		if !strings.ContainsFunc(name, func(r rune) bool {
			return unicode.IsLetter(r) && !unicode.Is(unicode.Latin, r) && !sharesScript(text, r)
		}) {
			return name
		}
	}
	return names[0]
}

// sharesScript reports whether text has a letter of the script that r is of.
func sharesScript(text string, r rune) bool {
	for _, script := range unicode.Scripts {
		if unicode.Is(script, r) {
			return strings.ContainsFunc(text, func(t rune) bool { return unicode.Is(script, t) })
		}
	}
	return false
}

// helpWords writes commands the way the reader can send them.
type helpWords struct {
	g            *Gateway
	locale       string
	table        PrefixTable
	slash, typed bool
}

// how is one command as it is sent: "`/날씨`", with the typed word beside it where that is another one, or only
// "`!날씨`" where no slash commands are registered. Empty: it cannot be sent here.
func (h helpWords) how(c Command) string {
	name, word := LocalName(h.g.catalog(), c, h.locale), h.word(c)
	switch {
	case !h.slash && word == "":
		return ""
	case !h.slash:
		return "`" + h.g.cfg.CommandPrefix + word + "`"
	case word == "" || word == name:
		return "`/" + name + "`"
	}
	return "`/" + name + "` (`" + h.g.cfg.CommandPrefix + word + "`)"
}

// word is the "!" word that runs c: its name in the reader's language where that works, else the first that does. The
// words of a tool can be the operator's own.
func (h helpWords) word(c Command) string {
	if !h.typed {
		return ""
	}
	words := append([]string{LocalName(h.g.catalog(), c, h.locale)}, aliasesForLocale(h.g.catalog(), c.Name, h.locale)...)
	for _, tool := range h.g.svc.ToolCommands() {
		if tool.Tool == c.Action {
			words = append(words, tool.Aliases...)
		}
	}
	for _, w := range words {
		if found, ok := h.table.byAlias(w); ok && found.Name == c.Name {
			return w
		}
	}
	return ""
}

// named is how the command called name is sent, for use inside a sentence; empty where it cannot be.
func (h helpWords) named(name string, inv action.Invoker) string {
	c, ok := ByName(h.g.catalog(), name)
	if !ok || !h.g.svc.CommandHere(c.Action, inv) {
		return ""
	}
	if h.slash {
		return "`/" + LocalName(h.g.catalog(), c, h.locale) + "`"
	}
	return h.how(c)
}

// ownTools are the operator's own tools that a "!" word runs here, each with what to write after it.
func (g *Gateway) ownTools(inv action.Invoker) []string {
	var out []string
	for _, c := range g.svc.ToolCommands() {
		if !c.Custom || len(c.Aliases) == 0 || !g.svc.CommandHere(c.Tool, inv) {
			continue
		}
		line := "`" + g.cfg.CommandPrefix + c.Aliases[0]
		if c.Asks != "" {
			line += " <" + truncate(strings.ReplaceAll(c.Asks, "`", ""), 60) + ">"
		}
		out = append(out, line+"`")
	}
	return out
}
