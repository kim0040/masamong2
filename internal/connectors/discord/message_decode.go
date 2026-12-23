package discord

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"sync"

	"github.com/bwmarrin/discordgo"

	"masamong/internal/crash"
)

// DiscordGo refuses a whole message when it carries a component of a type it does not know (Discord adds
// types now and then), also when the component sits on the message it replies to or on one it forwards. The
// bot does not read the components of other people's messages, so such a message is read once more without
// those it cannot decode instead of being lost. Its own messages keep theirs: the bot sends them back when it
// changes the buttons under a reply.

// quoteDepth is how far a message is followed into the messages it quotes. Discord nests one level.
const quoteDepth = 4

// readMessage reads one message as Discord sent it, without the components DiscordGo cannot decode;
// nil = it cannot be read at all. The log names the component type or the kind of fault, never
// anything of the message.
func (g *Gateway) readMessage(raw []byte) *discordgo.Message {
	m := &discordgo.Message{}
	err := json.Unmarshal(raw, m)
	if err == nil {
		return m
	}
	var left []json.RawMessage
	if bare, bareErr := withoutComponents(raw, quoteDepth, &left); bareErr == nil && len(left) > 0 {
		m = &discordgo.Message{}
		first := err
		if err = json.Unmarshal(bare, m); err == nil {
			const text = "discord: message decoded without its components"
			types := unknownComponentTypes(left)
			for _, t := range types {
				g.noteDecode(text, "component_type", strconv.Itoa(t))
			}
			if len(types) == 0 {
				g.noteDecode(text, "fault", decodeFault(first))
			}
			return m
		}
	}
	g.noteDecode("discord: message could not be decoded", "fault", decodeFault(err))
	return nil
}

// withoutComponents drops the lists of components DiscordGo cannot decode from a message, from the messages it
// quotes and from the ones it forwards, and adds what it dropped to left.
func withoutComponents(raw []byte, depth int, left *[]json.RawMessage) (json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return raw, err // null stays null
	}
	if c, ok := fields["components"]; ok && !readableComponents(c) {
		*left = append(*left, c)
		delete(fields, "components")
	}
	if quoted, ok := fields["referenced_message"]; ok && depth > 0 {
		bare, err := withoutComponents(quoted, depth-1, left)
		if err != nil {
			return nil, err
		}
		fields["referenced_message"] = bare
	}
	if list, ok := fields["message_snapshots"]; ok && depth > 0 {
		var snapshots []map[string]json.RawMessage
		if err := json.Unmarshal(list, &snapshots); err != nil {
			return nil, err
		}
		for _, snapshot := range snapshots {
			forwarded, ok := snapshot["message"]
			if !ok {
				continue
			}
			bare, err := withoutComponents(forwarded, depth-1, left)
			if err != nil {
				return nil, err
			}
			snapshot["message"] = bare
		}
		bare, err := json.Marshal(snapshots)
		if err != nil {
			return nil, err
		}
		fields["message_snapshots"] = bare
	}
	return json.Marshal(fields)
}

// readableComponents reports whether DiscordGo can decode a message's list of components.
func readableComponents(list json.RawMessage) bool {
	raw, err := json.Marshal(map[string]json.RawMessage{"components": list})
	return err == nil && json.Unmarshal(raw, &discordgo.Message{}) == nil
}

// unknownComponentTypes lists the component types in these lists of components that DiscordGo cannot decode.
func unknownComponentTypes(lists []json.RawMessage) []int {
	found := map[int]bool{}
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case []any:
			for _, e := range x {
				walk(e)
			}
		case map[string]any:
			if n, ok := x["type"].(float64); ok {
				found[int(n)] = true
			}
			for _, e := range x {
				walk(e)
			}
		}
	}
	for _, raw := range lists {
		var v any
		if json.Unmarshal(raw, &v) == nil {
			walk(v)
		}
	}
	var out []int
	for t := range found {
		if _, err := discordgo.MessageComponentFromJSON([]byte(`{"type":` + strconv.Itoa(t) + `}`)); err != nil {
			out = append(out, t)
		}
	}
	slices.Sort(out)
	return out
}

// fetchMessage asks Discord for one message and reads it with readMessage. It comes with the message it answers,
// which can be anyone's.
func (g *Gateway) fetchMessage(ctx context.Context, s *discordgo.Session, channelID, messageID string) (*discordgo.Message, error) {
	body, err := s.RequestWithBucketID(http.MethodGet, discordgo.EndpointChannelMessage(channelID, messageID), nil,
		discordgo.EndpointChannelMessage(channelID, ""), discordgo.WithContext(ctx))
	if err != nil {
		return nil, err
	}
	m := g.readMessage(body)
	if m == nil {
		return nil, errors.New("discord: the message could not be decoded")
	}
	return m, nil
}

// editMessage changes one of the bot's messages. Discord answers with the message, and that DiscordGo cannot
// decode it does not undo the edit.
func editMessage(ctx context.Context, s *discordgo.Session, edit *discordgo.MessageEdit) error {
	_, err := s.ChannelMessageEditComplex(edit, discordgo.WithContext(ctx))
	if errors.Is(err, discordgo.ErrJSONUnmarshal) {
		return nil
	}
	return err
}

// decodeNotes counts the messages read without their components, or not at all, by cause.
type decodeNotes struct {
	mu   sync.Mutex
	seen map[string]int
}

func (n *decodeNotes) count(cause string) int {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.seen == nil {
		n.seen = map[string]int{}
	}
	n.seen[cause]++
	return n.seen[cause]
}

// noteDecode warns once per cause, because a card of an unknown type can be posted many times a day; later
// ones are counted at the debug level.
func (g *Gateway) noteDecode(text, key, value string) {
	if n := g.decodes.count(text + key + value); n > 1 {
		g.log.Debug(text, key, value, "times", n)
		return
	}
	g.log.Warn(text, key, value)
}

// decodeFault names what was wrong with a message: the field, or else only the kind of error, because the
// text of an error can quote the value.
func decodeFault(err error) string {
	var field *json.UnmarshalTypeError
	if errors.As(err, &field) && field.Field != "" {
		return "field " + field.Field
	}
	return fmt.Sprintf("%T", err)
}

// undecodedMessage reports whether e is a message event DiscordGo could not decode. It hands the message
// handlers an empty message then, which they drop.
func undecodedMessage(e *discordgo.Event) bool {
	if e == nil {
		return false
	}
	switch m := e.Struct.(type) {
	case *discordgo.MessageCreate:
		return m.Message == nil || m.ID == ""
	case *discordgo.MessageUpdate:
		return m.Message == nil || m.ID == ""
	}
	return false
}

// onUndecodedMessage hands a message event DiscordGo could not decode to its handler, read by readMessage.
func (g *Gateway) onUndecodedMessage(s *discordgo.Session, e *discordgo.Event) {
	defer crash.Recover(g.log, "discord undecoded message")
	m := g.readMessage(e.RawData)
	if m == nil || m.ID == "" {
		return
	}
	switch e.Struct.(type) {
	case *discordgo.MessageCreate:
		g.onMessage(s, &discordgo.MessageCreate{Message: m})
	case *discordgo.MessageUpdate:
		g.onMessageUpdate(s, &discordgo.MessageUpdate{Message: m})
	}
}
