package application

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"masamong/internal/clock"
	"masamong/internal/providers"
	"masamong/internal/testutil"
)

// Somebody who asks for the weather waits less than ten seconds for KMA before the other source is asked,
// and the bot's own two checks fit into one scheduler minute.
func TestKMALimitsLeaveTimeForTheRest(t *testing.T) {
	t.Parallel()
	l := (&Registry{}).kmaLimits()
	if l.gate <= 0 || l.gate+l.ask >= 10*time.Second {
		t.Fatalf("a question waits %s for a slot and %s for the answer", l.gate, l.ask)
	}
	if 2*l.check >= time.Minute {
		t.Fatalf("one check takes up to %s", l.check)
	}
}

// Every six hours the log gets how long KMA takes for each kind of request, so that the limits can be set
// from what it does. A request that got no slot, or that our own side gave up, is not counted.
func TestKMAAnswerTimesAreLogged(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	now := testutil.NewClock(time.Date(2026, 10, 1, 1, 0, 0, 0, time.UTC))
	s := &Service{Log: slog.New(slog.NewTextHandler(&logs, nil)), Clock: now}
	ctx := context.Background()
	for i := 1; i <= 20; i++ {
		s.noteKMA(ctx, kmaEarthquakes, time.Duration(i)*100*time.Millisecond, nil)
	}
	s.noteKMA(ctx, kmaEarthquakes, 25*time.Second, &providers.Error{Kind: "timeout"})
	s.noteKMA(ctx, kmaWarnings, time.Second, &providers.Error{Kind: "status", Status: 503})
	s.noteKMA(ctx, kmaEarthquakes, 3*time.Second, &providers.Error{Kind: "busy", Err: providers.ErrBusy})
	stopping, stop := context.WithCancel(ctx)
	stop()
	s.noteKMA(stopping, kmaEarthquakes, 9*time.Second, errors.New("cancelled"))
	if logs.Len() != 0 {
		t.Fatalf("nothing is due yet: %s", logs.String())
	}

	now.Add(kmaReportEvery)
	s.noteKMA(ctx, kmaWarnings, 400*time.Millisecond, nil)
	lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "request=earthquake answered=20 median_ms=1100 p95_ms=1900 max_ms=2000 timeouts=1 failed=0") ||
		!strings.Contains(lines[1], "request=warning answered=1 median_ms=400 p95_ms=400 max_ms=400 timeouts=0 failed=1") {
		t.Fatalf("one line for each kind of request:\n%s", logs.String())
	}
	logs.Reset()
	s.noteKMA(ctx, kmaWarnings, time.Second, nil)
	if logs.Len() != 0 {
		t.Fatalf("the next report comes six hours later: %s", logs.String())
	}
}

// Only the interface behind the weather decides whether questions pass KMA over, and only for a moment.
func TestKMAIsPassedOverForAMomentAfterSilence(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 10, 1, 1, 0, 0, 0, time.UTC)
	s := &Service{Log: slog.New(slog.DiscardHandler), Clock: clock.Fixed{T: now}}
	ctx, silence := context.Background(), &providers.Error{Kind: "timeout"}
	for _, step := range []struct {
		call   string
		err    error
		silent bool
	}{
		{kmaWarnings, silence, false}, // another interface
		{kmaEarthquakes, silence, true},
		{kmaWarnings, nil, true},
		{kmaWeather, &providers.Error{Kind: "busy", Err: providers.ErrBusy}, true}, // nothing was sent
		{kmaEarthquakes, &providers.Error{Kind: "status", Status: 503}, false},     // it answers, badly
		{kmaWeather, silence, true},
		{kmaEarthquakes, nil, false},
	} {
		s.noteKMA(ctx, step.call, time.Second, step.err)
		if s.kma.silent(now) != step.silent {
			t.Fatalf("after %s with %v: silent is %v", step.call, step.err, !step.silent)
		}
	}
	s.noteKMA(ctx, kmaWeather, time.Second, silence)
	if !s.kma.silent(now.Add(kmaSilentFor-time.Second)) || s.kma.silent(now.Add(kmaSilentFor)) {
		t.Fatalf("KMA is passed over for %s", kmaSilentFor)
	}
}
