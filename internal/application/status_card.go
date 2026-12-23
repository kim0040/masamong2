package application

import (
	"context"
	"errors"
	"slices"
	"strings"

	"masamong/internal/action"
	"masamong/internal/config"
	"masamong/internal/tools"
)

// What a part of the bot is for somebody in a room: it works, it should and does not at the moment (no key, its
// service refuses us, a pause), or it is switched off for this room or for the whole bot.
const (
	partOn   = "on"
	partDown = "down"
	partOff  = "off"
)

var partIcons = map[string]string{partOn: "🟢", partDown: "🟡", partOff: "⚫"}

// botParts are what the status card lists after conversation and memory: the console's name for the part, and the
// tool that does it.
var botParts = []struct{ feature, tool string }{
	{"weather", "weather.query"}, {"search", "search.web"}, {"finance", "finance.quote"}, {"images", "images.generate"},
	{"reminders", "reminders.propose"}, {"fortune", "fortune.query"}, {"notices", "notices.status"}, {"disasters", "disasters.query"},
}

// statusCard answers "status" for the people who talk with the bot: what works here now, each in a word. It reads
// only what it shows. The doctor's full list, with keys, limits and advice for the host, is for those who run
// the bot and is shown to nobody else.
func (s *Service) statusCard(ctx context.Context, req action.Request) action.Card {
	inv := *req.Invoker
	var lines []string
	add := func(name, state string) {
		lines = append(lines, partIcons[state]+" "+name+": "+s.msg(req, "discord.status."+state))
	}
	add(s.msg(req, "discord.status.chat"), s.chatState(ctx, inv))
	if inv.GuildID != "" {
		add(FeatureName(req.Locale, "memory"), s.memoryState(inv))
	}
	registry, memo := s.toolRegistry(), map[string]string{}
	for _, part := range botParts {
		if r, ok := tools.Find(registry, part.tool); ok {
			add(FeatureName(req.Locale, part.feature), s.toolState(r, inv, memo))
		}
	}
	card := action.Card{Title: s.msg(req, "discord.render.status.title"), Text: strings.Join(lines, "\n"), Tone: "neutral"}
	if s.mayAdmin(&inv) && s.Doc().Discord.RegisterCommands {
		card.Text += "\n\n" + s.msg(req, "discord.status.full", "command", "/"+orDefault(s.commandText(req.Locale, "status", "name"), "status"))
	}
	return card
}

func (s *Service) chatState(ctx context.Context, inv action.Invoker) string {
	switch err := s.chatOpen(ChatInput{GuildID: inv.GuildID, ChannelID: inv.ChannelID, SpeakerID: inv.UserID}); {
	case errors.Is(err, ErrChatDisabled):
		return partOff
	case err != nil || !s.chatReady() || s.roleDown("response"):
		return partDown
	case s.Welcome(ctx, inv).Talk == "":
		return partOff
	}
	return partOn
}

// memoryState is whether this room's conversations are kept and can be looked up.
func (s *Service) memoryState(inv action.Invoker) string {
	r, ok := tools.Find(s.toolRegistry(), "memory.search")
	inv.Via = viaChat
	if allowed, _ := s.toolAllowedHere(r, &inv); !ok || !r.Enabled || !allowed || s.Doc().Memory.Retrieve == "off" || !s.captureOn(inv.GuildID, inv.ChannelID) {
		return partOff
	}
	if a, err := s.llmAdapter("embed"); err != nil || !a.Configured() || s.roleDown("embed") {
		return partDown
	}
	return partOn
}

func (s *Service) toolState(r tools.Resolved, inv action.Invoker, memo map[string]string) string {
	here := slices.ContainsFunc([]string{"command", viaChat}, func(via string) bool {
		inv.Via = via
		allowed, _ := s.toolAllowedHere(r, &inv)
		return allowed
	})
	ready, _ := s.toolReady(r, memo)
	switch {
	case !r.Enabled || !here:
		return partOff
	case !ready || r.Role != "" && s.roleDown(r.Role) || len(r.Providers) > 0 && s.allRefused(r.Providers):
		return partDown
	}
	return partOn
}

// roleDown reports whether no model of role can answer now: its service refuses our key, or the breaker rests it
// after failures.
func (s *Service) roleDown(role string) bool {
	m, ok := modelOf(s.Doc(), role)
	down := func(provider, model string) bool {
		return s.refused(provider) || s.breaker().Resting(provider+"/"+model)
	}
	return ok && down(m.Provider, m.Model) && !slices.ContainsFunc(m.Fallbacks, func(fb config.ModelFallback) bool { return !down(fb.Provider, fb.Model) })
}

// allRefused reports whether every service of these kinds refuses our key.
func (s *Service) allRefused(kinds []string) bool {
	any := false
	for _, st := range s.Registry().Statuses() {
		if slices.Contains(kinds, st.Kind) && st.Configured && !st.Disabled {
			if any = true; !s.refused(st.ID) {
				return false
			}
		}
	}
	return any
}

// refused reports whether the service refused our key the last time it was asked.
func (s *Service) refused(provider string) bool {
	var h ProviderHealth
	if s.Store != nil {
		_, _ = s.kvGet("provider:"+provider, &h)
	}
	return h.Rejected
}
