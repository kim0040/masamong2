package application

import (
	"context"
	"strings"
	"time"

	"masamong/internal/chat"
	"masamong/internal/config"
	"masamong/internal/crash"
)

// The first part of a reply is posted while the model still writes the rest (internal/chat/firstpart.go finds it). The
// post runs beside the model, so a slow Discord does not hold up the answer, and the turn waits for it before it goes
// on; what is left to say follows when the answer is there. A turn that ends in between has answered with what reached
// the channel, which is kept like any reply that was cut short.

// earlyReply is the first part of a turn's reply. A nil one belongs to a reply that goes out in one go.
type earlyReply struct {
	s    *Service
	ctx  context.Context
	in   ChatInput
	safe func(answer string) string // Service.safeAnswer for this turn
	// the part as the model wrote it and when it was finished; done is closed when the connector is through with it
	part  string
	ready time.Time
	done  chan struct{}
	// what of it reached the channel, and when the post ended: to be read after wait
	said string
	end  time.Time
}

// repliesEarly reports whether the first part of a turn's reply may go out before the rest: in a conversation, in a room
// where a reply may be several messages (in the other shapes it is one, or its rest waits behind a button). What the
// bot says of its own accord is a line or two, and what a picture's turn has to say about the pictures comes first and
// is known at the end only. practice is the bot of the practice mode, whose replies the console shows.
func repliesEarly(in ChatInput, pol config.ChannelPolicy, practice bool) bool {
	return in.Deliver != nil && in.DeliverFirst != nil && !in.DryRun && !practice && !in.Proactive && !in.banter &&
		len(in.Images) == 0 && pol.Conversation.ReplyShape == "bubbles" && pol.Conversation.ReplyStart != "whole"
}

// firstPart is what the runtime does with the first part of the answer; nil when the reply goes out in one go.
func (e *earlyReply) firstPart() *chat.FirstPart {
	if e == nil {
		return nil
	}
	return &chat.FirstPart{Clean: func(text string) bool { return e.safe(text) == text }, Send: e.send}
}

func (e *earlyReply) send(res chat.Result) {
	e.part, e.ready, e.done = res.Answer, time.Now(), make(chan struct{})
	res.TurnID = e.in.turnID
	go func() {
		defer close(e.done)
		defer crash.Recover(e.s.Log, "first part of a reply")
		e.said = e.in.DeliverFirst(e.ctx, res)
		e.end = time.Now()
	}()
}

// wait returns when nothing of the first part is under way any more.
func (e *earlyReply) wait() {
	if e != nil && e.done != nil {
		<-e.done
	}
}

// out reports that something of the first part has reached the channel.
func (e *earlyReply) out() bool { return e != nil && e.said != "" }

// rest is what is still to be said of an answer, checked like every answer, and makes res.Answer the turn's answer. err
// is how the model ended: when it is set there is nothing left to say but what has gone out.
func (e *earlyReply) rest(res *chat.Result, err error, safe func(string) string) string {
	if err != nil {
		res.Answer = e.said
		return ""
	}
	answer := res.Answer
	res.Answer = safe(answer)
	if !e.out() {
		return res.Answer
	}
	left := chat.AfterFirstPart(answer, e.part) // nothing, when the answer was cut before the end of the part
	if res.Answer != answer {
		left = res.Answer // the prompt was recited further down: this sentence is said instead
	}
	res.Answer = strings.TrimSpace(e.part + "\n\n" + left) // as the channel shows it
	return left
}

// note puts the early start into the turn's record: that it was one, when the part was finished and how long its post took.
func (e *earlyReply) note(res *chat.Result) {
	if !e.out() {
		return
	}
	e.in.made.early = true
	noteTurnTiming(res, "first_part", int(e.ready.Sub(e.in.started).Milliseconds()))
	e.in.stepped("send_first", e.ready, e.end)
}
