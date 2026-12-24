package application_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"masamong/internal/application"
	"masamong/internal/clock"
)

// asked reports whether the service was asked to restart since the last look.
func asked(svc *application.Service) bool {
	select {
	case l := <-svc.LifecycleRequests():
		return l == "restart"
	default:
		return false
	}
}

// A restart that does not help is not repeated until an hour has passed, although the process that asks is another one.
func TestAStuckConnectionRestartsTheServiceOnceAnHour(t *testing.T) {
	svc, gw, advance := settledAlerts(t) // 21:00 in Seoul
	svc.RestartStuckDiscord()
	if !asked(svc) {
		t.Fatal("no restart")
	}
	svc.AlertTickForTest(context.Background())
	if texts, _ := gw.take(); len(texts) != 2 || !strings.Contains(texts[0], "21:00에 서비스가 스스로 다시 시작했어요") || strings.Contains(texts[0], "{") {
		t.Fatalf("one message per operator, got %q", texts)
	}
	advance(59 * time.Minute)
	svc.RestartStuckDiscord()
	if asked(svc) {
		t.Fatal("restarted again after 59 minutes")
	}
	root, now := svc.DataRoot, svc.Clock.Now()
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := application.Open(root, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = again.Close() })
	again.SetClockForTest(clock.Fixed{T: now})
	again.RestartStuckDiscord()
	if asked(again) {
		t.Fatal("a new process forgot the last restart")
	}
	again.SetClockForTest(clock.Fixed{T: now.Add(2 * time.Minute)})
	again.RestartStuckDiscord()
	if !asked(again) {
		t.Fatal("no restart after an hour")
	}
	again.SetClockForTest(clock.Fixed{T: now.Add(-24 * time.Hour)}) // the clock was wrong and is set right
	again.RestartStuckDiscord()
	if !asked(again) {
		t.Fatal("no restart while the clock is behind the last one")
	}
}
