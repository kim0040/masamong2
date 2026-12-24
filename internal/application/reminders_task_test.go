package application_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"masamong/internal/action"
	"masamong/internal/application"
	"masamong/internal/clock"
	"masamong/internal/config"
)

func viaChat(user string) *action.Invoker {
	return &action.Invoker{Via: "chat", GuildID: "g", ChannelID: "c", UserID: user, Name: "철수"}
}

// "매일 오전 9시에 뉴스 정리해서 알려줘": the run needs a topic, so the loop passes the question to ask.
// Nothing is saved, no card is posted, and the answer is told to ask instead of claiming it was set.
func TestTaskMissingDetailIsAskedNotSaved(t *testing.T) {
	t.Parallel()
	seoul, _ := time.LoadLocation("Asia/Seoul")
	svc, _ := remindSvc(t, time.Date(2026, 10, 15, 20, 0, 0, 0, seoul))
	r := as(svc, "reminders.propose", map[string]any{"kind": "task", "when": "오전 9시", "repeat": "daily", "what": "뉴스 정리",
		"ask": "어떤 분야 뉴스로 할까요?"}, viaChat("u1"))
	if !r.OK || r.Output["status"] != "needs_detail" || r.Output["question"] != "어떤 분야 뉴스로 할까요?" || r.Output["card"] != nil {
		t.Fatalf("needs_detail: %+v", r)
	}
	if list := as(svc, "reminders.update", map[string]any{"op": "list"}, viaChat("u1")); len(list.Output["reminders"].([]map[string]any)) != 0 {
		t.Fatalf("something was saved: %+v", list.Output)
	}
}

// Once the request is whole the task is set at once, in the channel it was asked in, and the chat answer
// gets what was set (no card). Saying "뉴스 예약 취소해 줘" finds it by its words and cancels it.
func TestTaskSetFromChatAndCancelledByWords(t *testing.T) {
	t.Parallel()
	seoul, _ := time.LoadLocation("Asia/Seoul")
	svc, _ := remindSvc(t, time.Date(2026, 10, 15, 20, 0, 0, 0, seoul))
	r := as(svc, "reminders.propose", map[string]any{"kind": "task", "when": "오전 9시", "repeat": "daily", "what": "국제 정세 뉴스",
		"task": "오늘 국제 정세 주요 뉴스를 찾아 5개로 짧게 정리해 줘"}, viaChat("u1"))
	if !r.OK || r.Output["status"] != "scheduled" || r.Output["kind"] != "task" || r.Output["card"] != nil {
		t.Fatalf("set: %+v", r)
	}
	if r.Output["repeat"] == "none" || r.Output["first_run"] == "" || r.Output["where"] == "" || !strings.Contains(r.Output["task"].(string), "국제 정세") {
		t.Fatalf("what the answer confirms: %+v", r.Output)
	}
	// a plain reminder from the same person stays as it was: proposed, with its card
	if p := as(svc, "reminders.propose", map[string]any{"when": "내일 오후 3시", "what": "약 먹기"}, viaChat("u1")); p.Output["status"] != "proposed" || p.Output["card"] == nil {
		t.Fatalf("reminder: %+v", p)
	}
	// two of them: words that fit both change nothing and list them
	if amb := as(svc, "reminders.update", map[string]any{"op": "cancel"}, viaChat("u1")); amb.Output["status"] != "ambiguous" || amb.Output["changed"] != false {
		t.Fatalf("no words, two reminders: %+v", amb.Output)
	}
	c := as(svc, "reminders.update", map[string]any{"op": "cancel", "match": "뉴스"}, viaChat("u1"))
	if !c.OK || c.Output["status"] != "cancelled" || c.Output["name"] != "국제 정세 뉴스" {
		t.Fatalf("cancel by words: %+v", c)
	}
	// someone else's words never reach it
	if other := as(svc, "reminders.update", map[string]any{"op": "cancel", "match": "약"}, viaChat("u2")); other.Output["status"] != "not_found" {
		t.Fatalf("another person: %+v", other.Output)
	}
}

// Discord refuses the post of a task that runs once: the next try posts the answer the run already gave. A
// run costs model and tool calls, so it is not made again for a post; a run that failed is.
func TestARefusedTaskPostDoesNotRunTheTaskAgain(t *testing.T) {
	t.Parallel()
	seoul, _ := time.LoadLocation("Asia/Seoul")
	at := func(h, m, s int) clock.Fixed { return clock.Fixed{T: time.Date(2026, 10, 15, h, m, s, 0, seoul)} }
	svc, f := chatSvc(t, `{"memory_requirement":"none","question_kind":"other","tool_plan":[]}`)
	serveAnyServer(t, svc)
	applyDoc(t, svc, func(d *config.Document) { d.Discord.Enabled = true; d.I18n.Timezone = "Asia/Seoul" })
	gw := &postGateway{failCh: fmt.Errorf("%w: missing access", application.ErrNotDelivered)}
	svc.SetDiscord(gw)
	svc.SetClockForTest(at(20, 0, 0))
	if r := as(svc, "reminders.propose", map[string]any{"kind": "task", "when": "오후 9시", "what": "국제 정세 뉴스",
		"task": "오늘 국제 정세 주요 뉴스를 찾아 정리해 줘"}, viaChat("u1")); r.Output["status"] != "scheduled" {
		t.Fatalf("set: %+v", r)
	}
	svc.SetClockForTest(at(21, 0, 20))
	application.DeliverRemindersForTest(svc, context.Background())
	if n := f.calls("fake/response"); n != 1 || gw.postCount() != 0 {
		t.Fatalf("the refused try: %d runs, %d posts", n, gw.postCount())
	}
	svc.SetClockForTest(at(21, 1, 30)) // still refused
	application.DeliverRemindersForTest(svc, context.Background())
	gw.failCh = nil
	svc.SetClockForTest(at(21, 5, 40))
	application.DeliverRemindersForTest(svc, context.Background())
	if gw.postCount() != 1 || !strings.Contains(gw.posts[0], "캠핑") {
		t.Fatalf("posted: %+v", gw.posts)
	}
	if n := f.calls("fake/response"); n != 1 {
		t.Fatalf("the task ran %d times for one answer", n)
	}
	if n := application.HeldTaskAnswersForTest(svc); n != 0 {
		t.Fatalf("%d answers are still kept", n)
	}
}

// An answer is kept only for a try that comes: a series that goes on runs its next occurrence anew, and a
// task cancelled between two tries leaves nothing behind.
func TestAKeptTaskAnswerDoesNotStay(t *testing.T) {
	t.Parallel()
	seoul, _ := time.LoadLocation("Asia/Seoul")
	at := func(d, h, m, s int) clock.Fixed { return clock.Fixed{T: time.Date(2026, 10, d, h, m, s, 0, seoul)} }
	svc, f := chatSvc(t, `{"memory_requirement":"none","question_kind":"other","tool_plan":[]}`)
	serveAnyServer(t, svc)
	applyDoc(t, svc, func(d *config.Document) { d.Discord.Enabled = true; d.I18n.Timezone = "Asia/Seoul" })
	refused := fmt.Errorf("%w: missing access", application.ErrNotDelivered)
	gw := &postGateway{failCh: refused}
	svc.SetDiscord(gw)
	svc.SetClockForTest(at(15, 20, 0, 0))
	for name, in := range map[string]map[string]any{
		"series": {"kind": "task", "when": "오후 9시", "repeat": "daily", "what": "국제 정세 뉴스", "task": "오늘 국제 정세 주요 뉴스를 찾아 정리해 줘"},
		"once":   {"kind": "task", "when": "모레 오후 9시", "what": "경기 결과", "task": "오늘 야구 경기 결과를 찾아 정리해 줘"},
	} {
		if r := as(svc, "reminders.propose", in, viaChat("u1")); r.Output["status"] != "scheduled" {
			t.Fatalf("%s: %+v", name, r)
		}
	}
	svc.SetClockForTest(at(15, 21, 0, 20))
	application.DeliverRemindersForTest(svc, context.Background())
	if n := application.HeldTaskAnswersForTest(svc); n != 0 || f.calls("fake/response") != 1 {
		t.Fatalf("a series that goes on: %d answers kept, %d runs", n, f.calls("fake/response"))
	}
	gw.failCh = nil
	svc.SetClockForTest(at(16, 21, 0, 20))
	application.DeliverRemindersForTest(svc, context.Background())
	if n := f.calls("fake/response"); n != 2 || gw.postCount() != 1 {
		t.Fatalf("the next day's run: %d runs, %d posts", n, gw.postCount())
	}
	if r := as(svc, "reminders.update", map[string]any{"op": "cancel", "match": "뉴스"}, viaChat("u1")); r.Output["status"] != "cancelled" {
		t.Fatalf("cancel the series: %+v", r)
	}
	gw.failCh = refused
	svc.SetClockForTest(at(17, 21, 0, 20))
	application.DeliverRemindersForTest(svc, context.Background())
	if n := application.HeldTaskAnswersForTest(svc); n != 1 {
		t.Fatalf("a task that runs once is tried again: %d answers kept", n)
	}
	if r := as(svc, "reminders.update", map[string]any{"op": "cancel", "match": "경기"}, viaChat("u1")); r.Output["status"] != "cancelled" {
		t.Fatalf("cancel: %+v", r)
	}
	svc.SetClockForTest(at(17, 21, 20, 0))
	application.DeliverRemindersForTest(svc, context.Background())
	if n := application.HeldTaskAnswersForTest(svc); n != 0 {
		t.Fatalf("%d answers of a cancelled task are still kept", n)
	}
}

// When due, a task runs as a bot turn over the read-only tools and its answer is posted in the channel
// under a one-line header; the series goes on to the next morning.
func TestTaskRunsWhenDueAndPostsTheAnswer(t *testing.T) {
	t.Parallel()
	seoul, _ := time.LoadLocation("Asia/Seoul")
	now := time.Date(2026, 10, 15, 20, 0, 0, 0, seoul)
	svc, f := chatSvc(t, `{"memory_requirement":"none","question_kind":"other","tool_plan":[]}`)
	serveAnyServer(t, svc)
	applyDoc(t, svc, func(d *config.Document) { d.Discord.Enabled = true; d.I18n.Timezone = "Asia/Seoul" })
	gw := &postGateway{}
	svc.SetDiscord(gw)
	svc.SetClockForTest(clock.Fixed{T: now})
	r := as(svc, "reminders.propose", map[string]any{"kind": "task", "when": "오전 9시", "repeat": "daily", "what": "국제 정세 뉴스",
		"task": "오늘 국제 정세 주요 뉴스를 찾아 정리해 줘"}, viaChat("u1"))
	if r.Output["status"] != "scheduled" {
		t.Fatalf("set: %+v", r)
	}
	svc.SetClockForTest(clock.Fixed{T: time.Date(2026, 10, 16, 9, 0, 20, 0, seoul)})
	application.DeliverRemindersForTest(svc, context.Background())
	if gw.postCount() != 1 || !strings.Contains(gw.posts[0], "c: -# ") || !strings.Contains(gw.posts[0], "캠핑") {
		t.Fatalf("posted: %+v", gw.posts)
	}
	answer := f.prompt("fake/response")
	if !strings.Contains(answer, "오늘 국제 정세 주요 뉴스를 찾아 정리해 줘") || !strings.Contains(answer, "예약해 둔 작업") {
		t.Fatalf("the run's answer prompt: %s", answer)
	}
	list := as(svc, "reminders.update", map[string]any{"op": "list"}, viaChat("u1")).Output["reminders"].([]map[string]any)
	if len(list) != 1 || list[0]["status"] != "scheduled" || !strings.Contains(list[0]["next"].(string), "17") {
		t.Fatalf("the series goes on: %+v", list)
	}
}
