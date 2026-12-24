package openai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"masamong/internal/errclass"
	"masamong/internal/providers"
)

// heardText is a listener that remembers what it was told. holdAt is the text that, once heard, it has passed on and
// cannot take back any more ("" = it can always).
type heardText struct {
	mu     sync.Mutex
	text   string
	pieces int
	voids  int // how often text that had been heard was taken back
	holdAt string
	onText func(all string)
}

func (h *heardText) Text(piece string) {
	h.mu.Lock()
	h.text += piece
	h.pieces++
	all := h.text
	h.mu.Unlock()
	if h.onText != nil {
		h.onText(all)
	}
}

func (h *heardText) Void() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.holdAt != "" && strings.Contains(h.text, h.holdAt) {
		return false
	}
	if h.text != "" {
		h.voids++
	}
	h.text = ""
	return true
}

// streamHost is a fake host: write answers one request, n counts from 1.
type streamHost struct {
	mu     sync.Mutex
	bodies []map[string]any
}

func (h *streamHost) requests() []map[string]any {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]map[string]any(nil), h.bodies...)
}

func newStreamHost(t *testing.T, api API, write func(n int, body map[string]any, w http.ResponseWriter, r *http.Request)) (*streamHost, *Adapter) {
	t.Helper()
	h := &streamHost{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("request: %v", err)
		}
		h.mu.Lock()
		h.bodies = append(h.bodies, body)
		n := len(h.bodies)
		h.mu.Unlock()
		write(n, body, w, r)
	}))
	t.Cleanup(srv.Close)
	c := providers.NewClient(20*time.Second, slog.New(slog.DiscardHandler))
	c.Sleep = func(context.Context, time.Duration) error { return nil }
	a := New(c, srv.URL+"/v1", testCred(t))
	a.API = api
	return h, a
}

func testCred(t *testing.T) providers.Credential {
	t.Helper()
	path := t.TempDir() + "/key"
	if err := os.WriteFile(path, []byte("k"), 0o600); err != nil {
		t.Fatal(err)
	}
	cred, err := providers.Resolve("file:" + path)
	if err != nil || !cred.Present() {
		t.Fatalf("key: %v", err)
	}
	return cred
}

// events answers with one stream, sent in one go.
func events(w http.ResponseWriter, stream string) {
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = io.WriteString(w, stream)
}

func answerJSON(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, body)
}

// hangUp breaks the connection off in the middle of the answer.
func hangUp(w http.ResponseWriter) {
	w.(http.Flusher).Flush()
	if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
		_ = conn.Close()
	}
}

func ask(sink TextSink) ChatRequest {
	return ChatRequest{Model: "m", MaxTokens: 500, Messages: []Message{{Role: "system", Content: "Be brief."}, {Role: "user", Content: "안녕?"}}, Sink: sink}
}

// The same answers, as a host sends them in one piece and as a stream. The streams hold what real hosts put between the
// text: comments, the role alone, thinking, null and absent content, a finish reason in a chunk of its own, the use of
// tokens in the last one.
var sameAnswers = []struct {
	name          string
	api           API
	whole, stream string
}{
	{"openrouter", APIOpenRouter,
		`{"id":"gen-1","provider":"Upstream","model":"m-1","choices":[{"index":0,"message":{"role":"assistant","content":"안녕! 반가워 👋\n\nLine \"two\" <b>"},"finish_reason":"stop"}],"usage":{"prompt_tokens":21,"completion_tokens":9,"cost":0.00042,"prompt_tokens_details":{"cached_tokens":8},"completion_tokens_details":{"reasoning_tokens":4}}}`,
		`: OPENROUTER PROCESSING

: OPENROUTER PROCESSING

data: {"id":"gen-1","provider":"Upstream","model":"m-1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null,"native_finish_reason":null}]}

data: {"id":"gen-1","provider":"Upstream","model":"m-1","choices":[{"index":0,"delta":{"role":"assistant","content":"","reasoning":"Say hello.","reasoning_details":[{"type":"reasoning.text","text":"Say hello."}]},"finish_reason":null}]}

data: {"id":"gen-1","provider":"Upstream","model":"m-1","choices":[{"index":0,"delta":{"role":"assistant","content":"안녕! 반가"},"finish_reason":null}]}

: OPENROUTER PROCESSING

data: {"id":"gen-1","provider":"Upstream","model":"m-1","choices":[{"index":0,"delta":{"content":"워 👋\n\nLine "},"finish_reason":null}]}

data: {"id":"gen-1","provider":"Upstream","model":"m-1","choices":[{"index":0,"delta":{"content":"\"two\" \u003cb>"},"finish_reason":null}]}

data: {"id":"gen-1","provider":"Upstream","model":"m-1","choices":[{"index":0,"delta":{"content":""},"finish_reason":"stop","native_finish_reason":"end_turn"}]}

data: {"id":"gen-1","provider":"Upstream","model":"m-1","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":"stop","native_finish_reason":"end_turn"}],"usage":{"prompt_tokens":21,"completion_tokens":9,"cost":0.00042,"prompt_tokens_details":{"cached_tokens":8},"completion_tokens_details":{"reasoning_tokens":4}}}

data: [DONE]

`},
	{"openai", APIOpenAI,
		`{"id":"c-1","model":"m-2","choices":[{"index":0,"message":{"role":"assistant","content":"One.\n\nTwo."},"finish_reason":"length"}],"usage":{"prompt_tokens":11,"completion_tokens":5,"total_tokens":16}}`,
		"data: {\"id\":\"c-1\",\"model\":\"m-2\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":null,\"refusal\":null},\"logprobs\":null,\"finish_reason\":null}],\"usage\":null}\r\n\r\n" +
			"data: {\"id\":\"c-1\",\"model\":\"m-2\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"One.\\n\"},\"finish_reason\":null}],\"usage\":null}\r\n\r\n" +
			"data: {\"id\":\"c-1\",\"model\":\"m-2\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"\\nTwo.\"},\"finish_reason\":null}],\"usage\":null}\r\n\r\n" +
			"data: {\"id\":\"c-1\",\"model\":\"m-2\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"length\"}],\"usage\":null}\r\n\r\n" +
			"data: {\"id\":\"c-1\",\"model\":\"m-2\",\"choices\":[],\"usage\":{\"prompt_tokens\":11,\"completion_tokens\":5,\"total_tokens\":16}}\r\n\r\n" +
			"data: [DONE]\r\n\r\n"},
	// no space after the colon, an event name, a data field over several lines, content in parts, use of tokens in every
	// chunk, no [DONE] and no empty line at the end
	{"a compatible host", APICompatible,
		`{"model":"m-3","choices":[{"message":{"role":"assistant","content":"ab c"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2}}`,
		`id: 7
event: message
data:{"model":"m-3","choices":[{"delta":{"content":[{"type":"text","text":"a"}]}}],"usage":{"prompt_tokens":3,"completion_tokens":1}}

retry: 100
data: {"model":"m-3",
data:  "choices":[{"delta":{"content":"b c"}}],
data:  "usage":{"prompt_tokens":3,"completion_tokens":2}}

data: {"choices":[{"delta":{"content":null,"reasoning_content":"hm"},"finish_reason":"stop"}]}`},
	{"anthropic", APIAnthropic,
		`{"id":"msg_1","type":"message","role":"assistant","model":"claude-x","content":[{"type":"thinking","thinking":"Let me see.","signature":"c2ln"},{"type":"text","text":"안녕!\n\nBye."}],"stop_reason":"end_turn","stop_sequence":null,"usage":{"input_tokens":20,"cache_creation_input_tokens":5,"cache_read_input_tokens":7,"output_tokens":15,"output_tokens_details":{"thinking_tokens":6}}}`,
		`event: message_start
data: {"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","content":[],"model":"claude-x","stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":20,"cache_creation_input_tokens":5,"cache_read_input_tokens":7,"output_tokens":1}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}

event: ping
data: {"type": "ping"}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"Let me "}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"see."}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"c2ln"}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: something_new
data: {"type":"something_new","payload":[1,2]}

event: content_block_start
data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"안녕!\n"}}

event: content_block_delta
data: {"type":"content_block_delta","index":1,"delta":{"type":"another_delta","text":"not text"}}

event: content_block_delta
data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"\nBye."}}

event: content_block_stop
data: {"type":"content_block_stop","index":1}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":15,"output_tokens_details":{"thinking_tokens":6}}}

event: message_stop
data: {"type":"message_stop"}

`},
	// each text begins in the first event of its block, and the counts that do not change are empty at the end
	{"an anthropic-format host", APIAnthropic,
		`{"model":"m-5","content":[{"type":"text","text":"One."},{"type":"text","text":"Two, three."}],"stop_reason":"end_turn","usage":{"input_tokens":20,"cache_creation_input_tokens":5,"cache_read_input_tokens":7,"cache_creation":{"ephemeral_5m_input_tokens":2,"ephemeral_1h_input_tokens":3},"output_tokens":6}}`,
		`data: {"type":"message_start","message":{"model":"m-5","usage":{"input_tokens":20,"cache_creation_input_tokens":5,"cache_read_input_tokens":7,"cache_creation":{"ephemeral_5m_input_tokens":2,"ephemeral_1h_input_tokens":3},"output_tokens":1}}}

data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":"One."}}

data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":"Two, "}}

data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"three."}}

data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":null,"cache_creation_input_tokens":null,"cache_read_input_tokens":null,"cache_creation":null,"output_tokens":6}}

data: {"type":"message_stop"}

`},
}

// sameResult compares two answers without what differs by nature (the time a call took).
func sameResult(t *testing.T, name string, got, want ChatResult) {
	t.Helper()
	got.Elapsed, want.Elapsed = 0, 0
	shown := func(r ChatResult) string {
		var msg any
		_ = json.Unmarshal(r.Message, &msg)
		cost := "unknown"
		if r.CostUSD != nil {
			cost = fmt.Sprintf("%.8f", *r.CostUSD)
		}
		r.Message, r.CostUSD = nil, nil
		return fmt.Sprintf("%+v message %v cost %s", r, msg, cost)
	}
	if g, w := shown(got), shown(want); g != w {
		t.Errorf("%s:\n got %s\nwant %s", name, g, w)
	}
}

// A streamed answer is the same answer: text, finish reason, use of tokens, cost, model, upstream host and message are
// those of the answer in one piece, and the listener heard the text, piece by piece.
func TestAStreamedAnswerIsTheSameAnswer(t *testing.T) {
	t.Parallel()
	for _, c := range sameAnswers {
		price := func(string) (float64, float64, bool) { return 1e-6, 2e-6, true }
		_, plain := newStreamHost(t, c.api, func(_ int, body map[string]any, w http.ResponseWriter, _ *http.Request) {
			if _, on := body["stream"]; on {
				t.Errorf("%s: a request nobody listens to asked for a stream", c.name)
			}
			answerJSON(w, c.whole)
		})
		plain.Price = price
		want, err := plain.Chat(context.Background(), ask(nil))
		if err != nil || want.Content == "" || want.CostUSD == nil {
			t.Fatalf("%s: %v %+v", c.name, err, want)
		}
		host, a := newStreamHost(t, c.api, func(_ int, _ map[string]any, w http.ResponseWriter, _ *http.Request) { events(w, c.stream) })
		a.Price = price
		a.BaseURL, plain.BaseURL = strings.TrimRight(a.BaseURL, "/"), strings.TrimRight(plain.BaseURL, "/")
		sink := &heardText{}
		got, err := a.Chat(context.Background(), ask(sink))
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if c.api == APIAnthropic { // which host wrote the thinking blocks is noted in the message
			got.Message, want.Message = withOrigin(got.Message, "here"), withOrigin(want.Message, "here")
		}
		sameResult(t, c.name, got, want)
		if sink.text != want.Content || sink.pieces < 2 || sink.voids != 0 {
			t.Errorf("%s: heard %q in %d pieces", c.name, sink.text, sink.pieces)
		}
		sent := host.requests()
		if len(sent) != 1 || sent[0]["stream"] != true {
			t.Errorf("%s: %d requests, %v", c.name, len(sent), sent)
			continue
		}
		options, _ := sent[0]["stream_options"].(map[string]any)
		if wantOptions := c.api != APIOpenRouter && c.api != APIAnthropic; (options["include_usage"] == true) != wantOptions || (options != nil) != wantOptions {
			t.Errorf("%s: stream_options %v", c.name, options)
		}
	}
}

// Nothing depends on how the network cuts the stream: every split into two gives the same answer.
func TestAStreamMayBeCutAnywhereByTheNetwork(t *testing.T) {
	t.Parallel()
	for _, c := range sameAnswers {
		parse := ParseChat
		if c.api == APIAnthropic {
			parse = ParseAnthropicChat
		}
		want, err := parse("application/json", []byte(c.whole))
		if err != nil {
			t.Fatal(err)
		}
		for at := 0; at <= len(c.stream); at++ {
			sink := &heardText{}
			st := &streamed{a: &Adapter{API: c.api}, req: ChatRequest{Sink: sink}}
			err := st.readFrom(io.MultiReader(strings.NewReader(c.stream[:at]), strings.NewReader(c.stream[at:])), func() {}, func() {})
			if err != nil || !st.whole {
				t.Fatalf("%s cut at %d: %v whole %v", c.name, at, err, st.whole)
			}
			got, err := st.parsed(nil)
			if err != nil {
				t.Fatalf("%s cut at %d: %v", c.name, at, err)
			}
			if got.Content != want.Content || sink.text != want.Content || got.FinishReason != want.FinishReason || got.CompletionTokens != want.CompletionTokens {
				t.Fatalf("%s cut at %d: %+v", c.name, at, got)
			}
		}
		// byte by byte, as the slowest network would
		sink := &heardText{}
		st := &streamed{a: &Adapter{API: c.api}, req: ChatRequest{Sink: sink}}
		if err := st.readFrom(oneByte{strings.NewReader(c.stream)}, func() {}, func() {}); err != nil || sink.text != want.Content {
			t.Errorf("%s byte by byte: %v %q", c.name, err, sink.text)
		}
	}
}

type oneByte struct{ r io.Reader }

func (o oneByte) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	return o.r.Read(p[:1])
}

// The listener hears a piece as soon as it is there, not at the end of the answer.
func TestTheListenerHearsTextWhileTheModelWrites(t *testing.T) {
	t.Parallel()
	for _, api := range []API{APICompatible, APIAnthropic} {
		heard := make(chan struct{})
		_, a := newStreamHost(t, api, func(_ int, _ map[string]any, w http.ResponseWriter, r *http.Request) {
			first, second := chatChunk("first", ""), chatChunk(" second", "stop")+"data: [DONE]\n\n"
			if api == APIAnthropic {
				first = anthropicStart + anthropicText("first")
				second = anthropicText(" second") + anthropicEnd("end_turn")
			}
			events(w, first)
			w.(http.Flusher).Flush()
			select {
			case <-heard: // the model goes on only once the listener has the first piece
				_, _ = io.WriteString(w, second)
			case <-r.Context().Done():
			}
		})
		sink := &heardText{onText: func(all string) {
			if all == "first" {
				close(heard)
			}
		}}
		out, err := a.Chat(context.Background(), ask(sink))
		if err != nil || out.Content != "first second" || out.FinishReason != "stop" {
			t.Errorf("%s: %v %+v", api, err, out)
		}
	}
}

// chatChunk is one event of a chat-completions stream.
func chatChunk(text, finish string) string {
	delta := map[string]any{"content": text}
	choice := map[string]any{"index": 0, "delta": delta, "finish_reason": nil}
	if finish != "" {
		choice["finish_reason"] = finish
	}
	raw, _ := json.Marshal(map[string]any{"model": "m", "choices": []any{choice}})
	return "data: " + string(raw) + "\n\n"
}

const usageChunk = `data: {"model":"m","choices":[],"usage":{"prompt_tokens":12,"completion_tokens":6}}` + "\n\n"

const anthropicStart = `event: message_start
data: {"type":"message_start","message":{"type":"message","role":"assistant","content":[],"model":"claude-x","usage":{"input_tokens":40,"cache_read_input_tokens":100,"output_tokens":1}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}

`

func anthropicText(text string) string {
	raw, _ := json.Marshal(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "text_delta", "text": text}})
	return "event: content_block_delta\ndata: " + string(raw) + "\n\n"
}

func anthropicEnd(stop string) string {
	return `event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"` + stop + `"},"usage":{"output_tokens":9}}

event: message_stop
data: {"type":"message_stop"}

`
}

// One line may be longer than any buffer: nothing limits it but the size of the whole answer.
func TestAStreamedLineHasNoLimit(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("가나다 ", 60_000)
	_, a := newStreamHost(t, APICompatible, func(_ int, _ map[string]any, w http.ResponseWriter, _ *http.Request) {
		events(w, chatChunk(long, "stop")+usageChunk+"data: [DONE]\n\n")
	})
	sink := &heardText{}
	out, err := a.Chat(context.Background(), ask(sink))
	if err != nil || out.Content != long || sink.text != long {
		t.Fatalf("%v, %d of %d bytes", err, len(out.Content), len(long))
	}
}

// Some hosts send the whole answer once more at the end, as the message it is when nothing is streamed, or beside every
// piece as far as it has come: that is no more text. Others call each piece a message, and those are the text.
func TestAMessageBesideThePiecesIsNotMoreText(t *testing.T) {
	t.Parallel()
	const whole = `"message":{"role":"assistant","content":"Hello there."}`
	event := func(choice string) string { return `data: {"model":"m","choices":[{"index":0,` + choice + "}]}\n\n" }
	for name, stream := range map[string]string{
		"at the end, beside an empty delta": chatChunk("Hello ", "") + chatChunk("there.", "") + event(`"delta":{},`+whole+`,"finish_reason":"stop"`),
		"at the end, in a chunk of its own": chatChunk("Hello ", "") + chatChunk("there.", "stop") + event(whole+`,"finish_reason":"stop"`),
		"beside every piece": event(`"delta":{"role":"assistant","content":"Hello "},"message":{"role":"assistant","content":"Hello "}`) +
			event(`"delta":{"content":"there."},`+whole) + event(`"delta":{},`+whole+`,"finish_reason":"stop"`),
		"the only text there is": event(`"delta":{"role":"assistant","content":""}`) + event(`"delta":{},`+whole+`,"finish_reason":"stop"`),
		"each piece a message":   event(`"message":{"role":"assistant","content":"Hello "}`) + event(`"delta":{},"message":{"content":"there."},"finish_reason":"stop"`),
	} {
		_, a := newStreamHost(t, APICompatible, func(_ int, _ map[string]any, w http.ResponseWriter, _ *http.Request) {
			events(w, stream+usageChunk+"data: [DONE]\n\n")
		})
		sink := &heardText{}
		out, err := a.Chat(context.Background(), ask(sink))
		if err != nil || out.Content != "Hello there." || sink.text != out.Content || out.FinishReason != "stop" {
			t.Errorf("%s: %v %q, heard %q", name, err, out.Content, sink.text)
		}
	}
}

// Without a finish reason an answer that ends is one that broke off; with one it is complete, whether or not the host
// says goodbye.
func TestAStreamIsCompleteWithAFinishReason(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		api   API
		body  string
		whole bool
	}{
		{"finish reason, no [DONE]", APICompatible, chatChunk("text", "") + chatChunk("", "stop"), true},
		{"[DONE], no finish reason", APICompatible, chatChunk("text", "") + "data: [DONE]\n\n", true},
		{"neither", APICompatible, chatChunk("text", ""), false},
		{"half an event", APICompatible, chatChunk("text", "") + `data: {"choices":[{"delta":{"content":"mo`, false},
		{"stop reason, no message_stop", APIAnthropic, anthropicStart + anthropicText("text") + strings.Split(anthropicEnd("end_turn"), "event: message_stop")[0], true},
		{"no stop reason", APIAnthropic, anthropicStart + anthropicText("text"), false},
	} {
		st := &streamed{a: &Adapter{API: c.api}, req: ChatRequest{Sink: &heardText{}}}
		err := st.readFrom(strings.NewReader(c.body), func() {}, func() {})
		if err != nil || st.whole != c.whole {
			t.Errorf("%s: %v whole %v", c.name, err, st.whole)
		}
		if out, err := st.parsed(nil); err != nil || out.Content != "text" {
			t.Errorf("%s: %v %q", c.name, err, out.Content)
		}
	}
}

// As long as nothing was passed on, a stream that breaks is asked for again as any answer is, and what was heard of it
// is void: the listener ends up with the text of the answer that came.
func TestABrokenStreamIsAskedForAgain(t *testing.T) {
	t.Parallel()
	for _, api := range []API{APICompatible, APIAnthropic} {
		start, text, end := "", func(s string) string { return chatChunk(s, "") }, chatChunk("", "stop")+usageChunk+"data: [DONE]\n\n"
		if api == APIAnthropic {
			start, text, end = anthropicStart, anthropicText, anthropicEnd("end_turn")
		}
		host, a := newStreamHost(t, api, func(n int, _ map[string]any, w http.ResponseWriter, _ *http.Request) {
			if n == 1 {
				events(w, start+text("lost words"))
				hangUp(w)
				return
			}
			events(w, start+text("The ")+text("answer.")+end)
		})
		sink := &heardText{}
		out, err := a.Chat(context.Background(), ask(sink))
		if err != nil || out.Content != "The answer." || sink.text != "The answer." || sink.voids != 1 || len(host.requests()) != 2 {
			t.Errorf("%s: %v %q, heard %q, taken back %d, %d requests", api, err, out.Content, sink.text, sink.voids, len(host.requests()))
		}
	}
}

// Once a part was passed on the adapter asks nobody again: not the same host, not a fallback. It returns what it has,
// with an error that says so and still names what went wrong.
func TestABrokenStreamIsNotAskedForAgainOnceAPartWasPassedOn(t *testing.T) {
	t.Parallel()
	overloaded := `event: error
data: {"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}

`
	for _, c := range []struct {
		name  string
		api   API
		write func(w http.ResponseWriter)
		class errclass.Class
	}{
		{"connection lost", APICompatible, func(w http.ResponseWriter) { events(w, chatChunk("First. ", "")+chatChunk("Then", "")); hangUp(w) }, errclass.Network},
		{"ends in the middle", APICompatible, func(w http.ResponseWriter) { events(w, chatChunk("First. ", "")+chatChunk("Then", "")) }, errclass.Network},
		{"error event", APIOpenRouter, func(w http.ResponseWriter) {
			events(w, chatChunk("First. ", "")+chatChunk("Then", "")+
				`data: {"id":"x","model":"m","provider":"Up","error":{"code":429,"message":"Rate limit exceeded","metadata":{"error_type":"rate_limit_exceeded"}},"choices":[{"index":0,"delta":{"content":""},"finish_reason":"error"}]}`+"\n\n"+
				chatChunk("after the error", ""))
		}, errclass.RateLimited},
		{"finish reason error", APICompatible, func(w http.ResponseWriter) { events(w, chatChunk("First. ", "")+chatChunk("Then", "error")) }, errclass.Unknown},
		{"anthropic error event", APIAnthropic, func(w http.ResponseWriter) {
			events(w, anthropicStart+anthropicText("First. ")+anthropicText("Then")+overloaded)
		}, errclass.Overloaded},
		{"anthropic connection lost", APIAnthropic, func(w http.ResponseWriter) {
			events(w, anthropicStart+anthropicText("First. ")+anthropicText("Then"))
			hangUp(w)
		}, errclass.Network},
	} {
		host, a := newStreamHost(t, c.api, func(_ int, _ map[string]any, w http.ResponseWriter, _ *http.Request) { c.write(w) })
		other, b := newStreamHost(t, APICompatible, func(_ int, _ map[string]any, w http.ResponseWriter, _ *http.Request) {
			answerJSON(w, `{"choices":[{"message":{"content":"from the fallback"}}]}`)
		})
		breaker := NewBreaker(nil)
		a.Failover = &Failover{Provider: "p", Model: "m", Timeout: 10 * time.Second, Breaker: breaker, Fallbacks: []Fallback{{A: b, Provider: "q", Model: "n"}},
			OnFail: func(string, string, error) { t.Errorf("%s: moved on to the fallback", c.name) }}
		sink := &heardText{holdAt: "First."}
		out, err := a.Chat(context.Background(), ask(sink))
		if !errors.Is(err, ErrBrokenOff) || errclass.Of(err) != c.class {
			t.Errorf("%s: %v (%s)", c.name, err, errclass.Of(err))
		}
		if out.Content != "First. Then" || sink.text != "First. Then" || out.Provider != "p" {
			t.Errorf("%s: %q from %s, heard %q", c.name, out.Content, out.Provider, sink.text)
		}
		if len(host.requests()) != 1 || len(other.requests()) != 0 {
			t.Errorf("%s: asked %d and %d times", c.name, len(host.requests()), len(other.requests()))
		}
		if st := breaker.state["p/m"]; st == nil || st.run != 1 {
			t.Errorf("%s: the breaker did not hear of it: %+v", c.name, st)
		}
	}
}

// Nothing passed on: the fallback answers, and the listener hears only its text. Its answer is streamed too.
func TestAFallbackAnswersForAStreamThatFailed(t *testing.T) {
	t.Parallel()
	for name, first := range map[string]string{
		"an error as the only event": `data: {"error":{"code":502,"message":"Provider disconnected"},"choices":[{"index":0,"delta":{"content":""},"finish_reason":"error"}]}` + "\n\n",
		"an error after some text":   chatChunk("lost", "") + `data: {"error":{"code":502,"message":"Provider disconnected"},"choices":[{"index":0,"delta":{"content":""},"finish_reason":"error"}]}` + "\n\n",
		"an answer without text":     chatChunk(" \n", "stop") + usageChunk + "data: [DONE]\n\n",
	} {
		host, a := newStreamHost(t, APICompatible, func(_ int, _ map[string]any, w http.ResponseWriter, _ *http.Request) { events(w, first) })
		_, b := newStreamHost(t, APIAnthropic, func(_ int, body map[string]any, w http.ResponseWriter, _ *http.Request) {
			if body["stream"] != true {
				t.Errorf("%s: the fallback was not asked to stream", name)
			}
			events(w, anthropicStart+anthropicText("from ")+anthropicText("the fallback")+anthropicEnd("end_turn"))
		})
		a.Failover = &Failover{Provider: "p", Model: "m", Timeout: 10 * time.Second, Fallbacks: []Fallback{{A: b, Provider: "q", Model: "n"}}}
		sink := &heardText{}
		out, err := a.Chat(context.Background(), ask(sink))
		if err != nil || out.Content != "from the fallback" || !out.Fallback || sink.text != out.Content || len(host.requests()) != 1 {
			t.Errorf("%s: %v %+v, heard %q, %d requests", name, err, out, sink.text, len(host.requests()))
		}
	}
}

// A model that declines in the middle has said its last word: what it wrote comes back with the refusal.
func TestARefusalInTheMiddleOfAStream(t *testing.T) {
	t.Parallel()
	for _, passedOn := range []bool{false, true} {
		_, a := newStreamHost(t, APIAnthropic, func(_ int, _ map[string]any, w http.ResponseWriter, _ *http.Request) {
			events(w, anthropicStart+anthropicText("Well")+anthropicEnd("refusal"))
		})
		sink := &heardText{}
		if passedOn {
			sink.holdAt = "Well"
		}
		out, err := a.Chat(context.Background(), ask(sink))
		if !errors.Is(err, ErrRefused) || errors.Is(err, ErrBrokenOff) != passedOn || errclass.Of(err) != errclass.Empty || out.FinishReason != "content_filter" {
			t.Errorf("passed on %v: %v %+v", passedOn, err, out)
		}
		if want := map[bool]string{false: "", true: "Well"}[passedOn]; sink.text != want {
			t.Errorf("passed on %v: heard %q", passedOn, sink.text)
		}
	}
}

// The person says stop: the call ends as cancelled, at once, and the host loses the connection.
func TestACancelledStream(t *testing.T) {
	t.Parallel()
	for _, passedOn := range []bool{false, true} {
		gone := make(chan struct{})
		host, a := newStreamHost(t, APICompatible, func(_ int, _ map[string]any, w http.ResponseWriter, r *http.Request) {
			events(w, chatChunk("One.", ""))
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			close(gone)
		})
		ctx, stop := context.WithCancelCause(context.Background())
		sink := &heardText{onText: func(string) { stop(errors.New("the person said stop")) }}
		if passedOn {
			sink.holdAt = "One."
		}
		out, err := a.Chat(ctx, ask(sink))
		if errclass.Of(err) != errclass.Canceled || errors.Is(err, ErrBrokenOff) != passedOn || len(host.requests()) != 1 {
			t.Errorf("passed on %v: %v (%s), %d requests", passedOn, err, errclass.Of(err), len(host.requests()))
		}
		if want := map[bool]string{false: "", true: "One."}[passedOn]; out.Content != want {
			t.Errorf("passed on %v: %q", passedOn, out.Content)
		}
		select {
		case <-gone:
		case <-time.After(10 * time.Second):
			t.Fatal("the host still has the connection")
		}
	}
}

// The time limit of one model ends its stream; the whole chain's limit is not needed for that.
func TestAStreamKeepsTheModelsTimeLimit(t *testing.T) {
	t.Parallel()
	_, a := newStreamHost(t, APICompatible, func(_ int, _ map[string]any, w http.ResponseWriter, r *http.Request) {
		events(w, chatChunk("One.", ""))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	other, b := newStreamHost(t, APICompatible, func(_ int, _ map[string]any, w http.ResponseWriter, _ *http.Request) {
		events(w, chatChunk("late", "stop")+usageChunk)
	})
	a.Failover = &Failover{Provider: "p", Model: "m", Timeout: 150 * time.Millisecond, Fallbacks: []Fallback{{A: b, Provider: "q", Model: "n", Timeout: 10 * time.Second}}}
	sink := &heardText{holdAt: "One."}
	out, err := a.Chat(context.Background(), ask(sink))
	if errclass.Of(err) != errclass.Timeout || !errors.Is(err, ErrBrokenOff) || out.Content != "One." || len(other.requests()) != 0 {
		t.Errorf("a part passed on: %v (%s) %q", err, errclass.Of(err), out.Content)
	}
	sink = &heardText{}
	if out, err = a.Chat(context.Background(), ask(sink)); err != nil || out.Content != "late" || sink.text != "late" {
		t.Errorf("nothing passed on: %v %q, heard %q", err, out.Content, sink.text)
	}
}

// What is asked in passing, what may be asked only once, what offers tools or shows pictures is never streamed.
func TestRequestsThatAreNeverStreamed(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*ChatRequest){
		"quick":    func(r *ChatRequest) { r.Quick = true },
		"once":     func(r *ChatRequest) { r.Once = true },
		"tools":    func(r *ChatRequest) { r.Tools = []Tool{{Function: ToolFunction{Name: "f"}}} },
		"pictures": func(r *ChatRequest) { r.Messages[1].Images = []ImagePart{{MIME: "image/png", Data: []byte("x")}} },
	} {
		for _, api := range []API{APICompatible, APIAnthropic} {
			host, a := newStreamHost(t, api, func(_ int, _ map[string]any, w http.ResponseWriter, _ *http.Request) {
				if api == APIAnthropic {
					answerJSON(w, `{"content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`)
					return
				}
				answerJSON(w, `{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
			})
			sink := &heardText{}
			req := ask(sink)
			change(&req)
			out, err := a.Chat(context.Background(), req)
			if err != nil || out.Content != "ok" || sink.pieces != 0 {
				t.Errorf("%s/%s: %v %q, heard %q", api, name, err, out.Content, sink.text)
			}
			for _, body := range host.requests() {
				if _, on := body["stream"]; on {
					t.Errorf("%s/%s: asked to stream", api, name)
				}
			}
		}
	}
}

// A host that answers in one piece although it was asked to stream is read as ever; nobody hears the text early.
func TestAHostThatIgnoresTheWishToStream(t *testing.T) {
	t.Parallel()
	_, a := newStreamHost(t, APICompatible, func(_ int, _ map[string]any, w http.ResponseWriter, _ *http.Request) {
		answerJSON(w, `{"model":"m","choices":[{"message":{"content":"whole"},"finish_reason":"stop"}],"usage":{"prompt_tokens":4,"completion_tokens":2}}`)
	})
	sink := &heardText{}
	out, err := a.Chat(context.Background(), ask(sink))
	if err != nil || out.Content != "whole" || out.PromptTokens != 4 || sink.pieces != 0 {
		t.Errorf("%v %+v, heard %q", err, out, sink.text)
	}
}

// A stream that its host, or a proxy before it, calls something else arrives in one piece. All that holds for a stream
// holds for it: it may break off, and it may not say what it used.
func TestAStreamUnderAnotherName(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		stream  string
		content string
		asked   string // by two calls
	}{
		"complete":          {": hello\n\n" + chatChunk("who", "") + chatChunk("le", "stop") + usageChunk + "data: [DONE]\n\n", "whole", "stream+usage stream+usage"},
		"without a count":   {chatChunk("who", "") + chatChunk("le", "stop") + "data: [DONE]\n\n", "whole", "stream+usage plain"},
		"cut in the middle": {chatChunk("who", ""), "plain", "stream+usage plain plain"},
	} {
		host, a := newStreamHost(t, APICompatible, func(_ int, body map[string]any, w http.ResponseWriter, _ *http.Request) {
			if body["stream"] != true {
				answerJSON(w, plainAnswer)
				return
			}
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, c.stream)
		})
		a.Price = func(string) (float64, float64, bool) { return 1e-6, 2e-6, true }
		out, err := a.Chat(context.Background(), ask(&heardText{}))
		if err != nil || out.Content != c.content || out.PromptTokens == 0 || out.CompletionTokens == 0 || out.CostUSD == nil || *out.CostUSD <= 0 {
			t.Errorf("%s: %v %+v", name, err, out)
		}
		_, _ = a.Chat(context.Background(), ask(&heardText{}))
		if got := wishes(host.requests()); got != c.asked {
			t.Errorf("%s: asked for %s, want %s", name, got, c.asked)
		}
	}
}

// Whatever a request looked like before is what it looks like now, but for the wish to stream.
func TestTheRequestChangesOnlyByTheWishToStream(t *testing.T) {
	t.Parallel()
	temp := 0.2
	for _, api := range []API{APIOpenRouter, APIOpenAI, APIGemini, APICompatible, APIAnthropic} {
		a := &Adapter{API: api, BaseURL: "https://host.example/v1"}
		req := ask(nil)
		req.Temperature, req.Effort = &temp, "low"
		before, err := a.shapedBody(req, shape{}, Caps{})
		if err != nil {
			t.Fatal(err)
		}
		req.Sink = &heardText{}
		after, err := a.shapedBody(req, shape{}, Caps{})
		if err != nil {
			t.Fatal(err)
		}
		var b, c map[string]any
		_ = json.Unmarshal(before, &b)
		_ = json.Unmarshal(after, &c)
		if c["stream"] != true {
			t.Errorf("%s: %s", api, after)
		}
		delete(c, "stream")
		delete(c, "stream_options")
		x, _ := json.Marshal(b)
		y, _ := json.Marshal(c)
		if string(x) != string(y) {
			t.Errorf("%s:\n%s\n%s", api, x, y)
		}
	}
}
