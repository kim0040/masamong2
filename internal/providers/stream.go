package providers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Stream is what PostStream does with an answer the host writes piece by piece.
type Stream struct {
	// Read reads such an answer to its end. An error says that the answer broke off: the connection failed, or it
	// ended in the middle (io.ErrUnexpectedEOF). What the host itself said went wrong is no error of the
	// connection, so Read keeps that for its caller and returns nil.
	Read func(*StreamBody) error
	// Again is asked before a broken answer is requested once more: whatever Read passed on until then is void.
	// False when it can no longer be taken back; the call then ends with what broke the answer.
	Again func() bool
}

const (
	// streamQuiet is how long an answer that has begun may send nothing (Client.StreamQuiet).
	streamQuiet = 30 * time.Second
	// streamRest is how long a host may take to end its stream once the answer is complete.
	streamRest = 5 * time.Second
	// streamRoom is how much longer a stream may be than an answer in one piece (Client.MaxBody): every word comes in some
	// hundred bytes of its own, which are not kept.
	streamRoom = 8
)

var (
	errStreamQuiet = errors.New("the answer had begun, then nothing more came")
	errBodyLimit   = errors.New("body exceeds the size limit")
)

// StreamBody is the body of a streamed answer, within its size limit.
type StreamBody struct {
	body  io.Reader
	ctx   context.Context
	stop  context.CancelCauseFunc
	quiet time.Duration
	left  int64
	alarm *time.Timer // runs once the answer has begun
	over  bool        // the answer is complete
}

// Begun says that the answer proper has begun (its first text is there). From then on a host that sends nothing at all
// for a while (Client.StreamQuiet) has broken it off; before that a model may think for as long as the time limits
// of the call allow.
func (b *StreamBody) Begun() {
	if b.alarm == nil {
		b.alarm = time.AfterFunc(b.quiet, func() { b.stop(errStreamQuiet) })
	}
}

// Ended says that the answer is complete: only the count of its tokens and the mark of the end can still follow. A host
// that sends neither and keeps the connection open is not waited for longer than a moment; Read then returns io.EOF.
func (b *StreamBody) Ended() {
	if b.over {
		return
	}
	b.over, b.quiet = true, min(b.quiet, streamRest)
	b.Begun()
	b.alarm.Reset(b.quiet)
}

func (b *StreamBody) Read(p []byte) (int, error) {
	if b.left < 0 {
		return 0, errBodyLimit
	}
	if int64(len(p)) > b.left+1 {
		p = p[:b.left+1] // one byte more than allowed shows that there is more
	}
	n, err := b.body.Read(p)
	if b.left -= int64(n); b.left < 0 {
		return n - 1, errBodyLimit
	}
	if n > 0 && b.alarm != nil && !b.over {
		b.alarm.Reset(b.quiet)
	}
	if err != nil && err != io.EOF && b.ctx.Err() != nil {
		// the transport may report the caller's own reason for the end, which would read as a failed connection
		if err = b.ctx.Err(); errors.Is(context.Cause(b.ctx), errStreamQuiet) {
			if err = errStreamQuiet; b.over {
				err = io.EOF
			}
		}
	}
	return n, err
}

// PostStream is Post for an answer that is read while the host writes it: st.Read gets the body as it comes in. The
// limits, the slot (one for the whole answer), the redirects, the retries and the errors are Post's; an answer that
// has begun to come in is requested again only while st.Again allows it. An answer that is no stream of events (a host
// that ignored the wish, an error) is returned with its body, as Post returns it; a streamed one has none.
func (c *Client) PostStream(ctx context.Context, rawURL string, headers map[string]string, body []byte, contentType string, st Stream) (*Response, error) {
	return c.do(ctx, http.MethodPost, rawURL, headers, body, contentType, &st)
}

// isStream reports an answer in the server-sent events format. An error is read whole, whatever its type.
func isStream(resp *http.Response) bool {
	return resp.StatusCode >= 200 && resp.StatusCode < 300 &&
		strings.HasPrefix(strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Type"))), "text/event-stream")
}

// readStream runs st.Read over the body of one attempt, whose request runs under ctx and is ended by stop.
func (c *Client) readStream(ctx context.Context, stop context.CancelCauseFunc, body io.Reader, st *Stream) error {
	b := &StreamBody{body: body, ctx: ctx, stop: stop, quiet: c.StreamQuiet, left: c.MaxBody * streamRoom}
	if b.quiet <= 0 {
		b.quiet = streamQuiet
	}
	defer func() {
		if b.alarm != nil {
			b.alarm.Stop()
		}
	}()
	return st.Read(b)
}

// tooLarge is the error of an answer longer than limit.
func tooLarge(redacted string, attempt, status int, limit int64) *Error {
	return &Error{Kind: "too_large", URL: redacted, Attempts: attempt, Status: status, Err: fmt.Errorf("body exceeds %d bytes", limit)}
}
