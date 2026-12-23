package application

import (
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"

	"masamong/internal/crash"
)

// The scheduler's steps. Every minute runs the same ones (minuteTick, schedule.go), each under its own
// guard, so a crash ends only the step it happened in. A crash that repeats every minute (a row that
// cannot be read) would still stop that one function for good with nothing but a log line to show for
// it: the crashes in a row are counted here, and from the third one on the operators are told.

// stepCrashesTold is how many crashes in a row make a step an attention item; a single one may pass.
const stepCrashesTold = 3

// schedulerSteps are the steps by the name the log gives them, with how serious it is when one keeps
// crashing: people wait for a reminder and for a warning. The console names each (attention.step.*).
var schedulerSteps = map[string]string{
	"reminders":             "danger",
	"disaster alerts":       "danger",
	"scheduled backup":      "warn",
	"action statistics":     "warn",
	"fortune briefings":     "warn",
	"room styles":           "warn",
	"participation":         "warn",
	"idle threads":          "warn",
	"notices":               "warn",
	"usage_gc":              "warn",
	"update check":          "warn",
	"update news":           "warn",
	"maintenance leftovers": "warn",
	"operator alerts":       "warn",
}

// stepPart is what one count belongs to. The part a step does in the scheduler's loop and the pass it
// starts in the background are counted apart: a pass that starts well may still crash.
type stepPart struct {
	step string
	pass bool
}

// stepGuard counts each part's crashes since it last went through, in memory only.
type stepGuard struct {
	mu      sync.Mutex
	crashes map[stepPart]int
}

// note records how a part ended; a nil err means it went through.
func (g *stepGuard) note(part stepPart, err error) {
	if _, ok := schedulerSteps[part.step]; !ok {
		return // work that is not the scheduler's
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if err == nil {
		delete(g.crashes, part)
		return
	}
	if g.crashes == nil {
		g.crashes = map[stepPart]int{}
	}
	g.crashes[part]++
}

// inARow is how many times in a row the step crashed.
func (g *stepGuard) inARow(step string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return max(g.crashes[stepPart{step: step}], g.crashes[stepPart{step: step, pass: true}])
}

// ended is deferred by every background pass (ownedGo). Like crash.Recover it turns a panic into a log
// line; it also counts how a pass of the scheduler ended.
func (g *stepGuard) ended(log *slog.Logger, name string) {
	var err error
	if r := recover(); r != nil {
		err = crash.Error(log, name, r)
	}
	g.note(stepPart{step: name, pass: true}, err)
}

// step runs one step of the minute under its own guard: the work itself, or the start of its pass.
func (s *Service) step(name string, fn func()) {
	s.steps.note(stepPart{step: name}, crash.Run(s.Log, name, func() {
		if h := s.hooks.schedulerStep; h != nil {
			h(name)
		}
		fn()
	}))
}

// stepAttention is one item for each step that keeps crashing.
func (s *Service) stepAttention() []attention {
	var att []attention
	for _, step := range slices.Sorted(maps.Keys(schedulerSteps)) {
		if n := s.steps.inARow(step); n >= stepCrashesTold {
			att = append(att, attention{schedulerSteps[step], "step_failing", map[string]any{"step": stepTextKey(step), "n": n}, "/logs"})
		}
	}
	return att
}

// stepTextKey is a step's name as the console text keys spell it (attention.step.<key>).
func stepTextKey(step string) string { return strings.ReplaceAll(step, " ", "_") }
