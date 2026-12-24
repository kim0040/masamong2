package discord

import (
	"slices"
	"strings"

	"github.com/bwmarrin/discordgo"
)

// ownRoleCall reads a mention of the bot's own role as a mention of the bot. Discord makes that role when the bot joins
// a server and gives it the bot's name, so in the list that opens after "@" nobody can tell the two apart. Every other
// message comes back as it is. New messages, edits and the history all pass here: what is stored and what is compared
// with it later must be the same words.
func (g *Gateway) ownRoleCall(guildID string, m *discordgo.Message) *discordgo.Message {
	if m == nil || len(m.MentionRoles) == 0 {
		return m
	}
	botID, role := g.ownRole(guildID)
	if role == "" || !slices.Contains(m.MentionRoles, role) {
		return m
	}
	call := *m // the session's state holds the original
	call.Content = strings.ReplaceAll(m.Content, "<@&"+role+">", "<@"+botID+">")
	call.MentionRoles = slices.DeleteFunc(slices.Clone(m.MentionRoles), func(id string) bool { return id == role })
	if !slices.ContainsFunc(m.Mentions, func(u *discordgo.User) bool { return u != nil && u.ID == botID }) {
		call.Mentions = append(slices.Clone(m.Mentions), &discordgo.User{ID: botID, Bot: true})
	}
	return &call
}

// ownRole is the bot's ID and the role Discord made for it in a server, "" when it has none there: of the roles a bot
// holds, only that one is managed by an integration.
func (g *Gateway) ownRole(guildID string) (botID, role string) {
	if p := g.botID.Load(); p != nil {
		botID = *p
	}
	if botID == "" || guildID == "" || g.sess == nil {
		return botID, ""
	}
	guild, err := g.sess.State.Guild(guildID)
	if err != nil {
		return botID, ""
	}
	me, err := g.sess.State.Member(guildID, botID)
	if err != nil {
		return botID, ""
	}
	g.sess.State.RLock()
	defer g.sess.State.RUnlock()
	for _, r := range guild.Roles {
		if r.Managed && slices.Contains(me.Roles, r.ID) {
			return botID, r.ID
		}
	}
	return botID, ""
}
