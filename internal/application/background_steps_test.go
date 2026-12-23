package application_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"masamong/internal/action"
	"masamong/internal/application"
	"masamong/internal/clock"
	"masamong/internal/config"
)

// until waits for work done beside the test. Its minute only ends a test that hangs.
func until(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); !done(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("waited for: %s", what)
		}
	}
}

func stepItems(t *testing.T, svc *application.Service) []map[string]any {
	t.Helper()
	var items []map[string]any
	list, _ := out(t, svc, "dashboard.overview", nil)["attention"].([]any)
	for _, a := range list {
		if m := a.(map[string]any); m["key"] == "step_failing" {
			items = append(items, m)
		}
	}
	return items
}

// A step that crashes ends alone: the reminder of that minute goes out and KMA is asked. One that crashes
// every minute is told to the operators after the third time, and the item goes away once it works again.
func TestACrashingStepLeavesTheRestOfTheMinuteRunning(t *testing.T) {
	t.Parallel()
	seoul, _ := time.LoadLocation("Asia/Seoul")
	now := time.Date(2026, 9, 28, 10, 0, 0, 0, seoul)
	svc, gw := remindSvc(t, now)
	pointAt(t, svc, "kma", (&kmaFeed{}).server(t).URL, "KMA_TEST_KEY", "k")
	if r := exec(svc, "channels.configure", map[string]any{"guild_id": "g", "id": "c", "respond": "mention"}); !r.OK {
		t.Fatal(r.Error)
	}
	r := as(svc, "reminders.propose", map[string]any{"text": "tomorrow at 3pm call mom"}, inChannel("u1"))
	if c := as(svc, "reminders.update", map[string]any{"op": "confirm", "id": reminderID(t, r), "destination": "dm"}, inChannel("u1")); !c.OK {
		t.Fatal(c.Error)
	}
	now = time.Date(2026, 9, 29, 15, 0, 30, 0, seoul)
	svc.Clock = clock.Fixed{T: now}
	broken := true
	minute := application.SchedulerMinutesForTest(svc, 0, func(step string) {
		if broken && step == "action statistics" {
			panic("a row that cannot be read")
		}
	})
	minute()
	until(t, "the reminder of the minute", func() bool { return gw.dmCount() == 1 })
	until(t, "the disaster check of the minute", func() bool {
		st := out(t, svc, "disasters.alerts", nil)["state"].(map[string]any)
		return st["checked_at"] == now.UTC().Format(time.RFC3339)
	})
	minute()
	if items := stepItems(t, svc); len(items) != 0 {
		t.Fatalf("two crashes may pass: %v", items)
	}
	minute()
	items := stepItems(t, svc)
	if len(items) != 1 {
		t.Fatalf("one item after three crashes in a row, got %v", items)
	}
	args := items[0]["args"].(map[string]any)
	if args["step"] != "action_statistics" || args["n"] != float64(3) || items[0]["route"] != "/logs" {
		t.Fatalf("item: %v", items[0])
	}
	applyDoc(t, svc, func(d *config.Document) {
		d.Access.Operators, d.I18n.DefaultLocale = []string{"op1"}, "ko"
	})
	svc.AlertTickForTest(context.Background())
	gw.mu.Lock()
	told := gw.sent[len(gw.sent)-1].Text
	gw.mu.Unlock()
	if !strings.Contains(told, "‘사용 통계 저장’") || !strings.Contains(told, "3번") {
		t.Fatalf("the operators' message names the step: %q", told)
	}
	broken = false
	minute()
	if items := stepItems(t, svc); len(items) != 0 {
		t.Fatalf("the step works again: %v", items)
	}
}

// holdGateway keeps every direct message waiting until it is let go.
type holdGateway struct {
	*dmGateway
	started chan string
	release chan struct{}
}

func (g *holdGateway) SendDM(ctx context.Context, user string, c action.Card, img string) error {
	g.started <- user
	select {
	case <-g.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	return g.dmGateway.SendDM(ctx, user, c, img)
}

// A slow message to the operators does not hold the minute, and a second one never starts beside it.
func TestASlowOperatorMessageDoesNotHoldTheScheduler(t *testing.T) {
	t.Parallel()
	svc, gw, advance := alertSvc(t)
	hold := &holdGateway{dmGateway: gw, started: make(chan string, 8), release: make(chan struct{})}
	svc.SetDiscord(hold)
	minute := application.SchedulerMinutesForTest(svc, time.Hour, nil)
	ended := make(chan struct{})
	go func() { minute(); close(ended) }()
	select {
	case <-hold.started:
	case <-time.After(10 * time.Second):
		t.Fatal("no message to the operators")
	}
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		close(hold.release)
		<-ended
		t.Fatal("the minute waited for the operators' message")
	}
	advance(10 * time.Minute)
	minute()
	select {
	case <-hold.started:
		t.Fatal("a second message started while the first was going out")
	case <-time.After(200 * time.Millisecond):
	}
	close(hold.release)
	until(t, "both operators' messages", func() bool {
		gw.mu.Lock()
		defer gw.mu.Unlock()
		return strings.Join(gw.to, ",") == "op1,op2"
	})
}
