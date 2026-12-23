package discord

import (
	"context"
	"strings"
	"time"

	"masamong/internal/chat"
	"masamong/internal/errclass"
)

// The first part of an answer is posted while the model still writes the rest (application.ChatInput.DeliverFirst): what
// the tools made, then that part, shaped like a reply. The rest follows as one more reply, a moment after it at the
// earliest. For everything that looks at replies the two are one: one text, one delivery report, one offer of a thread.

// firstPart is what became of the first part of an answer.
type firstPart struct {
	said string    // what of it the channel shows
	left string    // what of it did not go out: it comes with the rest
	ids  []string  // the messages it is in
	at   time.Time // when the last of them was posted
	rep  deliveryReport
}

// deliverFirst posts the first part of the answer. "Typing" ends with it and comes back for the rest.
func (t *answerTurn) deliverFirst(ctx context.Context, res chat.Result) string {
	g, m := t.g, t.m
	t.typing.stop()
	t.still.clear()
	if ctx.Err() != nil {
		return ""
	}
	t.postTools(ctx, res)
	parts, split := bubbles(res.Answer, bubbleMax-1) // one message of the reply is the rest's
	if !split {
		parts = []string{res.Answer}
	}
	p := &t.first
	p.said, p.ids, p.rep = g.sendBubbles(ctx, t.s, m.GuildID, m.ChannelID, m.Reference(), parts)
	p.left, p.at = strings.Join(parts[len(p.rep.PartEnds):], "\n"), time.Now()
	g.svc.NoteReplyMessages(res.TurnID, m.GuildID, m.ChannelID, p.ids, p.rep.PartEnds...) // a reaction to it counts from now on
	t.replied = t.replied || p.said != ""
	t.typing = newTypingKeepalive(t.s, m.ChannelID, g.log)
	t.typing.start(ctx)
	return p.said
}

// deliverRest posts what is left to say after the first part. It replies to no message, and in bubbles it has only the
// messages the first part left of a reply's. A turn that was ended has nothing more to say; its report has the message
// that is missing.
func (t *answerTurn) deliverRest(ctx context.Context, res chat.Result) string {
	g, m, first := t.g, t.m, t.first
	text := strings.TrimSpace(first.left + "\n\n" + res.Answer)
	if text != "" {
		sleepCtx(ctx, bubbleGap()-time.Since(first.at))
	}
	t.typing.stop()
	said, ids, rep := first.said, first.ids, first.rep
	rep.Parts, rep.Class = rep.Sent, errclass.None // what did not go out of the first part is among the rest's
	switch {
	case ctx.Err() != nil:
		rep.Parts, rep.Class = rep.Parts+1, errclass.Canceled
	case text != "":
		rest, restIDs, r := g.sendShaped(ctx, t.s, shapedReply{guildID: m.GuildID, channelID: m.ChannelID, text: text, shape: "bubbles", used: len(first.ids)})
		for _, end := range r.PartEnds {
			rep.PartEnds = append(rep.PartEnds, len(said)+2+end)
		}
		if rest != "" {
			said += "\n\n" + rest
		}
		ids = append(ids, restIDs...)
		rep.MessageIDs, rep.Class = ids, r.Class
		rep.Parts, rep.Sent, rep.Retries = rep.Parts+r.Parts, rep.Sent+r.Sent, rep.Retries+r.Retries
	}
	return t.noteReply(ctx, res.TurnID, said, ids, rep)
}
