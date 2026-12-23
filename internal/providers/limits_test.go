package providers

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"masamong/internal/errclass"
)

// A copy with its own limits gives up the wait for a slot after gateWait, says that nothing was sent and
// does not try again. It shares the slots with the client it came from, which keeps its own limits.
func TestLimitsEndTheWaitForASlot(t *testing.T) {
	for name, gated := range map[string]*Client{
		"shared by the process": NewClient(time.Minute, nil).WithProviderGate("limits-test", "https://limits.test", Credential{}, 1),
		"the client's own":      NewClient(time.Minute, nil).WithGate(1),
	} {
		t.Run(name, func(t *testing.T) {
			var sent atomic.Int32
			gated.InProcess = true
			gated.HTTP.Transport = gateTransport(func(*http.Request) (*http.Response, error) {
				sent.Add(1)
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`))}, nil
			})
			hurried := gated.WithLimits(time.Second, 2, 30*time.Millisecond)
			if gated.HTTP.Timeout != time.Minute || gated.MaxRetries != 2 || gated.GateWait != 0 || hurried.HTTP.Timeout != time.Second {
				t.Fatal("the limits belong to the copy alone")
			}
			if err := gated.enter(context.Background()); err != nil { // another request takes the only slot
				t.Fatal(err)
			}
			hurried.Sleep = func(context.Context, time.Duration) error { t.Error("a busy gate was tried again"); return nil }
			_, err := hurried.Get(context.Background(), "https://limits.test", nil)
			var e *Error
			if !errors.As(err, &e) || e.Kind != "busy" || !e.NotSent || !errors.Is(err, ErrBusy) {
				t.Fatalf("a wait that ended is not the host's failure: %#v", err)
			}
			if !e.Retryable() || errclass.Of(err) != errclass.Timeout {
				t.Fatalf("it may work a moment later: retryable %v, class %q", e.Retryable(), errclass.Of(err))
			}
			hurried.Sleep = nil
			// the caller's own limit ends the wait as it always did
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
			defer cancel()
			if _, err := hurried.Get(ctx, "https://limits.test", nil); !errors.As(err, &e) || e.Kind == "busy" {
				t.Fatalf("the caller's deadline passed: %#v", err)
			}
			if sent.Load() != 0 {
				t.Fatalf("%d requests were sent past the gate", sent.Load())
			}
			gated.leave()
			if _, err := hurried.Get(context.Background(), "https://limits.test", nil); err != nil {
				t.Fatal("a free slot:", err)
			}
			if _, active := gated.GateState(); active != 0 || sent.Load() != 1 {
				t.Fatalf("%d slots taken, %d requests sent", active, sent.Load())
			}
		})
	}
}

// One attempt of the copy ends after its own timeout, however patient the client it came from is.
func TestLimitsEndAnAttempt(t *testing.T) {
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		<-r.Context().Done()
	}))
	defer srv.Close()
	started := time.Now()
	_, err := NewClient(time.Minute, nil).WithLimits(50*time.Millisecond, 0, 0).Get(context.Background(), srv.URL, nil)
	var e *Error
	if !errors.As(err, &e) || e.Kind != "timeout" || e.NotSent || e.Attempts != 1 || asked.Load() != 1 {
		t.Fatalf("%d requests, %#v", asked.Load(), err)
	}
	if took := time.Since(started); took > 10*time.Second {
		t.Fatalf("it took %s", took)
	}
}
