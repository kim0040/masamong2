package application_test

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"masamong/internal/application"
	"masamong/internal/config"
	"masamong/internal/tools"
)

// makeReady prepares the turn for in and waits until what was asked for it is answered.
func makeReady(svc *application.Service, p *application.Preparation, in application.ChatInput) {
	svc.PrepareTurn(context.Background(), p, in)
	application.AwaitCallsForTest(p)
}

// ready gives in back with the turn for it prepared, as the connector does.
func ready(svc *application.Service, in application.ChatInput) application.ChatInput {
	p := application.NewPreparation()
	makeReady(svc, p, in)
	in.Held = application.Held{First: time.Now(), Last: time.Now(), Messages: 1, Prepared: p}
	return in
}

// What was asked while the message was held is what the turn asks: it finds everything but its answer made.
func TestTheTurnTakesWhatWasMadeReady(t *testing.T) {
	t.Parallel()
	h := &aheadHost{}
	svc, in := aheadSvc(t, h, nil)
	in = ready(svc, in)
	if got := h.came1st(); len(got) < 1 || slices.Contains(got, "answer") {
		t.Fatalf("before the turn: %v", got)
	}
	// others go on talking, also while the message is held
	svc.Observe(application.ObservedMessage{GuildID: "g", ChannelID: "c", MessageID: "3", AuthorID: "ua", AuthorName: "Alex", Content: "아니면 부산?", At: time.Now()})
	res, err := svc.ChatTurn(context.Background(), in)
	if err != nil || res.Answer != "알겠어" {
		t.Fatalf("%+v %v", res, err)
	}
	if got := h.came1st(); len(got) != 4 || got[3] != "answer" {
		t.Fatalf("calls: %v", got)
	}
	if made, used, lost := madeAhead(t, svc, res.TurnID); made != 3 || used != 3 || lost != 0 {
		t.Fatalf("made %v, used %v, lost %v", made, used, lost)
	}
	turnCostsItsCalls(t, svc, res, 4)
}

// The turn begins while the first of them is still being answered: it waits for that one, and nothing is asked twice.
func TestTheTurnBeginsBeforeItIsReady(t *testing.T) {
	t.Parallel()
	begun := make(chan struct{})
	h := &aheadHost{refer: `"m1"`}
	h.before = func(_ context.Context, kind string, nth int) {
		if kind == "refer" && nth == 1 {
			<-begun
			time.Sleep(50 * time.Millisecond)
		}
	}
	svc, in := aheadSvc(t, h, nil)
	p := application.NewPreparation()
	prepared := make(chan struct{})
	go func() {
		defer close(prepared)
		svc.PrepareTurn(context.Background(), p, in)
	}()
	inTime(t, "the look at the earlier lines", h.came("refer"))
	in.Held.Prepared, in.TurnTimeout = p, time.Minute
	application.OnTurnLimitForTest(svc, func(string, time.Time) { close(begun) })
	res, err := svc.ChatTurn(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	inTime(t, "the end of the preparation", prepared)
	// once without the line Alex said and once with it, by the preparation or by the turn
	if refer, plan, loop := h.calls("refer"), h.calls("plan"), h.calls("loop"); len(refer) != 1 || len(plan) != 2 || len(loop) != 2 || !strings.Contains(plan[1], "제주도") {
		t.Fatalf("asked: %v", h.came1st())
	}
	if _, _, lost := madeAhead(t, svc, res.TurnID); !near(lost, 2*aheadCallUSD) {
		t.Fatalf("lost %v", lost)
	}
	turnCostsItsCalls(t, svc, res, 6)
}

// The rest of the request comes: the turn is made ready anew with all of it, and answers all of it.
func TestMoreOfTheRequestComes(t *testing.T) {
	t.Parallel()
	h := &aheadHost{}
	svc, in := aheadSvc(t, h, nil)
	p := application.NewPreparation()
	makeReady(svc, p, in)
	svc.Observe(application.ObservedMessage{GuildID: "g", ChannelID: "c", MessageID: "3", AuthorID: "uc", AuthorName: "Chris", Content: "비행기는 비싸겠지", At: time.Now(), Addressed: true})
	in.Message, in.MessageID, in.Fragments = in.Message+"\n비행기는 비싸겠지", "3", []string{"2"}
	makeReady(svc, p, in)
	in.Held = application.Held{Messages: 2, Prepared: p}
	res, err := svc.ChatTurn(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if got := h.calls("answer"); len(got) != 1 || !strings.Contains(got[0], "비행기는 비싸겠지") {
		t.Fatalf("the answer was asked for with:\n%s", strings.Join(got, "\n"))
	}
	for _, kind := range []string{"refer", "plan", "loop"} {
		if got := h.calls(kind); len(got) != 2 {
			t.Errorf("%s asked %d times, want once without the rest and once with it", kind, len(got))
		}
	}
	if made, used, lost := madeAhead(t, svc, res.TurnID); made != 6 || used != 3 || !near(lost, 3*aheadCallUSD) {
		t.Fatalf("made %v, used %v, lost %v", made, used, lost)
	}
	turnCostsItsCalls(t, svc, res, 7)
}

// Somebody who goes on and on: the turn is made ready three times at most, and answers all of it.
func TestATurnIsNotMadeReadyWithoutEnd(t *testing.T) {
	t.Parallel()
	h := &aheadHost{}
	svc, in := aheadSvc(t, h, nil)
	p := application.NewPreparation()
	for _, more := range []string{"", "\n그리고", "\n비행기는", "\n비싸겠지", "\n그치?"} {
		in.Message += more
		makeReady(svc, p, in)
	}
	if got := h.calls("plan"); len(got) != 3 {
		t.Fatalf("made ready %d times", len(got))
	}
	in.Held = application.Held{Messages: 5, Prepared: p}
	if _, err := svc.ChatTurn(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	if got := h.calls("answer"); len(got) != 1 || !strings.Contains(got[0], "그치?") {
		t.Fatalf("the answer was asked for with:\n%s", strings.Join(got, "\n"))
	}
}

// Calls that are taken back right after they were sent count against no limit on replies. Five a day are made ready for
// one person all the same, and then none: the person is answered as before, only later.
func TestCallsTakenBackAreNotMadeReadyAllDay(t *testing.T) {
	t.Parallel()
	h := &aheadHost{}
	svc, in := aheadSvc(t, h, func(d *config.Document) {
		d.Tools["chat.respond"] = tools.Settings{Limits: tools.Limits{PerUserPerDay: 3}}
	})
	takenBack := func(in application.ChatInput) (asked bool) {
		before, p := len(h.calls("plan")), application.NewPreparation()
		makeReady(svc, p, in)
		p.End()
		return len(h.calls("plan")) > before
	}
	if _, err := svc.ChatTurn(context.Background(), ready(svc, in)); err != nil { // a turn that came counts for nothing
		t.Fatal(err)
	}
	for i := range 4 {
		if !takenBack(in) {
			t.Fatalf("after %d it is not made ready", i)
		}
	}
	elsewhere := in // two rooms at once have the one that is left between them
	elsewhere.ChannelID, elsewhere.MessageID = "c2", ""
	here, there, asked := application.NewPreparation(), application.NewPreparation(), len(h.calls("plan"))
	makeReady(svc, here, in)
	makeReady(svc, there, elsewhere)
	here.End()
	there.End()
	if got := len(h.calls("plan")) - asked; got != 1 {
		t.Fatalf("%d were made ready at once with one left", got)
	}
	if takenBack(in) || takenBack(elsewhere) {
		t.Fatal("a sixth is made ready")
	}
	other := in
	other.Speaker, other.SpeakerID = "Dana", "ud"
	if !takenBack(other) {
		t.Fatal("somebody else's call is not made ready")
	}
	before := len(h.calls("plan"))
	if _, err := svc.ChatTurn(context.Background(), ready(svc, in)); err != nil {
		t.Fatal(err)
	}
	if got := len(h.calls("plan")); got != before+1 {
		t.Fatalf("the planner was asked %d times for a call that was not made ready", got-before)
	}
}

// A call goes on, and is paid for, when its message was taken back. Until it has ended it has its place, so that taking
// messages back does not get more of them going at once than turns.
func TestACallMadeReadyKeepsItsPlace(t *testing.T) {
	t.Parallel()
	answered := make(chan struct{})
	answer := sync.OnceFunc(func() { close(answered) })
	defer answer()
	h := &aheadHost{}
	h.before = func(_ context.Context, kind string, nth int) {
		if kind == "plan" && nth == 1 {
			<-answered
		}
	}
	svc, in := aheadSvc(t, h, func(d *config.Document) { d.Limits.MaxConcurrentTurns = 1 })
	p := application.NewPreparation()
	svc.PrepareTurn(context.Background(), p, in)
	inTime(t, "the planner's call", h.came("plan"))
	p.End()
	in.ChannelID, in.MessageID, in.Speaker, in.SpeakerID = "c2", "", "Dana", "ud"
	makeReady(svc, application.NewPreparation(), in)
	if got := h.calls("plan"); len(got) != 1 {
		t.Fatalf("%d are asked at once with one place", len(got))
	}
	answer()
	for range 200 { // the place is free a moment after the answer
		if makeReady(svc, application.NewPreparation(), in); len(h.calls("plan")) == 2 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the place is never free again")
}

// A message that was taken back, or a turn that has begun: nothing more is asked.
func TestNothingIsMadeReadyAfterTheEnd(t *testing.T) {
	t.Parallel()
	h := &aheadHost{refer: `"m1"`}
	p := application.NewPreparation()
	h.before = func(_ context.Context, kind string, _ int) {
		if kind == "refer" {
			inTime(t, "the planner's call", h.came("plan"))
			p.End()
		}
	}
	svc, in := aheadSvc(t, h, nil)
	svc.PrepareTurn(context.Background(), p, in)
	svc.PrepareTurn(context.Background(), p, in)
	time.Sleep(50 * time.Millisecond)
	if got := h.calls("plan"); len(got) != 1 || strings.Contains(got[0], "제주도") || len(h.calls("refer")) != 1 {
		t.Fatalf("asked: %v", h.came1st())
	}
}

// Where the turn would get no answer, or not at once, nothing is asked; and being made ready counts for no limit.
func TestNothingIsMadeReadyForNoAnswer(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		doc  func(*config.Document)
		do   func(*testing.T, *application.Service, *application.ChatInput)
		want bool
	}{
		"an ordinary call": {want: true},
		"the last reply of the day": {want: true, doc: func(d *config.Document) {
			d.Tools["chat.respond"] = tools.Settings{Limits: tools.Limits{PerUserPerDay: 1}}
		}},
		"no reply left today": {doc: func(d *config.Document) {
			d.Tools["chat.respond"] = tools.Settings{Limits: tools.Limits{PerUserPerDay: 1}}
		}, do: func(t *testing.T, svc *application.Service, in *application.ChatInput) {
			if _, err := svc.ChatTurn(context.Background(), application.ChatInput{GuildID: "g", ChannelID: "elsewhere", Message: "안녕", Speaker: in.Speaker, SpeakerID: in.SpeakerID}); err != nil {
				t.Fatal(err)
			}
		}},
		"paused": {do: func(t *testing.T, svc *application.Service, _ *application.ChatInput) {
			if r := exec(svc, "runtime.pause", map[string]any{"scope": "channel", "guild_id": "g", "channel_id": "c"}); !r.OK {
				t.Fatalf("%+v", r.Error)
			}
		}},
		"turned off":     {doc: func(d *config.Document) { d.Chat.PrepareAhead = "off" }},
		"the name alone": {do: func(_ *testing.T, _ *application.Service, in *application.ChatInput) { in.NameOnly = true }},
		"nothing said":   {do: func(_ *testing.T, _ *application.Service, in *application.ChatInput) { in.Message = " " }},
		"another reply being written here": {do: func(t *testing.T, svc *application.Service, _ *application.ChatInput) {
			t.Cleanup(svc.HoldChannelForTest(t, "g", "c"))
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := &aheadHost{}
			svc, in := aheadSvc(t, h, c.doc)
			if c.do != nil {
				c.do(t, svc, &in)
			}
			before := len(h.came1st())
			svc.PrepareTurn(context.Background(), application.NewPreparation(), in)
			time.Sleep(30 * time.Millisecond)
			if asked := len(h.came1st()) > before; asked != c.want {
				t.Fatalf("asked: %v, want %v (%v)", asked, c.want, h.came1st()[before:])
			}
			if !c.want || name != "the last reply of the day" {
				return
			}
			if _, err := svc.ChatTurn(context.Background(), in); err != nil {
				t.Fatalf("the reply was used up by making it ready: %v", err)
			}
		})
	}
}

// A room that shows the bot everything has no small model to ask: the turn is made ready all the same.
func TestARoomWithoutAttributionIsMadeReady(t *testing.T) {
	t.Parallel()
	h := &aheadHost{}
	svc, in := aheadSvc(t, h, nil)
	applyDoc(t, svc, func(d *config.Document) {
		if d.Guilds == nil {
			d.Guilds = map[string]config.GuildSettings{}
		}
		d.Guilds["g"] = config.GuildSettings{Channels: map[string]config.ChannelPolicy{"c": {Respond: "mention", Attribution: "off"}}}
	})
	res, err := svc.ChatTurn(context.Background(), ready(svc, in))
	if err != nil {
		t.Fatal(err)
	}
	if got := h.came1st(); len(got) != 3 || got[2] != "answer" {
		t.Fatalf("calls: %v", got)
	}
	if made, used, _ := madeAhead(t, svc, res.TurnID); made != 2 || used != 2 {
		t.Fatalf("made %v, used %v", made, used)
	}
}
