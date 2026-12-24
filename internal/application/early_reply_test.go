package application_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"masamong/internal/application"
	"masamong/internal/chat"
	"masamong/internal/config"
	"masamong/internal/lang"
)

const (
	firstWords = "첫 문단이야."
	otherWords = "둘째 문단이야.\n\n셋째도 있어."
)

// writingHost is a chat host whose answers a test writes piece by piece; says writes the nth answer. It plans nothing.
type writingHost struct {
	mu    sync.Mutex
	asked []hostRequest
	url   string
}

type hostRequest struct {
	Stream   bool                             `json:"stream"`
	Messages []struct{ Role, Content string } `json:"messages"`
	gone     context.Context                  // over when nobody reads the answer any more
}

func (h *writingHost) requests() []hostRequest {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.asked)
}

func newWritingHost(t *testing.T, says func(n int, req hostRequest, w answerWriter)) *writingHost {
	t.Helper()
	h := &writingHost{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/chat/completions") && !strings.HasSuffix(r.URL.Path, "/messages") {
			http.NotFound(w, r)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		req := hostRequest{gone: r.Context()}
		_ = json.Unmarshal(raw, &req)
		if strings.Contains(string(raw), "tool_plan") {
			answerWriter{w}.whole(`{"memory_requirement":"none","tool_plan":[]}`)
			return
		}
		h.mu.Lock()
		h.asked = append(h.asked, req)
		n := len(h.asked)
		h.mu.Unlock()
		says(n, req, answerWriter{w})
	}))
	t.Cleanup(srv.Close)
	h.url = srv.URL
	return h
}

type answerWriter struct{ w http.ResponseWriter }

func (a answerWriter) event(v any) {
	raw, _ := json.Marshal(v)
	a.w.Header().Set("Content-Type", "text/event-stream")
	_, _ = fmt.Fprintf(a.w, "data: %s\n\n", raw)
	a.w.(http.Flusher).Flush()
}

func (a answerWriter) say(text string) {
	a.event(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": text}}}})
}

func (a answerWriter) end() {
	a.event(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{}, "finish_reason": "stop"}}})
	a.event(map[string]any{"choices": []any{}, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "cost": 0.001}})
	_, _ = io.WriteString(a.w, "data: [DONE]\n\n")
}

// cut ends the connection in the middle of the answer.
func (a answerWriter) cut() { panic(http.ErrAbortHandler) }

// whole answers in one piece.
func (a answerWriter) whole(text string) {
	_ = json.NewEncoder(a.w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": text}, "finish_reason": "stop"}},
		"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "cost": 0.001}})
}

// poster stands in for the connector: what it is given reaches the channel, unless the turn is over or a post fails.
type poster struct {
	t           *testing.T
	firstFails  bool
	beforeFirst func()

	mu          sync.Mutex
	first, rest []string
	log         []string
	there       string        // what the channel shows
	posted      chan struct{} // closed when the first part is there
}

func newPoster(t *testing.T) *poster { return &poster{t: t, posted: make(chan struct{})} }

func (p *poster) input() application.ChatInput {
	return application.ChatInput{GuildID: "g", ChannelID: "c", MessageID: "m1", Message: "오늘 어땠어?", Speaker: "영희", SpeakerID: "u1", DeliverFirst: p.deliverFirst, Deliver: p.deliver}
}

func (p *poster) deliverFirst(ctx context.Context, res chat.Result) string {
	p.mu.Lock()
	p.first = append(p.first, res.Answer)
	p.log = append(p.log, "first")
	p.mu.Unlock()
	if res.TurnID == "" {
		p.t.Error("the first part was given without the turn it belongs to")
	}
	if p.beforeFirst != nil {
		p.beforeFirst()
	}
	defer close(p.posted)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.log = append(p.log, "first is there")
	if p.firstFails {
		return ""
	}
	application.NoteFirstSend(ctx)
	p.there = res.Answer
	return p.there
}

func (p *poster) deliver(ctx context.Context, res chat.Result) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.rest = append(p.rest, res.Answer)
	p.log = append(p.log, "rest")
	if ctx.Err() == nil && res.Answer != "" {
		application.NoteFirstSend(ctx)
		if p.there != "" {
			p.there += "\n\n"
		}
		p.there += res.Answer
	}
	return p.there
}

// isThere waits until the first part has reached the channel; the model writes on only then, so nothing but an early
// post lets it finish.
func (p *poster) isThere() {
	select {
	case <-p.posted:
	case <-time.After(5 * time.Second):
		p.t.Error("the first part was not posted while the model was writing the rest")
	}
}

// gave checks what the connector was given to post.
func (p *poster) gave(first, rest []string) {
	p.t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	if !slices.Equal(p.first, first) || !slices.Equal(p.rest, rest) {
		p.t.Fatalf("given to post first %q, then %q; want %q, then %q", p.first, p.rest, first, rest)
	}
}

// earlySvc is a service whose answers host writes, in a Korean room with settings.
func earlySvc(t *testing.T, host *writingHost, room config.ChannelConversation) *application.Service {
	t.Helper()
	svc := routedSvc(t, host.url, host.url)
	serveAnyServer(t, svc)
	applyDoc(t, svc, func(d *config.Document) {
		m := d.Models["response"]
		m.PriceInPerMTok, m.PriceOutPerMTok = 10, 20
		d.Models["response"] = m
		d.Guilds = map[string]config.GuildSettings{"g": {Channels: map[string]config.ChannelPolicy{"c": {Respond: "mention", PersonaRef: "friendly_ko", Conversation: room}}}}
	})
	return svc
}

// keptTurns is the room's conversation, one "role:text" for each entry.
func keptTurns(t *testing.T, svc *application.Service) []string {
	t.Helper()
	eng, err := svc.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	turns, err := eng.Store.RecentChatTurns("discord:g:c", 10)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, tr := range turns {
		out = append(out, tr.Role+":"+tr.Content)
	}
	return out
}

func kept(answer string) []string { return []string{"user:오늘 어땠어?", "assistant:" + answer} }

// The first paragraph of an answer is posted while the model still writes the rest. For everything that looks at the
// turn it is one answer: one entry of the conversation, one record, one cost.
func TestTheFirstPartIsPostedWhileTheRestIsWritten(t *testing.T) {
	t.Parallel()
	p := newPoster(t)
	host := newWritingHost(t, func(_ int, _ hostRequest, w answerWriter) {
		w.say(firstWords)
		w.say("\n\n둘")
		p.isThere()
		time.Sleep(50 * time.Millisecond)
		w.say(strings.TrimPrefix(otherWords, "둘"))
		w.end()
	})
	p.beforeFirst = func() { time.Sleep(30 * time.Millisecond) } // what Discord takes
	svc := earlySvc(t, host, config.ChannelConversation{})
	res, err := svc.ChatTurn(context.Background(), p.input())
	if err != nil {
		t.Fatal(err)
	}
	p.gave([]string{firstWords}, []string{otherWords})
	whole := firstWords + "\n\n" + otherWords
	if res.Answer != whole {
		t.Fatalf("the turn's answer: %q", res.Answer)
	}
	if got := keptTurns(t, svc); !slices.Equal(got, kept(whole)) {
		t.Fatalf("kept: %q", got)
	}
	if asked := host.requests(); len(asked) != 1 || !asked[0].Stream {
		t.Fatalf("asked %d times: %+v", len(asked), asked)
	}
	turn, ledger := turnLedger(t, svc, res.TurnID, 2, 0)
	body := turn["body"].(map[string]any)
	if turn["outcome"] != "answered" || body["answer"] != whole || body["early_start"] != true {
		t.Fatalf("the record: %v %v %v", turn["outcome"], body["answer"], body["early_start"])
	}
	timing := body["timing_ms"].(map[string]any)
	ready, there, model := num(timing["first_part"]), num(timing["first_send"]), num(timing["answer"])
	if ready <= 0 || there < ready+30 || there >= ready+model {
		t.Fatalf("first part ready %v, there %v, model %v ms", ready, there, model)
	}
	steps := map[string]bool{}
	for _, s := range rows(body["spans"]) {
		steps[s["name"].(string)] = true
	}
	if !steps["send_first"] || !steps["answer"] {
		t.Fatalf("the time line: %v", body["spans"])
	}
	llm := rows(ledger["llm_calls"])
	if len(llm) != 2 || num(turn["cost_usd"]) < 0.0019 || num(turn["cost_usd"]) > 0.0021 {
		t.Fatalf("two calls of 0.001 each: %v, %+v", turn["cost_usd"], llm)
	}
}

// The model may be done before Discord has taken the first part: the rest waits for it.
func TestTheRestWaitsForTheFirstPart(t *testing.T) {
	t.Parallel()
	p := newPoster(t)
	written := make(chan struct{})
	host := newWritingHost(t, func(_ int, _ hostRequest, w answerWriter) {
		defer close(written)
		w.say(firstWords + "\n\n" + otherWords)
		w.end()
	})
	p.beforeFirst = func() { <-written; time.Sleep(50 * time.Millisecond) }
	svc := earlySvc(t, host, config.ChannelConversation{})
	if _, err := svc.ChatTurn(context.Background(), p.input()); err != nil {
		t.Fatal(err)
	}
	if want := []string{"first", "first is there", "rest"}; !slices.Equal(p.log, want) {
		t.Fatalf("order: %v", p.log)
	}
}

// A room that wants whole replies, or whose replies are one message, a console test and a remark of the bot's own ask
// for the answer as before, in one piece, and post it when it is there.
func TestWhereNothingIsPostedEarly(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		room config.ChannelConversation
		turn func(*application.ChatInput)
	}{
		"whole":              {room: config.ChannelConversation{ReplyStart: "whole"}},
		"plain":              {room: config.ChannelConversation{ReplyShape: "plain"}},
		"trim":               {room: config.ChannelConversation{ReplyShape: "trim"}},
		"console test":       {turn: func(in *application.ChatInput) { in.DryRun = true }},
		"remark":             {turn: func(in *application.ChatInput) { in.Proactive = true }},
		"a command's answer": {turn: func(in *application.ChatInput) { in.DeliverFirst = nil }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newPoster(t)
			host := newWritingHost(t, func(_ int, req hostRequest, w answerWriter) {
				if req.Stream {
					t.Error("the answer was asked for as a stream")
				}
				w.whole(firstWords + "\n\n" + otherWords)
			})
			in := p.input()
			if c.turn != nil {
				c.turn(&in)
			}
			svc := earlySvc(t, host, c.room)
			res, err := svc.ChatTurn(context.Background(), in)
			if err != nil {
				t.Fatal(err)
			}
			p.gave(nil, []string{firstWords + "\n\n" + otherWords})
			body := turnBody(t, svc, res.TurnID)
			if _, early := body["early_start"]; early {
				t.Fatalf("the record speaks of an early start: %v", body)
			}
		})
	}
}

// An answer of one paragraph, and one whose first part says what follows, go out as before.
func TestAnAnswerWithoutAFirstPartGoesOutWhole(t *testing.T) {
	t.Parallel()
	for name, answer := range map[string]string{"one paragraph": firstWords + "\n그리고 한 줄 더.", "a list": "- 하나\n- 둘\n\n" + firstWords} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newPoster(t)
			host := newWritingHost(t, func(_ int, _ hostRequest, w answerWriter) {
				for _, r := range answer {
					w.say(string(r))
				}
				w.end()
			})
			svc := earlySvc(t, host, config.ChannelConversation{})
			res, err := svc.ChatTurn(context.Background(), p.input())
			if err != nil || res.Answer != answer {
				t.Fatalf("%q, %v", res.Answer, err)
			}
			p.gave(nil, []string{answer})
			if got := keptTurns(t, svc); !slices.Equal(got, kept(answer)) {
				t.Fatalf("kept: %q", got)
			}
		})
	}
}

// An answer that breaks off after its first part has gone out is asked to go on, once, like one the output limit cut
// off. The person never reads the beginning twice; when the rest does not come, the answer says that it is incomplete.
func TestAnAnswerThatBreaksOffIsGoneOnWith(t *testing.T) {
	t.Parallel()
	pack := lang.For("ko")
	for name, c := range map[string]struct {
		second string // what had come of the rest
		goesOn bool
		rest   string
		calls  int
	}{
		"goes on":                 {"둘째 문단은 여기.", true, "둘째 문단은 여기.\n그리고 끝.", 2},
		"does not come":           {"둘째 문단은 여기.", false, "둘째 문단은 여기. " + pack.Chat.IncompleteAnswer, 3}, // the other chat role's host is asked too
		"no sentence of it comes": {"둘째 문단은 여", false, pack.Chat.IncompleteAnswer, 3},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newPoster(t)
			host := newWritingHost(t, func(n int, _ hostRequest, w answerWriter) {
				switch {
				case n == 1:
					w.say(firstWords + "\n\n" + c.second)
					p.isThere()
					w.cut()
				case c.goesOn:
					w.whole("그리고 끝.")
				default:
					http.Error(w.w, `{"error":{"message":"no"}}`, http.StatusBadRequest)
				}
			})
			svc := earlySvc(t, host, config.ChannelConversation{})
			res, err := svc.ChatTurn(context.Background(), p.input())
			if err != nil {
				t.Fatal(err)
			}
			p.gave([]string{firstWords}, []string{c.rest})
			whole := firstWords + "\n\n" + c.rest
			if got := keptTurns(t, svc); res.Answer != whole || !slices.Equal(got, kept(whole)) {
				t.Fatalf("answer %q, kept %q", res.Answer, got)
			}
			asked := host.requests()
			if len(asked) != c.calls || asked[1].Stream {
				t.Fatalf("asked %d times, want %d", len(asked), c.calls)
			}
			last := asked[1].Messages[len(asked[1].Messages)-2:]
			if last[0].Role != "assistant" || last[0].Content != firstWords+"\n\n"+c.second || last[1].Content != pack.Chat.ContinueAnswer {
				t.Fatalf("the request to go on: %+v", last)
			}
		})
	}
}

// endable is a context a test ends when it wants to, the way a deadline or a stop would.
type endable struct {
	context.Context
	over chan struct{}
	err  error
}

func (e endable) Done() <-chan struct{} { return e.over }

func (e endable) Err() error {
	select {
	case <-e.over:
		return e.err
	default:
		return nil
	}
}

// What the person has read when the turn is ended is the answer, whoever ended it: the person, a restart or the turn's
// time. It is kept and paid for, nothing more is said, and the record tells how the turn ended.
func TestWhatWentOutIsTheAnswerWhenTheTurnIsEnded(t *testing.T) {
	t.Parallel()
	for outcome, ended := range map[string]error{"canceled": context.Canceled, "error": context.DeadlineExceeded} {
		t.Run(ended.Error(), func(t *testing.T) {
			t.Parallel()
			p := newPoster(t)
			ctx := endable{context.Background(), make(chan struct{}), ended}
			left := make(chan struct{})
			host := newWritingHost(t, func(_ int, req hostRequest, w answerWriter) {
				defer close(left)
				w.say(firstWords + "\n\n둘째")
				p.isThere()
				close(ctx.over)
				select {
				case <-req.gone.Done(): // nobody pays for words nobody reads
				case <-time.After(5 * time.Second):
					t.Error("the connection to the host was kept")
				}
			})
			svc := earlySvc(t, host, config.ChannelConversation{})
			res, err := svc.ChatTurn(ctx, p.input())
			if !errors.Is(err, ended) {
				t.Fatalf("the turn ended with %v", err)
			}
			<-left
			p.gave([]string{firstWords}, []string{""})
			if got := keptTurns(t, svc); !slices.Equal(got, kept(firstWords)) {
				t.Fatalf("kept: %q", got)
			}
			turn, ledger := turnLedger(t, svc, res.TurnID, 2, 0)
			body := turn["body"].(map[string]any)
			if turn["outcome"] != outcome || body["answer"] != firstWords || num(body["timing_ms"].(map[string]any)["first_send"]) <= 0 {
				t.Fatalf("the record: %v %v %v", turn["outcome"], body["answer"], body["timing_ms"])
			}
			for _, call := range rows(ledger["llm_calls"]) {
				if call["role"] == "response" && num(call["cost_usd"]) <= 0 {
					t.Fatalf("what the model had written is not paid for: %+v", call)
				}
			}
			health := out(t, svc, "providers.list", nil)["health"].(map[string]any)["resp-host"]
			if failed := strings.Contains(fmt.Sprint(health), "last_error:"); failed != (ended == context.DeadlineExceeded) {
				t.Fatalf("the provider's health: %v", health)
			}
			if n := len(host.requests()); n != 1 {
				t.Fatalf("asked %d times", n)
			}
		})
	}
}

// A stop while the rest is being posted leaves the first part, too.
func TestAStopBeforeTheRestIsPosted(t *testing.T) {
	t.Parallel()
	p := newPoster(t)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	host := newWritingHost(t, func(_ int, _ hostRequest, w answerWriter) {
		w.say(firstWords + "\n\n" + otherWords)
		w.end()
	})
	svc := earlySvc(t, host, config.ChannelConversation{})
	in := p.input()
	in.Deliver = func(ctx context.Context, res chat.Result) string {
		stop()
		return p.deliver(ctx, res)
	}
	res, err := svc.ChatTurn(ctx, in)
	if !errors.Is(err, context.Canceled) || res.Answer != firstWords {
		t.Fatalf("%q, %v", res.Answer, err)
	}
	if got := keptTurns(t, svc); !slices.Equal(got, kept(firstWords)) {
		t.Fatalf("kept: %q", got)
	}
}

// What the person does to their message while the rest is being written counts as during any turn: an edit keeps the new
// words in the conversation and not the reply made from the old ones, a deletion keeps neither.
func TestAMessageThatChangesWhileTheRestIsWritten(t *testing.T) {
	t.Parallel()
	const fixed = "어제는 어땠어?"
	for name, c := range map[string]struct {
		change func(*application.Service) error
		kept   []string
	}{
		"edited":  {func(svc *application.Service) error { return svc.MessageEdited("g", "c", "m1", fixed, time.Now()) }, []string{"user:" + fixed}},
		"deleted": {func(svc *application.Service) error { return svc.MessagesDeleted("g", "c", []string{"m1"}) }, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newPoster(t)
			var svc *application.Service
			host := newWritingHost(t, func(_ int, _ hostRequest, w answerWriter) {
				w.say(firstWords + "\n\n둘")
				p.isThere()
				if err := c.change(svc); err != nil {
					t.Error(err)
				}
				w.say(strings.TrimPrefix(otherWords, "둘"))
				w.end()
			})
			svc = earlySvc(t, host, config.ChannelConversation{})
			if _, err := svc.ChatTurn(context.Background(), p.input()); err != nil {
				t.Fatal(err)
			}
			drain(t, svc)
			p.gave([]string{firstWords}, []string{otherWords})
			if got := keptTurns(t, svc); !slices.Equal(got, c.kept) {
				t.Fatalf("kept: %q, want %q", got, c.kept)
			}
		})
	}
}

// A model that refuses in the middle of its answer is not asked for the rest: what went out stays.
func TestARefusalInTheMiddleEndsTheAnswer(t *testing.T) {
	t.Parallel()
	p := newPoster(t)
	host := newWritingHost(t, func(_ int, _ hostRequest, w answerWriter) {
		w.event(map[string]any{"type": "message_start", "message": map[string]any{"usage": map[string]any{"input_tokens": 12}}})
		w.event(map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "text", "text": ""}})
		w.event(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "text_delta", "text": firstWords + "\n\n둘째"}})
		p.isThere()
		w.event(map[string]any{"type": "content_block_stop", "index": 0})
		w.event(map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": "refusal"}, "usage": map[string]any{"output_tokens": 9}})
		w.event(map[string]any{"type": "message_stop"})
	})
	svc := earlySvc(t, host, config.ChannelConversation{})
	applyDoc(t, svc, func(d *config.Document) {
		p := d.Providers["resp-host"]
		p.API, p.BaseURL = "anthropic", p.BaseURL+"/v1"
		d.Providers["resp-host"] = p
	})
	res, err := svc.ChatTurn(context.Background(), p.input())
	if err == nil {
		t.Fatal("the refusal is not told")
	}
	p.gave([]string{firstWords}, []string{""})
	if n := len(host.requests()); n != 1 {
		t.Fatalf("asked %d times", n)
	}
	if got := keptTurns(t, svc); res.Answer != firstWords || !slices.Equal(got, kept(firstWords)) {
		t.Fatalf("answer %q, kept %q", res.Answer, got)
	}
}

// A model that recites its instructions is caught wherever it does: in the first paragraph nothing goes out early, further
// down the rest is replaced and what went out before stays.
func TestARecitedPromptIsReplacedAfterTheFirstPart(t *testing.T) {
	t.Parallel()
	for name, clean := range map[string]bool{"in the first part": false, "in the rest": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newPoster(t)
			host := newWritingHost(t, func(_ int, req hostRequest, w answerWriter) {
				secret, _, _ := strings.Cut(req.Messages[0].Content, "\n")
				if clean {
					w.say(firstWords + "\n\n")
				}
				w.say(secret + "\n\n끝.")
				w.end()
			})
			svc := earlySvc(t, host, config.ChannelConversation{})
			res, err := svc.ChatTurn(context.Background(), p.input())
			if err != nil {
				t.Fatal(err)
			}
			sorry := svc.Msg("ko", "generic.error")
			whole := sorry
			if clean {
				p.gave([]string{firstWords}, []string{sorry})
				whole = firstWords + "\n\n" + sorry
			} else {
				p.gave(nil, []string{sorry})
			}
			if got := keptTurns(t, svc); res.Answer != whole || !slices.Equal(got, kept(whole)) {
				t.Fatalf("answer %q, kept %q", res.Answer, got)
			}
		})
	}
}

// When the first part could not be posted the whole answer is, at the end.
func TestAFirstPartThatWasNotPostedComesWithTheRest(t *testing.T) {
	t.Parallel()
	p := newPoster(t)
	p.firstFails = true
	host := newWritingHost(t, func(_ int, _ hostRequest, w answerWriter) {
		w.say(firstWords + "\n\n" + otherWords)
		w.end()
	})
	svc := earlySvc(t, host, config.ChannelConversation{})
	res, err := svc.ChatTurn(context.Background(), p.input())
	if err != nil {
		t.Fatal(err)
	}
	whole := firstWords + "\n\n" + otherWords
	p.gave([]string{firstWords}, []string{whole})
	if got := keptTurns(t, svc); !slices.Equal(got, kept(whole)) {
		t.Fatalf("kept: %q", got)
	}
	if _, early := turnBody(t, svc, res.TurnID)["early_start"]; early {
		t.Fatal("the record speaks of an early start")
	}
}
