package application_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"masamong/internal/application"
	"masamong/internal/clock"
	"masamong/internal/memory/corpus"
)

// storeOld stores a conversation of n full leaves (8 messages each) that ended 20 days ago, as a room holds it whose
// vectors were lost or never made.
func storeOld(t *testing.T, svc *application.Service, room string, n int) {
	t.Helper()
	eng, err := svc.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().Add(-20*24*time.Hour - time.Duration(n*8)*time.Minute)
	var batch []corpus.Observation
	for i := range n * 8 {
		batch = append(batch, corpus.Observation{ObservationID: fmt.Sprintf("%s#old%d", room, i), Platform: corpus.PlatformOfRoom(room), Collection: "t",
			SourceRoom: room, ActorLabel: "철수", ActorAccount: "u", Content: fmt.Sprintf("오래된 캠핑 이야기 %d", i),
			ParsedTime: start.Add(time.Duration(i) * time.Minute).UTC().Format(time.RFC3339), RecordKind: corpus.HumanText})
	}
	if _, err := eng.Store.InsertObservations(batch, nil); err != nil {
		t.Fatal(err)
	}
}

func attentionArgs(t *testing.T, svc *application.Service, key string) map[string]any {
	t.Helper()
	for _, a := range out(t, svc, "dashboard.overview", nil)["attention"].([]any) {
		if m := a.(map[string]any); m["key"] == key {
			args, _ := m["args"].(map[string]any)
			return args
		}
	}
	return nil
}

// doctorLine is what the doctor says about a reason, "" when it does not come up.
func doctorLine(t *testing.T, svc *application.Service, reason string) string {
	t.Helper()
	res := exec(svc, "runtime.doctor", nil)
	if !res.OK {
		t.Fatalf("%+v", res.Error)
	}
	for _, a := range res.Output["attention"].([]map[string]any) {
		if code, _, _ := strings.Cut(a["reason"].(string), ":"); code == reason {
			return a["reason_text"].(string)
		}
	}
	return ""
}

func reopened(t *testing.T, svc *application.Service) *application.Service {
	t.Helper()
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := application.ReopenForTest(svc, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = next.Close() })
	return next
}

// The background pass keeps up with the conversation, but a whole history that waits is the operator's decision: it is
// not paid for, not after a restart either, the dashboard says so, and preparing the room ends it.
func TestAnOldHistoryWaitsForTheOperator(t *testing.T) {
	t.Parallel()
	const room, older = "discord:g:history", 310
	f := &flakyEmbedder{}
	svc := embedSvc(t, t.TempDir(), f.server(t).URL)
	storeOld(t, svc, room, older)
	capture(t, svc, "history", 8) // one leaf

	svc.MemoryPassForTest(context.Background())
	if n := embedded(t, svc, room); n != 1 {
		t.Fatalf("the pass embedded %d leaves; only the new one was its own", n)
	}
	args := attentionArgs(t, svc, "memory_history_waits")
	if args == nil || args["n"] != float64(older+8*older) || args["rooms"] != float64(1) || args["usd"] != "0.01" {
		t.Fatalf("the dashboard does not say what waits: %v", args)
	}
	if got := doctorLine(t, svc, "memory_history_waits"); !strings.Contains(got, fmt.Sprint(older+8*older)) {
		t.Fatalf("the doctor does not say what waits: %q", got)
	}
	if q := svc.IndexQueueForTest(); len(q) != 0 {
		t.Fatalf("a room whose rest waits for a person is not looked at every ten minutes: %v", q)
	}

	svc = reopened(t, svc)
	capture(t, svc, "history2", 8)
	calls := f.calls.Load()
	storeOld(t, svc, "discord:g:history2", 1) // what an edit leaves behind is still finished
	svc.MemoryPassForTest(context.Background())
	if n := embedded(t, svc, "discord:g:history2"); n != 2 || embedded(t, svc, room) != 1 || f.calls.Load() == calls {
		t.Fatalf("after a restart: %d leaves in the small room, %d in the big one", n, embedded(t, svc, room))
	}
	if attentionArgs(t, svc, "memory_history_waits") == nil {
		t.Fatal("the restart forgot what waits")
	}

	if res := exec(svc, "memory.blocks.prepare", map[string]any{"source_room": room, "budget_usd": "1"}); !res.OK {
		t.Fatalf("%+v", res.Error)
	}
	if n := embedded(t, svc, room); n != older+1 {
		t.Fatalf("the operator's run embedded %d of %d leaves", n, older+1)
	}
	if args := attentionArgs(t, svc, "memory_history_waits"); args != nil {
		t.Fatalf("finished work still waits: %v", args)
	}
	if got := doctorLine(t, svc, "memory_history_waits"); got != "" {
		t.Fatalf("the doctor still reports finished work: %q", got)
	}
}

// A room whose block was deleted, or that the background pass no longer touches, has nothing to decide.
func TestNothingWaitsInARoomThatIsLeftAlone(t *testing.T) {
	t.Parallel()
	f := &flakyEmbedder{}
	svc := embedSvc(t, t.TempDir(), f.server(t).URL)
	for _, room := range []string{"discord:g:paused", "discord:g:deleted"} {
		storeOld(t, svc, room, 310)
	}
	svc.MemoryPassForTest(context.Background())
	if args := attentionArgs(t, svc, "memory_history_waits"); args == nil || args["rooms"] != float64(2) {
		t.Fatalf("%v", args)
	}
	if res := exec(svc, "memory.blocks.update", map[string]any{"source_room": "discord:g:paused", "auto_update": false}); !res.OK {
		t.Fatalf("%+v", res.Error)
	}
	if args := attentionArgs(t, svc, "memory_history_waits"); args == nil || args["rooms"] != float64(1) {
		t.Fatalf("a room without automatic updating still asks: %v", args)
	}
	if res := exec(svc, "memory.blocks.delete", map[string]any{"source_room": "discord:g:deleted", "confirm": "discord:g:deleted"}); !res.OK {
		t.Fatalf("%+v", res.Error)
	}
	if args := attentionArgs(t, svc, "memory_history_waits"); args != nil {
		t.Fatalf("a deleted room still asks: %v", args)
	}
}

// However often the background pass runs, 24 hours cost at most memory.index_budget_usd. A person's own run has its own
// amount, and the next day goes on by itself.
func TestTheBackgroundPassesOfADayShareOneAmount(t *testing.T) {
	t.Parallel()
	f := &flakyEmbedder{}
	f.expensive.Store(true) // $1 a call, the default amount
	svc := embedSvc(t, t.TempDir(), f.server(t).URL)
	capture(t, svc, "one", 8)
	svc.MemoryPassForTest(context.Background())
	if n := f.calls.Load(); n != 1 {
		t.Fatalf("the first pass made %d calls", n)
	}
	waitSpent(t, svc, 1)

	capture(t, svc, "two", 8)
	for range 2 {
		svc.MemoryPassForTest(context.Background())
		svc = reopened(t, svc)
	}
	if n := f.calls.Load(); n != 1 {
		t.Fatalf("the day's amount was used up, and the passes still made %d more calls", n-1)
	}
	if args := attentionArgs(t, svc, "memory_day_budget"); args == nil || args["budget"] != "1.00" {
		t.Fatalf("the operator is not told: %v", args)
	}

	if res := exec(svc, "memory.blocks.prepare", map[string]any{"source_room": "discord:g:two", "budget_usd": "5"}); !res.OK {
		t.Fatalf("%+v", res.Error)
	}
	if n := embedded(t, svc, "discord:g:two"); n != 1 {
		t.Fatalf("the operator's own run was held back: %d leaves", n)
	}

	f.expensive.Store(false)
	svc.Clock = clock.Fixed{T: time.Now().Add(25 * time.Hour)}
	svc.MemoryPassForTest(context.Background())
	if q := svc.IndexQueueForTest(); len(q) != 0 {
		t.Fatalf("the next day did not finish what was left: %v", q)
	}
	if args := attentionArgs(t, svc, "memory_day_budget"); args != nil {
		t.Fatalf("the next day still shows the used-up amount: %v", args)
	}
}

// waitSpent waits until the call ledger, which is written a moment later, holds the amount.
func waitSpent(t *testing.T, svc *application.Service, usd float64) {
	t.Helper()
	var got float64
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if err := svc.Store.DB.QueryRow(`SELECT COALESCE(SUM(cost_usd),0) FROM llm_calls`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got >= usd {
			return
		}
	}
	t.Fatalf("the ledger holds $%.2f, want $%.2f", got, usd)
}
