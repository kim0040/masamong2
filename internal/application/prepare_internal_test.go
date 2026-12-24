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
		if _, ok := p.begin(context.Background()); !ok {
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
		if _, ok := p.begin(context.Background()); ok {
			t.Errorf("%s: it begins again after the turn did", c.name)
		}
	}
}

// The time is that of the last run that got to ask, and nobody's once the messages were taken back.
func TestARunThatAsksNothingLeavesTheTime(t *testing.T) {
	t.Parallel()
	s, _ := deliveryService(t)
	made := func() (*Preparation, time.Time) {
		p := NewPreparation()
		run, _ := p.begin(context.Background())
		at, ok := p.enter(run, s, "a")
		if !ok {
			t.Fatal("it may not ask")
		}
		p.calls.made = []*aheadCall{madeCall()}
		return p, at
	}
	p, at := made()
	if _, ok := p.begin(context.Background()); !ok {
		t.Fatal("it does not begin again")
	}
	if _, got := p.handOver(at.Add(2*time.Second), time.UTC); !got.Equal(at) {
		t.Errorf("the time is %v, want that of the calls, %v", got, at)
	}
	p, at = made()
	p.End()
	if _, got := p.handOver(at.Add(2*time.Second), time.UTC); !got.Equal(at.Add(2 * time.Second)) {
		t.Errorf("after its end it hands over %v", got)
	}
}

// A later run ends the one before it, and there are only so many, whether or not they got to ask. They have one place.
func TestAPreparationHasOneRunAtATime(t *testing.T) {
	t.Parallel()
	s, _ := deliveryService(t)
	doc := s.Doc()
	doc.Limits.MaxConcurrentTurns = 1
	s.SetDocForTest(doc)
	p := NewPreparation()
	var runs []context.Context
	for i := range preparedRuns {
		run, ok := p.begin(context.Background())
		if !ok {
			t.Fatalf("run %d does not begin", i+1)
		}
		runs = append(runs, run)
	}
	if _, ok := p.begin(context.Background()); ok {
		t.Fatal("it begins once more")
	}
	for i, run := range runs {
		if _, ok := p.enter(run, s, "a"); ok || run.Err() == nil {
			t.Fatalf("run %d still asks after a later one began", i+1)
		}
	}

	p = NewPreparation()
	for i := range 2 {
		run, _ := p.begin(context.Background())
		if _, ok := p.enter(run, s, "a"); !ok { // the second while the first has not left yet
			t.Fatalf("run %d has no place", i+1)
		}
	}
	other := NewPreparation()
	run, _ := other.begin(context.Background())
	if _, ok := other.enter(run, s, "b"); ok || s.unusedPreps.of["b"] != 0 {
		t.Fatal("another one has the only place as well, or counts without it")
	}
	p.place.leave(s)
	if n := s.preparing.Load(); n != 1 {
		t.Fatalf("%d places are taken, want the one", n)
	}
	p.place.leave(s)
	if _, ok := other.enter(run, s, "b"); !ok {
		t.Fatal("the place is not free after the end")
	}
	(*Preparation)(nil).End()
}

// What no turn came of is counted once, and only when something was asked. One that goes on is counted: two at a time
// do not both get what is left.
func TestAPreparationThatWasForNothingIsCounted(t *testing.T) {
	t.Parallel()
	s, clk := deliveryService(t)
	begin := func(person string) (*Preparation, bool) {
		p := NewPreparation()
		run, _ := p.begin(context.Background())
		_, ok := p.enter(run, s, person)
		if ok {
			p.place.leave(s)
		}
		return p, ok
	}
	for name, c := range map[string]struct {
		called, turn bool
		want         int
	}{"taken back": {true, false, 1}, "nothing asked": {false, false, 0}, "the turn came": {true, true, 0}} {
		p, _ := begin(name)
		if n := s.unusedPreps.of[name]; n != 1 {
			t.Errorf("%s: counted %d times while it goes on", name, n)
		}
		if c.called {
			p.calls.made = []*aheadCall{madeCall()}
		}
		if c.turn {
			p.handOver(time.Now(), time.UTC)
		}
		p.End()
		p.End()
		if n := s.unusedPreps.of[name]; n != c.want {
			t.Errorf("%s: counted %d times, want %d", name, n, c.want)
		}
	}
	var last *Preparation
	for i := range unusedPerDay {
		p, ok := begin("a")
		if !ok {
			t.Fatalf("none left after %d", i)
		}
		p.calls.made = []*aheadCall{madeCall()}
		last = p
	}
	if _, ok := begin("a"); ok || s.preparing.Load() != 0 {
		t.Fatal("one more than there are, or a place is kept for it")
	}
	if _, ok := begin("b"); !ok {
		t.Fatal("the count is not one person's")
	}
	clk.Add(24 * time.Hour)
	if _, ok := begin("b"); !ok || len(s.unusedPreps.of) != 1 {
		t.Fatal("yesterday's counts are still there")
	}
	if last.handOver(time.Now(), time.UTC); s.unusedPreps.of["a"] != 0 {
		t.Fatal("what came of yesterday's is taken off today's")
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
	limited := calls.start(short, s, nil, keyOf("limited"), end)
	asking, stop := context.WithCancel(context.Background())
	free := calls.start(asking, s, nil, keyOf("free"), end)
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
	s, _ := deliveryService(t)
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
