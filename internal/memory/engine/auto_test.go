package engine

import (
	"context"
	"fmt"
	"math"
	"testing"
	"time"

	"masamong/internal/memory/corpus"
)

const twoWeeks = 14 * 24 * time.Hour

// seedLeaves stores one conversation of n full leaves (8 messages each, a minute apart) that ended ago before now.
func seedLeaves(t *testing.T, e *Engine, room string, first, n int, ago time.Duration) {
	t.Helper()
	total := n * 8
	start := time.Now().Add(-ago).Add(-time.Duration(total) * time.Minute)
	batch := make([]corpus.Observation, 0, total)
	for i := range total {
		id := first*8 + i
		batch = append(batch, obs(room, id, []string{"철수", "영희"}[i%2], fmt.Sprintf("%d번째 캠핑 이야기", id), start.Add(time.Duration(i)*time.Minute)))
	}
	if _, err := e.Store.InsertObservations(batch, nil); err != nil {
		t.Fatal(err)
	}
}

func autoPass(t *testing.T, e *Engine, opts IndexOptions) IndexReport {
	t.Helper()
	if opts.Auto == nil {
		opts.Auto = &AutoLimits{}
	}
	opts.Auto.Since = time.Now().Add(-twoWeeks)
	rep, err := e.IndexRooms(context.Background(), opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func personPass(t *testing.T, e *Engine, opts IndexOptions) IndexReport {
	t.Helper()
	rep, err := e.IndexRooms(context.Background(), opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

const (
	bigRoom   = "discord:1:20"
	smallRoom = "discord:1:21"
)

// A whole history that waits (an import, a changed recipe or embedding space, a defect) is never paid for by a pass
// nobody started: the pass keeps up with the new conversation, says what waits and what it would cost, and a person
// starts the rest.
func TestAnAutomaticPassLeavesAHistoryToAPerson(t *testing.T) {
	e, fp := messageEngine(t)
	e.Settings.Summaries = true
	older := maxOlderLeaves + 10
	seedLeaves(t, e, bigRoom, 0, older, 20*24*time.Hour)
	seedLeaves(t, e, bigRoom, older, 2, 24*time.Hour)
	seedLeaves(t, e, smallRoom, 0, 5, 20*24*time.Hour) // what an edit of an old message leaves behind
	seedLeaves(t, e, smallRoom, 5, 1, 24*time.Hour)
	both := []string{bigRoom, smallRoom}

	rep := autoPass(t, e, IndexOptions{Rooms: both, BudgetUSD: 1})
	if rep.LeafVectors != 8 || rep.Summaries != 8 || rep.MessageVectors != 64 || rep.StoppedBy != "" || fp.chatCalls.Load() != 8 {
		t.Fatalf("the pass did not finish exactly the new conversation and the small room: %+v, %d summaries asked", rep, fp.chatCalls.Load())
	}
	held := rep.Held[bigRoom]
	if len(rep.Held) != 1 || held.Leaves != older || held.Messages != 8*older || held.USD <= 0 {
		t.Fatalf("what waits for a person: %+v", rep.Held)
	}
	// the price it names is the one the person sees before starting the work
	dry := personPass(t, e, IndexOptions{Rooms: []string{bigRoom}, DryRun: true})
	if math.Abs(dry.Estimate.TotalUSD-held.USD) > 1e-9 {
		t.Fatalf("the waiting work is priced at $%.6f, its preparation at $%.6f", held.USD, dry.Estimate.TotalUSD)
	}
	// it waits for as long as it takes, pass after pass
	embeds := fp.embedCalls.Load()
	if again := autoPass(t, e, IndexOptions{Rooms: both, BudgetUSD: 1}); again.Held[bigRoom] != held || again.SpentUSD != 0 || fp.embedCalls.Load() != embeds {
		t.Fatalf("a later pass: %+v", again)
	}

	if rep := personPass(t, e, IndexOptions{Rooms: []string{bigRoom}, BudgetUSD: 1}); rep.LeafVectors != older || rep.Summaries != older || rep.MessageVectors != 8*older || rep.Held != nil {
		t.Fatalf("a person's run did not finish the history: %+v", rep)
	}
	if rep := autoPass(t, e, IndexOptions{Rooms: both, BudgetUSD: 1}); rep.Held != nil || rep.Pending != 0 {
		t.Fatalf("finished work still waits: %+v", rep)
	}
}

// Vectors and summaries that vanish as a whole, whatever the reason, are not made again unasked, however often the
// pass runs. Before this rule every pass paid for one more memory.index_budget_usd of them, every ten minutes.
func TestAnInvalidatedHistoryIsNotMadeAgainUnasked(t *testing.T) {
	e, fp := messageEngine(t)
	e.Settings.Summaries = true
	n := maxOlderLeaves + 60
	seedLeaves(t, e, bigRoom, 0, n, 20*24*time.Hour)
	personPass(t, e, IndexOptions{BudgetUSD: 1})
	for _, q := range []string{`UPDATE memory_leaves SET leaf_vec=NULL, summary_vec=NULL, summary=''`, `DELETE FROM memory_message_vectors`, `DELETE FROM memory_embed_cache`} {
		if _, err := e.Store.DB.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	embeds, chats := fp.embedCalls.Load(), fp.chatCalls.Load()
	for range 3 {
		if rep := autoPass(t, e, IndexOptions{Rooms: []string{bigRoom}, BudgetUSD: 1}); rep.Held[bigRoom].Leaves != n || rep.SpentUSD != 0 {
			t.Fatalf("%+v", rep)
		}
	}
	if fp.embedCalls.Load() != embeds || fp.chatCalls.Load() != chats {
		t.Fatalf("an invalidated history was paid for again: %d embedding and %d summary calls", fp.embedCalls.Load()-embeds, fp.chatCalls.Load()-chats)
	}
}

// A deletion moves every later cut of its conversation. That is a lot of older work, but a person made it, so nobody
// else has to start it.
func TestWhatPeopleChangedIsFinishedUnasked(t *testing.T) {
	e, _ := newEngine(t, true)
	n := maxOlderLeaves + 10
	seedLeaves(t, e, bigRoom, 0, n, 20*24*time.Hour)
	personPass(t, e, IndexOptions{BudgetUSD: 1})
	if _, err := e.DeleteObservations(context.Background(), []string{bigRoom + "#0"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	rep := autoPass(t, e, IndexOptions{Rooms: []string{bigRoom}, BudgetUSD: 1})
	if rep.Held != nil || rep.StoppedBy != "" || rep.LeafVectors <= maxOlderLeaves || rep.Summaries != rep.LeafVectors {
		t.Fatalf("the room of a deleted message was not finished: %+v", rep)
	}
}

// All automatic passes of a period share one amount. At its end a pass still does what is free: it cuts the new
// conversation and takes vectors that are already stored.
func TestAutomaticPassesShareOneAmount(t *testing.T) {
	e, fp := newEngine(t, false)
	seedLeaves(t, e, bigRoom, 0, 2, 24*time.Hour)
	personPass(t, e, IndexOptions{BudgetUSD: 1})
	other := e.Models
	other.Embed = "other-embed"
	personPass(t, successor(e, other), IndexOptions{BudgetUSD: 1})
	back := successor(e, e.Models) // the first model again: its vectors were kept
	seedLeaves(t, back, bigRoom, 2, 1, 2*time.Hour)
	calls := fp.embedCalls.Load()

	rep := autoPass(t, back, IndexOptions{Rooms: []string{bigRoom}, BudgetUSD: 1, Auto: &AutoLimits{SpentUSD: 1}})
	if rep.StoppedBy != "budget" || rep.SpentUSD != 0 || rep.LeafVectors != 0 || rep.FromCache != 2 || fp.embedCalls.Load() != calls {
		t.Fatalf("a pass with nothing left to spend: %+v, %d calls", rep, fp.embedCalls.Load()-calls)
	}
	rep = autoPass(t, back, IndexOptions{Rooms: []string{bigRoom}, BudgetUSD: 1, Auto: &AutoLimits{SpentUSD: 0.5}})
	if rep.StoppedBy != "" || rep.LeafVectors != 1 || rep.SpentUSD <= 0 || rep.SpentUSD > 0.001 {
		t.Fatalf("a pass reports its own cost, not the period's: %+v", rep)
	}
}
