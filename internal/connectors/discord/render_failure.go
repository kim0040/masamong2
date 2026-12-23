package discord

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/bwmarrin/discordgo"

	"masamong/internal/action"
	"masamong/internal/application"
	"masamong/internal/errcode"
	"masamong/internal/i18n"
)

// What a person reads when a command did not work: what happened, in words that are theirs, and what to do next.

// memberTexts are the sentences that tell an operator what to look at or to set up, and the one a member reads in
// their place.
var memberTexts = map[string]string{
	"error.storage": "generic.error", "error.file": "generic.error", "config.failed": "generic.error",
	"memory.not_ready": "tool.not_ready", "provider.unconfigured": "tool.not_ready", "tool.key_too_short": "tool.not_ready",
	"notices.catalog_invalid": "tool.not_ready", "models.recommend.none": "tool.not_ready",
	"summary.budget": "discord.render.not_now", "provider.quota": "discord.render.not_today",
}

// renderFailure is the card of a command that failed, seen only by the person who sent it after a slash command.
func renderFailure(cat *i18n.Catalog, res action.Result, cmd Command, locale string, operator bool) Rendered {
	name := LocalName(cat, cmd, locale)
	e := &discordgo.MessageEmbed{Color: colorError, Title: cat.T(locale, "discord.render.failed_title", "command", name)}
	if application.IsInputError(res) { // nothing went wrong: the card shows how to write the command
		e.Color, e.Title = colorNeutral, name
	}
	key, msg := "generic.error", ""
	if res.Error != nil && cat.Has(res.Error.MessageKey) {
		key = res.Error.MessageKey
		if other, ok := memberTexts[key]; ok && !operator {
			key = other
		}
		args, dropped := errorMessageArgs(res.Error.Args)
		// a sentence whose subject was withheld ("no such pair {pair}") would read as broken text: the
		// generic line says less but is true
		if needsAny(cat, locale, key, dropped) {
			key = "generic.error"
		}
		msg = cat.T(locale, key, args...)
	}
	if msg == "" {
		msg = cat.T(locale, key)
	}
	if next := nextStep(res.Error, key, operator); next != "" {
		msg += "\n" + cat.T(locale, "discord.render."+next)
	}
	e.Description = truncate(msg, 1000)
	return Rendered{Embed: e, Ephemeral: true}
}

// nextStep names the sentence (discord.render.*) that says what to do about a failure whose own sentence, key,
// does not. Most sentences do.
func nextStep(e *action.Error, key string, operator bool) string {
	switch {
	case e == nil:
		return "retry"
	case e.Retryable && (key == "generic.error" || key == "tool.http_failed"):
		return "retry"
	case operator: // the footer names the error and the service
		return ""
	case key == "tool.disabled" || key == "tool.channel_off":
		return "ask_operator"
	case (key == "generic.error" || key == "tool.http_failed") && e.Code == errcode.ProviderRejected:
		return "service_problem"
	case key == "generic.error" || key == "tool.http_failed":
		return "tell_operator"
	}
	return ""
}

// failureNote is what a person who may administer the bot also reads: the error's code, and which service refused
// with which HTTP status.
func failureNote(e *action.Error) string {
	note := e.Code
	if p, _ := e.Args["provider"].(string); p != "" && !unsafeErrorArgValue(p) {
		note += " · " + p
	}
	if status := toF(e.Args["status"]); status > 0 {
		note += fmt.Sprintf(" · HTTP %.0f", status)
	}
	return note
}

// renderTool shows what an operator's own tool answered: its text, or the fields of its data, one to a line.
func renderTool(in renderInput, e *discordgo.MessageEmbed) Rendered {
	e.Title = truncate(LocalName(in.cat, in.cmd, in.locale), embedTitleMax)
	if in.status == "unconfigured" {
		return in.notReady(e)
	}
	text, _ := in.out["data_text"].(string)
	if data, ok := in.out["data"]; ok {
		lines := dataLines(nil, "", data)
		if len(lines) > toolLinesMax {
			lines = append(lines[:toolLinesMax], "…")
		}
		text = strings.Join(lines, "\n")
	}
	if strings.TrimSpace(text) == "" {
		text = in.t("search.none")
	}
	e.Description = truncate(text, 2000)
	return in.embedOnly(e)
}

// toolLinesMax is how many fields of an operator's tool its card shows.
const toolLinesMax = 30

// dataLines adds v, called name, to lines: "**name**: value", the parts of a list or an object under names of their
// own ("**arrival · 2 · bus**: 12").
func dataLines(lines []string, name string, v any) []string {
	under := func(part string) string {
		if name == "" {
			return part
		}
		return name + " · " + part
	}
	switch v := v.(type) {
	case nil:
		return lines
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(v)) {
			lines = dataLines(lines, under(k), v[k])
		}
		return lines
	case []any:
		var plain []string
		for _, item := range v {
			switch item.(type) {
			case map[string]any, []any, nil:
			default:
				plain = append(plain, plainValue(item))
			}
		}
		if len(plain) == len(v) {
			if len(plain) == 0 {
				return lines
			}
			return dataLines(lines, name, strings.Join(plain, ", "))
		}
		for i, item := range v {
			if len(v) == 1 {
				lines = dataLines(lines, name, item)
				continue
			}
			lines = dataLines(lines, under(fmt.Sprint(i+1)), item)
		}
		return lines
	}
	text := plainValue(v)
	if text == "" {
		return lines
	}
	if name != "" {
		text = "**" + name + "**: " + text
	}
	return append(lines, text)
}

// plainValue is a single value as it reads in a sentence: a large number without an exponent.
func plainValue(v any) string {
	if n, ok := v.(float64); ok {
		return strconv.FormatFloat(n, 'f', -1, 64)
	}
	return strings.TrimSpace(fmt.Sprint(v))
}
