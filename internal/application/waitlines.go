package application

import (
	"fmt"
	"strings"

	"masamong/internal/config"
	"masamong/internal/i18n"
)

// WaitLine is the "still looking" line of one room and persona. more chooses the second-round pool;
// pick chooses among the lines that are there (math/rand/v2.IntN in production, fixed in tests).
func (s *Service) WaitLine(guildID, channelID, locale string, more bool, pick func(n int) int) string {
	if s == nil || s.I18n == nil || pick == nil {
		return ""
	}
	persona, register := s.roomPersona(guildID, channelID)
	if len(persona.WaitLines) > 0 {
		return persona.WaitLines[pick(len(persona.WaitLines))]
	}

	prefix := "discord.chat.interim"
	if more {
		prefix = "discord.chat.interim_more"
	}
	resolved := s.I18n.Resolve(locale)
	if register == "casual" {
		casual := prefix + "_casual"
		if count := waitLineCount(s.I18n, resolved, casual); count > 0 {
			return waitLineText(s.I18n, resolved, casual, count, pick)
		}
	}
	count := waitLineCount(s.I18n, resolved, prefix)
	if count == 0 && resolved != "en" {
		resolved = "en"
		count = waitLineCount(s.I18n, resolved, prefix)
	}
	if count == 0 {
		return ""
	}
	return waitLineText(s.I18n, resolved, prefix, count, pick)
}

// roomPersona is the room's persona and how it speaks: "polite" or "casual".
func (s *Service) roomPersona(guildID, channelID string) (config.Persona, string) {
	ref := s.channelPolicy(guildID, channelID).PersonaRef
	if ref == "" {
		ref = s.defaultPersonaFor(guildID)
	}
	persona, found := s.Doc().Personas[ref]
	if !found {
		persona, found = config.BuiltinPersonas()[ref]
	}
	if !found {
		return persona, "polite"
	}
	return persona, effectivePersonaRegister(ref, persona)
}

// roomKey is the catalog key of a line the bot says in a conversation: the casual form (key_casual) in a room that
// speaks casually.
func (s *Service) roomKey(guildID, channelID, key string) string {
	if _, register := s.roomPersona(guildID, channelID); register == "casual" {
		return key + "_casual"
	}
	return key
}

// RoomMsg is Msg in the way the room speaks, for the keys that have a casual form.
func (s *Service) RoomMsg(guildID, channelID, locale, key string) string {
	return s.Msg(locale, s.roomKey(guildID, channelID, key))
}

// effectivePersonaRegister applies the auto rule: friendly personas speak casually, every other
// persona politely, unless the persona chose a register itself.
func effectivePersonaRegister(id string, persona config.Persona) string {
	if persona.Register != "" {
		return persona.Register
	}
	if strings.HasPrefix(id, "friendly_") {
		return "casual"
	}
	return "polite"
}

// waitLineCount counts the consecutive numbered lines of one pool in exactly one locale. A gap ends
// the pool; English is never consulted for a locale that is present but missing a number.
func waitLineCount(catalog *i18n.Catalog, locale, prefix string) int {
	count := 0
	for {
		if _, ok := catalog.Lookup(locale, fmt.Sprintf("%s.%d", prefix, count+1)); !ok {
			return count
		}
		count++
	}
}

func waitLineText(catalog *i18n.Catalog, locale, prefix string, count int, pick func(n int) int) string {
	text, _ := catalog.Lookup(locale, fmt.Sprintf("%s.%d", prefix, 1+pick(count)))
	return text
}
