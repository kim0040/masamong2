package openai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

	"masamong/internal/errclass"
)

const plainAnswer = `{"model":"m","choices":[{"message":{"content":"plain"},"finish_reason":"stop"}],"usage":{"prompt_tokens":4,"completion_tokens":2}}`

const goodStream = `data: {"model":"m","choices":[{"index":0,"delta":{"content":"streamed"},"finish_reason":"stop"}]}

` + usageChunk + "data: [DONE]\n\n"

func refuse(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

// wishes says what each request asked for: "stream+usage", "stream" or "plain".
func wishes(bodies []map[string]any) string {
	var out []string
	for _, b := range bodies {
		switch {
		case b["stream"] != true:
			out = append(out, "plain")
		case b["stream_options"] != nil:
			out = append(out, "stream+usage")
		default:
			out = append(out, "stream")
		}
	}
	return strings.Join(out, " ")
}

// What a host cannot do is left out after one refusal, in the same call and in the ones after it.
func TestAHostThatCannotStreamIsAskedWithoutAfterOneRefusal(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		api    API
		status int
		body   string
	}{
		"an organisation that may not": {APIOpenAI, 400, `{"error":{"message":"Your organization must be verified to stream this model. Please go to the settings.","type":"invalid_request_error","param":"stream","code":"unsupported_value"}}`},
		"the field, by its name":       {APICompatible, 422, `{"error":{"message":"Unknown parameter: 'stream'."}}`},
		"the feature":                  {APICompatible, 404, `{"error":{"message":"Streaming is not supported for this model"}}`},
		"a key without the right":      {APICompatible, 403, `{"error":{"message":"streaming is not enabled for your account"}}`},
		"not built":                    {APICompatible, 501, `{"error":{"message":"stream mode not implemented"}}`},
		"another error format":         {APICompatible, 422, `{"detail":[{"loc":["body","stream"],"msg":"Extra inputs are not permitted"}]}`},
		"anthropic format":             {APIAnthropic, 400, `{"type":"error","error":{"type":"invalid_request_error","message":"stream: Extra inputs are not permitted"}}`},
		"no reason at all":             {APICompatible, 400, `{"error":{"message":"Request contains an invalid argument."}}`},
		"no words at all":              {APICompatible, 400, `bad request`},
	} {
		host, a := newStreamHost(t, c.api, func(_ int, body map[string]any, w http.ResponseWriter, _ *http.Request) {
			switch {
			case body["stream"] == true:
				refuse(w, c.status, c.body)
			case c.api == APIAnthropic:
				answerJSON(w, `{"content":[{"type":"text","text":"plain"}],"stop_reason":"end_turn","usage":{"input_tokens":4,"output_tokens":2}}`)
			default:
				answerJSON(w, plainAnswer)
			}
		})
		a.Client.MaxRetries = 0
		for range 2 {
			sink := &heardText{}
			if out, err := a.Chat(context.Background(), ask(sink)); err != nil || out.Content != "plain" || sink.text != "" {
				t.Errorf("%s: %v %q, heard %q", name, err, out.Content, sink.text)
			}
		}
		first := "stream+usage"
		if c.api == APIAnthropic {
			first = "stream"
		}
		if got := wishes(host.requests()); got != first+" plain plain" {
			t.Errorf("%s: asked for %s", name, got)
		}
		a.Caps.ResetShapes() // the operator changed or tested the provider: nothing is known any more
		_, _ = a.Chat(context.Background(), ask(&heardText{}))
		if got := wishes(host.requests()); got != first+" plain plain "+first+" plain" {
			t.Errorf("%s: after a reset: %s", name, got)
		}
	}
}

// A refusal of the count of tokens costs only that field. The stream then ends without a count, so the model is asked
// without streaming from the next call on.
func TestAHostThatDoesNotTakeStreamOptions(t *testing.T) {
	t.Parallel()
	host, a := newStreamHost(t, APICompatible, func(_ int, body map[string]any, w http.ResponseWriter, _ *http.Request) {
		switch {
		case body["stream_options"] != nil:
			refuse(w, 400, `{"error":{"message":"Unrecognized request argument supplied: stream_options"}}`)
		case body["stream"] == true:
			events(w, chatChunk("streamed", "stop")+"data: [DONE]\n\n")
		default:
			answerJSON(w, plainAnswer)
		}
	})
	a.Price = func(string) (float64, float64, bool) { return 1e-6, 2e-6, true }
	var texts []string
	for range 3 {
		sink := &heardText{}
		out, err := a.Chat(context.Background(), ask(sink))
		if err != nil || out.CostUSD == nil || *out.CostUSD <= 0 || !out.CostEstimated {
			t.Fatalf("%v %+v", err, out)
		}
		texts = append(texts, out.Content+"/"+sink.text)
	}
	if got := strings.Join(texts, " "); got != "streamed/streamed plain/ plain/" {
		t.Errorf("answers: %s", got)
	}
	if got := wishes(host.requests()); got != "stream+usage stream plain plain" {
		t.Errorf("asked for %s", got)
	}
}

// Streaming is blamed only when leaving it out helped. Any other refusal is dealt with as without streaming, and the
// answers after it are streamed.
func TestStreamingIsNotBlamedForAnotherRefusal(t *testing.T) {
	t.Parallel()
	temp := 0.2
	for name, c := range map[string]struct {
		refusal string
		want    string // what the first call asked for
	}{
		"names the field":  {`{"error":{"message":"temperature is not supported with this model"}}`, "stream+usage stream+usage"},
		"names no field":   {`{"error":{"message":"Request contains an invalid argument."}}`, "stream+usage plain plain"},
		"echoes the input": {`{"error":{"message":"temperature: extra field; input: {model: m, stream: true}"}}`, "stream+usage plain plain"},
	} {
		host, a := newStreamHost(t, APICompatible, func(_ int, body map[string]any, w http.ResponseWriter, _ *http.Request) {
			switch {
			case body["temperature"] != nil:
				refuse(w, 400, c.refusal)
			case body["stream"] == true:
				events(w, goodStream)
			default:
				answerJSON(w, plainAnswer)
			}
		})
		req := ask(&heardText{})
		req.Temperature = &temp
		if _, err := a.Chat(context.Background(), req); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		sink := &heardText{}
		req.Sink = sink
		if out, err := a.Chat(context.Background(), req); err != nil || out.Content != "streamed" || sink.text != "streamed" {
			t.Errorf("%s: the next answer: %v %q, heard %q", name, err, out.Content, sink.text)
		}
		if got := wishes(host.requests()); got != c.want+" stream+usage" {
			t.Errorf("%s: asked for %s", name, got)
		}
	}
}

// A host may refuse the stream field by its name and then another one. Both lessons are kept, or every answer would begin
// with a refused request.
func TestAHostThatRefusesTwoFields(t *testing.T) {
	t.Parallel()
	temp := 0.2
	for name, c := range map[string]struct {
		field, refusal string
		take           func(*ChatRequest)
		next           string // what the second call asked for
	}{
		"the temperature": {"temperature", `{"error":{"message":"temperature is not supported"}}`, func(r *ChatRequest) { r.Temperature = &temp }, "stream"},
		// that lesson holds for this call only
		"thinking off": {"reasoning_effort", `{"error":{"message":"reasoning_effort: extra inputs are not permitted"}}`, func(r *ChatRequest) { r.Effort = "none" }, "stream stream"},
	} {
		host, a := newStreamHost(t, APICompatible, func(_ int, body map[string]any, w http.ResponseWriter, _ *http.Request) {
			switch {
			case body["stream_options"] != nil:
				refuse(w, 400, `{"error":{"message":"stream_options: extra inputs are not permitted"}}`)
			case body[c.field] != nil:
				refuse(w, 400, c.refusal)
			default:
				events(w, goodStream)
			}
		})
		for range 2 {
			req := ask(&heardText{})
			c.take(&req)
			if out, err := a.Chat(context.Background(), req); err != nil || out.Content != "streamed" {
				t.Errorf("%s: %v %q", name, err, out.Content)
			}
		}
		if got := wishes(host.requests()); got != "stream+usage stream stream "+c.next {
			t.Errorf("%s: asked for %s", name, got)
		}
	}
}

// A request that is wrong whether or not it is streamed ends with the error it always ended with; nothing is learned.
func TestAWrongRequestStaysWrong(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		status int
		body   string
		class  errclass.Class
		want   string
	}{
		"malformed":     {400, `{"error":{"message":"messages must alternate"}}`, errclass.BadRequest, "stream+usage plain"},
		"too long":      {400, `{"error":{"message":"This model's maximum context length is 10 tokens","code":"context_length_exceeded"}}`, errclass.ContextLength, "stream+usage"},
		"a wrong key":   {401, `{"error":{"message":"no such key"}}`, errclass.Auth, "stream+usage"},
		"no such model": {404, `{"error":{"message":"model not found"}}`, errclass.NotFound, "stream+usage"},
		"no credit":     {402, `{"error":{"message":"add credit to stream more"}}`, errclass.Quota, "stream+usage"},
	} {
		host, a := newStreamHost(t, APICompatible, func(_ int, _ map[string]any, w http.ResponseWriter, _ *http.Request) { refuse(w, c.status, c.body) })
		for range 2 {
			if _, err := a.Chat(context.Background(), ask(&heardText{})); errclass.Of(err) != c.class || errors.Is(err, ErrBrokenOff) {
				t.Errorf("%s: %v (%s)", name, err, errclass.Of(err))
			}
		}
		if got := wishes(host.requests()); got != c.want+" "+c.want {
			t.Errorf("%s: asked for %s", name, got)
		}
	}
}

// A stream that ends well but does not say what it used would let the bot spend without counting: the call is
// estimated, and the model is asked without streaming from then on. One whose connection breaks after its last word is
// estimated too, but says nothing about the host.
func TestAStreamThatDoesNotSayWhatItUsed(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		write func(w http.ResponseWriter)
		next  string
	}{
		"nothing": {func(w http.ResponseWriter) { events(w, chatChunk("streamed", "stop")+"data: [DONE]\n\n") }, "plain"},
		"zeros": {func(w http.ResponseWriter) {
			events(w, chatChunk("streamed", "stop")+`data: {"choices":[],"usage":{"prompt_tokens":0,"completion_tokens":0}}`+"\n\ndata: [DONE]\n\n")
		}, "plain"},
		"broken at the end": {func(w http.ResponseWriter) { events(w, chatChunk("streamed", "stop")); hangUp(w) }, "stream+usage"},
	} {
		host, a := newStreamHost(t, APICompatible, func(_ int, body map[string]any, w http.ResponseWriter, _ *http.Request) {
			if body["stream"] == true {
				c.write(w)
				return
			}
			answerJSON(w, plainAnswer)
		})
		a.Price = func(string) (float64, float64, bool) { return 1e-6, 2e-6, true }
		out, err := a.Chat(context.Background(), ask(&heardText{}))
		if err != nil || out.Content != "streamed" {
			t.Fatalf("%s: %v %q", name, err, out.Content)
		}
		in, written := EstimateTokens("Be brief.", "안녕?"), EstimateTokens("streamed")
		if out.PromptTokens != in || out.CompletionTokens != written || !out.CostEstimated || out.CostUSD == nil || math.Abs(*out.CostUSD-float64(in)*1e-6-float64(written)*2e-6) > 1e-12 {
			t.Errorf("%s: %d + %d tokens, cost %v", name, out.PromptTokens, out.CompletionTokens, out.CostUSD)
		}
		_, _ = a.Chat(context.Background(), ask(&heardText{}))
		if got := wishes(host.requests()); got != "stream+usage "+c.next {
			t.Errorf("%s: asked for %s", name, got)
		}
	}
}

// A host that keeps the connection open after the end of its answer has ended it all the same. This one did not say what
// it used either.
func TestAHostThatDoesNotHangUpAfterItsAnswer(t *testing.T) {
	t.Parallel()
	host, a := newStreamHost(t, APICompatible, func(_ int, body map[string]any, w http.ResponseWriter, r *http.Request) {
		if body["stream"] != true {
			answerJSON(w, plainAnswer)
			return
		}
		events(w, chatChunk("streamed words", "stop"))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	a.Client.StreamQuiet = 300 * time.Millisecond
	a.Price = func(string) (float64, float64, bool) { return 1e-6, 2e-6, true }
	out, err := a.Chat(context.Background(), ask(&heardText{}))
	if err != nil || out.Content != "streamed words" || out.CompletionTokens != EstimateTokens("streamed words") || out.CostUSD == nil {
		t.Fatalf("%v %+v", err, out)
	}
	_, _ = a.Chat(context.Background(), ask(&heardText{}))
	if got := wishes(host.requests()); got != "stream+usage plain" {
		t.Errorf("asked for %s", got)
	}
}

// Nor is an answer counted by a host that says only what it was asked: the Messages format does so before the first word,
// with an output of nothing or one token, and not every host that speaks it says more at the end. An answer without words
// has nothing else to count.
func TestAStreamThatCountsOnlyWhatItWasAsked(t *testing.T) {
	t.Parallel()
	stop := "event: message_stop\n" + `data: {"type":"message_stop"}` + "\n\n"
	zero := `data: {"choices":[],"usage":{"prompt_tokens":12,"completion_tokens":0}}` + "\n\ndata: [DONE]\n\n"
	for name, c := range map[string]struct {
		api    API
		text   string
		stream string
		prompt int
		asked  string // what the two calls asked for
	}{
		"no count at the end": {APIAnthropic, "streamed words", anthropicStart + anthropicText("streamed words") +
			"event: message_delta\n" + `data: {"type":"message_delta","delta":{"stop_reason":"end_turn"}}` + "\n\n" + stop, 140, "stream plain"},
		"no piece after the first event": {APIAnthropic, "streamed words", anthropicStart +
			`data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":"streamed words"}}` + "\n\n" + stop, 140, "stream plain"},
		"no reason either": {APIAnthropic, "streamed words", anthropicStart + anthropicText("streamed words") + stop, 140, "stream plain"},
		"a count of zero":  {APICompatible, "streamed words", chatChunk("streamed words", "stop") + zero, 12, "stream+usage plain"},
		"no words":         {APICompatible, "", chatChunk("", "stop") + zero, 12, "stream+usage stream+usage"},
	} {
		host, a := newStreamHost(t, c.api, func(_ int, body map[string]any, w http.ResponseWriter, _ *http.Request) {
			switch {
			case body["stream"] == true:
				events(w, c.stream)
			case c.api == APIAnthropic:
				answerJSON(w, `{"content":[{"type":"text","text":"plain"}],"stop_reason":"end_turn","usage":{"input_tokens":4,"output_tokens":2}}`)
			default:
				answerJSON(w, plainAnswer)
			}
		})
		a.Price = func(string) (float64, float64, bool) { return 1e-6, 2e-6, true }
		out, err := a.Chat(context.Background(), ask(&heardText{}))
		if err != nil || out.Content != c.text {
			t.Fatalf("%s: %v %q", name, err, out.Content)
		}
		written := EstimateTokens(c.text)
		if out.PromptTokens != c.prompt || out.CompletionTokens != written || out.CostUSD == nil || math.Abs(*out.CostUSD-float64(c.prompt)*1e-6-float64(written)*2e-6) > 1e-12 {
			t.Errorf("%s: %d + %d tokens, want %d + %d", name, out.PromptTokens, out.CompletionTokens, c.prompt, written)
		}
		_, _ = a.Chat(context.Background(), ask(&heardText{}))
		if got := wishes(host.requests()); got != c.asked {
			t.Errorf("%s: asked for %s, want %s", name, got, c.asked)
		}
	}
}

// A host that ends its streams without saying why would cost a second call for every answer: it is asked without from the
// next answer on, whether or not this one could still be asked for again.
func TestAStreamThatEndsInTheMiddleSpeaksAgainstItsHost(t *testing.T) {
	t.Parallel()
	for holdAt, want := range map[string]string{"": "stream+usage plain plain", "stre": "stream+usage plain"} {
		host, a := newStreamHost(t, APICompatible, func(_ int, body map[string]any, w http.ResponseWriter, _ *http.Request) {
			if body["stream"] == true {
				events(w, chatChunk("stream", ""))
				return
			}
			answerJSON(w, plainAnswer)
		})
		out, err := a.Chat(context.Background(), ask(&heardText{holdAt: holdAt}))
		if errors.Is(err, ErrBrokenOff) != (holdAt != "") || out.Content != map[string]string{"": "plain", "stre": "stream"}[holdAt] {
			t.Errorf("%q: %v %q", holdAt, err, out.Content)
		}
		_, _ = a.Chat(context.Background(), ask(&heardText{}))
		if got := wishes(host.requests()); got != want {
			t.Errorf("%q: asked for %s", holdAt, got)
		}
	}
}

// Every streamed answer that was begun is counted, however it ended: broken off, taken back and asked for again, ended
// by the person. Anthropic says what the input was before it writes; elsewhere it is estimated.
func TestABrokenStreamIsPaidFor(t *testing.T) {
	t.Parallel()
	const in, out, cached = 1e-6, 2e-6, 1e-7
	promptGuess, thought := float64(EstimateTokens("Be brief.", "안녕?")), "thinking about it"
	thinking := `data: {"choices":[{"index":0,"delta":{"reasoning_content":"` + thought + `"}}]}` + "\n\n"
	lostChat := promptGuess*in + float64(EstimateTokens(thought+"First. "))*out
	lostAnthropic := 40*in + 100*cached + float64(EstimateTokens("First. "))*out
	for name, c := range map[string]struct {
		api    API
		first  func(w http.ResponseWriter, r *http.Request)
		passed bool // a part had been passed on: nobody is asked again
		stop   bool // the person ends the turn
		want   float64
	}{
		"broken off": {APICompatible, func(w http.ResponseWriter, _ *http.Request) { events(w, thinking+chatChunk("First. ", "")); hangUp(w) }, true, false, lostChat},
		"broken off, anthropic": {APIAnthropic, func(w http.ResponseWriter, _ *http.Request) {
			events(w, anthropicStart+anthropicText("First. "))
			hangUp(w)
		}, true, false, lostAnthropic},
		"asked for again": {APICompatible, func(w http.ResponseWriter, _ *http.Request) { events(w, thinking+chatChunk("First. ", "")); hangUp(w) }, false, false, lostChat + 12*in + 6*out},
		"cut short":       {APICompatible, func(w http.ResponseWriter, _ *http.Request) { events(w, thinking+chatChunk("First. ", "")) }, false, false, lostChat + 12*in + 6*out},
		"asked again, anthropic": {APIAnthropic, func(w http.ResponseWriter, _ *http.Request) {
			events(w, anthropicStart+anthropicText("First. "))
			hangUp(w)
		}, false, false, lostAnthropic + 40*in + 100*cached + 9*out},
		"stopped by the person": {APICompatible, func(w http.ResponseWriter, r *http.Request) {
			events(w, thinking+chatChunk("First. ", ""))
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		}, false, true, lostChat},
		"refused before it began": {APICompatible, func(w http.ResponseWriter, _ *http.Request) {
			events(w, `data: {"error":{"code":502,"message":"no"}}`+"\n\n")
		}, false, false, 0},
	} {
		_, a := newStreamHost(t, c.api, func(n int, body map[string]any, w http.ResponseWriter, r *http.Request) {
			switch {
			case n == 1:
				c.first(w, r)
			case c.api == APIAnthropic:
				events(w, anthropicStart+anthropicText("Answer.")+anthropicEnd("end_turn"))
			case body["stream"] == true:
				events(w, chatChunk("Answer.", "stop")+usageChunk+"data: [DONE]\n\n")
			default:
				answerJSON(w, `{"choices":[{"message":{"content":"Answer."},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":6}}`)
			}
		})
		a.Price = func(string) (float64, float64, bool) { return in, out, true }
		a.CachedPrice = func(string) (float64, bool) { return cached, true }
		ctx, stop := context.WithCancel(context.Background())
		sink := &heardText{}
		if c.passed {
			sink.holdAt = "First."
		}
		if c.stop {
			sink.onText = func(string) { stop() }
		}
		res, err := a.Chat(ctx, ask(sink))
		stop()
		if failed := c.passed || c.stop || c.want == 0; (err != nil) != failed {
			t.Errorf("%s: %v", name, err)
		}
		got := 0.0
		if res.CostUSD != nil {
			got = *res.CostUSD
		}
		if math.Abs(got-c.want) > 1e-12 || c.want > 0 && !res.CostEstimated {
			t.Errorf("%s: cost %.8f (estimated %v), want %.8f; %d + %d tokens", name, got, res.CostEstimated, c.want, res.PromptTokens, res.CompletionTokens)
		}
	}
}

// A host that ends its stream with an error has not said what the answer used: its last count is from before the text
// (Anthropic counts one token of the output before the first word). The text that came is paid for, whether or not a part
// of it had been passed on. An error before the first word costs the input the host counted.
func TestAStreamThatEndsWithAnErrorIsPaidFor(t *testing.T) {
	t.Parallel()
	const in, out = 1e-6, 1e-5
	text := strings.Repeat("Words that were written. ", 320) // 8,000 characters
	overloaded := "event: error\n" + `data: {"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}` + "\n\n"
	for name, c := range map[string]struct {
		api             API
		stream          string
		prompt, written int
	}{
		"anthropic": {APIAnthropic, anthropicStart + anthropicText(text) + overloaded, 140, EstimateTokens(text)},
		"a host that counts along": {APICompatible, `data: {"choices":[{"index":0,"delta":{"role":"assistant"}}],"usage":{"prompt_tokens":12,"completion_tokens":1}}` + "\n\n" +
			chatChunk(text, "") + `data: {"error":{"code":502,"message":"gone"}}` + "\n\n", 12, EstimateTokens(text)},
		"an error beside an empty field": {APICompatible, `data: {"choices":[{"index":0,"delta":{"role":"assistant"}}],"usage":{"prompt_tokens":12,"completion_tokens":1}}` + "\n\n" +
			chatChunk(text, "") + "event: error\n" + `data: {"error":null,"message":"upstream overloaded"}` + "\n\n", 12, EstimateTokens(text)},
		"before the first word": {APIAnthropic, anthropicStart + overloaded, 140, 0},
	} {
		for _, holdAt := range []string{"", "Words"} {
			_, a := newStreamHost(t, c.api, func(_ int, _ map[string]any, w http.ResponseWriter, _ *http.Request) { events(w, c.stream) })
			a.Price = func(string) (float64, float64, bool) { return in, out, true }
			res, err := a.Chat(context.Background(), ask(&heardText{holdAt: holdAt}))
			if err == nil || errors.Is(err, ErrBrokenOff) != (holdAt != "" && c.written > 0) {
				t.Errorf("%s, passed on %q: %v", name, holdAt, err)
			}
			want := float64(c.prompt)*in + float64(c.written)*out
			if res.PromptTokens != c.prompt || res.CompletionTokens != c.written || !res.CostEstimated || res.CostUSD == nil || math.Abs(*res.CostUSD-want) > 1e-12 {
				t.Errorf("%s, passed on %q: %d + %d tokens (estimated %v), want %d + %d", name, holdAt, res.PromptTokens, res.CompletionTokens, res.CostEstimated, c.prompt, c.written)
			}
		}
	}
}

// What a failed stream cost is part of what the whole call cost when a fallback answers.
func TestTheFallbacksAnswerCarriesTheCostOfTheLostStream(t *testing.T) {
	t.Parallel()
	_, a := newStreamHost(t, APICompatible, func(_ int, _ map[string]any, w http.ResponseWriter, _ *http.Request) {
		events(w, chatChunk("lost", "")+`data: {"error":{"code":502,"message":"gone"}}`+"\n\n")
	})
	_, b := newStreamHost(t, APICompatible, func(_ int, _ map[string]any, w http.ResponseWriter, _ *http.Request) { events(w, goodStream) })
	a.Price = func(string) (float64, float64, bool) { return 1, 1, true }
	b.Price = a.Price
	a.Failover = &Failover{Provider: "p", Model: "m", Fallbacks: []Fallback{{A: b, Provider: "q", Model: "n"}}}
	out, err := a.Chat(context.Background(), ask(&heardText{}))
	want := float64(EstimateTokens("Be brief.", "안녕?") + EstimateTokens("lost") + 12 + 6)
	if err != nil || out.CostUSD == nil || *out.CostUSD != want {
		t.Fatalf("%v cost %v, want %v", err, out.CostUSD, want)
	}
}

// A price nobody knows stays unknown.
func TestABrokenStreamWithoutAPrice(t *testing.T) {
	t.Parallel()
	_, a := newStreamHost(t, APICompatible, func(_ int, _ map[string]any, w http.ResponseWriter, _ *http.Request) {
		events(w, chatChunk("First.", ""))
		hangUp(w)
	})
	out, err := a.Chat(context.Background(), ask(&heardText{holdAt: "First."}))
	if !errors.Is(err, ErrBrokenOff) || out.CostUSD != nil || out.CompletionTokens == 0 {
		t.Fatalf("%v %+v", err, out)
	}
	if raw, _ := json.Marshal(out.Message); !strings.Contains(string(raw), "First.") {
		t.Errorf("message %s", raw)
	}
}
