package openai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"masamong/internal/errclass"
	"masamong/internal/providers"
)

// A chat answer that is heard while the model writes it. With a listener (ChatRequest.Sink) the host is asked to stream:
// the listener hears each piece of the text, and the pieces are put together (stream_parts.go) to the body the host sends
// when it does not stream, which is then read by the same rules (ParseChat, ParseAnthropicChat). The caller gets the same
// ChatResult either way.
//
// As long as the listener can take back what it heard, a stream that breaks is a failed call like any other: it is asked
// for again, or a fallback is. Once a part has been passed on nobody is asked again, because a second answer would begin
// differently; the call returns what it has, with an error that is ErrBrokenOff.

// TextSink hears the text of an answer while the model writes it. Its methods are called by the goroutine that reads the
// answer and must not wait for anything.
type TextSink interface {
	// Text is the next piece of the answer. The model's thinking is not part of it.
	Text(piece string)
	// Void says that what was heard so far belongs to an answer that will not come: another one is asked for. False when
	// a part of it has been passed on and cannot be taken back.
	Void() bool
}

// ErrBrokenOff is an answer that stopped after a part of it had been passed on: the result holds what was received. It
// stands beside the cause, whose class it has.
var ErrBrokenOff = errors.New("the answer broke off after a part of it had been passed on")

type brokenOff struct{ cause error }

func (e *brokenOff) Error() string            { return ErrBrokenOff.Error() + ": " + e.cause.Error() }
func (e *brokenOff) Unwrap() []error          { return []error{ErrBrokenOff, e.cause} }
func (e *brokenOff) ErrClass() errclass.Class { return errclass.Of(e.cause) }

// streamable reports a request whose answer may be streamed: somebody listens, and it is neither a call in passing nor
// one that may be made only once, offers no tools and shows no pictures.
func (r ChatRequest) streamable() bool {
	return r.Sink != nil && !r.Quick && !r.Once && len(r.Tools) == 0 && !hasImages(r)
}

// streamed is one chat request somebody listens to. A nil one is a request nobody listens to.
type streamed struct {
	a     *Adapter
	req   ChatRequest
	parts answerParts
	came  bool // the host answers with a stream
	whole bool // the stream came to its end: the model or the host said that this was all
}

// listen prepares req for an answer that may be streamed; nil when it may not.
func (a *Adapter) listen(req ChatRequest) *streamed {
	if !req.streamable() {
		return nil
	}
	return &streamed{a: a, req: req}
}

// unless is st, or nil when the answer is not to be streamed after all.
func (s *streamed) unless(not bool) *streamed {
	if not {
		return nil
	}
	return s
}

// streamFields asks a chat-completions host for a stream. The use of tokens is in it only when asked for, but for
// OpenRouter, which always sends it.
func (a *Adapter) streamFields(p map[string]any, req ChatRequest, sh shape) {
	if !req.streamable() || sh.NoStream {
		return
	}
	p["stream"] = true
	if a.API != APIOpenRouter {
		p["stream_options"] = map[string]any{"include_usage": true}
	}
}

// post sends one written chat request, whose answer may be a stream when st is set.
func (a *Adapter) post(ctx context.Context, addr string, headers map[string]string, body []byte, st *streamed) (*providers.Response, error) {
	if st == nil {
		return a.Client.PostJSON(ctx, addr, headers, body)
	}
	return a.Client.PostStream(ctx, addr, headers, body, "application/json", providers.Stream{
		Read:  func(b *providers.StreamBody) error { return st.readFrom(b, b.Begun) },
		Again: st.again,
	})
}

// readFrom reads one stream to its end; begun is called with its first text. An error is the connection's. A stream that
// ends in order but in the middle of the answer is none (cutShort).
func (s *streamed) readFrom(r io.Reader, begun func()) error {
	s.parts, s.came = newParts(s.a.API), true
	err := readEvents(r, func(name string, data []byte) bool {
		text, done := s.parts.add(name, data)
		if text != "" {
			begun()
			s.req.Sink.Text(text)
		}
		return done
	})
	if s.whole = s.parts.ended(); s.whole {
		return nil // everything had been said when the connection failed
	}
	return err
}

// again takes back what was heard of an answer that broke off, so that another one can be asked for.
func (s *streamed) again() bool {
	if !s.req.Sink.Void() {
		return false
	}
	s.came = false
	return true
}

// streaming reports that the answer in hand came as a stream, whole or not.
func (s *streamed) streaming() bool { return s != nil && s.came }

// cutShort reports a stream that the host ended in order without saying why the model stopped.
func (s *streamed) cutShort() bool { return s.streaming() && !s.whole }

// parsed reads the pieces put together, by the rules for an answer in one piece. broke is what ended the stream early:
// the answer then holds what had come until there.
func (s *streamed) parsed(broke error) (ChatResult, error) {
	out, err := s.a.parseChat("application/json", s.parts.body())
	if failed := s.parts.failure(); failed != nil { // the host's own error, which came after whatever text there is
		_, err = s.a.parseChat("application/json", failed)
	}
	if broke != nil {
		err = broke
	}
	return out, err
}

// done is the outcome of a call somebody listened to. When it failed what was heard is void, and forgotten here too,
// unless a part has been passed on.
func (s *streamed) done(out ChatResult, err error) (ChatResult, error) {
	if !s.streaming() || err == nil {
		return out, err
	}
	if s.req.Sink.Void() {
		out.Content, out.Message = "", nil
		return out, err
	}
	return out, &brokenOff{cause: err}
}

// cutError is the error of an answer that ended in the middle, that of a connection which failed there.
func cutError(resp *providers.Response) error {
	return &providers.Error{Kind: "connection", Status: resp.Status, URL: resp.URL, Attempts: resp.Attempts, Err: io.ErrUnexpectedEOF}
}

// parseChat reads an answer in one piece, in the host family's format.
func (a *Adapter) parseChat(contentType string, body []byte) (ChatResult, error) {
	if a.API == APIAnthropic {
		return ParseAnthropicChat(contentType, body)
	}
	return ParseChat(contentType, body)
}

// parseMislabelled is parseChat for the answer to a request that asked for a stream: a host (or a proxy before it) may
// send one under another content type, and it then arrives here as one body.
func (a *Adapter) parseMislabelled(contentType string, body []byte) (ChatResult, error) {
	if !looksStreamed(body) {
		return a.parseChat(contentType, body)
	}
	st := &streamed{a: a, req: ChatRequest{Sink: nobody{}}}
	if err := st.readFrom(bytes.NewReader(body), func() {}); err != nil {
		return ChatResult{}, err
	}
	return st.parsed(nil)
}

type nobody struct{}

func (nobody) Text(string) {}
func (nobody) Void() bool  { return true }

func looksStreamed(body []byte) bool {
	for _, field := range []string{"data:", "event:", "id:", "retry:", ":"} {
		if bytes.HasPrefix(bytes.TrimSpace(body), []byte(field)) {
			return true
		}
	}
	return false
}

// readEvents hands each event of a server-sent event stream to event, by its name and its data, until event says that
// nothing more follows or the stream ends. A line may have any length, a data field several lines. An event the stream
// ended in counts when its data is complete. The data is valid only during the call.
func readEvents(r io.Reader, event func(name string, data []byte) (done bool)) error {
	br := bufio.NewReaderSize(r, 32<<10)
	name, data := "", []byte(nil)
	for first := true; ; first = false {
		line, err := br.ReadBytes('\n')
		if first {
			line = bytes.TrimPrefix(line, []byte("\ufeff"))
		}
		line = bytes.TrimSuffix(bytes.TrimSuffix(line, []byte("\n")), []byte("\r"))
		field, value, _ := bytes.Cut(line, []byte(":")) // a comment has no field name
		value = bytes.TrimPrefix(value, []byte(" "))
		switch string(field) {
		case "event":
			name = string(value)
		case "data":
			if len(data) > 0 {
				data = append(data, '\n')
			}
			data = append(data, value...)
		}
		switch {
		case err != nil:
			if len(data) > 0 && (json.Valid(data) || isDone(data)) && event(name, data) || err == io.EOF {
				return nil
			}
			return err
		case len(line) == 0: // the empty line that ends an event
			if len(data) > 0 && event(name, data) {
				return nil
			}
			name, data = "", data[:0]
		}
	}
}

// isDone reports the last event of a chat-completions stream.
func isDone(data []byte) bool { return strings.TrimSpace(string(data)) == "[DONE]" }
