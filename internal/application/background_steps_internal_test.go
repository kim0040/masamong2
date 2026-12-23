package application

import (
	"context"
	"maps"
	"slices"
	"testing"
	"time"
)

// Every step a minute runs is counted and has a name in every console language, and what people wait for
// starts first.
func TestSchedulerStepsAreCountedAndNamed(t *testing.T) {
	t.Parallel()
	s, _ := deliveryService(t)
	var ran []string
	s.hooks.schedulerStep = func(step string) { ran = append(ran, step) }
	s.minuteTick(context.Background(), &minuteState{started: s.Clock.Now()})
	if len(ran) < 2 || ran[0] != "reminders" || ran[1] != "disaster alerts" {
		t.Fatalf("reminders and disaster alerts start before the rest: %v", ran)
	}
	slices.Sort(ran)
	if counted := slices.Sorted(maps.Keys(schedulerSteps)); !slices.Equal(ran, counted) {
		t.Fatalf("a minute runs %v, counted are %v", ran, counted)
	}
	for _, locale := range []string{"ko", "en", "ja", "es", "zh-Hans"} {
		for step := range schedulerSteps {
			if _, ok := uiCatalog().Lookup(locale, "attention.step."+stepTextKey(step)); !ok {
				t.Errorf("%s has no name in %s", step, locale)
			}
		}
	}
}

// A step whose work runs in the background is counted by how that work ends: starting it well does not
// hide that it crashes every time, and one pass that goes through clears it.
func TestABackgroundPassThatKeepsCrashingIsCounted(t *testing.T) {
	t.Parallel()
	s, _ := deliveryService(t)
	pass := func(name string, crash bool) {
		t.Helper()
		ended := make(chan struct{})
		s.step(name, func() {
			s.ownedGo(name, func(context.Context) {
				defer close(ended)
				if crash {
					panic("a row that cannot be read")
				}
			})
		})
		<-ended
	}
	told := func() int { return len(s.stepAttention()) }
	waitFor := func(what string, want int) {
		t.Helper()
		// the count is made right after the pass's own code ends
		for deadline := time.Now().Add(5 * time.Second); told() != want; time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%s: %v", what, s.stepAttention())
			}
		}
	}
	for range stepCrashesTold {
		pass("reminders", true)
	}
	waitFor("three crashes in a row are told", 1)
	if a := s.stepAttention()[0]; a.Severity != "danger" || a.Args.(map[string]any)["step"] != "reminders" {
		t.Fatalf("item: %+v", a)
	}
	pass("reminders", false)
	waitFor("a pass that goes through clears it", 0)
	// other background work is guarded as before, but it is not a step of the scheduler
	for range stepCrashesTold {
		pass("something else", true)
	}
	if told() != 0 {
		t.Fatalf("not a scheduler step: %v", s.stepAttention())
	}
}
