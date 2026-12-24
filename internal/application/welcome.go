package application

import (
	"context"
	"slices"

	"masamong/internal/action"
	"masamong/internal/tools"
)

// Welcome is what a person can do with the bot where they ask for help. The help card is written from it, so
// that it offers nothing that would not work there.
type Welcome struct {
	Talk  string   // how to talk to the bot: TalkCall, TalkFree, or "" where it does not talk
	Names []string // saying one of these names calls it as well; none where it does not
	Asks  []string // what can be asked for in plain words: weather, search, remind, image
	Rates bool     // a 👍 or 👎 on an answer counts
}

const (
	TalkCall = "call" // mention the bot, or reply to it
	TalkFree = "free" // just write
)

// welcomeAsks are the tools an example is given for, each with the example's name.
var welcomeAsks = []struct{ tool, name string }{
	{"weather.query", "weather"}, {"search.web", "search"}, {"reminders.propose", "remind"}, {"images.generate", "image"}}

// Welcome looks at the rules a message of this person goes through, not at one message.
func (s *Service) Welcome(ctx context.Context, inv action.Invoker) Welcome {
	var w Welcome
	if s.chatOpen(ChatInput{GuildID: inv.GuildID, ChannelID: inv.ChannelID, SpeakerID: inv.UserID}) != nil || !s.chatReady() {
		return w
	}
	pol := s.ChannelPolicyFor(inv.GuildID, inv.ChannelID)
	switch {
	case inv.GuildID == "":
		if s.DMChatAllowed(ctx, inv.UserID) {
			w.Talk = TalkFree
		}
	case !s.Doc().Discord.MessageContent: // Discord hands over only the messages that mention the bot
		if pol.Respond == "always" || pol.Respond == "mention" {
			w.Talk = TalkCall
		}
	case pol.Respond == "always":
		w.Talk = TalkFree
	case pol.Respond == "mention":
		w.Talk = TalkCall
		if pol.NameCall != "off" {
			w.Names = s.Doc().BotNames()
		}
	}
	if w.Talk == "" {
		return w
	}
	registry, memo := s.toolRegistry(), map[string]string{}
	asked := inv
	asked.Via = viaChat
	for _, ask := range welcomeAsks {
		if r, ok := tools.Find(registry, ask.tool); ok && r.Enabled && r.Chat {
			ready, _ := s.toolReady(r, memo)
			if allowed, _ := s.toolAllowedHere(r, &asked); ready && allowed {
				w.Asks = append(w.Asks, ask.name)
			}
		}
	}
	w.Rates = s.feedbackAllowed(inv.GuildID, inv.UserID)
	return w
}

// chatReady reports whether a model can answer.
func (s *Service) chatReady() bool {
	r, ok := tools.Find(s.toolRegistry(), "chat.respond")
	if !ok || !r.Enabled {
		return false
	}
	ready, _ := s.toolReady(r, map[string]string{})
	return ready
}

// serverOnly are the commands that say something about one server or one of its rooms.
var serverOnly = []string{"activity.ranking", "summaries.channel", "memory.mine.show", "memory.mine.forget", "access.policy"}

// CommandHere reports whether the command that runs tool works where inv is: the tool is on and ready, this
// channel lets commands use it, and it has something to say outside a server.
func (s *Service) CommandHere(tool string, inv action.Invoker) bool {
	if !s.ToolCommandEnabled(tool) || !s.ToolCommandReady(tool) || inv.GuildID == "" && slices.Contains(serverOnly, tool) {
		return false
	}
	r, ok := tools.Find(s.toolRegistry(), tool)
	if !ok {
		return true
	}
	inv.Via = "command"
	allowed, _ := s.toolAllowedHere(r, &inv)
	return allowed
}
