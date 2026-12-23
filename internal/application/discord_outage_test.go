package application_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"masamong/internal/application"
	"masamong/internal/config"
)

func noted(t *testing.T, svc *application.Service) []application.DiscordOutage {
	t.Helper()
	var raw string
	if err := svc.Store.Reader().QueryRow(`SELECT COALESCE((SELECT v FROM admin_state WHERE k='discord:outages'),'[]')`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var out []application.DiscordOutage
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// settledAlerts is an instance whose operators know about everything that is not about the test.
func settledAlerts(t *testing.T) (*application.Service, *dmGateway, func(time.Duration)) {
	t.Helper()
	svc, gw, advance := alertSvc(t)
	svc.AlertTickForTest(context.Background())
	gw.take()
	return svc, gw, advance
}

// Nobody could be told while Discord was away. The operators get one message once it is over, and the console's
// connection page shows the outage.
func TestALongDiscordOutageIsToldOnceItIsOver(t *testing.T) {
	svc, gw, advance := settledAlerts(t)
	ctx := context.Background()
	now := svc.Clock.Now() // 2026-09-30 21:00 in Seoul
	svc.NoteDiscordOutage(now.Add(-5*time.Minute), now)
	if len(noted(t, svc)) != 0 || out(t, svc, "channels.list", nil)["last_outage"] != nil {
		t.Error("five minutes are not worth a word")
	}
	svc.NoteDiscordOutage(now.Add(-24*time.Hour), now.Add(-10*time.Minute))
	if last, _ := out(t, svc, "channels.list", nil)["last_outage"].(map[string]any); last["from"] != "2026-09-29T12:00:00Z" || last["to"] != "2026-09-30T11:50:00Z" {
		t.Errorf("the console shows %v", last)
	}
	svc.AlertTickForTest(ctx)
	texts, to := gw.take()
	if len(texts) != 2 || strings.Join(to, ",") != "op1,op2" {
		t.Fatalf("one message per operator, got %q to %v", texts, to)
	}
	if text := texts[0]; !strings.HasPrefix(text, "마사몽 운영 알림: 해결됐어요\n") || !strings.Contains(text, "09-29 21:00부터 20:50까지") || strings.Contains(text, "{") {
		t.Errorf("message %q", text)
	}
	for range 3 {
		advance(2 * time.Hour)
		svc.AlertTickForTest(ctx)
	}
	if texts, _ := gw.take(); len(texts) != 0 {
		t.Errorf("told again: %q", texts)
	}
}

// A connection that keeps coming and going is one message an hour, with every outage in it. What needs the operators
// does not wait for that.
func TestOutagesInARowAreToldTogether(t *testing.T) {
	svc, gw, advance := settledAlerts(t)
	applyDoc(t, svc, func(d *config.Document) { d.I18n.DefaultLocale = "en" })
	ctx := context.Background()
	outage := func() { now := svc.Clock.Now(); svc.NoteDiscordOutage(now.Add(-6*time.Minute), now) }
	outage()
	svc.AlertTickForTest(ctx)
	if texts, _ := gw.take(); len(texts) != 2 || !strings.Contains(texts[0], "from 20:54 to 21:00") {
		t.Fatalf("the first outage: %q", texts)
	}
	for range 2 {
		advance(10 * time.Minute)
		outage()
		svc.AlertTickForTest(ctx)
	}
	if texts, _ := gw.take(); len(texts) != 0 {
		t.Fatalf("a message for each outage: %q", texts)
	}
	svc.QueueAlertForTest("memory_scope", map[string]any{"n": 1})
	svc.AlertTickForTest(ctx)
	if texts, _ := gw.take(); len(texts) != 2 || strings.Contains(texts[0], "21:10") || !strings.Contains(texts[0], "other rooms") {
		t.Fatalf("what needs the operators: %q", texts)
	}
	advance(41 * time.Minute)
	svc.AlertTickForTest(ctx)
	if texts, _ := gw.take(); len(texts) != 2 || !strings.Contains(texts[0], "from 21:04 to 21:10") || !strings.Contains(texts[0], "from 21:14 to 21:20") {
		t.Fatalf("the outages since: %q", texts)
	}
	svc.AlertTickForTest(ctx)
	if texts, _ := gw.take(); len(texts) != 0 {
		t.Fatalf("told again: %q", texts)
	}
	for range 30 {
		advance(10 * time.Minute)
		outage()
	}
	if list := noted(t, svc); len(list) != 20 || !list[19].To.Equal(svc.Clock.Now().UTC()) {
		t.Errorf("%d outages are kept, the last one until %v", len(list), list[len(list)-1].To)
	}
}
