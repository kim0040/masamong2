package application_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"masamong/internal/application"
	"masamong/internal/chat"
	"masamong/internal/clock"
	"masamong/internal/config"
)

// Where follow-ups are off, a message the bot would have answered was left alone all the same. When its author tags the
// bot within a minute, that is the best proof that an answer was wanted, and it is recorded ("called_after_would"): once,
// for that person, and only within the minute.
func TestATagAfterAnAnswerThatWasNotSentIsRecorded(t *testing.T) {
	t.Parallel()
	var plan, resp recordingServer
	planURL := plan.start(t, func(string) string { return `{"memory_requirement":"none","tool_plan":[]}` })
	respURL := resp.start(t, func(string) string { return "내일은 맑아. 우산 필요해?" })
	svc := routedSvc(t, planURL, respURL)
	applyDoc(t, svc, func(d *config.Document) {
		d.Guilds = map[string]config.GuildSettings{"g": {Channels: map[string]config.ChannelPolicy{"c": {Respond: "mention"}}}}
	})
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	svc.SetClockForTest(clock.Fixed{T: now})
	pass := func(d time.Duration) {
		now = now.Add(d)
		svc.SetClockForTest(clock.Fixed{T: now})
	}
	left := func(id string) { // a reply, and the untagged message after it that a window would have answered
		t.Helper()
		if _, err := svc.ChatTurn(context.Background(), application.ChatInput{GuildID: "g", ChannelID: "c", MessageID: id, Message: "@마사몽 내일 날씨", Speaker: "Chris", SpeakerID: "uc",
			Deliver: func(_ context.Context, r chat.Result) string { return r.Answer }}); err != nil {
			t.Fatal(err)
		}
		pass(5 * time.Second)
		m := application.ObservedMessage{GuildID: "g", ChannelID: "c", MessageID: id + "-more", AuthorID: "uc", AuthorName: "Chris", Content: "응 챙길게", At: now}
		svc.Observe(m)
		if svc.FollowUp(context.Background(), m) {
			t.Fatal("off: never answered")
		}
	}
	outcome := func(want int) {
		t.Helper()
		var got map[string]int
		for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			r := exec(svc, "conversation.log", map[string]any{"guild_id": "g", "channel_id": "c"})
			if !r.OK {
				t.Fatalf("%+v", r.Error)
			}
			var out struct {
				Outcomes map[string]map[string]int `json:"outcomes"`
			}
			raw, _ := json.Marshal(r.Output)
			_ = json.Unmarshal(raw, &out)
			if got = out.Outcomes["follow"]; got["called_after_would"] == want {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("follow outcomes %v, want %d called_after_would", got, want)
			}
		}
		if got["retagged"] != 0 || got["retagged_after_answer"] != 0 {
			t.Fatalf("nothing else is noted: %v", got)
		}
	}

	left("1")
	pass(20 * time.Second)
	svc.NoteDirectCall("g", "c", "someone-else")
	svc.NoteDirectCall("g", "c", "uc")
	outcome(1)
	svc.NoteDirectCall("g", "c", "uc") // a second tag is not the same event
	left("2")
	pass(61 * time.Second)
	svc.NoteDirectCall("g", "c", "uc") // too late to be about that message
	left("3")
	pass(59 * time.Second)
	svc.NoteDirectCall("g", "c", "uc")
	outcome(2)
	if rows := svc.ConversationLogForTest("follow"); len(rows) != 3 || rows[0] != "would_answer" || rows[1] != "would_answer" || rows[2] != "would_answer" {
		t.Fatalf("decisions: %v", rows)
	}
}

// For the person it is the same: their message was left alone and they had to tag the bot. The reply the message followed
// gets the signal ("retag") whether the bot would have answered or not.
func TestRetagAfterAnAnswerThatWasNotSentIsNoted(t *testing.T) {
	t.Parallel()
	svc := implicitSvc(t)
	t0 := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	svc.SetClockForTest(clock.Fixed{T: t0})
	turn := implicitAnswer(t, svc, "u1", "m1")
	more := application.ObservedMessage{GuildID: "g", ChannelID: "c", MessageID: "m2", AuthorID: "u1", AuthorName: "Chris", Content: "그럼 내일은", At: t0}
	svc.Observe(more)
	if svc.FollowUp(context.Background(), more) {
		t.Fatal("off: never answered")
	}
	if rows := svc.ConversationLogForTest("follow"); len(rows) != 1 || rows[0] != "would_answer" {
		t.Fatalf("decisions: %v", rows)
	}
	svc.SetClockForTest(clock.Fixed{T: t0.Add(20 * time.Second)})
	implicitSay(svc, "u1", "m3", "@마사몽 그럼 내일은", "mention", t0)
	if got := implicitRows(t, svc, turn, 2); got["implicit:retag"] != 1 || got["implicit:recall"] != 1 {
		t.Fatalf("rows: %v", got)
	}
}
