package discord

import (
	"context"

	"github.com/bwmarrin/discordgo"

	"masamong/internal/action"
)

// A button that settles something once (a reminder waiting for its yes, a preview of what will be forgotten) does not
// stay open on its card: the card shows what was decided. What could not be done, and a press by somebody else, is
// told to that person alone and the card stays as it is.

// decisionButton reports a button whose answer changes its own card. Every other button's answer is a message of its
// own.
func decisionButton(parts []string) bool {
	return len(parts) > 1 && (parts[0] == "mem" || parts[0] == "remind" && parts[1] != "join")
}

// roomSees reports a card in a server that is not shown to one person alone.
func roomSees(i *discordgo.InteractionCreate) bool {
	return i.GuildID != "" && (i.Message == nil || i.Message.Flags&discordgo.MessageFlagsEphemeral == 0)
}

// showDecision shows the answer to a decision: on the card when the answer says so (action.Card.Pressed), and in a
// message of its own to the person for what the card does not say.
func (g *Gateway) showDecision(ctx context.Context, s *discordgo.Session, i *discordgo.InteractionCreate, res action.Result, r Rendered, ictx InvokeContext) {
	components := []discordgo.MessageComponent{} // not nil: the buttons go
	if r.Components != nil {
		components = *dmRefresh(r.Components, i.GuildID, ictx) // a DM press keeps the server (private_cards.go)
	}
	card, _ := res.Output["card"].(action.Card)
	if res.OK && card.Pressed != "" {
		edit := &discordgo.WebhookEdit{Embeds: ptrEmbeds(r.Embeds()), Components: &components, AllowedMentions: noMentions}
		over := card.Pressed == action.CardDone && roomSees(i)
		if over { // the room keeps what it already saw, under what became of it; where it goes is the person's own
			e := discordgo.MessageEmbed{}
			if i.Message != nil && len(i.Message.Embeds) > 0 {
				e = *i.Message.Embeds[0]
			}
			e.Title, e.Color, e.Footer = r.Embed.Title, r.Embed.Color, nil
			edit.Embeds, edit.Components = ptrEmbeds([]*discordgo.MessageEmbed{&e}), &[]discordgo.MessageComponent{}
		}
		if _, err := s.InteractionResponseEdit(i.Interaction, edit, discordgo.WithContext(ctx)); err != nil {
			g.log.Warn("discord: the pressed card was not updated", "err", err)
		} else if !over {
			return
		}
	}
	if _, err := s.FollowupMessageCreate(i.Interaction, false, &discordgo.WebhookParams{Embeds: r.Embeds(), Components: components,
		Flags: discordgo.MessageFlagsEphemeral, AllowedMentions: noMentions}, discordgo.WithContext(ctx)); err != nil {
		g.log.Warn("discord: button response failed", "err", err)
	}
}
