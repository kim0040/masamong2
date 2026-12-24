package providers

import (
	"bufio"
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

// eventServer answers every request with an event stream written by send, which may flush after each piece.
func eventServer(t *testing.T, send func(n int32, w http.ResponseWriter, r *http.Request, flush func(string))) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		send(n.Add(1), w, r, func(s string) {
			_, _ = io.WriteString(w, s)
			w.(http.Flusher).Flush()
		})
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

func streamClient() *Client {
	c := NewClient(20*time.Second, nil)
	c.Sleep = noSleep
	return c
}

// hangUp breaks the connection in the middle of an answer, as a host or a proxy that dies does.
func hangUp(w http.ResponseWriter) {
	conn, _, err := w.(http.Hijacker).Hijack()
	if err == nil {
		_ = conn.Close()
	}
}

func post(ctx context.Context, c *Client, url string, st Stream) (*Response, error) {
	return c.PostStream(ctx, url, nil, []byte(`{}`), "application/json", st)
}

func TestAStreamIsReadWhileItIsWritten(t *testing.T) {
	t.Parallel()
	read := make(chan struct{})
	srv, _ := eventServer(t, func(_ int32, _ http.ResponseWriter, r *http.Request, flush func(string)) {
		flush("one\n")
		select {
		case <-read: // the second line is written only once the first has been read
			flush("two\n")
		case <-r.Context().Done():
		}
	})
	c := streamClient().WithGate(1)
	var got []string
	resp, err := post(context.Background(), c, srv.URL, Stream{Read: func(b *StreamBody) error {
		sc := bufio.NewScanner(b)
		for sc.Scan() {
			if got = append(got, sc.Text()); len(got) == 1 {
				if _, held := c.GateState(); held != 1 {
					t.Errorf("%d slots held while the answer comes in", held)
				}
				close(read)
			}
		}
		return sc.Err()
	}, Again: func() bool { t.Error("nothing broke"); return false }})
	if err != nil || strings.Join(got, "+") != "one+two" {
		t.Fatalf("%v %q", err, got)
	}
	if resp.Status != 200 || resp.Attempts != 1 || len(resp.Body) != 0 {
		t.Fatalf("%+v", resp)
	}
	if _, held := c.GateState(); held != 0 {
		t.Fatalf("%d slots still held", held)
	}
}

// A broken answer is asked for again only as long as nothing of it was handed on.
func TestABrokenStreamIsAskedForAgainOnlyWhileNothingWasHandedOn(t *testing.T) {
	t.Parallel()
	for _, handedOn := range []bool{false, true} {
		srv, n := eventServer(t, func(n int32, w http.ResponseWriter, _ *http.Request, flush func(string)) {
			flush("part")
			if n == 1 {
				hangUp(w)
				return
			}
			flush(" and rest")
		})
		got, asked := "", 0
		resp, err := post(context.Background(), streamClient(), srv.URL, Stream{
			Read: func(b *StreamBody) error {
				raw, err := io.ReadAll(b)
				got = string(raw)
				return err
			},
			Again: func() bool { asked++; return !handedOn },
		})
		if asked != 1 {
			t.Errorf("handed on %v: asked %d times whether the text can be forgotten", handedOn, asked)
		}
		if !handedOn {
			if err != nil || got != "part and rest" || resp.Attempts != 2 {
				t.Errorf("asked again: %v %q %+v", err, got, resp)
			}
			continue
		}
		var pe *Error
		if !errors.As(err, &pe) || pe.Kind != "connection" || pe.Attempts != 1 || pe.NotSent || n.Load() != 1 || got != "part" {
			t.Errorf("must end with what broke it: %v, %d requests, %q", err, n.Load(), got)
		}
	}
}

// Read may find that an answer ended in the middle although the connection ended in order.
func TestAStreamThatEndsInTheMiddleIsABrokenOne(t *testing.T) {
	t.Parallel()
	srv, n := eventServer(t, func(_ int32, _ http.ResponseWriter, _ *http.Request, flush func(string)) { flush("half") })
	c := streamClient()
	_, err := post(context.Background(), c, srv.URL, Stream{
		Read: func(b *StreamBody) error {
			if _, err := io.ReadAll(b); err != nil {
				return err
			}
			return io.ErrUnexpectedEOF
		},
		Again: func() bool { return true },
	})
	if errclass.Of(err) != errclass.Network || int(n.Load()) != c.MaxRetries+1 {
		t.Fatalf("%v after %d requests", err, n.Load())
	}
}

// Only an answer that has begun may not fall silent: before its first text a model may think for as long as
// the time limits of the call allow.
func TestAStreamMayNotFallSilentOnceItHasBegun(t *testing.T) {
	t.Parallel()
	const quiet = 60 * time.Millisecond
	srv, n := eventServer(t, func(_ int32, _ http.ResponseWriter, r *http.Request, flush func(string)) {
		flush("thinking")
		time.Sleep(4 * quiet)
		flush("text")
		<-r.Context().Done() // and then nothing any more
	})
	c := streamClient()
	c.StreamQuiet = quiet
	got := ""
	began := time.Now()
	_, err := post(context.Background(), c, srv.URL, Stream{
		Read: func(b *StreamBody) error {
			buf := make([]byte, 64)
			for {
				k, err := b.Read(buf)
				if got += string(buf[:k]); strings.HasSuffix(got, "text") {
					b.Begun()
				}
				if err != nil {
					return err
				}
			}
		},
		Again: func() bool { return false },
	})
	if errclass.Of(err) != errclass.Timeout || got != "thinkingtext" || n.Load() != 1 {
		t.Fatalf("%v after %q", err, got)
	}
	if !errors.Is(err, errStreamQuiet) {
		t.Errorf("ended by something else than the silence: %v", errors.Unwrap(err))
	}
	if took := time.Since(began); took > 10*time.Second {
		t.Fatalf("noticed after %s", took)
	}
}

// A host may leave the connection open after the whole answer, with signs of life or without. That is its end, soon.
func TestAStreamThatIsCompleteIsNotWaitedFor(t *testing.T) {
	t.Parallel()
	for name, life := range map[string]string{"silent": "", "signs of life": ":\n"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			const quiet = 300 * time.Millisecond
			srv, n := eventServer(t, func(_ int32, _ http.ResponseWriter, r *http.Request, flush func(string)) {
				flush("all of it")
				for r.Context().Err() == nil {
					flush(life)
					time.Sleep(quiet / 10)
				}
			})
			c := streamClient()
			c.StreamQuiet = quiet
			got := ""
			_, err := post(context.Background(), c, srv.URL, Stream{
				Read: func(b *StreamBody) error {
					buf := make([]byte, 64)
					for {
						k, err := b.Read(buf)
						if got += string(buf[:k]); strings.HasPrefix(got, "all of it") {
							b.Ended()
						}
						if err == io.EOF {
							return nil
						} else if err != nil {
							return err
						}
					}
				},
				Again: func() bool { return false },
			})
			if err != nil || !strings.HasPrefix(got, "all of it") || n.Load() != 1 {
				t.Fatalf("%v after %q", err, got)
			}
		})
	}
}

// Text that keeps coming keeps the answer alive, however long all of it takes.
func TestAStreamThatKeepsWritingIsNotSilent(t *testing.T) {
	t.Parallel()
	const quiet = 400 * time.Millisecond
	srv, _ := eventServer(t, func(_ int32, _ http.ResponseWriter, _ *http.Request, flush func(string)) {
		for range 12 {
			flush(".")
			time.Sleep(quiet / 8)
		}
	})
	c := streamClient()
	c.StreamQuiet = quiet
	got := 0
	_, err := post(context.Background(), c, srv.URL, Stream{
		Read: func(b *StreamBody) error {
			b.Begun()
			raw, err := io.ReadAll(b)
			got = len(raw)
			return err
		},
		Again: func() bool { return false },
	})
	if err != nil || got != 12 {
		t.Fatalf("%v after %d pieces", err, got)
	}
}

// Whoever pays by the token wants the host to stop at once: a cancelled call closes its connection.
func TestACancelledStreamClosesItsConnection(t *testing.T) {
	t.Parallel()
	gone := make(chan struct{})
	srv, n := eventServer(t, func(_ int32, _ http.ResponseWriter, r *http.Request, flush func(string)) {
		flush("text")
		<-r.Context().Done()
		close(gone)
	})
	// with a reason of the caller's own, as a turn that a person stopped has one
	ctx, stop := context.WithCancelCause(context.Background())
	cancel := func() { stop(errors.New("the person said stop")) }
	defer cancel()
	_, err := post(ctx, streamClient(), srv.URL, Stream{
		Read: func(b *StreamBody) error {
			buf := make([]byte, 8)
			for {
				k, err := b.Read(buf)
				if k > 0 {
					cancel()
				}
				if err != nil {
					return err
				}
			}
		},
		Again: func() bool { t.Error("a cancelled call is not asked for again"); return true },
	})
	var pe *Error
	if !errors.As(err, &pe) || pe.Kind != "cancelled" || errclass.Of(err) != errclass.Canceled || n.Load() != 1 {
		t.Fatalf("%v", err)
	}
	select {
	case <-gone:
	case <-time.After(10 * time.Second):
		t.Fatal("the host still has the connection")
	}
}

// Whatever is not a stream is read as Post reads it: refusals, retries with their waits, and a host that answers
// in one piece although it was asked to stream.
func TestAnAnswerThatIsNoStreamIsReadAsByPost(t *testing.T) {
	t.Parallel()
	never := Stream{Read: func(*StreamBody) error { t.Error("read as a stream"); return nil }, Again: func() bool { return true }}
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		case r.URL.Path == "/refused":
			w.Header().Set("Content-Type", "text/event-stream") // an error keeps its body whatever its type says
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":"no"}`))
		case n.Add(1) < 3:
			w.WriteHeader(503)
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":"late"}`))
		}
	}))
	defer srv.Close()
	c := streamClient()
	if resp, err := post(context.Background(), c, srv.URL+"/json", never); err != nil || string(resp.Body) != `{"ok":true}` {
		t.Errorf("%v %+v", err, resp)
	}
	resp, err := post(context.Background(), c, srv.URL+"/refused", never)
	var pe *Error
	if !errors.As(err, &pe) || pe.Status != 400 || resp == nil || string(resp.Body) != `{"error":"no"}` {
		t.Errorf("%v %+v", err, resp)
	}
	if resp, err := post(context.Background(), c, srv.URL+"/busy", never); err != nil || resp.Attempts != 3 || string(resp.Body) != `{"ok":"late"}` {
		t.Errorf("%v %+v", err, resp)
	}
}

func TestAStreamHasTheSizeLimit(t *testing.T) {
	t.Parallel()
	srv, n := eventServer(t, func(_ int32, _ http.ResponseWriter, _ *http.Request, flush func(string)) {
		flush(strings.Repeat("x", 40))
		flush(strings.Repeat("x", 40))
	})
	c := streamClient()
	for limit, fits := range map[int64]bool{80/streamRoom - 1: false, 80 / streamRoom: true} {
		c.MaxBody = limit
		n.Store(0)
		_, err := post(context.Background(), c, srv.URL, Stream{
			Read:  func(b *StreamBody) error { _, err := io.Copy(io.Discard, b); return err },
			Again: func() bool { t.Error("a larger answer does not fit the next time either"); return true },
		})
		var pe *Error
		if fits && err != nil || !fits && (!errors.As(err, &pe) || pe.Kind != "too_large") || n.Load() != 1 {
			t.Errorf("limit %d: %v after %d requests", limit, err, n.Load())
		}
	}
}

func TestAStreamKeepsTheOfflineRule(t *testing.T) {
	t.Setenv("MASAMONG_OFFLINE", "1")
	_, err := post(context.Background(), streamClient(), "https://example.test/v1", Stream{
		Read: func(*StreamBody) error { t.Error("sent"); return nil }, Again: func() bool { return true }})
	if !errors.Is(err, ErrOffline) {
		t.Fatalf("%v", err)
	}
}

func TestAPanicWhileReadingAStreamGivesTheSlotBack(t *testing.T) {
	t.Parallel()
	srv, _ := eventServer(t, func(_ int32, _ http.ResponseWriter, _ *http.Request, flush func(string)) { flush("x") })
	c := streamClient().WithGate(1)
	func() {
		defer func() {
			if recover() == nil {
				t.Error("expected panic")
			}
		}()
		_, _ = post(context.Background(), c, srv.URL, Stream{Read: func(*StreamBody) error { panic("test read panic") }, Again: func() bool { return true }})
	}()
	if _, held := c.GateState(); held != 0 {
		t.Fatalf("leaked %d gate slots", held)
	}
}
