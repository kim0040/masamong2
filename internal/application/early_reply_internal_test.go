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
		want, practice bool
		set            func(*ChatInput, *config.ChannelPolicy)
	}{
		"a call":           {want: true},
		"a message to it":  {want: true, set: func(in *ChatInput, _ *config.ChannelPolicy) { in.GuildID = "" }},
		"a follow-up":      {want: true, set: func(in *ChatInput, _ *config.ChannelPolicy) { in.FollowUp = true }},
		"early by name":    {want: true, set: func(_ *ChatInput, p *config.ChannelPolicy) { p.Conversation.ReplyStart = "early" }},
		"whole":            {set: func(_ *ChatInput, p *config.ChannelPolicy) { p.Conversation.ReplyStart = "whole" }},
		"plain":            {set: func(_ *ChatInput, p *config.ChannelPolicy) { p.Conversation.ReplyShape = "plain" }},
		"trim":             {set: func(_ *ChatInput, p *config.ChannelPolicy) { p.Conversation.ReplyShape = "trim" }},
		"a console test":   {set: func(in *ChatInput, _ *config.ChannelPolicy) { in.DryRun = true }},
		"the practice bot": {practice: true},
		"a remark":         {set: func(in *ChatInput, _ *config.ChannelPolicy) { in.Proactive = true }},
		"banter":           {set: func(in *ChatInput, _ *config.ChannelPolicy) { in.banter = true }},
		"pictures":         {set: func(in *ChatInput, _ *config.ChannelPolicy) { in.Images = make([]vision.Ref, 1) }},
		"nobody posts":     {set: func(in *ChatInput, _ *config.ChannelPolicy) { in.Deliver = nil }},
		"in one go":        {set: func(in *ChatInput, _ *config.ChannelPolicy) { in.DeliverFirst = nil }},
	} {
		in := ChatInput{GuildID: "g", ChannelID: "c", Deliver: post, DeliverFirst: post}
		pol := config.NormalizeChannelPolicy(config.DefaultChannelPolicy())
		if c.set != nil {
			c.set(&in, &pol)
		}
		if got := repliesEarly(in, pol, c.practice); got != c.want {
			t.Errorf("%s: early %v, want %v", name, got, c.want)
		}
	}
}
