package openai

import (
	"bytes"
	"cmp"
	"encoding/json"
	"maps"
	"strings"

	"masamong/internal/providers/decode"
)

// answerParts puts the pieces of a streamed answer together to the body the host would have sent in one piece. What it
// does not know (a new event, a host's own field) is left out.
type answerParts interface {
	// add takes one event and returns the text it adds to the answer. done: the host has said that nothing more follows.
	add(name string, data []byte) (text string, done bool)
	// ended reports whether it is known why the answer ended: the model said so, the host did, or it reported an error.
	ended() bool
	// body is the answer so far; failure is the error the host reported in the stream, as an answer of its own (nil: none).
	body() []byte
	failure() []byte
	// written is everything the model has written as far as it could be heard, its thinking included: that is paid for too.
	written() string
}

func newParts(api API) answerParts {
	if api == APIAnthropic {
		return &anthropicParts{at: map[int]*anthropicBlock{}, usage: map[string]json.RawMessage{}}
	}
	return &chatParts{}
}

// chatParts are the chunks of a chat-completions stream. Tool calls are not put together: a request that offers tools is
// never streamed.
type chatParts struct {
	model, upstream, usage, failed json.RawMessage
	finish                         string
	text, thought                  strings.Builder
	deltas                         bool // the text comes in deltas: a message beside or after them repeats it
	done                           bool
}

func (p *chatParts) add(name string, data []byte) (string, bool) {
	if isDone(data) {
		p.done = true
		return "", true
	}
	var chunk struct {
		Model    json.RawMessage `json:"model"`
		Provider json.RawMessage `json:"provider"`
		Usage    json.RawMessage `json:"usage"`
		Error    json.RawMessage `json:"error"`
		Choices  json.RawMessage `json:"choices"`
	}
	if json.Unmarshal(data, &chunk) != nil {
		return "", false // no piece of an answer (a host's own sign of life)
	}
	keep(&p.model, chunk.Model)
	keep(&p.upstream, chunk.Provider)
	keep(&p.usage, chunk.Usage) // the last one is the answer's: a host may count along in every chunk
	if name == "error" && !says(chunk.Error) {
		chunk.Error = bytes.Clone(data)
	}
	if keep(&p.failed, chunk.Error) {
		return "", true
	}
	var choices []struct {
		Index   int             `json:"index"`
		Delta   json.RawMessage `json:"delta"`
		Message json.RawMessage `json:"message"`
		Finish  json.RawMessage `json:"finish_reason"`
		Error   json.RawMessage `json:"error"`
	}
	_ = json.Unmarshal(chunk.Choices, &choices)
	added := ""
	for _, c := range choices {
		if c.Index != 0 {
			continue
		}
		piece, delta := c.Delta, says(c.Delta)
		if !delta && !p.deltas {
			piece = c.Message // some hosts call the piece by the name it has in a whole answer
		}
		var m struct {
			Content json.RawMessage `json:"content"`
			// the model's thinking, under the name one host or another gives it
			Reasoning json.RawMessage `json:"reasoning"`
			Thinking  json.RawMessage `json:"reasoning_content"`
		}
		_ = json.Unmarshal(piece, &m)
		text := contentText(m.Content)
		added += text
		p.deltas = p.deltas || delta && text != ""
		p.thought.WriteString(cmp.Or(decode.Str(m.Reasoning), decode.Str(m.Thinking)))
		p.finish = cmp.Or(decode.Str(c.Finish), p.finish)
		keep(&p.failed, c.Error)
	}
	p.text.WriteString(added)
	return added, p.failed != nil
}

func (p *chatParts) ended() bool { return p.done || p.finish != "" || p.failed != nil }

func (p *chatParts) body() []byte {
	out := map[string]any{"choices": []any{map[string]any{"finish_reason": p.finish,
		"message": map[string]any{"role": "assistant", "content": p.text.String()}}}}
	for key, raw := range map[string]json.RawMessage{"model": p.model, "provider": p.upstream, "usage": p.usage} {
		if raw != nil {
			out[key] = raw
		}
	}
	b, _ := json.Marshal(out)
	return b
}

func (p *chatParts) failure() []byte { return failureBody(p.failed) }

func (p *chatParts) written() string { return p.thought.String() + p.text.String() }

// anthropicParts are the events of a Messages stream.
type anthropicParts struct {
	model  json.RawMessage
	blocks []*anthropicBlock       // in the order they began
	at     map[int]*anthropicBlock // by their index in the stream
	usage  map[string]json.RawMessage
	stop   string
	failed json.RawMessage
	done   bool
}

// anthropicBlock is one content block: how it began, and what was added to its fields since.
type anthropicBlock struct {
	start map[string]json.RawMessage
	added map[string]*strings.Builder
}

func (b *anthropicBlock) add(field, piece string) {
	if b.added[field] == nil {
		b.added[field] = &strings.Builder{}
		b.added[field].WriteString(decode.Str(b.start[field]))
	}
	b.added[field].WriteString(piece)
}

func (p *anthropicParts) add(name string, data []byte) (string, bool) {
	var ev struct {
		Type    string                     `json:"type"`
		Message json.RawMessage            `json:"message"`
		Index   int                        `json:"index"`
		Block   map[string]json.RawMessage `json:"content_block"`
		Delta   struct {
			Type      string `json:"type"`
			Text      string `json:"text"`
			Thinking  string `json:"thinking"`
			Signature string `json:"signature"`
			Partial   string `json:"partial_json"`
			Stop      string `json:"stop_reason"`
		} `json:"delta"`
		Usage map[string]json.RawMessage `json:"usage"`
		Error json.RawMessage            `json:"error"`
	}
	if json.Unmarshal(data, &ev) != nil {
		return "", false
	}
	p.count(ev.Usage)
	switch cmp.Or(ev.Type, name) {
	case "message_start":
		var m struct {
			Model json.RawMessage            `json:"model"`
			Usage map[string]json.RawMessage `json:"usage"`
		}
		_ = json.Unmarshal(ev.Message, &m)
		keep(&p.model, m.Model)
		delete(m.Usage, "output_tokens") // no count of the answer, whose first word is still to come; not every host sends one later
		p.count(m.Usage)
	case "content_block_start":
		p.begin(ev.Index, ev.Block)
		if decode.Str(ev.Block["type"]) == "text" {
			return decode.Str(ev.Block["text"]), false
		}
	case "content_block_delta":
		switch ev.Delta.Type {
		case "text_delta":
			p.block(ev.Index, "text").add("text", ev.Delta.Text)
			return ev.Delta.Text, false
		case "thinking_delta":
			p.block(ev.Index, "thinking").add("thinking", ev.Delta.Thinking)
		case "signature_delta":
			p.block(ev.Index, "thinking").add("signature", ev.Delta.Signature)
		case "input_json_delta":
			p.block(ev.Index, "tool_use").add("input", ev.Delta.Partial)
		}
	case "message_delta":
		p.stop = cmp.Or(ev.Delta.Stop, p.stop)
	case "message_stop":
		p.done = true
		return "", true
	case "error":
		if !keep(&p.failed, ev.Error) {
			p.failed = bytes.Clone(data)
		}
		return "", true
	}
	return "", false
}

func (p *anthropicParts) begin(index int, start map[string]json.RawMessage) *anthropicBlock {
	b := &anthropicBlock{start: start, added: map[string]*strings.Builder{}}
	p.blocks, p.at[index] = append(p.blocks, b), b
	return b
}

// block is the one a delta adds to; a host that never announced it begins one with the delta.
func (p *anthropicParts) block(index int, kind string) *anthropicBlock {
	if b := p.at[index]; b != nil {
		return b
	}
	return p.begin(index, map[string]json.RawMessage{"type": quoted(kind)})
}

// count takes the use of tokens an event reports. The counts only grow, but a host may send a zero or a null for one it
// has reported before.
func (p *anthropicParts) count(usage map[string]json.RawMessage) {
	for key, raw := range usage {
		if !says(raw) {
			continue
		}
		n, isNumber := decode.Number(raw)
		if old, had := decode.Number(p.usage[key]); isNumber && had && old > n {
			continue
		}
		p.usage[key] = raw
	}
}

func (p *anthropicParts) ended() bool { return p.done || p.stop != "" || p.failed != nil }

func (p *anthropicParts) body() []byte {
	content := make([]any, len(p.blocks))
	for i, b := range p.blocks {
		block := map[string]json.RawMessage{}
		maps.Copy(block, b.start)
		for field, text := range b.added {
			if block[field] = quoted(text.String()); field == "input" { // the one field that is JSON, not text
				if block[field] = json.RawMessage(text.String()); !json.Valid(block[field]) {
					block[field] = json.RawMessage(`{}`)
				}
			}
		}
		content[i] = block
	}
	out := map[string]any{"type": "message", "role": "assistant", "content": content, "usage": p.usage, "stop_reason": p.stop}
	if p.model != nil {
		out["model"] = p.model
	}
	b, _ := json.Marshal(out)
	return b
}

func (p *anthropicParts) failure() []byte { return failureBody(p.failed) }

func (p *anthropicParts) written() string {
	var all strings.Builder
	for _, b := range p.blocks {
		for _, field := range []string{"thinking", "text", "input"} {
			if text := b.added[field]; text != nil {
				all.WriteString(text.String())
			} else {
				all.WriteString(decode.Str(b.start[field])) // nothing followed what the block began with
			}
		}
	}
	return all.String()
}

// says reports a field with something in it.
func says(raw json.RawMessage) bool {
	switch strings.TrimSpace(string(raw)) {
	case "", "null", "false", "{}", "[]", `""`:
		return false
	}
	return true
}

// keep replaces *field by raw when raw says something, and reports whether it did.
func keep(field *json.RawMessage, raw json.RawMessage) bool {
	if !says(raw) {
		return false
	}
	*field = raw
	return true
}

// failureBody is the error a host reported in a stream, as the answer it is when nothing is streamed.
func failureBody(failed json.RawMessage) []byte {
	if failed == nil {
		return nil
	}
	b, _ := json.Marshal(map[string]any{"type": "error", "error": failed})
	return b
}

func quoted(s string) json.RawMessage {
	b, _ := json.Marshal(s)
	return b
}
