package application_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"masamong/internal/application"
	"masamong/internal/chat"
	"masamong/internal/config"
	"masamong/internal/memory/store"
	"masamong/internal/tools"
)

// recordingServer answers chat completions: refer prompts with refer, other planner prompts with plan,
// and everything else with answer. It keeps every prompt it was sent.
type recordingServer struct {
	mu      sync.Mutex
	prompts []string
}

func (rs *recordingServer) start(t *testing.T, reply func(prompt string) string) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			http.NotFound(w, r)
			return
		}
		var req struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		var b strings.Builder
		for _, m := range req.Messages {
			b.WriteString(m.Content + "\n")
		}
		prompt := b.String()
		rs.mu.Lock()
		rs.prompts = append(rs.prompts, prompt)
		rs.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{
			"message": map[string]any{"role": "assistant", "content": reply(prompt)}, "finish_reason": "stop"}},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "cost": 0.00001}})
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func (rs *recordingServer) all() []string {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return append([]string(nil), rs.prompts...)
}

// The user's example: one friend talks to the bot while two others pick a game. The game talk never
// reaches the planner or the answer; the bot's earlier exchange with the caller does.
func TestBusyRoomShowsOnlyTheCallersConversation(t *testing.T) {
	t.Parallel()
	var plan, resp recordingServer
	planURL := plan.start(t, func(p string) string {
		if strings.Contains(p, "refers_to") {
			return `{"refers_to": []}`
		}
		return `{"memory_requirement":"none","tool_plan":[]}`
	})
	respURL := resp.start(t, func(string) string { return "응 우산 챙겨" })
	svc := routedSvc(t, planURL, respURL)
	now := time.Now()
	obs := func(id, author, name, text string, sec int, mentionBot bool, reply string) {
		m := application.ObservedMessage{GuildID: "g", ChannelID: "c", MessageID: id, AuthorID: author, AuthorName: name, Content: text,
			At: now.Add(time.Duration(sec) * time.Second), FromBot: author == "bot", ReplyTo: reply}
		if mentionBot {
			m.Mentions = []string{"bot"}
		}
		svc.Observe(m)
	}
	obs("1", "uc", "Chris", "@마사몽 내일 서울 비 와?", -60, true, "")
	obs("2", "ua", "Alex", "오늘 밤 롤 할 사람", -55, false, "")
	obs("3", "ud", "Dana", "ㄴㄴ 발로란트 하자", -50, false, "")
	obs("4", "bot", "마사몽", "내일 오후부터 비 소식 있어", -45, false, "1")
	obs("5", "ua", "Alex", "발로 몇 시에 켬?", -20, false, "")
	obs("6", "uc", "Chris", "@마사몽 그럼 우산 챙겨야 돼?", -5, true, "")
	res, err := svc.ChatTurn(context.Background(), application.ChatInput{GuildID: "g", ChannelID: "c", MessageID: "6",
		Message: "@마사몽 그럼 우산 챙겨야 돼?", Speaker: "Chris", SpeakerID: "uc"})
	if err != nil || res.Answer == "" {
		t.Fatalf("turn: %+v %v", res, err)
	}
	for _, p := range append(plan.all(), resp.all()...) {
		if strings.Contains(p, "refers_to") {
			// the classifier is shown the other lines on purpose, as candidates
			continue
		}
		for _, game := range []string{"롤 할 사람", "발로란트", "발로 몇 시"} {
			if strings.Contains(p, game) {
				t.Fatalf("game talk %q reached a prompt:\n%s", game, p)
			}
		}
	}
	answer := resp.all()[0]
	if !strings.Contains(answer, "내일 서울 비 와?") || !strings.Contains(answer, "내일 오후부터 비 소식") {
		t.Fatalf("the caller's earlier exchange is missing:\n%s", answer)
	}
}

// When the call points at the other talk ("what do you think of that?"), the classifier's pick brings
// that line in with the ones next to it, and nothing else.
func TestPointedAtLineComesIn(t *testing.T) {
	t.Parallel()
	var plan, resp recordingServer
	planURL := plan.start(t, func(p string) string {
		if strings.Contains(p, "refers_to") {
			return `{"refers_to": ["m2", "m2"]}`
		}
		return `{"memory_requirement":"none","tool_plan":[]}`
	})
	respURL := resp.start(t, func(string) string { return "괜찮은데?" })
	svc := routedSvc(t, planURL, respURL)
	now := time.Now()
	svc.Observe(application.ObservedMessage{GuildID: "g", ChannelID: "c", MessageID: "0", AuthorID: "ud", AuthorName: "Dana",
		Content: "어제 축구 봤어?", At: now.Add(-10 * time.Minute)})
	svc.Observe(application.ObservedMessage{GuildID: "g", ChannelID: "c", MessageID: "1", AuthorID: "ua", AuthorName: "Alex",
		Content: "이번 주말 제주도 갈까", At: now.Add(-30 * time.Second)})
	svc.Observe(application.ObservedMessage{GuildID: "g", ChannelID: "c", MessageID: "2", AuthorID: "ud", AuthorName: "Dana",
		Content: "점심 뭐 먹지", At: now.Add(-20 * time.Second)})
	svc.Observe(application.ObservedMessage{GuildID: "g", ChannelID: "c", MessageID: "3", AuthorID: "uc", AuthorName: "Chris",
		Content: "@마사몽 저거 어때?", At: now, Mentions: []string{"bot"}})
	res, err := svc.ChatTurn(context.Background(), application.ChatInput{GuildID: "g", ChannelID: "c", MessageID: "3",
		Message: "@마사몽 저거 어때?", Speaker: "Chris", SpeakerID: "uc"})
	if err != nil {
		t.Fatal(err)
	}
	answer := resp.all()[0]
	if !strings.Contains(answer, "제주도") || !strings.Contains(answer, "점심") || strings.Contains(answer, "축구") {
		t.Fatalf("expected the pointed-at line and the one next to it:\n%s", answer)
	}
	if a := attributionOf(t, svc, res.TurnID); a["refer"] != "picked" || a["candidates"] != 3.0 || a["referenced"] != 1.0 || a["around"] != 1.0 {
		t.Fatalf("the ledger: %v", a)
	}
}

// attributionOf is a turn's record of which lines it was given.
func attributionOf(t *testing.T, svc *application.Service, turn string) map[string]any {
	t.Helper()
	body := wire(t, exec(svc, "turns.get", map[string]any{"id": turn}).Output)["turn"].(map[string]any)["body"].(map[string]any)
	a, _ := body["context"].(map[string]any)["attribution"].(map[string]any)
	return a
}

// "Is that right?" about what the bot has just told somebody else: the bot's answers to other people are offered
// too, a long one by its beginning, and the one that is meant reaches the answer with the question it answered. A
// thread is offered to one person's conversation: whoever was only next to the line does not make it a group.
func TestTheBotsAnswerToSomebodyElseComesIn(t *testing.T) {
	t.Parallel()
	var plan, resp recordingServer
	pick := `["m2"]`
	planURL := plan.start(t, func(p string) string {
		if strings.Contains(p, "refers_to") {
			return `{"refers_to": ` + pick + `}`
		}
		return `{"memory_requirement":"none","tool_plan":[]}`
	})
	long := "고래는 포유류야. " + strings.Repeat("새끼에게 젖을 먹이고 폐로 숨을 쉬어. ", 30) + "끝."
	respURL := resp.start(t, func(p string) string {
		if strings.Contains(p, "맞아?") {
			return "응 맞아"
		}
		return long
	})
	svc := routedSvc(t, planURL, respURL)
	ask := func(id, account, name, text string) string {
		t.Helper()
		svc.Observe(application.ObservedMessage{GuildID: "g", ChannelID: "c", MessageID: id, AuthorID: account, AuthorName: name,
			Content: text, At: time.Now(), Mentions: []string{"bot"}})
		res, err := svc.ChatTurn(context.Background(), application.ChatInput{GuildID: "g", ChannelID: "c", MessageID: id,
			Message: text, Speaker: name, SpeakerID: account})
		if err != nil {
			t.Fatal(err)
		}
		return res.TurnID
	}
	ask("1", "ua", "Alex", "@마사몽 고래는 물고기야?")
	second := ask("2", "uc", "Chris", "@마사몽 저거 진짜 맞아?")
	var refer string
	for _, p := range plan.all() {
		if strings.Contains(p, "refers_to") {
			refer = p
		}
	}
	if !strings.Contains(refer, "고래는 물고기야?") || !strings.Contains(refer, "고래는 포유류야.") || strings.Contains(refer, "끝.") {
		t.Fatalf("the choice was asked about:\n%s", refer)
	}
	last := resp.all()[len(resp.all())-1]
	if !strings.Contains(last, "고래는 물고기야?") || !strings.Contains(last, "고래는 포유류야.") || strings.Contains(last, "끝.") {
		t.Fatalf("the answer was given:\n%s", last)
	}
	if a := attributionOf(t, svc, second); a["referenced"] != 1.0 || a["around"] != 1.0 || a["callers"] != 1.0 {
		t.Fatalf("the ledger: %v", a)
	}
	pick = `["m1", "m2"]`
	if a := attributionOf(t, svc, ask("3", "ud", "Dana", "@마사몽 둘 다 맞아?")); a["callers"] != 2.0 {
		t.Fatalf("Alex's question is part of what Dana asks about: %v", a)
	}
}

// An answer that read what the bot told somebody else rests on it like any other (postmortem 0006): when that person
// deletes or changes the request, it goes if the request itself was read, and stays if only the bot's answer was; when
// they withdraw, it goes either way.
func TestReadingTheBotsAnswerToSomebodyElseLeavesALink(t *testing.T) {
	t.Parallel()
	for _, alone := range []bool{false, true} { // the bot's answer without the request it answered
		for _, change := range []string{"delete", "edit", "withdraw"} {
			t.Run(fmt.Sprintf("%s/alone=%v", change, alone), func(t *testing.T) {
				t.Parallel()
				var plan, resp recordingServer
				planURL := plan.start(t, func(p string) string {
					if strings.Contains(p, "refers_to") {
						return `{"refers_to": ["m2"]}`
					}
					return `{"memory_requirement":"none","tool_plan":[]}`
				})
				respURL := resp.start(t, func(p string) string {
					if strings.Contains(p, "맞아?") {
						return "응 맞아"
					}
					return "고래는 포유류야."
				})
				svc := routedSvc(t, planURL, respURL)
				asked := time.Now()
				if alone {
					asked = asked.Add(-4 * time.Minute) // further from the answer than the lines that come along
				}
				ask := func(id, account, name, text string, at time.Time) string {
					t.Helper()
					svc.Observe(application.ObservedMessage{GuildID: "g", ChannelID: "c", MessageID: id, AuthorID: account, AuthorName: name,
						Content: text, At: at, Mentions: []string{"bot"}})
					res, err := svc.ChatTurn(context.Background(), application.ChatInput{GuildID: "g", ChannelID: "c", MessageID: id,
						Message: text, Speaker: name, SpeakerID: account})
					if err != nil {
						t.Fatal(err)
					}
					return res.TurnID
				}
				ask("1", "ua", "Alex", "@마사몽 고래는 물고기야?", asked)
				second := ask("2", "uc", "Chris", "@마사몽 저거 진짜 맞아?", time.Now())
				last := resp.all()[len(resp.all())-1]
				if !strings.Contains(last, "고래는 포유류야.") || strings.Contains(last, "고래는 물고기야?") == alone {
					t.Fatalf("the answer was given:\n%s", last)
				}
				changeSource(t, svc, change, "1", "ua")
				if kept, want := answerKept(t, svc, second), alone && change != "withdraw"; kept != want {
					t.Fatalf("the answer that read it was kept: %v, want %v", kept, want)
				}
				if n := chainCount(t, svc, `SELECT COUNT(*) FROM chat_turns WHERE content LIKE '%고래%'`); n != 0 {
					t.Fatalf("%d rows still hold the exchange with Alex", n)
				}
				ask("3", "ud", "Dana", "@마사몽 뭐가 맞아?", time.Now())
				if last := resp.all()[len(resp.all())-1]; strings.Contains(last, "고래") {
					t.Fatalf("the next turn read it:\n%s", last)
				}
			})
		}
	}
}

// pickRoom is a channel whose classifier picks the lines that hold one of the words, and whose bot posts its answers.
type pickRoom struct {
	t          *testing.T
	svc        *application.Service
	plan, resp recordingServer
	words      []string
	asked      func() // what happens in the channel while the classifier thinks
}

func newPickRoom(t *testing.T, words ...string) *pickRoom {
	r := &pickRoom{t: t, words: words}
	planURL := r.plan.start(t, func(p string) string {
		if !strings.Contains(p, "refers_to") {
			return `{"memory_requirement":"none","tool_plan":[]}`
		}
		if r.asked != nil {
			r.asked()
		}
		var labels []string
		for _, m := range regexp.MustCompile(`\[(m\d+)\]([^\[]*)`).FindAllStringSubmatch(p, -1) {
			if slices.ContainsFunc(r.words, func(w string) bool { return strings.Contains(m[2], w) }) {
				labels = append(labels, strconv.Quote(m[1]))
			}
		}
		return `{"refers_to": [` + strings.Join(labels, ",") + `]}`
	})
	respURL := r.resp.start(t, func(p string) string {
		if strings.Contains(p, "맞아?") {
			return "응 맞아"
		}
		return "고래는 포유류야."
	})
	r.svc = routedSvc(t, planURL, respURL)
	return r
}

// ask is a call and the bot's posted answer, whose message is "post-" and the call's ID.
func (r *pickRoom) ask(id, account, text string, at time.Time) string {
	r.t.Helper()
	r.svc.Observe(application.ObservedMessage{GuildID: "g", ChannelID: "c", MessageID: id, AuthorID: account, AuthorName: "name of " + account,
		Content: text, At: at, Mentions: []string{"bot"}})
	res, err := r.svc.ChatTurn(context.Background(), application.ChatInput{GuildID: "g", ChannelID: "c", MessageID: id, Message: text, Speaker: "name of " + account, SpeakerID: account,
		Deliver: func(_ context.Context, res chat.Result) string {
			r.svc.Observe(application.ObservedMessage{GuildID: "g", ChannelID: "c", MessageID: "post-" + id, AuthorID: "bot", AuthorName: "마사몽",
				Content: res.Answer, At: at.Add(time.Second), FromBot: true, ReplyTo: id})
			r.svc.NoteReplyMessages(res.TurnID, "g", "c", []string{"post-" + id})
			return res.Answer
		}})
	if err != nil {
		r.t.Fatal(err)
	}
	return res.TurnID
}

// seen reports which prompts since the marks hold the words: the classifier's, the planner's, the answer's.
func (r *pickRoom) seen(words string, plans, answers int) (out []string) {
	for _, p := range r.plan.all()[plans:] {
		if strings.Contains(p, words) {
			out = append(out, map[bool]string{true: "classifier", false: "planner"}[strings.Contains(p, "refers_to")])
		}
	}
	for _, p := range r.resp.all()[answers:] {
		if strings.Contains(p, words) {
			out = append(out, "answer")
		}
	}
	return out
}

// An answer of the bot's that somebody deleted in Discord is said to nobody again, the person it was for included.
func TestADeletedPostOfTheBotIsNotReadAgain(t *testing.T) {
	t.Parallel()
	r := newPickRoom(t, "고래")
	r.ask("1", "ua", "@마사몽 물고기 얘기 해줘", time.Now().Add(-5*time.Minute))
	plans, answers := len(r.plan.all()), len(r.resp.all())
	r.ask("2", "uc", "@마사몽 저거 진짜 맞아?", time.Now().Add(-4*time.Minute))
	if got := r.seen("고래는 포유류야.", plans, answers); !slices.Equal(got, []string{"classifier", "planner", "answer"}) {
		t.Fatalf("the bot's answer reached %v", got)
	}
	if err := r.svc.MessagesDeleted("g", "c", []string{"post-1"}); err != nil {
		t.Fatal(err)
	}
	if err := r.svc.DrainRedactions(context.Background()); err != nil {
		t.Fatal(err)
	}
	for i, who := range []string{"ud", "ua"} {
		plans, answers = len(r.plan.all()), len(r.resp.all())
		r.ask(strconv.Itoa(3+i), who, "@마사몽 저거 진짜 맞아?", time.Now().Add(-time.Minute))
		if got := r.seen("고래는 포유류야.", plans, answers); len(got) > 0 {
			t.Fatalf("%s: the deleted answer reached %v", who, got)
		}
	}
}

// The bot's posts that are no stored answer (it left the kept rows, or it never was one) have no link a withdrawal
// could follow, so they are not offered to another person's call.
func TestAPostWithoutAStoredAnswerIsNotOffered(t *testing.T) {
	t.Parallel()
	r := newPickRoom(t, "고래", "알림")
	r.ask("1", "ua", "@마사몽 물고기 얘기 해줘", time.Now().Add(-5*time.Minute))
	r.svc.Observe(application.ObservedMessage{GuildID: "g", ChannelID: "c", MessageID: "card", AuthorID: "bot", AuthorName: "마사몽",
		Content: "알림: 고래 보러 가기", At: time.Now().Add(-4 * time.Minute), FromBot: true})
	eng, err := r.svc.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	for i := range 40 {
		if err := eng.Store.AppendChatTurns("discord:g:c", []store.ChatTurn{{Role: "user", Speaker: "C", Content: "내 얘기", NativeID: fmt.Sprintf("c%d", i), SpeakerID: "uc"}}, 40); err != nil {
			t.Fatal(err)
		}
	}
	plans, answers := len(r.plan.all()), len(r.resp.all())
	r.ask("2", "uc", "@마사몽 저거 진짜 맞아?", time.Now())
	if got := r.seen("고래", plans, answers); len(got) > 0 {
		t.Fatalf("a post nothing links to reached %v", got)
	}
}

// A call by the bot's role or name does not mention its account. Its writer talks to the bot all the same, and a thread
// is not offered to two.
func TestAPickedCallWithoutAMentionHasACaller(t *testing.T) {
	t.Parallel()
	r := newPickRoom(t, "고래")
	r.svc.Observe(application.ObservedMessage{GuildID: "g", ChannelID: "c", MessageID: "1", AuthorID: "ua", AuthorName: "A",
		Content: "마사몽 고래는 물고기야", At: time.Now().Add(-5 * time.Minute), BotCall: "mention"})
	if a := attributionOf(t, r.svc, r.ask("2", "uc", "@마사몽 저거 진짜 맞아?", time.Now())); a["referenced"] != 1.0 || a["callers"] != 2.0 {
		t.Fatalf("the ledger: %v", a)
	}
}

// Picking the lines takes a second. What is deleted, changed or withdrawn in it is not in the answer's prompt.
func TestAChangeWhileTheLinesArePickedCounts(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"delete", "edit", "withdraw"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			r := newPickRoom(t, "고래")
			r.ask("1", "ua", "@마사몽 고래는 물고기야?", time.Now().Add(-5*time.Minute))
			r.asked = func() { changeSource(t, r.svc, change, "1", "ua") }
			plans, answers := len(r.plan.all()), len(r.resp.all())
			r.ask("2", "uc", "@마사몽 저거 진짜 맞아?", time.Now())
			if got := r.seen("고래", plans, answers); !slices.Equal(got, []string{"classifier"}) {
				t.Fatalf("the words reached %v", got)
			}
			last := r.resp.all()[len(r.resp.all())-1]
			if strings.Contains(last, "corrected words") != (change == "edit") {
				t.Fatalf("the answer was given:\n%s", last)
			}
		})
	}
}

// attribution: off keeps the old behaviour (every recent stored line), for channels that want it.
func TestAttributionOffKeepsEverything(t *testing.T) {
	t.Parallel()
	var plan, resp recordingServer
	planURL := plan.start(t, func(string) string { return `{"memory_requirement":"none","tool_plan":[]}` })
	respURL := resp.start(t, func(string) string { return "ok" })
	svc := routedSvc(t, planURL, respURL)
	applyDoc(t, svc, func(d *config.Document) {
		if d.Guilds == nil {
			d.Guilds = map[string]config.GuildSettings{}
		}
		d.Guilds["g"] = config.GuildSettings{Channels: map[string]config.ChannelPolicy{"c": {Respond: "mention", Attribution: "off"}}}
	})
	svc.Observe(application.ObservedMessage{GuildID: "g", ChannelID: "c", MessageID: "1", AuthorID: "ua", AuthorName: "Alex",
		Content: "롤 할 사람", At: time.Now().Add(-10 * time.Second)})
	if _, err := svc.ChatTurn(context.Background(), application.ChatInput{GuildID: "g", ChannelID: "c", MessageID: "2",
		Message: "@마사몽 안녕", Speaker: "Chris", SpeakerID: "uc"}); err != nil {
		t.Fatal(err)
	}
	for _, p := range plan.all() {
		if strings.Contains(p, "refers_to") {
			t.Fatal("no classifier when attribution is off")
		}
	}
}

// A message that only says the bot's name is answered when the classifier hears it said to the bot, and
// left alone (and logged) when it is talk about the bot.
func TestNameOnlyCall(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		verdict string
		answer  bool
	}{{`{"to":"bot","tone":"neutral"}`, true}, {`{"to":"about_bot","tone":"playful"}`, false}, {`not json`, false}} {
		var plan, resp recordingServer
		planURL := plan.start(t, func(p string) string {
			if strings.Contains(p, "about_bot") {
				return c.verdict
			}
			return `{"memory_requirement":"none","tool_plan":[]}`
		})
		respURL := resp.start(t, func(string) string { return "왜 불러" })
		svc := routedSvc(t, planURL, respURL)
		applyDoc(t, svc, func(d *config.Document) {
			if d.Guilds == nil {
				d.Guilds = map[string]config.GuildSettings{}
			}
			d.Guilds["g"] = config.GuildSettings{Channels: map[string]config.ChannelPolicy{"c": {Respond: "mention"}}}
		})
		res, err := svc.ChatTurn(context.Background(), application.ChatInput{GuildID: "g", ChannelID: "c", MessageID: "9",
			Message: "마사몽 또 고장났네 ㅋㅋ", Speaker: "Chris", SpeakerID: "uc", NameOnly: true})
		if c.answer && (err != nil || res.Answer == "") {
			t.Fatalf("%s: expected an answer, got %v %q", c.verdict, err, res.Answer)
		}
		if !c.answer && !errors.Is(err, application.ErrNotAddressed) {
			t.Fatalf("%s: expected ErrNotAddressed, got %v", c.verdict, err)
		}
		if !c.answer && len(resp.all()) != 0 {
			t.Fatalf("%s: the answer model was called", c.verdict)
		}
		if !c.answer {
			// the turn record keeps the words (the room logs them) and what the check decided
			r := exec(svc, "turns.list", map[string]any{"limit": 1})
			list := wire(t, r.Output)["turns"].([]any)
			b := list[0].(map[string]any)["body"].(map[string]any)
			nc, _ := b["name_call"].(map[string]any)
			want := map[string]string{`{"to":"about_bot","tone":"playful"}`: "about_bot", `not json`: "unparsed"}[c.verdict]
			if b["message"] != "마사몽 또 고장났네 ㅋㅋ" || b["speaker"] != "Chris" || nc["decision"] != want {
				t.Fatalf("%s: record %+v", c.verdict, b)
			}
		}
	}
}

// The follow-up window: off by default, where it only records what it would have done; in window mode it
// answers the person the bot just answered, and closes when they turn to someone else.
func TestFollowUpWindow(t *testing.T) {
	t.Parallel()
	var plan, resp recordingServer
	planURL := plan.start(t, func(string) string { return `{"memory_requirement":"none","tool_plan":[]}` })
	respURL := resp.start(t, func(string) string { return "내일은 맑아. 우산 필요해?" })
	svc := routedSvc(t, planURL, respURL)
	setFollow := func(mode string) {
		applyDoc(t, svc, func(d *config.Document) {
			if d.Guilds == nil {
				d.Guilds = map[string]config.GuildSettings{}
			}
			d.Guilds["g"] = config.GuildSettings{Channels: map[string]config.ChannelPolicy{"c": {Respond: "mention",
				Conversation: config.ChannelConversation{Follow: mode}}}}
		})
	}
	turn := func(id string) {
		t.Helper()
		svc.Observe(application.ObservedMessage{GuildID: "g", ChannelID: "c", MessageID: id, AuthorID: "uc", AuthorName: "Chris",
			Content: "@마사몽 내일 날씨", At: time.Now(), Mentions: []string{"bot"}})
		if _, err := svc.ChatTurn(context.Background(), application.ChatInput{GuildID: "g", ChannelID: "c", MessageID: id,
			Message: "@마사몽 내일 날씨", Speaker: "Chris", SpeakerID: "uc",
			Deliver: func(_ context.Context, r chat.Result) string { return r.Answer }}); err != nil {
			t.Fatal(err)
		}
	}
	msg := func(id, text string, mentions ...string) application.ObservedMessage {
		m := application.ObservedMessage{GuildID: "g", ChannelID: "c", MessageID: id, AuthorID: "uc", AuthorName: "Chris",
			Content: text, At: time.Now(), Mentions: mentions}
		svc.Observe(m)
		return m
	}
	setFollow("")
	turn("1")
	if !svc.FollowWindowOpen("g", "c", "uc") {
		t.Fatal("a delivered reply opens the window")
	}
	if svc.FollowUp(context.Background(), msg("2", "응 챙길게")) {
		t.Fatal("off by default: never answers")
	}
	setFollow("window")
	turn("3")
	if !svc.FollowUp(context.Background(), msg("4", "응 챙길게")) {
		t.Fatal("window mode answers a clear follow-up")
	}
	turn("5")
	if svc.FollowUp(context.Background(), msg("6", "@Alex 너도 가?", "ua")) || svc.FollowWindowOpen("g", "c", "uc") {
		t.Fatal("turning to a friend is not a follow-up and closes the window")
	}
	rows := svc.ConversationLogForTest("follow")
	if len(rows) != 3 || rows[0] != "would_answer" || rows[1] != "answer" || rows[2] != "skip" {
		t.Fatalf("decisions logged: %v", rows)
	}
}

// Banter (experimental): a playful mention of the bot gets nothing while off, only a record in shadow,
// and in on mode one light line, then emoji once the hourly lines are used; a 👎-less room keeps going.
func TestBanterLadder(t *testing.T) {
	var plan, resp recordingServer
	planURL := plan.start(t, func(p string) string {
		if strings.Contains(p, "about_bot") {
			return `{"to":"about_bot","tone":"playful"}`
		}
		return `{"memory_requirement":"none","tool_plan":[]}`
	})
	respURL := resp.start(t, func(string) string { return "고장은 너 기분이겠지" })
	svc := routedSvc(t, planURL, respURL)
	set := func(mode string) {
		applyDoc(t, svc, func(d *config.Document) {
			if d.Guilds == nil {
				d.Guilds = map[string]config.GuildSettings{}
			}
			d.Guilds["g"] = config.GuildSettings{Channels: map[string]config.ChannelPolicy{"c": {Respond: "mention",
				Conversation: config.ChannelConversation{Banter: mode}}}}
		})
	}
	turn := func(id string) (chat.Result, error) {
		return svc.ChatTurn(context.Background(), application.ChatInput{GuildID: "g", ChannelID: "c", MessageID: id,
			Message: "마사몽 또 고장났네 ㅋㅋ", Speaker: "Chris", SpeakerID: "uc", NameOnly: true,
			Deliver: func(_ context.Context, r chat.Result) string { return r.Answer }})
	}
	set("")
	if _, err := turn("1"); !errors.Is(err, application.ErrNotAddressed) {
		t.Fatalf("off: %v", err)
	}
	set("shadow")
	if _, err := turn("2"); !errors.Is(err, application.ErrNotAddressed) {
		t.Fatalf("shadow: %v", err)
	}
	if len(resp.all()) != 0 {
		t.Fatal("off and shadow never call the answer model")
	}
	if got := svc.ConversationLogForTest("banter"); len(got) != 1 || got[0] != "would_line" {
		t.Fatalf("shadow records what it would have done: %v", got)
	}
	set("on")
	for i, want := range []string{"line", "line", "emoji"} {
		res, err := turn(strconv.Itoa(10 + i))
		var react application.ReactOnly
		switch want {
		case "line":
			if err != nil || res.Answer == "" {
				t.Fatalf("turn %d: want a line, got %v", i, err)
			}
			if row, _ := turnRow(t, svc, res.TurnID); row["trigger"] != "banter" { // a playful line is not a call that was answered
				t.Fatalf("turn %d: recorded as %v", i, row["trigger"])
			}
		case "emoji":
			if !errors.As(err, &react) || react.Emoji == "" {
				t.Fatalf("turn %d: want an emoji, got %v", i, err)
			}
		}
	}
	last := resp.all()[len(resp.all())-1]
	if !strings.Contains(last, "장난스럽게") {
		t.Fatal("a banter line carries the pack's banter rules")
	}
	if got := svc.ConversationLogForTest("banter"); len(got) != 4 || got[3] != "emoji" {
		t.Fatalf("every rung is logged: %v", got)
	}
	// where replies are switched off, a name alone costs nothing: no classifier call, no emoji
	calls := len(plan.all())
	applyDoc(t, svc, func(d *config.Document) {
		d.Tools["chat.respond"] = tools.Settings{Enabled: boolp(false)}
	})
	if _, err := turn("20"); !errors.Is(err, application.ErrChatDisabled) || len(plan.all()) != calls {
		t.Fatalf("replies off: %v, %d classifier calls", err, len(plan.all())-calls)
	}
}

func restartServiceForTest(t *testing.T, svc *application.Service) *application.Service {
	t.Helper()
	if err := svc.Close(); err != nil {
		t.Fatal("close service before simulated restart")
	}
	next, err := application.ReopenForTest(svc, nil, false)
	if err != nil {
		t.Fatal("reopen service for simulated restart")
	}
	t.Cleanup(func() { _ = next.Close() })
	return next
}

func banterTestService(t *testing.T) (*application.Service, func(string)) {
	t.Helper()
	var plan, resp recordingServer
	planURL := plan.start(t, func(p string) string {
		if strings.Contains(p, "about_bot") {
			return `{"to":"about_bot","tone":"playful"}`
		}
		return `{"memory_requirement":"none","tool_plan":[]}`
	})
	respURL := resp.start(t, func(string) string { return "reply" })
	svc := routedSvc(t, planURL, respURL)
	set := func(mode string) {
		applyDoc(t, svc, func(d *config.Document) {
			if d.Guilds == nil {
				d.Guilds = map[string]config.GuildSettings{}
			}
			d.Guilds["g"] = config.GuildSettings{Channels: map[string]config.ChannelPolicy{"c": {Respond: "mention",
				Conversation: config.ChannelConversation{Banter: mode}}}}
		})
	}
	set("on")
	return svc, set
}

func runBanterTurn(svc *application.Service, id string) (chat.Result, error) {
	return svc.ChatTurn(context.Background(), application.ChatInput{GuildID: "g", ChannelID: "c", MessageID: id,
		Message: "마사몽 또 고장났네 ㅋㅋ", Speaker: "speaker", SpeakerID: "speaker-id", NameOnly: true,
		Deliver: func(_ context.Context, r chat.Result) string { return r.Answer }})
}

func TestBanterCapsSurviveRestart(t *testing.T) {
	svc, _ := banterTestService(t)
	for _, id := range []string{"cap-1", "cap-2"} {
		res, err := runBanterTurn(svc, id)
		if err != nil || res.Answer == "" {
			t.Fatal("expected a sent banter line")
		}
	}
	svc = restartServiceForTest(t, svc)
	res, err := runBanterTurn(svc, "cap-after-restart")
	var react application.ReactOnly
	if !errors.As(err, &react) || react.Emoji == "" || res.Answer != "" {
		t.Fatal("hourly line cap was not restored after restart")
	}
}

func TestBanterDislikeMappingSurvivesRestart(t *testing.T) {
	svc, _ := banterTestService(t)
	res, err := runBanterTurn(svc, "dislike-1")
	if err != nil || res.Answer == "" || res.TurnID == "" {
		t.Fatal("expected a sent banter line with a turn")
	}
	svc.NoteReplyMessages(res.TurnID, "g", "c", []string{"posted-reply"})
	svc = restartServiceForTest(t, svc)
	if !svc.RateReply("g", "posted-reply", "rater", false, "") {
		t.Fatal("rating of the persisted reply was not accepted")
	}
	res, err = runBanterTurn(svc, "dislike-after-restart")
	var react application.ReactOnly
	if !errors.As(err, &react) || react.Emoji == "" || res.Answer != "" {
		t.Fatal("a persisted dislike did not mute banter lines")
	}
}

func TestBanterDislikeMuteSurvivesRestart(t *testing.T) {
	svc, _ := banterTestService(t)
	res, err := runBanterTurn(svc, "mute-1")
	if err != nil || res.Answer == "" || res.TurnID == "" {
		t.Fatal("expected a sent banter line with a turn")
	}
	svc.NoteReplyMessages(res.TurnID, "g", "c", []string{"muted-reply"})
	if !svc.RateReply("g", "muted-reply", "rater", false, "") {
		t.Fatal("the dislike was not accepted")
	}
	svc = restartServiceForTest(t, svc)
	res, err = runBanterTurn(svc, "mute-after-restart")
	var react application.ReactOnly
	if !errors.As(err, &react) || react.Emoji == "" || res.Answer != "" {
		t.Fatal("the dislike mute was lost on restart")
	}
}

func TestFailedBanterReactionDoesNotConsumeCap(t *testing.T) {
	svc, _ := banterTestService(t)
	for _, id := range []string{"line-1", "line-2"} {
		if res, err := runBanterTurn(svc, id); err != nil || res.Answer == "" {
			t.Fatal("expected a sent banter line")
		}
	}
	for i := 0; i < 5; i++ {
		res, err := runBanterTurn(svc, strconv.Itoa(i))
		var react application.ReactOnly
		if !errors.As(err, &react) || react.Emoji == "" || res.Answer != "" {
			t.Fatalf("failed reaction %d consumed the emoji cap", i+1)
		}
		// No Sent notification models MessageReactionAdd failing in the gateway.
	}
}

func TestSentBanterReactionConsumesCap(t *testing.T) {
	svc, _ := banterTestService(t)
	for _, id := range []string{"sent-line-1", "sent-line-2"} {
		if res, err := runBanterTurn(svc, id); err != nil || res.Answer == "" {
			t.Fatal("expected a sent banter line")
		}
	}
	for i := 0; i < 4; i++ {
		_, err := runBanterTurn(svc, strconv.Itoa(100+i))
		var react application.ReactOnly
		if !errors.As(err, &react) || react.Emoji == "" {
			t.Fatal("expected an emoji rung")
		}
		if i == 0 {
			_, err = runBanterTurn(svc, "before-first-reaction-sent")
			if !errors.As(err, &react) || react.Emoji == "" {
				t.Fatal("selecting an emoji consumed the cap before delivery")
			}
		}
		react.Sent()
		var raw string
		if err := svc.Store.DB.QueryRow(`SELECT emoji FROM banter_channel_state WHERE guild_id='g' AND channel_id='c'`).Scan(&raw); err != nil {
			t.Fatal("could not inspect the reaction usage")
		}
		var counted []time.Time
		if err := json.Unmarshal([]byte(raw), &counted); err != nil || len(counted) != i+1 {
			t.Fatal("one successful Sent notification should count exactly once")
		}
	}
	if _, err := runBanterTurn(svc, "sent-emoji-cap"); !errors.Is(err, application.ErrNotAddressed) {
		t.Fatal("successfully sent reactions did not use the emoji cap")
	}
}

func TestFailedBanterLineDoesNotConsumeCap(t *testing.T) {
	svc, _ := banterTestService(t)
	for _, id := range []string{"failed-line-1", "failed-line-2"} {
		_, err := svc.ChatTurn(context.Background(), application.ChatInput{GuildID: "g", ChannelID: "c", MessageID: id,
			Message: "마사몽 또 고장났네 ㅋㅋ", Speaker: "speaker", SpeakerID: "speaker-id", NameOnly: true,
			Deliver: func(context.Context, chat.Result) string { return "" }})
		if err != nil {
			t.Fatal("failed delivery should not fail the chat turn")
		}
	}
	for _, id := range []string{"after-failed-lines-1", "after-failed-lines-2"} {
		res, err := runBanterTurn(svc, id)
		var react application.ReactOnly
		if err != nil || res.Answer == "" || errors.As(err, &react) {
			t.Fatal("failed deliveries consumed the line cap")
		}
	}
	_, err := runBanterTurn(svc, "after-two-successful-lines")
	var react application.ReactOnly
	if !errors.As(err, &react) || react.Emoji == "" {
		t.Fatal("successful line deliveries should still consume the line cap")
	}
}

func TestBanterDBWriteFailureDoesNotBlockReply(t *testing.T) {
	svc, _ := banterTestService(t)
	if _, err := svc.Store.DB.Exec(`DROP TABLE banter_channel_state`); err != nil {
		t.Fatal("could not simulate a banter database write failure")
	}
	res, err := runBanterTurn(svc, "db-write-failure")
	if err != nil || res.Answer == "" {
		t.Fatal("banter state persistence failure blocked the reply")
	}
}

func TestBanterDropsFutureUsageAfterClockMovesBack(t *testing.T) {
	svc, _ := banterTestService(t)
	future := time.Now().UTC().Add(2 * time.Hour)
	futureJSON, _ := json.Marshal([]time.Time{future, future.Add(time.Second), future.Add(2 * time.Second), future.Add(3 * time.Second)})
	linesJSON, _ := json.Marshal([]time.Time{future, future.Add(time.Second)})
	// the mute lies beyond now+banterMute, which a real mute never does
	if _, err := svc.Store.DB.Exec(`INSERT INTO banter_channel_state(guild_id,channel_id,lines,emoji,muted_until) VALUES('g','c',?,?,?)`,
		string(linesJSON), string(futureJSON), future.Add(time.Hour).Format(time.RFC3339Nano)); err != nil {
		t.Fatal("could not seed future banter state")
	}
	for _, id := range []string{"future-use-1", "future-use-2"} {
		res, err := runBanterTurn(svc, id)
		var react application.ReactOnly
		if err != nil || res.Answer == "" || errors.As(err, &react) {
			t.Fatal("future line timestamps or mute remained active")
		}
	}
	for i := 0; i < 4; i++ {
		_, err := runBanterTurn(svc, "future-emoji-"+strconv.Itoa(i))
		var react application.ReactOnly
		if !errors.As(err, &react) || react.Emoji == "" {
			t.Fatal("future emoji timestamps consumed the cap")
		}
		react.Sent()
	}
	if _, err := runBanterTurn(svc, "after-future-cap"); !errors.Is(err, application.ErrNotAddressed) {
		t.Fatal("four actual reactions should exhaust the hourly emoji cap")
	}
}

func TestBanterDropsFutureTurnMappingAfterClockMovesBack(t *testing.T) {
	svc, _ := banterTestService(t)
	if _, err := svc.Store.DB.Exec(`INSERT INTO banter_turns(turn_id,guild_id,channel_id,created_at) VALUES(?,?,?,?)`,
		"future-turn", "g", "c", banterTestStamp(time.Now().UTC().Add(time.Hour))); err != nil {
		t.Fatal("could not seed a future turn mapping")
	}
	svc.NoteReplyMessages("future-turn", "g", "c", []string{"future-reply"})
	if !svc.RateReply("g", "future-reply", "rater", false, "") {
		t.Fatal("the saved reply should accept feedback")
	}
	var remaining int
	if err := svc.Store.DB.QueryRow(`SELECT COUNT(*) FROM banter_turns WHERE turn_id='future-turn'`).Scan(&remaining); err != nil {
		t.Fatal("could not inspect the future turn mapping")
	}
	if remaining != 0 {
		t.Fatal("a future turn mapping survived pruning")
	}
	res, err := runBanterTurn(svc, "after-future-turn")
	var react application.ReactOnly
	if err != nil || res.Answer == "" || errors.As(err, &react) {
		t.Fatal("a future turn mapping muted the channel")
	}
}

func TestBanterTurnMappingPrunesByAgeAndCount(t *testing.T) {
	svc, _ := banterTestService(t)
	now := time.Now().UTC()
	if _, err := svc.Store.DB.Exec(`INSERT INTO banter_turns(turn_id,guild_id,channel_id,created_at) VALUES(?,?,?,?)`,
		"old-turn", "g", "c", banterTestStamp(now.Add(-25*time.Hour))); err != nil {
		t.Fatal("could not seed an old turn mapping")
	}
	for i := 0; i < 200; i++ {
		if _, err := svc.Store.DB.Exec(`INSERT INTO banter_turns(turn_id,guild_id,channel_id,created_at) VALUES(?,?,?,?)`,
			"recent-"+strconv.Itoa(i), "g", "c", banterTestStamp(now.Add(-time.Duration(i+1)*time.Second))); err != nil {
			t.Fatal("could not seed recent turn mappings")
		}
	}
	if res, err := runBanterTurn(svc, "new-turn-mapping"); err != nil || res.Answer == "" {
		t.Fatal("a new banter line should be delivered")
	}
	var old, total int
	if err := svc.Store.DB.QueryRow(`SELECT COUNT(*) FROM banter_turns WHERE turn_id='old-turn'`).Scan(&old); err != nil {
		t.Fatal("could not inspect old turn mapping")
	}
	if err := svc.Store.DB.QueryRow(`SELECT COUNT(*) FROM banter_turns`).Scan(&total); err != nil {
		t.Fatal("could not inspect turn mapping count")
	}
	if old != 0 || total != 200 {
		t.Fatal("turn mappings were not pruned to the age and row limits")
	}
}

func banterTestStamp(at time.Time) string { return at.UTC().Format("2006-01-02T15:04:05.000000000Z") }
