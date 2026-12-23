package application

import (
	"context"
	"testing"

	"masamong/internal/chat"
	"masamong/internal/config"
	"masamong/internal/vision"
)

// Which replies may begin before they are finished: an answer to a person, in a room whose replies are bubbles.
func TestWhichRepliesBeginEarly(t *testing.T) {
	t.Parallel()
	post := func(context.Context, chat.Result) string { return "" }
	for name, c := range map[string]struct {
		want bool
		set  func(*Service, *ChatInput, *config.ChannelPolicy)
	}{
		"a call":           {true, func(*Service, *ChatInput, *config.ChannelPolicy) {}},
		"a message to it":  {true, func(_ *Service, in *ChatInput, _ *config.ChannelPolicy) { in.GuildID = "" }},
		"a follow-up":      {true, func(_ *Service, in *ChatInput, _ *config.ChannelPolicy) { in.FollowUp = true }},
		"early by name":    {true, func(_ *Service, _ *ChatInput, p *config.ChannelPolicy) { p.Conversation.ReplyStart = "early" }},
		"whole":            {false, func(_ *Service, _ *ChatInput, p *config.ChannelPolicy) { p.Conversation.ReplyStart = "whole" }},
		"plain":            {false, func(_ *Service, _ *ChatInput, p *config.ChannelPolicy) { p.Conversation.ReplyShape = "plain" }},
		"trim":             {false, func(_ *Service, _ *ChatInput, p *config.ChannelPolicy) { p.Conversation.ReplyShape = "trim" }},
		"a console test":   {false, func(_ *Service, in *ChatInput, _ *config.ChannelPolicy) { in.DryRun = true }},
		"the practice bot": {false, func(s *Service, _ *ChatInput, _ *config.ChannelPolicy) { s.practice = true }},
		"a remark":         {false, func(_ *Service, in *ChatInput, _ *config.ChannelPolicy) { in.Proactive = true }},
		"banter":           {false, func(_ *Service, in *ChatInput, _ *config.ChannelPolicy) { in.banter = true }},
		"pictures":         {false, func(_ *Service, in *ChatInput, _ *config.ChannelPolicy) { in.Images = make([]vision.Ref, 1) }},
		"nobody posts":     {false, func(_ *Service, in *ChatInput, _ *config.ChannelPolicy) { in.Deliver = nil }},
		"in one go":        {false, func(_ *Service, in *ChatInput, _ *config.ChannelPolicy) { in.DeliverFirst = nil }},
	} {
		s, in := &Service{}, ChatInput{GuildID: "g", ChannelID: "c", Deliver: post, DeliverFirst: post}
		pol := config.NormalizeChannelPolicy(config.DefaultChannelPolicy())
		c.set(s, &in, &pol)
		if got := s.repliesEarly(in, pol); got != c.want {
			t.Errorf("%s: early %v, want %v", name, got, c.want)
		}
	}
}
