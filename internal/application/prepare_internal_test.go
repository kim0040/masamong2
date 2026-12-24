package application

import (
	"context"
	"errors"
	"testing"
	"time"

	"masamong/internal/chat"
	"masamong/internal/config"
	"masamong/internal/providers/openai"
)

// madeCall is a call that has ended.
func madeCall() *aheadCall {
	c := &aheadCall{done: make(chan struct{})}
	close(c.done)
	return c
}

func nothing() {}

// The time in a turn's prompts is the one its calls were made with, unless that is old by then or was another day.
func TestThePreparationHandsOverItsTime(t *testing.T) {
	t.Parallel()
	seoul := time.FixedZone("Asia/Seoul", 9*3600)
	noon := time.Date(2026, 12, 25, 12, 0, 0, 0, seoul)
	for _, c := range []struct {
		name   string
		at     time.Time
		after  time.Duration
		called bool
		its    bool
	}{
		{"at once", noon, 2 * time.Second, true, true},
		{"as late as may be", noon, preparedFor, true, true},
		{"too late", noon, preparedFor + time.Second, true, false},
		{"nothing was asked with it", noon, 2 * time.Second, false, false},
		{"midnight came between", time.Date(2026, 12, 25, 23, 59, 59, 0, seoul), 2 * time.Second, true, false},
		{"midnight elsewhere", time.Date(2026, 12, 25, 8, 59, 59, 0, seoul), 2 * time.Second, true, true},
	} {
		p := NewPreparation()
		if _, _, ok := p.begin(context.Background(), nothing); !ok {
			t.Fatal("it does not begin")
		}
		if p.at = c.at; c.called {
			p.calls.made = []*aheadCall{madeCall()}
		}
		now, want := c.at.Add(c.after), c.at.Add(c.after)
		if c.its {
			want = c.at
		}
		if _, got := p.handOver(now.UTC(), seoul); !got.Equal(want) {
			t.Errorf("%s: the turn's time is %v, want %v", c.name, got, want)
		}
		if _, _, ok := p.begin(context.Background(), nothing); ok {
			t.Errorf("%s: it begins again after the turn did", c.name)
		}
	}
}

// A later run ends the one before it, and there are only so many.
func TestAPreparationHasOneRunAtATime(t *testing.T) {
	t.Parallel()
	s, _ := deliveryService(t)
	doc := s.Doc()
	doc.Limits.MaxConcurrentTurns = 1
	s.SetDocForTest(doc)
	p := NewPreparation()
	var last context.Context
	for i := range preparedRuns {
		run, _, ok := p.begin(context.Background(), nothing)
		if !ok || !p.takePlace(s) { // the runs of one preparation share its place, also while the one before still ends
			t.Fatalf("run %d does not begin", i+1)
		}
		if last != nil && last.Err() == nil {
			t.Fatalf("run %d goes on beside run %d", i, i+1)
		}
		last = run
	}
	if NewPreparation().takePlace(s) {
		t.Fatal("another one has the only place as well")
	}
	if _, _, ok := p.begin(context.Background(), nothing); ok || last.Err() == nil {
		t.Fatal("it begins once more, or what the last run asks is still wanted")
	}
	for range preparedRuns {
		p.leavePlace(s)
	}
	if n := s.preparing.Load(); n != 0 || !NewPreparation().takePlace(s) {
		t.Fatalf("%d places are taken after the end", n)
	}
	(*Preparation)(nil).End()
}

// What no turn came of is counted once, and only when something was asked.
func TestAPreparationThatWasForNothingIsCounted(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		called, turn bool
		want         int
	}{"taken back": {true, false, 1}, "nothing asked": {false, false, 0}, "the turn came": {true, true, 0}} {
		p, unused := NewPreparation(), 0
		p.begin(context.Background(), func() { unused++ })
		if c.called {
			p.calls.made = []*aheadCall{madeCall()}
		}
		if c.turn {
			p.handOver(time.Now(), time.UTC)
		}
		p.End()
		p.End()
		if unused != c.want {
			t.Errorf("%s: counted %d times, want %d", name, unused, c.want)
		}
	}
	var u unusedPreparations
	for i := range unusedPerDay {
		if !u.left("2026-12-25", "a") {
			t.Fatalf("none left after %d", i)
		}
		u.add("2026-12-25", "a")
	}
	if u.left("2026-12-25", "a") || !u.left("2026-12-25", "b") || !u.left("2026-12-26", "a") {
		t.Fatal("the count is not one person's for one day")
	}
	if u.add("2026-12-26", "b"); !u.left("2026-12-26", "a") || len(u.of) != 1 {
		t.Fatal("yesterday's counts are still there")
	}
}

// A call made ahead does not end with what asked for it, but it has no more time than that had.
func TestACallMadeAheadHasTheTimeItWasGiven(t *testing.T) {
	t.Parallel()
	s, _ := deliveryService(t)
	var calls aheadCalls
	end := func(ctx context.Context, c *aheadCall) {
		select {
		case <-ctx.Done():
			c.err = ctx.Err()
		case <-time.After(200 * time.Millisecond):
			c.err = nil
		}
	}
	short, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	limited := calls.start(short, s, keyOf("limited"), end)
	asking, stop := context.WithCancel(context.Background())
	free := calls.start(asking, s, keyOf("free"), end)
	stop()
	<-limited.done
	<-free.done
	if !errors.Is(limited.err, context.DeadlineExceeded) || free.err != nil {
		t.Fatalf("with a limit: %v, stopped: %v", limited.err, free.err)
	}
}

// Another revision of the configuration may have another address or key behind the same names.
func TestARequestIsOfItsConfiguration(t *testing.T) {
	t.Parallel()
	routes := map[string]chatRoute{"planner": {a: &openai.Adapter{}, provider: "p", model: "m"}}
	msgs := []chat.Msg{{Role: "user", Content: "hello"}}
	key := func(rev int) (text, tools aheadKey) {
		c := chatLLM{routes: routes, rev: rev}
		text, ok := c.textKey(context.Background(), "planner", msgs, 10, 0)
		tools, ok2 := c.toolsKey("planner", nil, nil, 10)
		if !ok || !ok2 {
			t.Fatal("no key")
		}
		return text, tools
	}
	text, tools := key(1)
	if a, b := key(1); a != text || b != tools {
		t.Fatal("the same request has another key")
	}
	if a, b := key(2); a == text || b == tools {
		t.Fatal("a request of another configuration has the same key")
	}
}

// What may not be needed is not asked of a service that counts its calls or is the operator's own machine.
func TestWhoMayGetACallMore(t *testing.T) {
	t.Parallel()
	s := &Service{}
	for name, c := range map[string]struct {
		p    config.Provider
		want bool
	}{
		"a hosted model": {config.Provider{BaseURL: "https://models.example.com/v1"}, true},
		"counted":        {config.Provider{BaseURL: "https://models.example.com/v1", DailyLimit: 1000}, false},
		"an own server":  {config.Provider{BaseURL: "http://192.168.0.7:8000/v1"}, false},
	} {
		if got := s.takesMore(c.p); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
