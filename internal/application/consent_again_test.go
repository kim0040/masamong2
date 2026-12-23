package application_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"masamong/internal/action"
	"masamong/internal/application"
	"masamong/internal/testutil"
)

// consenting is a channel that stores no messages: what is kept is the conversation with the bot. Everything a person does
// is a second later than what they did before.
type consenting struct {
	t       *testing.T
	svc     *application.Service
	prompts *promptServer
	at      time.Time
}

func newConsenting(t *testing.T) *consenting {
	t.Helper()
	svc, prompts := quietSvc(t)
	return &consenting{t: t, svc: svc, prompts: prompts, at: time.Now().Add(-10 * time.Minute)}
}

func (c *consenting) id() string {
	c.at = c.at.Add(time.Second)
	return snowflake(c.at)
}

func (c *consenting) decides(decision string) {
	c.t.Helper()
	r := c.svc.Execute(context.Background(), action.Request{Action: "privacy.consent", RequestID: "dc:" + c.id(),
		Invoker: &action.Invoker{Via: "command", GuildID: "g", ChannelID: "c", UserID: "alice", Name: "alice"},
		Input:   testutil.MustJSON(c.t, map[string]any{"scope": "memory", "decision": decision, "confirmed": true})})
	if !r.OK {
		c.t.Errorf("%s: %+v", decision, r.Error)
	}
	settleJobs(c.t, c.svc)
}

func (c *consenting) says(words string, during func()) {
	c.t.Helper()
	answerWhile(c.t, c.svc, c.prompts, application.ChatInput{MessageID: c.id(), Message: words}, during)
}

// rows are the kept words of people and how many replies are kept with them.
func (c *consenting) rows() string {
	c.t.Helper()
	var out []string
	for _, row := range channelRows(c.t, c.svc, "c") {
		if role, words, _ := strings.Cut(row, ": "); role == "assistant" {
			out = append(out, "(reply)")
		} else {
			out = append(out, words)
		}
	}
	return strings.Join(out, "|")
}

// records counts the turns whose words and answer the turn history holds.
func (c *consenting) records() int {
	c.t.Helper()
	return chainCount(c.t, c.svc, `SELECT COUNT(*) FROM turn_log WHERE json_extract(body,'$.message')<>'' AND json_extract(body,'$.answer')<>''`)
}

// A person who agrees again has a conversation with the bot again: before, every reply to them was refused for as long as
// the tombstones of their withdrawal stayed.
func TestTheConversationIsKeptAgainAfterAgreeingAgain(t *testing.T) {
	t.Parallel()
	c := newConsenting(t)
	c.says("words of the first period", nil)
	if got := c.rows(); got != "words of the first period|(reply)" {
		t.Fatalf("kept: %q", got)
	}
	c.decides("withdraw")
	c.says("words of the gap", nil)
	if got, n := c.rows(), c.records(); got != "" || n != 0 {
		t.Fatalf("without consent: %q kept, %d turns with words", got, n)
	}
	c.decides("grant")
	c.says("words after agreeing again", nil)
	c.says("and some more", nil)
	if got, n := c.rows(), c.records(); got != "words after agreeing again|(reply)|and some more|(reply)" || n != 2 {
		t.Fatalf("after agreeing again: %q kept, %d turns with words", got, n)
	}
	c.decides("withdraw")
	if got, n := c.rows(), c.records(); got != "" || n != 0 {
		t.Fatalf("withdrawn again: %q kept, %d turns with words", got, n)
	}
}

// A turn that was answering when they withdrew holds words from before, and stays out although they agreed again before it
// was done.
func TestATurnFromBeforeAgreeingAgainIsNotKept(t *testing.T) {
	t.Parallel()
	c := newConsenting(t)
	c.says("words of the first period", func() {
		c.decides("withdraw")
		c.decides("grant")
	})
	if got, n := c.rows(), c.records(); got != "" || n != 0 {
		t.Fatalf("%q kept, %d turns with words", got, n)
	}
}

// Someone else's reply that read what was withdrawn stays out as well.
func TestAReplyThatReadWithdrawnWordsIsNotKept(t *testing.T) {
	t.Parallel()
	c := newConsenting(t)
	c.says("words of the first period", nil)
	c.prompts.whileRunning(func() {
		c.decides("withdraw")
		c.decides("grant")
	})
	calls := c.prompts.calls()
	if _, err := c.svc.ChatTurn(context.Background(), application.ChatInput{GuildID: "g", ChannelID: "c", MessageID: c.id(), Message: "what did they say?", Speaker: "bob", SpeakerID: "bob"}); err != nil {
		t.Fatal(err)
	}
	if !c.prompts.sawSince(calls, "words of the first period") {
		t.Fatal("the turn did not read the words: this proves nothing")
	}
	if got := c.rows(); got != "what did they say?" {
		t.Fatalf("kept: %q, want only the question", got)
	}
}
