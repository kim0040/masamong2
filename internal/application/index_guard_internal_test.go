package application

import (
	"context"
	"testing"
	"time"

	"masamong/internal/clock"
)

// What the passes paid is written while they run, so a process that is killed does not start the day's amount again.
// Without a daily limit the amounts are kept no longer than with one.
func TestWhatThePassesPaidOutlivesAKilledProcess(t *testing.T) {
	t.Parallel()
	s := privacyService(t)
	pass := func(at time.Time, usd float64) {
		s.SetClockForTest(clock.Fixed{T: at})
		s.noteAutoSpend(memoryJobContext(context.Background(), autoIndexJob), usd)
	}
	kept := func() map[string]autoSpend {
		var m map[string]autoSpend
		if _, err := s.kvGet(indexSpentKey, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	now := time.Now()
	pass(now.Add(-25*time.Hour), 3*autoSpentStep)
	if len(kept()) != 1 {
		t.Fatalf("written during the pass: %v", kept())
	}
	pass(now, 2*autoSpentStep)
	if len(kept()) != 1 {
		t.Fatalf("a pass of yesterday is still kept: %v", kept())
	}
	s.autoSpent.byJob = nil // the next process
	if usd, err := s.autoIndexSpent(); err != nil || usd != 2*autoSpentStep {
		t.Fatalf("the next process counts $%v, %v", usd, err)
	}
	pass(now, autoSpentStep/10)
	if usd, _ := s.autoIndexSpent(); usd <= 2*autoSpentStep || len(kept()) != 1 {
		t.Fatalf("a small call is counted ($%v) and written with the next ones: %v", usd, kept())
	}
	s.keepAutoSpent()
	if len(kept()) != 2 {
		t.Fatalf("the end of a pass writes it: %v", kept())
	}
}
