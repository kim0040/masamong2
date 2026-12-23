package application_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"masamong/internal/application"
	"masamong/internal/chat"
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
