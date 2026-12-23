package discord

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/bwmarrin/discordgo"

	"masamong/internal/application"
)

// renderDoctor renders the doctor's full list, which only those who run the bot are given (everybody else gets a
// card made by the application). Each part has its state in a word beside the colour.
func renderDoctor(in renderInput, e *discordgo.MessageEmbed) Rendered {
	out, locale, t := in.out, in.locale, in.t
	e.Title = t("status.title")
	feats, _ := out["features"].(map[string]any)
	var lines []string
	for _, k := range slices.Sorted(maps.Keys(feats)) {
		m, _ := feats[k].(map[string]any)
		status, _ := m["status"].(string)
		line := fmt.Sprintf("%s %s: %s", statusIcon(status), application.FeatureName(locale, k), application.StateName(locale, status))
		if why, _ := m["reason_text"].(string); why != "" && status != "ready" {
			line += " — " + why
		}
		lines = append(lines, line)
	}
	e.Description = strings.Join(lines, "\n")
	e.Footer = &discordgo.MessageEmbedFooter{Text: fmt.Sprintf("v%v · rev %v", out["version"], out["revision"])}
	return Rendered{Embed: e, Ephemeral: true}
}

func statusIcon(status string) string {
	switch status {
	case "ready":
		return "🟢"
	case "error":
		return "🔴"
	case "disabled", "off":
		return "⚫"
	}
	return "🟡"
}
