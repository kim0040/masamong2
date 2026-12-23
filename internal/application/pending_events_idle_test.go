package application

import (
	"slices"
	"sync"
	"testing"
	"time"

	"masamong/internal/testutil"
)

func TestPendingEventPollBacksOffAndResetsWhenWorkExists(t *testing.T) {
	t.Parallel()
	delay := pendingEventPollMin
	for _, want := range []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 10 * time.Second, 10 * time.Second} {
		if delay != want {
			t.Fatalf("idle poll delay = %s, want %s", delay, want)
		}
		delay = nextPendingEventPoll(delay, false, pendingEventPollMin, pendingEventPollMax)
	}
	if got := nextPendingEventPoll(delay, true, pendingEventPollMin, pendingEventPollMax); got != time.Second {
		t.Fatalf("poll delay with pending work = %s, want 1s", got)
	}
}

// The real worker loop: it backs off while nothing is pending, an enqueue wakes it at once instead of
// waiting out the long interval, and shutdown ends it without waiting either. The intervals are shrunk
// and the passes are counted through the step hook.
func TestPendingEventWorkerBacksOffWakesOnEnqueueAndStopsOnShutdown(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var steps []time.Time
	// setting the service up starts the worker, with the shrunk intervals
	s := hookedService(t, func(h *serviceHooks) {
		h.pendingPollMin, h.pendingPollMax = 40*time.Millisecond, 10*time.Second
		h.pendingStep = func() {
			mu.Lock()
			steps = append(steps, time.Now())
			mu.Unlock()
		}
	})
	count := func() int { mu.Lock(); defer mu.Unlock(); return len(steps) }
	waitFor := func(what string, limit time.Duration, ok func() bool) {
		t.Helper()
		testutil.WaitFor(t, limit, what, ok)
	}

	// idle: waits of 40, 80, 160, 320, 640 ms ...; a fixed 40 ms poll would make ~25 passes in the first second
	waitFor("the idle passes", 10*time.Second, func() bool { return count() >= 7 })
	mu.Lock()
	gaps := make([]time.Duration, 0, len(steps)-1)
	for i := 1; i < len(steps); i++ {
		gaps = append(gaps, steps[i].Sub(steps[i-1]))
	}
	mu.Unlock()
	if gaps[len(gaps)-1] < 3*gaps[0] {
		t.Fatalf("idle polling did not back off: gaps %v", gaps)
	}

	// the next wait is now over a second; an enqueue must not sit through it
	n := count()
	time.Sleep(60 * time.Millisecond)
	if count() != n {
		t.Fatalf("a pass ran inside the backed-off wait")
	}
	started := time.Now()
	id, err := s.Store.EnqueueEvent("source-change", "not a replayable job")
	if err != nil {
		t.Fatal(err)
	}
	waitFor("the pass the enqueue wakes", 3*time.Second, func() bool { return count() > n })
	if woke := time.Since(started); woke > 800*time.Millisecond {
		t.Fatalf("the enqueue woke the worker after %v, it waited out the backoff", woke)
	}
	grown := func() bool {
		mu.Lock()
		defer mu.Unlock()
		k := len(steps)
		return k >= 3 && steps[k-1].Sub(steps[k-2]) >= 160*time.Millisecond
	}
	// the event cannot be replayed: it is set aside for a later try, and does not keep the worker busy
	waitFor("the event to be set aside", 5*time.Second, func() bool {
		_, aside, err := s.Store.EventIDs("source-change")
		return err == nil && slices.Equal(aside, []string{id})
	})
	waitFor("the backoff to grow beside an event that is set aside", 10*time.Second, grown)

	// work that can go on at any moment (an erasure under way) keeps the short interval: ten passes would
	// take 40 s with a wait that doubles
	s.redaction.running.Store(true)
	if _, err := s.Store.DB.Exec(`INSERT INTO redaction_jobs(payload,created_at) VALUES('{}','now')`); err != nil {
		t.Fatal(err)
	}
	n = count()
	waitFor("short polls while a job is pending", 8*time.Second, func() bool { return count() >= n+10 })
	if _, err := s.Store.DB.Exec(`DELETE FROM redaction_jobs`); err != nil {
		t.Fatal(err)
	}
	s.redaction.running.Store(false)

	// shutdown while it waits: it ends promptly
	waitFor("the backoff to grow again", 10*time.Second, grown)
	started = time.Now()
	closed := make(chan error, 1)
	go func() { closed <- s.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return")
	}
	if took := time.Since(started); took > 3*time.Second {
		t.Fatalf("shutdown took %v with the worker mid-wait", took)
	}
	if s.eventWorker.Load() {
		t.Fatal("the event worker is still running after Close")
	}
}
