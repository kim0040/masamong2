package application_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"masamong/internal/application"
	"masamong/internal/chat"
	"masamong/internal/testutil"
)

// longWait is under the time a turn's search may wait for the index (5 s): a turn that takes this long waited.
const longWait = 4 * time.Second

// startedAgain is a service on data whose index is not loaded yet, as right after a start.
func startedAgain(t *testing.T, plan string) (*application.Service, *warmProvider) {
	t.Helper()
	dir := t.TempDir()
	before, f := warmSvcAt(t, dir, plan)
	if err := before.Close(); err != nil {
		t.Fatal(err)
	}
	svc := embedSvc(t, dir, "")
	svc.SetEnvForTest(t, "FAKE_OR_KEY", "k")
	eng, err := svc.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	if eng.Index() != nil {
		t.Fatal("the index is loaded already")
	}
	return svc, f
}

type turnEnd struct {
	res  chat.Result
	err  error
	took time.Duration
}

func turnInBackground(ctx context.Context, svc *application.Service, f *warmProvider, msg string) <-chan turnEnd {
	f.message.Store(&msg)
	done := make(chan turnEnd, 1)
	go func() {
		started := time.Now()
		res, err := svc.ChatTurn(ctx, application.ChatInput{GuildID: "g", ChannelID: "c", Message: msg, Speaker: "영희", SpeakerID: "u1"})
		done <- turnEnd{res, err, time.Since(started)}
	}()
	return done
}

// Most turns search no memory: right after a start they do not wait for the index to load.
func TestTurnWithoutMemorySearchDoesNotWaitForTheIndex(t *testing.T) {
	t.Parallel()
	svc, f := startedAgain(t, warmNone)
	release := svc.HoldIndexLoadForTest(t)
	defer release()
	if end := <-turnInBackground(context.Background(), svc, f, "그냥 인사"); end.err != nil || end.res.Answer == "" || end.took > longWait {
		t.Fatalf("answer %q, error %v after %v", end.res.Answer, end.err, end.took)
	}
	if eng, err := svc.MemoryEngine(); err != nil || eng.Index() != nil {
		t.Fatalf("the turn loaded the index itself (error %v)", err)
	}
}

// A turn that searches memory waits for the index that is loading and has its memories.
func TestTurnThatSearchesMemoryWaitsForTheIndex(t *testing.T) {
	t.Parallel()
	svc, f := startedAgain(t, warmSearch)
	release := svc.HoldIndexLoadForTest(t)
	done := turnInBackground(context.Background(), svc, f, "캠핑 얘기 뭐였지")
	select {
	case end := <-done:
		release()
		t.Fatalf("the turn did not wait: %q %v", end.res.RagState, end.err)
	case <-time.After(300 * time.Millisecond):
	}
	release()
	if end := <-done; end.err != nil || end.res.RagState != "candidates" || len(end.res.Hits) == 0 {
		t.Fatalf("state %q, %d hits, error %v", end.res.RagState, len(end.res.Hits), end.err)
	}
}

// The turn itself starts the load when nobody else has.
func TestTurnStartsTheIndexLoad(t *testing.T) {
	t.Parallel()
	svc, f := startedAgain(t, warmSearch)
	if end := <-turnInBackground(context.Background(), svc, f, "캠핑 얘기 뭐였지"); end.err != nil || end.res.RagState != "candidates" {
		t.Fatalf("state %q, error %v", end.res.RagState, end.err)
	}
}

// Stopping a reply frees it from the wait at once.
func TestStoppingATurnEndsItsWaitForTheIndex(t *testing.T) {
	t.Parallel()
	svc, f := startedAgain(t, warmSearch)
	release := svc.HoldIndexLoadForTest(t)
	defer release()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	time.AfterFunc(300*time.Millisecond, cancel)
	if end := <-turnInBackground(ctx, svc, f, "캠핑 얘기 뭐였지"); !errors.Is(end.err, context.Canceled) || end.took > longWait {
		t.Fatalf("error %v after %v", end.err, end.took)
	}
}

// The backup of a new version's first start copies the whole database, and the first index load reads all of it: the
// load waits for the copy, whoever asks for the memory first. Until then a turn answers as it does while the index
// loads, but it does not wait, and a search says that the memory is not ready.
func TestTheFirstIndexLoadWaitsForTheUpgradeCopy(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	before, f := warmSvcAt(t, dir, warmSearch)
	out(t, before, "lab.review", map[string]any{"question": "캠핑 얘기 뭐였지", "answer": "가평", "verdict": "good", "channel_key": "g:c",
		"meta": map[string]any{"doc_ids": []any{"leaf-1"}}})
	capture(t, before, "d", 9)
	if err := before.Close(); err != nil {
		t.Fatal(err)
	}
	svc, err := application.OpenWithOptionsForTest(t, dir, application.OpenOptionsForTest{Env: map[string]string{"FAKE_OR_KEY": "k"}, Version: "0.3.0", Daemon: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	eng, err := svc.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}

	end := <-turnInBackground(context.Background(), svc, f, "캠핑 얘기 뭐였지")
	if end.err != nil || end.res.Answer == "" || end.res.Retrieve["error"] != "index_not_ready" || end.took > longWait {
		t.Errorf("a turn before the copy: %q %v, retrieval %v, after %v", end.res.Answer, end.err, end.res.Retrieve, end.took)
	}
	where := map[string]any{"guild_id": "g", "channel_id": "c", "query": "캠핑"}
	for name, in := range map[string]map[string]any{"memory.search": where, "eval.run": {"modes": []any{"hybrid"}}} {
		if r := exec(svc, name, in); r.OK || r.Error.MessageKey != "memory.upgrade_copy" {
			t.Errorf("%s before the copy: %+v %+v", name, r.Output, r.Error)
		}
	}
	if found := out(t, svc, "events.timeline", where); found["count"].(float64) != 9 {
		t.Errorf("the timeline does not find the messages by their words: %v", found)
	}
	out(t, svc, "memory.blocks.delete", map[string]any{"source_room": "discord:g:d", "confirm": "discord:g:d"})
	time.Sleep(300 * time.Millisecond)
	if eng.Index() != nil {
		t.Error("the index was loaded before the copy was made")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go svc.RunMemoryWorker(ctx)
	go svc.RunScheduler(ctx)
	testutil.WaitFor(t, 20*time.Second, "the index after the copy", func() bool { return eng.Index() != nil })
	if end := <-turnInBackground(ctx, svc, f, "캠핑 얘기 뭐였지"); end.err != nil || end.res.RagState != "candidates" {
		t.Errorf("a turn after the copy: state %q, %v", end.res.RagState, end.err)
	}
	if r := exec(svc, "memory.search", where); !r.OK {
		t.Errorf("a search after the copy: %+v", r.Error)
	}
}

// A backup that fails lets the load go on, as it does with the other work that waits for it.
func TestTheFirstIndexLoadDoesNotWaitForAFailedUpgradeCopy(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	before, _ := warmSvcAt(t, dir, warmSearch)
	if err := before.Close(); err != nil {
		t.Fatal(err)
	}
	// a file where the folder of the backups belongs: no copy can be made
	if err := os.WriteFile(filepath.Join(dir, "backups"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	svc, err := application.OpenWithOptionsForTest(t, dir, application.OpenOptionsForTest{Env: map[string]string{"FAKE_OR_KEY": "k"}, Version: "0.3.0", Daemon: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	where := map[string]any{"guild_id": "g", "channel_id": "c", "query": "캠핑"}
	if r := exec(svc, "memory.search", where); r.OK || r.Error.MessageKey != "memory.upgrade_copy" {
		t.Fatalf("before the try: %+v %+v", r.Output, r.Error)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go svc.RunScheduler(ctx) // and no memory worker: the search itself loads the index
	testutil.WaitFor(t, 20*time.Second, "the search after the failed try", func() bool { return exec(svc, "memory.search", where).OK })
}
