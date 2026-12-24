package discord

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"

	"masamong/internal/action"
	"masamong/internal/chat"
	"masamong/internal/config"
	"masamong/internal/errclass"
	"masamong/internal/testutil"
)

// roomView is a Discord that keeps what happens in a room, in order. refuse, when set, tells which posts it does not
// take (n counts them from 1).
type roomView struct {
	refuse func(n int, text string) int // the HTTP status, 0 to take it

	mu    sync.Mutex
	seen  []roomEvent
	posts int
}

type roomEvent struct {
	what          string // post, refused, typing, delete
	id, text, ref string
	at            time.Time
}

func (r *roomView) RoundTrip(req *http.Request) (*http.Response, error) {
	raw := []byte(nil)
	if req.Body != nil {
		raw, _ = io.ReadAll(req.Body)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := req.Context().Err(); err != nil { // taken back before it got here
		return nil, err
	}
	status, body := http.StatusOK, `{"id":"1"}`
	switch {
	case strings.HasSuffix(req.URL.Path, "/typing"):
		r.seen = append(r.seen, roomEvent{what: "typing", at: time.Now()})
		status, body = http.StatusNoContent, ""
	case req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/messages"):
		var sent struct {
			Content string          `json:"content"`
			Poll    json.RawMessage `json:"poll"`
			Ref     struct {
				MessageID string `json:"message_id"`
			} `json:"message_reference"`
		}
		_ = json.Unmarshal(raw, &sent)
		if len(sent.Poll) > 0 {
			sent.Content = "(poll)"
		}
		r.posts++
		ev := roomEvent{what: "post", text: sent.Content, ref: sent.Ref.MessageID, at: time.Now()}
		no, _ := strconv.Atoi(discordSnowflake(ev.at))
		ev.id = strconv.Itoa(no + r.posts)
		if r.refuse != nil {
			status = max(r.refuse(r.posts, sent.Content), http.StatusOK)
		}
		if body = fmt.Sprintf(`{"id":%q,"channel_id":"c"}`, ev.id); status != http.StatusOK {
			ev.what, body = "refused", `{"message":"no"}`
		}
		r.seen = append(r.seen, ev)
	case req.Method == http.MethodDelete:
		r.seen = append(r.seen, roomEvent{what: "delete", at: time.Now()})
		status, body = http.StatusNoContent, ""
	}
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
}

func (r *roomView) events() []roomEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.seen)
}

func (r *roomView) messages() (out []roomEvent) {
	for _, ev := range r.events() {
		if ev.what == "post" {
			out = append(out, ev)
		}
	}
	return out
}

// texts are the messages the room shows, with the message they reply to ("text ↩m1").
func (r *roomView) texts() []string {
	out := []string{}
	for _, ev := range r.messages() {
		if ev.ref != "" {
			ev.text += " ↩" + ev.ref
		}
		out = append(out, ev.text)
	}
	return out
}

// first is the ID of the first message, "" as long as there is none.
func (r *roomView) first() string {
	if posts := r.messages(); len(posts) > 0 {
		return posts[0].id
	}
	return ""
}

// soon waits until cond holds, five seconds at most. A fake model runs in a goroutine of its own, where a test must not
// be ended: it says what is wrong and goes on.
func soon(cond func() bool) bool {
	for deadline := time.Now().Add(5 * time.Second); !cond(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			return false
		}
	}
	return true
}

// types reports that the newest thing in the room is "typing …".
func (r *roomView) types() bool {
	seen := r.events()
	return len(seen) > 0 && seen[len(seen)-1].what == "typing"
}

// shows waits until text stands in the room.
func (r *roomView) shows(t *testing.T, text string) {
	t.Helper()
	if !soon(func() bool {
		return slices.ContainsFunc(r.messages(), func(ev roomEvent) bool { return ev.text == text })
	}) {
		t.Errorf("the room does not show %q while the model writes: %q", text, r.texts())
	}
}

// writes sends one piece of a streamed answer.
func writes(w http.ResponseWriter, text string) {
	raw, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": text}}}})
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = fmt.Fprintf(w, "data: %s\n\n", raw)
	w.(http.Flusher).Flush()
}

func finishes(w http.ResponseWriter) {
	_, _ = io.WriteString(w, `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`+"\n\n"+
		`data: {"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":5,"cost":0.001}}`+"\n\ndata: [DONE]\n\n")
}

// quickBubbles makes the pause between two messages last d.
func quickBubbles(t *testing.T, d time.Duration) {
	t.Helper()
	oldMin, oldMax := bubbleGapMin, bubbleGapMax
	bubbleGapMin, bubbleGapMax = d, d
	t.Cleanup(func() { bubbleGapMin, bubbleGapMax = oldMin, oldMax })
}

// roomGateway is a gateway whose answers write writes, in a room that room shows.
func roomGateway(t *testing.T, room *roomView, write func(http.ResponseWriter, *http.Request)) *Gateway {
	t.Helper()
	g := answerGateway(t, &answerModels{write: write}, &posting{})
	g.sess.Client = &http.Client{Transport: room}
	return g
}

// turnOf reads the record of the turn a message belongs to, with its delivery reports.
func turnOf(t *testing.T, g *Gateway, messageID string) (body map[string]any, outcome string, reports []map[string]any) {
	t.Helper()
	id, ok := g.svc.ReplyTurn(messageID)
	if !ok {
		t.Fatalf("message %s belongs to no turn", messageID)
	}
	res := g.svc.Execute(context.Background(), action.Request{Action: "turns.get", Input: mustJSON(map[string]any{"id": id}), Locale: "en"})
	if !res.OK {
		t.Fatalf("turns.get: %+v", res.Error)
	}
	raw, _ := json.Marshal(res.Output)
	var got struct {
		Turn struct {
			Outcome string         `json:"outcome"`
			Body    map[string]any `json:"body"`
		} `json:"turn"`
		Ledger struct {
			Delivery []map[string]any `json:"delivery"`
		} `json:"ledger"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	return got.Turn.Body, got.Turn.Outcome, got.Ledger.Delivery
}

func report(parts, sent, retries int, class errclass.Class) map[string]any {
	return map[string]any{"parts": float64(parts), "sent": float64(sent), "retries": float64(retries), "class": string(class)}
}

// oneReport checks that a reply left one delivery report.
func oneReport(t *testing.T, reports []map[string]any, want map[string]any) {
	t.Helper()
	if len(reports) != 1 {
		t.Fatalf("%d delivery reports, want one: %v", len(reports), reports)
	}
	for k, v := range want {
		if reports[0][k] != v {
			t.Fatalf("the delivery report: %v, want %v", reports[0], want)
		}
	}
}

// The whole way, from the message to the last word, with a model that writes slowly. The person reads the first message
// while the model is still writing; the messages together are the answer; and what is kept of it is one reply.
func TestThePersonReadsWhileTheModelWrites(t *testing.T) {
	const pause = 60 * time.Millisecond
	quickBubbles(t, pause)
	room := &roomView{}
	var g *Gateway
	var written time.Time
	g = roomGateway(t, room, func(w http.ResponseWriter, _ *http.Request) {
		if !soon(room.types) {
			t.Error("the bot does not type while the model thinks")
		}
		for _, piece := range []string{"안녕! ", "오늘은 ", "좋았어.", "\n", "\n점심엔 ", "국수를 먹었고"} {
			writes(w, piece)
			time.Sleep(10 * time.Millisecond)
		}
		// the model goes on when the first message can be read, and a reaction to it counts
		room.shows(t, "안녕! 오늘은 좋았어.")
		if !soon(func() bool { _, ok := g.svc.ReplyTurn(room.first()); return ok }) {
			t.Error("the first message is not known as a reply")
		}
		g.svc.ReactionFeedback("g", room.first(), "u2", "👍", true)
		if !soon(room.types) {
			t.Error("the bot does not type again while the rest is being written")
		}
		time.Sleep(10 * time.Millisecond)
		writes(w, ", 저녁엔 걸었어.\n너는?")
		written = time.Now()
		finishes(w)
	})
	g.answer(context.Background(), g.sess, answerMessage("@bot 오늘 어땠어?"), "오늘 어땠어?", turnCall{addressed: true})

	const answer = "안녕! 오늘은 좋았어.\n\n점심엔 국수를 먹었고, 저녁엔 걸었어.\n너는?"
	if got, want := room.texts(), []string{"안녕! 오늘은 좋았어. ↩m1", "점심엔 국수를 먹었고, 저녁엔 걸었어.", "너는?"}; !slices.Equal(got, want) {
		t.Fatalf("the room shows %q, want %q", got, want)
	}
	posts := room.messages()
	if !posts[0].at.Before(written) || posts[1].at.Sub(posts[0].at) < pause || posts[2].at.Sub(posts[1].at) < pause {
		t.Fatalf("times: first %v, written %v, then %v and %v", posts[0].at, written, posts[1].at, posts[2].at)
	}
	var order []string
	for _, ev := range room.events() {
		if len(order) == 0 || order[len(order)-1] != ev.what {
			order = append(order, ev.what)
		}
	}
	if want := []string{"typing", "post", "typing", "post", "typing", "post"}; !slices.Equal(order, want) {
		t.Fatalf("order %v, want %v", order, want)
	}

	body, outcome, reports := turnOf(t, g, posts[0].id)
	if outcome != "answered" || body["answer"] != answer || body["early_start"] != true {
		t.Fatalf("the record: %s %q %v", outcome, body["answer"], body["early_start"])
	}
	oneReport(t, reports, report(3, 3, 0, errclass.None))
	eng, err := g.svc.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	turns, err := eng.Store.RecentChatTurns("discord:g:c", 10)
	if err != nil || len(turns) != 2 || turns[1].Content != answer {
		t.Fatalf("kept: %+v, %v", turns, err)
	}
	var spans []struct {
		End int       `json:"end"`
		At  time.Time `json:"at"`
	}
	if err := json.Unmarshal([]byte(turns[1].DeliverySpans), &spans); err != nil || len(spans) != 3 {
		t.Fatalf("the parts' ends: %s, %v", turns[1].DeliverySpans, err)
	}
	for i, end := range []int{strings.Index(answer, "\n\n"), strings.LastIndex(answer, "\n"), len(answer)} {
		if spans[i].End != end || spans[i].At.UnixMilli() != posts[i].at.UnixMilli() {
			t.Errorf("part %d ends at %d (%v), want %d (%v)", i, spans[i].End, spans[i].At, end, posts[i].at)
		}
		if turn, _ := g.svc.ReplyTurn(posts[i].id); turn == "" {
			t.Errorf("message %d is not known as a reply", i)
		}
	}
	rated, _ := json.Marshal(g.svc.Execute(context.Background(), action.Request{Action: "feedback.summary", Locale: "en"}).Output)
	if !strings.Contains(string(rated), `"good":1`) {
		t.Errorf("the reaction to the first message did not count: %s", rated)
	}
	if at, err := time.Parse(time.RFC3339Nano, turns[1].SpokenAt); err != nil || at.UnixMilli() != posts[0].at.UnixMilli() {
		t.Errorf("spoken at %s, the first message is of %v", turns[1].SpokenAt, posts[0].at)
	}
}

// In a room that wants whole replies nothing is read before the model has finished.
func TestARoomThatWantsWholeRepliesWaits(t *testing.T) {
	quickBubbles(t, time.Millisecond)
	room := &roomView{}
	g := roomGateway(t, room, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": "하나.\n\n둘."}, "finish_reason": "stop"}}})
	})
	doc := g.svc.Doc()
	pol := doc.Guilds["g"].Channels["c"]
	pol.Conversation.ReplyStart = "whole"
	doc.Guilds = map[string]config.GuildSettings{"g": {Channels: map[string]config.ChannelPolicy{"c": pol}}}
	applyDoc(t, g, doc)
	g.answer(context.Background(), g.sess, answerMessage("@bot 안녕"), "안녕", turnCall{addressed: true})
	if got, want := room.texts(), []string{"하나. ↩m1", "둘."}; !slices.Equal(got, want) {
		t.Fatalf("the room shows %q, want %q", got, want)
	}
	if body, _, _ := turnOf(t, g, room.messages()[0].id); body["early_start"] != nil {
		t.Fatal("the record speaks of an early start")
	}
}

// openTurn is a turn of g whose answer the test hands over itself, in a room of its own.
func openTurn(t *testing.T, g *Gateway, room *roomView) *answerTurn {
	t.Helper()
	sess, err := discordgo.New("Bot test")
	if err != nil {
		t.Fatal(err)
	}
	sess.Client = &http.Client{Transport: room}
	turn := &answerTurn{g: g, s: sess, m: answerMessage("@bot 안녕")}
	turn.typing = newTypingKeepalive(sess, "c", g.log)
	t.Cleanup(func() { turn.typing.stop() })
	turn.typing.start(context.Background())
	return turn
}

// The two together have the messages one reply has: at most three because of bubbles, more only when a text is too long
// for one message.
func TestTheRestHasTheMessagesTheFirstPartLeaves(t *testing.T) {
	quickBubbles(t, time.Millisecond)
	g := answerGateway(t, &answerModels{}, &posting{})
	long := strings.Repeat("이 문단은 아주 길어서 한 메시지에 다 들어가지 않아. ", 90)
	for name, c := range map[string]struct {
		first, rest string
		want        []string
	}{
		"one line, two lines":    {"안녕!", "잘 지냈어?\n난 좋아.", []string{"안녕! ↩m1", "잘 지냈어?", "난 좋아."}},
		"one line, four lines":   {"안녕!", "하나\n둘\n셋\n넷", []string{"안녕! ↩m1", "하나", "둘\n셋\n넷"}},
		"two lines, two lines":   {"안녕!\n반가워.", "잘 지냈어?\n난 좋아.", []string{"안녕! ↩m1", "반가워.", "잘 지냈어?\n난 좋아."}},
		"three lines, one":       {"하나\n둘\n셋", "넷", []string{"하나 ↩m1", "둘\n셋", "넷"}},
		"a list":                 {"골라 봐.", "- 하나\n- 둘", []string{"골라 봐. ↩m1", "- 하나\n- 둘"}},
		"a rest of two messages": {"안녕!", long, append([]string{"안녕! ↩m1"}, splitMessage(strings.TrimSpace(long), 1900)...)},
		"nothing left":           {"안녕!", "", []string{"안녕! ↩m1"}},
	} {
		t.Run(name, func(t *testing.T) {
			room := &roomView{}
			turn := openTurn(t, g, room)
			said := turn.deliverFirst(context.Background(), chat.Result{TurnID: "turn_1", Answer: c.first})
			all := turn.deliver(context.Background(), chat.Result{TurnID: "turn_1", Answer: c.rest})
			if got := room.texts(); !slices.Equal(got, c.want) {
				t.Fatalf("the room shows %q, want %q", got, c.want)
			}
			if said != c.first || c.rest != "" && !strings.HasPrefix(all, c.first+"\n\n") || c.rest == "" && all != c.first {
				t.Fatalf("said %q, then %q", said, all)
			}
			if !turn.delivered || !turn.replied || turn.unsent {
				t.Fatalf("delivered %v, replied %v, unsent %v", turn.delivered, turn.replied, turn.unsent)
			}
			if seen := room.events(); c.rest != "" && seen[len(seen)-1].what != "post" {
				t.Fatalf("after the last message: %s", seen[len(seen)-1].what)
			}
		})
	}
}

// The pause before the rest counts from the first part: a model that took longer than that has no more to wait for.
func TestThePauseCountsFromTheFirstPart(t *testing.T) {
	const pause = 800 * time.Millisecond
	quickBubbles(t, pause)
	g := answerGateway(t, &answerModels{}, &posting{})
	for name, c := range map[string]struct {
		writes        time.Duration
		atLeast, most time.Duration
	}{"at once": {0, pause, time.Hour}, "later": {pause + 20*time.Millisecond, pause, 2*pause - 40*time.Millisecond}} {
		t.Run(name, func(t *testing.T) {
			room := &roomView{}
			turn := openTurn(t, g, room)
			turn.deliverFirst(context.Background(), chat.Result{TurnID: "turn_1", Answer: "안녕!"})
			time.Sleep(c.writes)
			turn.deliver(context.Background(), chat.Result{TurnID: "turn_1", Answer: "잘 지냈어?"})
			posts := room.messages()
			if between := posts[1].at.Sub(posts[0].at); between < c.atLeast || between > c.most {
				t.Fatalf("%v between the two, want %v to %v", between, c.atLeast, c.most)
			}
		})
	}
}

// What the tools made is posted before the first words, once, and the "still looking" line is gone by then.
func TestTheToolsPostsComeBeforeTheFirstPart(t *testing.T) {
	quickBubbles(t, time.Millisecond)
	room := &roomView{}
	turn := openTurn(t, answerGateway(t, &answerModels{}, &posting{}), room)
	turn.still = turn.g.newInterim(context.Background(), turn.s, turn.m)
	turn.still.mode = "deep"
	turn.still.show(chat.Progress{Stage: chat.ProgressDeep, Round: 1, Searches: 1})
	turn.still.posts.Wait()
	tools := []chat.ToolResult{{Tool: "polls.create", OK: true, Data: map[string]any{"id": "poll_1", "question": "점심?",
		"options": []any{map[string]any{"label": "김밥"}, map[string]any{"label": "라면"}}}}}
	turn.deliverFirst(context.Background(), chat.Result{TurnID: "turn_1", Answer: "투표 올렸어!", Tools: tools})
	turn.deliver(context.Background(), chat.Result{TurnID: "turn_1", Answer: "골라 봐.", Tools: tools})
	var got []string
	for _, ev := range room.events() {
		if ev.what != "typing" {
			got = append(got, ev.what+" "+ev.text)
		}
	}
	if len(got) != 5 || !strings.HasPrefix(got[0], "post ") || !slices.Equal(got[1:], []string{"delete ", "post (poll)", "post 투표 올렸어!", "post 골라 봐."}) {
		t.Fatalf("in the room: %q", got)
	}
}

// When Discord does not take the first part, the answer is posted whole at the end; when it does not take one of its
// messages, that one comes with the rest. One report has every try.
func TestWhatOfTheFirstPartWasNotTakenComesWithTheRest(t *testing.T) {
	quickBubbles(t, time.Millisecond)
	fastReplyBackoff(t)
	write := func(w http.ResponseWriter, _ *http.Request) {
		writes(w, "하나.\n둘.\n\n셋.")
		finishes(w)
	}
	for name, c := range map[string]struct {
		refused []int
		want    []string
		report  map[string]any
		early   any
	}{
		"nothing of it": {[]int{1, 2, 3}, []string{"하나. ↩m1", "둘.", "셋."}, report(3, 3, 2, errclass.None), nil},
		"its second":    {[]int{2, 3, 4}, []string{"하나. ↩m1", "둘.", "셋."}, report(3, 3, 2, errclass.None), true},
	} {
		t.Run(name, func(t *testing.T) {
			room := &roomView{refuse: func(n int, _ string) int {
				if slices.Contains(c.refused, n) {
					return http.StatusInternalServerError
				}
				return 0
			}}
			g := roomGateway(t, room, write)
			g.answer(context.Background(), g.sess, answerMessage("@bot 안녕"), "안녕", turnCall{addressed: true})
			if got := room.texts(); !slices.Equal(got, c.want) {
				t.Fatalf("the room shows %q, want %q", got, c.want)
			}
			body, outcome, reports := turnOf(t, g, room.messages()[0].id)
			if outcome != "answered" || body["early_start"] != c.early {
				t.Fatalf("the record: %s, early %v", outcome, body["early_start"])
			}
			oneReport(t, reports, c.report)
		})
	}
}

// A turn that ends while the rest is being written leaves the first part, which is the answer from then on. After a stop
// nothing more is said; a bot that shuts down says so, as for every reply it could not finish.
func TestATurnThatEndsLeavesTheFirstPart(t *testing.T) {
	quickBubbles(t, time.Millisecond)
	for name, c := range map[string]struct {
		end    func(g *Gateway, m *discordgo.MessageCreate, cancelBase func())
		notice string
	}{
		"stop": {end: func(g *Gateway, m *discordgo.MessageCreate, _ func()) { g.turns.stop(m.ChannelID, m.Author.ID) }},
		"shutdown": {end: func(g *Gateway, _ *discordgo.MessageCreate, cancelBase func()) { g.stopping.Store(true); cancelBase() },
			notice: "discord.chat.restarting"},
	} {
		t.Run(name, func(t *testing.T) {
			room := &roomView{}
			base, cancelBase := context.WithCancel(context.Background())
			defer cancelBase()
			m := answerMessage("@bot 안녕")
			var g *Gateway
			g = roomGateway(t, room, func(w http.ResponseWriter, r *http.Request) {
				writes(w, "하나.\n\n둘")
				room.shows(t, "하나.")
				c.end(g, m, cancelBase)
				<-r.Context().Done()
			})
			g.answer(base, g.sess, m, "안녕", turnCall{addressed: true})
			want := []string{"하나. ↩m1"}
			if c.notice != "" {
				want = append(want, g.catalog().T(g.noticeLocale(m), c.notice)+" ↩m1")
			}
			if got := room.texts(); !slices.Equal(got, want) {
				t.Fatalf("the room shows %q, want %q", got, want)
			}
			body, outcome, reports := turnOf(t, g, room.messages()[0].id)
			if outcome != "canceled" || body["answer"] != "하나." {
				t.Fatalf("the record: %s %q", outcome, body["answer"])
			}
			oneReport(t, reports, report(2, 1, 0, errclass.Canceled))
			eng, err := g.svc.MemoryEngine()
			if err != nil {
				t.Fatal(err)
			}
			if turns, err := eng.Store.RecentChatTurns("discord:g:c", 10); err != nil || len(turns) != 2 || turns[1].Content != "하나." {
				t.Fatalf("kept: %+v, %v", turns, err)
			}
		})
	}
}

// Whatever ends the model's answer after the first part, no failure line stands behind it: the person has an answer.
func TestNoFailureLineAfterAFirstPart(t *testing.T) {
	room := &roomView{}
	turn := openTurn(t, answerGateway(t, &answerModels{}, &posting{}), room)
	turn.addressed.Store(true)
	turn.deliverFirst(context.Background(), chat.Result{TurnID: "turn_1", Answer: "하나."})
	turn.deliver(context.Background(), chat.Result{TurnID: "turn_1"})
	for _, err := range []error{context.DeadlineExceeded, errors.New("the model refused")} {
		turn.report(context.Background(), context.Background(), err)
	}
	if got := room.texts(); !slices.Equal(got, []string{"하나. ↩m1"}) {
		t.Fatalf("the room shows %q", got)
	}
}

// "Typing" comes back after the first part, and nothing of it outlives the turn.
func TestTypingComesBackForTheRestAndEnds(t *testing.T) {
	quickBubbles(t, time.Millisecond)
	room := &roomView{}
	turn := openTurn(t, answerGateway(t, &answerModels{}, &posting{}), room)
	first := turn.typing
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	turn.deliverFirst(ctx, chat.Result{TurnID: "turn_1", Answer: "하나."})
	if turn.typing == first || !first.done {
		t.Fatal("the first indicator goes on")
	}
	testutil.WaitFor(t, 5*time.Second, "typing after the first part", room.types)
	second := turn.typing
	cancel() // the turn is over, however it ended
	testutil.WaitFor(t, 5*time.Second, "the second indicator to end with the turn", func() bool {
		second.mu.Lock()
		defer second.mu.Unlock()
		return second.done
	})
}
