package application

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"time"

	"masamong/internal/providers"
	"masamong/internal/providers/kma"
)

// How long a request to KMA may take depends on who waits for it. This process sends KMA one request at a
// time (providerGate), and KMA sometimes leaves a request open for a long time. The bot's own checks
// (disaster_alerts.go) come again the next minute, so they make one patient attempt. Somebody who asks for
// the weather can get it from another source, so that question makes one short attempt and waits only a
// moment for a check that is under way. What only KMA can answer keeps the client's own limits.

// kmaLimits are those limits.
type kmaLimits struct {
	check time.Duration // one attempt of the bot's own checks
	ask   time.Duration // one attempt for a question that another source can answer
	gate  time.Duration // how long that question waits for the request under way
}

// defaultKMALimits are estimates. The log tells how long KMA really takes (kmaReportEvery).
var defaultKMALimits = kmaLimits{check: 25 * time.Second, ask: 6 * time.Second, gate: 3 * time.Second}

const (
	// kmaSilentFor is how long questions go to the other source first after KMA left a request unanswered.
	kmaSilentFor = 2 * time.Minute
	// kmaReportEvery is how often the log gets KMA's answer times.
	kmaReportEvery = 6 * time.Hour
)

// The requests to KMA by what they ask for, as the log names them.
const (
	kmaEarthquakes = "earthquake"
	kmaWarnings    = "warning"
	kmaWeather     = "weather"
)

func (r *Registry) kmaLimits() kmaLimits {
	if r.hooks != nil {
		if l := r.hooks.kma.Load(); l != nil {
			return *l
		}
	}
	return defaultKMALimits
}

// kmaForChecks and kmaForQuestions are KMA with the limits above. Both send through r.KMA's connections and
// wait for the same slot.
func (r *Registry) kmaForChecks() *kma.Adapter { return r.kmaWithin(r.kmaLimits().check, 0) }

func (r *Registry) kmaForQuestions() *kma.Adapter {
	l := r.kmaLimits()
	return r.kmaWithin(l.ask, l.gate)
}

func (r *Registry) kmaWithin(attempt, gate time.Duration) *kma.Adapter {
	a := *r.KMA
	a.Client = r.KMA.Client.WithLimits(attempt, 0, gate)
	return &a
}

// kmaMem is what the service remembers of its requests to KMA, in memory only.
type kmaMem struct {
	mu       sync.Mutex
	silentAt time.Time           // the last request went without an answer, then; zero once KMA answers
	since    time.Time           // when the answer times below began
	calls    map[string]kmaTimes // by request
}

type kmaTimes struct {
	answered         []time.Duration
	timeouts, failed int
}

// silent says whether KMA left the last request unanswered, a moment ago.
func (m *kmaMem) silent(now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return !m.silentAt.IsZero() && now.Sub(m.silentAt) < kmaSilentFor
}

// noteKMA remembers how KMA answered a request. One that waited in vain for its slot, or that our own side
// gave up, says nothing about KMA.
func (s *Service) noteKMA(ctx context.Context, call string, took time.Duration, err error) {
	if ctx.Err() != nil || errors.Is(err, providers.ErrBusy) {
		return
	}
	var failure *providers.Error
	failed := errors.As(err, &failure)
	timeout := failed && failure.Kind == "timeout"
	now := s.Clock.Now()

	m := &s.kma
	m.mu.Lock()
	// the warnings come from another interface of KMA's (typ01), which can hang while the one behind the
	// weather and the earthquakes (typ02) answers
	if call != kmaWarnings {
		m.silentAt = time.Time{}
		if timeout {
			m.silentAt = now
		}
	}
	if m.calls == nil {
		m.since, m.calls = now, map[string]kmaTimes{}
	}
	times := m.calls[call]
	switch {
	case timeout:
		times.timeouts++
	case failed:
		times.failed++
	default:
		times.answered = append(times.answered, took)
	}
	m.calls[call] = times
	var report map[string]kmaTimes
	if now.Sub(m.since) >= kmaReportEvery {
		report, m.calls = m.calls, nil
	}
	m.mu.Unlock()

	for _, call := range slices.Sorted(maps.Keys(report)) {
		t := report[call]
		slices.Sort(t.answered)
		s.Log.Info("KMA answer times", "request", call, "answered", len(t.answered), "median_ms", quantileMS(t.answered, 0.5),
			"p95_ms", quantileMS(t.answered, 0.95), "max_ms", quantileMS(t.answered, 1), "timeouts", t.timeouts, "failed", t.failed)
	}
}

// quantileMS is the q-quantile of sorted in milliseconds (0 when it is empty).
func quantileMS(sorted []time.Duration, q float64) int64 {
	if len(sorted) == 0 {
		return 0
	}
	return sorted[int(q*float64(len(sorted)-1)+0.5)].Milliseconds()
}
