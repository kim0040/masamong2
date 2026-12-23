package discord

import (
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bwmarrin/discordgo"

	"masamong/internal/application"
)

func msg(author, content string) *discordgo.MessageCreate {
	return &discordgo.MessageCreate{Message: &discordgo.Message{ID: content, GuildID: "g", ChannelID: "c", Content: content, Author: &discordgo.User{ID: author}}}
}

func shortWindows(t *testing.T) {
	old := [3]time.Duration{mergeSettle, mergeCallWait, mergeMax}
	mergeSettle, mergeCallWait, mergeMax = 40*time.Millisecond, 200*time.Millisecond, 400*time.Millisecond
	t.Cleanup(func() { mergeSettle, mergeCallWait, mergeMax = old[0], old[1], old[2] })
}

type turns struct {
	mu    sync.Mutex
	got   []string
	at    []time.Time
	held  []application.Held
	fired chan struct{} // when set, receives one send per fired turn: the test's end-of-work signal
}

func (tr *turns) fire(msgs []*discordgo.MessageCreate, held application.Held) {
	tr.mu.Lock()
	tr.got = append(tr.got, mergedText(msgs))
	tr.at = append(tr.at, time.Now())
	tr.held = append(tr.held, held)
	tr.mu.Unlock()
	if tr.fired != nil {
		tr.fired <- struct{}{}
	}
}

func (tr *turns) list() []string {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return append([]string(nil), tr.got...)
}

// "마사몽" then "내일 날씨 어때?": one turn with both, answered after the question, not the call.
func TestMergerJoinsACallWithItsQuestion(t *testing.T) {
	shortWindows(t)
	tr := &turns{}
	mg := &merger{fire: tr.fire}
	synctest.Test(t, func(t *testing.T) {
		tr.fired = make(chan struct{}, 8)
		start := time.Now()
		mg.add(msg("a", "마사몽"), true)
		time.Sleep(100 * time.Millisecond) // fake clock, not a wait: past the settle window, inside the call wait
		if !mg.waiting(msg("a", "")) || len(tr.list()) != 0 {
			t.Fatal("a bare call is held for its question")
		}
		mg.add(msg("a", "내일 날씨 어때?"), false)
		<-tr.fired // the settled turn
		if got := tr.list(); len(got) != 1 || got[0] != "마사몽\n내일 날씨 어때?" {
			t.Fatalf("turns: %q", got)
		}
		if d := tr.at[0].Sub(start); d < 100*time.Millisecond {
			t.Fatalf("answered too early: %v", d)
		}
		// the turn hears how long the person has waited: since the question, and since the call
		if want := (application.Held{First: start, Last: start.Add(100 * time.Millisecond), Messages: 2}); tr.held[0] != want {
			t.Fatalf("held %+v, want %+v", tr.held[0], want)
		}
	})
}

// A follow-up is held once a model said that it is one. The person has waited since they sent it.
func TestMergerCountsFromWhenTheMessageCame(t *testing.T) {
	shortWindows(t)
	tr := &turns{}
	mg := &merger{fire: tr.fire}
	synctest.Test(t, func(t *testing.T) {
		tr.fired = make(chan struct{}, 8)
		came := time.Now()
		time.Sleep(10 * time.Millisecond) // fake clock, not a wait: the model's answer
		mg.addSince(msg("a", "그럼 모레는?"), false, came)
		<-tr.fired
		if want := (application.Held{First: came, Last: came, Messages: 1}); tr.held[0] != want {
			t.Fatalf("held %+v, want %+v", tr.held[0], want)
		}
	})
}

// A call nobody follows is still answered; another person's messages never join.
func TestMergerAnswersALoneCallAndKeepsPeopleApart(t *testing.T) {
	shortWindows(t)
	tr := &turns{}
	mg := &merger{fire: tr.fire}
	synctest.Test(t, func(t *testing.T) {
		tr.fired = make(chan struct{}, 8)
		mg.add(msg("a", "마사몽"), true)
		mg.add(msg("b", "마사몽 이거 알아?"), false)
		<-tr.fired // b's question settles first
		<-tr.fired // a's bare call at the call wait
		if got := tr.list(); len(got) != 2 || got[0] != "마사몽 이거 알아?" || got[1] != "마사몽" {
			t.Fatalf("turns: %q", got)
		}
	})
}

// Fragments keep restarting the wait, but a turn is never held past the cap.
func TestMergerCapsTheWait(t *testing.T) {
	shortWindows(t)
	tr := &turns{}
	mg := &merger{fire: tr.fire}
	synctest.Test(t, func(t *testing.T) {
		tr.fired = make(chan struct{}, 8)
		start := time.Now()
		for i := 0; i < 20 && len(tr.fired) == 0; i++ {
			mg.add(msg("a", "조각"), false)
			time.Sleep(25 * time.Millisecond) // fake clock, not a wait: the next fragment arrives inside the settle window
		}
		<-tr.fired // the cap fired the turn
		if len(tr.at) == 0 {
			t.Fatal("no turn")
		}
		if d := tr.at[0].Sub(start); d > mergeMax {
			t.Fatalf("held %v, past the cap", d)
		}
	})
}

func TestBareCall(t *testing.T) {
	names := []string{"마사몽", "masamong"}
	for _, c := range []struct {
		content string
		bare    bool
	}{
		{"마사몽", true}, {"마사몽아", true}, {"야 마사몽~", true}, {"<@42> ?", true}, {"<@!42>", true}, {"Masamong!", true},
		{"마사몽 뭐해", false}, {"마사몽 내일 날씨 어때?", false}, {"<@42> 안녕", false}, {"오늘 덥다", false}, {"hey masamong", false},
	} {
		if got := bareCall(c.content, "42", names); got != c.bare {
			t.Errorf("bareCall(%q) = %v, want %v", c.content, got, c.bare)
		}
	}
}
