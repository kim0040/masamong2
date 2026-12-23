package chat

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"masamong/internal/errclass"
	"masamong/internal/lang"
)

// writingLLM plans nothing and answers each call from calls; a call somebody listens to is written piece by piece.
type writingLLM struct {
	calls []func(ctx context.Context, sink TextSink) (Completion, error)
	heard []bool
	msgs  [][]Msg
}

func (w *writingLLM) Chat(context.Context, string, []Msg, int, float64) (string, float64, error) {
	return `{"memory_requirement":"none","tool_plan":[]}`, 0, nil
}

func (w *writingLLM) ChatDetailed(ctx context.Context, model string, msgs []Msg, max int, temp float64) (Completion, error) {
	return w.next(ctx, msgs, nil)
}

func (w *writingLLM) ChatHeard(ctx context.Context, model string, msgs []Msg, max int, temp float64, sink TextSink) (Completion, error) {
	return w.next(ctx, msgs, sink)
}

func (w *writingLLM) next(ctx context.Context, msgs []Msg, sink TextSink) (Completion, error) {
	w.heard, w.msgs = append(w.heard, sink != nil), append(w.msgs, slices.Clone(msgs))
	if len(w.calls) == 0 {
		return Completion{}, errors.New("one call too many")
	}
	call := w.calls[0]
	w.calls = w.calls[1:]
	return call(ctx, sink)
}

// writes is a call that writes text and ends with out and err (out.Text is text).
func writes(text string, out Completion, err error) func(context.Context, TextSink) (Completion, error) {
	return func(_ context.Context, sink TextSink) (Completion, error) {
		if sink != nil {
			for _, r := range text {
				sink.Text(string(r))
			}
			out.BrokenOff = err != nil && !sink.Void()
		}
		out.Text = text
		if err != nil && !out.BrokenOff {
			out.Text = ""
		}
		return out, err
	}
}

func heardAnswer(ctx context.Context, llm LLM, first *FirstPart) (Result, error) {
	p, _ := lang.Get("ko")
	return (&Runtime{LLM: llm}).Answer(ctx, Request{Message: "내일 비 와?", Voice: Voice{Pack: p}, PlannerModel: "planner", ResponseModel: "response",
		Earlier: []ToolResult{{Tool: "weather", OK: true, Data: map[string]any{"rain": false}}}, First: first})
}

const twoParagraphs = "내일은 비 안 와.\n\n기상청이 그러는데 낮에는 맑대."

// The first part is there before the model has written the last word, with the tools' results it rests on; the answer
// is the whole text.
func TestTheFirstPartComesBeforeTheAnswerIsFinished(t *testing.T) {
	var got []Result
	llm := &writingLLM{calls: []func(context.Context, TextSink) (Completion, error){func(_ context.Context, sink TextSink) (Completion, error) {
		for i, r := range twoParagraphs {
			if sink.Text(string(r)); strings.HasSuffix(twoParagraphs[:i], "맑") && len(got) != 1 {
				t.Errorf("at the last word: %d parts", len(got))
			}
		}
		return Completion{Text: twoParagraphs, FinishReason: "stop", CostUSD: .01}, nil
	}}}
	out, err := heardAnswer(context.Background(), llm, &FirstPart{Send: func(r Result) { got = append(got, r) }})
	if err != nil || out.Answer != twoParagraphs || out.CostUSD != .01 {
		t.Fatalf("%v %q %v", err, out.Answer, out.CostUSD)
	}
	if len(got) != 1 || got[0].Answer != "내일은 비 안 와." || len(got[0].Tools) != 1 || got[0].Tools[0].Tool != "weather" {
		t.Fatalf("first part %+v", got)
	}
}

// An answer that broke off after its first part had gone out is gone on with once, like one the output limit cut off:
// from the text so far, never from its beginning.
func TestABrokenAnswerIsGoneOnWithOnce(t *testing.T) {
	p, _ := lang.Get("ko")
	gone := errors.New("connection lost")
	for name, c := range map[string]struct {
		second func(context.Context, TextSink) (Completion, error)
		want   string
	}{
		"the rest comes": {writes("맑대.", Completion{FinishReason: "stop", CostUSD: .02}, nil), "내일은 비 안 와.\n\n기상청이 그러는데 낮에는\n맑대."},
		"it does not":    {writes("", Completion{CostUSD: .02}, gone), "내일은 비 안 와. " + p.Chat.IncompleteAnswer},
	} {
		parts := 0
		llm := &writingLLM{calls: []func(context.Context, TextSink) (Completion, error){
			writes("내일은 비 안 와.\n\n기상청이 그러는데 낮에는", Completion{CostUSD: .01}, gone), c.second}}
		out, err := heardAnswer(context.Background(), llm, &FirstPart{Send: func(Result) { parts++ }})
		if err != nil || out.Answer != c.want || out.CostUSD != .03 || parts != 1 {
			t.Errorf("%s: %v %q, cost %v, %d first parts", name, err, out.Answer, out.CostUSD, parts)
		}
		if !slices.Equal(llm.heard, []bool{true, false}) {
			t.Errorf("%s: calls heard %v: nobody may listen to the second one", name, llm.heard)
		}
		last := llm.msgs[len(llm.msgs)-1]
		if n := len(last); n < 2 || last[n-1].Content != p.Chat.ContinueAnswer || last[n-2].Role != "assistant" || last[n-2].Content != "내일은 비 안 와.\n\n기상청이 그러는데 낮에는" {
			t.Errorf("%s: it was asked for with %+v", name, last)
		}
	}
}

// What nobody was shown is void: the error is the turn's, as without a listener.
func TestAnAnswerThatFailsBeforeItsFirstPartFails(t *testing.T) {
	gone := errors.New("connection lost")
	llm := &writingLLM{calls: []func(context.Context, TextSink) (Completion, error){writes("내일은 비", Completion{CostUSD: .01}, gone)}}
	out, err := heardAnswer(context.Background(), llm, &FirstPart{Send: func(Result) { t.Error("a first part") }})
	if !errors.Is(err, gone) || out.Answer != "" || out.CostUSD != .01 || len(llm.heard) != 1 {
		t.Fatalf("%v %q %v, %d calls", err, out.Answer, out.CostUSD, len(llm.heard))
	}
}

// A model that refuses to go on is not asked again, and what it had written after the first part is not the answer.
func TestARefusalInTheMiddleEndsTheAnswer(t *testing.T) {
	refused := errors.New("declined")
	llm := &writingLLM{calls: []func(context.Context, TextSink) (Completion, error){writes(twoParagraphs, Completion{FinishReason: "content_filter", CostUSD: .01}, refused)}}
	out, err := heardAnswer(context.Background(), llm, &FirstPart{Send: func(Result) {}})
	if !errors.Is(err, refused) || out.Answer != "" || out.CostUSD != .01 || len(llm.heard) != 1 {
		t.Fatalf("%v %q %v, %d calls", err, out.Answer, out.CostUSD, len(llm.heard))
	}
}

// The person says stop, or the turn's time is over: nothing more is asked for, whichever call that hits.
func TestAStoppedAnswerIsNotGoneOnWith(t *testing.T) {
	for name, inSecond := range map[string]bool{"in the answer": false, "while it is gone on with": true} {
		ctx, stop := context.WithCancel(context.Background())
		stopped := func(ctx context.Context, sink TextSink) (Completion, error) {
			if sink != nil {
				sink.Text(twoParagraphs)
			}
			stop()
			return Completion{Text: twoParagraphs, CostUSD: .01, BrokenOff: sink != nil}, ctx.Err()
		}
		llm := &writingLLM{calls: []func(context.Context, TextSink) (Completion, error){stopped}}
		calls := 1
		if inSecond {
			llm.calls, calls = append([]func(context.Context, TextSink) (Completion, error){writes(twoParagraphs, Completion{FinishReason: "length"}, nil)}, stopped), 2
		}
		out, err := heardAnswer(ctx, llm, &FirstPart{Send: func(Result) {}})
		if !errors.Is(err, context.Canceled) || out.CostUSD != .01 || len(llm.heard) != calls {
			t.Errorf("%s: %v cost %v, %d calls", name, err, out.CostUSD, len(llm.heard))
		}
		stop()
	}
}

// The second try of a prompt that was too long is listened to like the first.
func TestTheSecondTryOfATooLongPromptIsHeard(t *testing.T) {
	parts := 0
	llm := &writingLLM{calls: []func(context.Context, TextSink) (Completion, error){
		writes("", Completion{}, classed{errclass.ContextLength}), writes(twoParagraphs, Completion{FinishReason: "stop"}, nil)}}
	out, err := heardAnswer(context.Background(), llm, &FirstPart{Send: func(Result) { parts++ }})
	if err != nil || out.Answer != twoParagraphs || parts != 1 || !slices.Equal(llm.heard, []bool{true, true}) {
		t.Fatalf("%v %q, %d first parts, heard %v", err, out.Answer, parts, llm.heard)
	}
}

// Without a listener, or with a model port that cannot be listened to, everything is as before.
func TestAnAnswerNobodyListensTo(t *testing.T) {
	llm := &writingLLM{calls: []func(context.Context, TextSink) (Completion, error){writes(twoParagraphs, Completion{FinishReason: "stop"}, nil)}}
	if out, err := heardAnswer(context.Background(), llm, nil); err != nil || out.Answer != twoParagraphs || !slices.Equal(llm.heard, []bool{false}) {
		t.Fatalf("no listener: %v %q, heard %v", err, out.Answer, llm.heard)
	}
	deaf := &truncatedLLM{calls: []Completion{{Text: twoParagraphs, FinishReason: "stop"}}}
	out, err := heardAnswer(context.Background(), deaf, &FirstPart{Send: func(Result) { t.Error("a first part of an answer that came in one piece") }})
	if err != nil || out.Answer != twoParagraphs {
		t.Fatalf("no such port: %v %q", err, out.Answer)
	}
}
