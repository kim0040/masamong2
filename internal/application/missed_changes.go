package application

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"masamong/internal/errclass"
	"masamong/internal/memory/engine"
)

// What people edited or deleted while the bot was away. Discord does not say it afterwards, and the catch-up reads only
// what was posted since. So once after a gap, the last messages from before it are read again and compared with what is
// stored of them. A change of an older message is not seen (docs/wiki/보안과-개인정보.md).

// comparedMessages is how many messages from before a gap are compared: what one request returns.
const comparedMessages = 100

// DiscordHistoryBefore is implemented by a gateway that can read a channel's history backwards.
type DiscordHistoryBefore interface {
	// HistoryBefore returns the newest messages posted before beforeID, up to limit (any order), and fewer only when there
	// are no older ones.
	HistoryBefore(ctx context.Context, channelID, beforeID string, limit int) ([]HistoryMessage, error)
}

// applyMissedChanges makes the comparisons a channel owes (catchUpRoom.Owed), each with one request.
func (s *Service) applyMissedChanges(ctx context.Context, t catchUpTarget) {
	h, ok := s.Discord().(DiscordHistoryBefore)
	if !ok || !s.Store.IsSQLite() {
		return
	}
	s.catchUp.comparing.Lock()
	defer s.catchUp.comparing.Unlock()
	owed, began := s.owedComparisons(engine.RoomKey(t.guildID, t.channelID))
	for _, upTo := range owed {
		s.compareUpTo(ctx, h, t, upTo, began)
	}
}

// compareUpTo compares a channel's last messages up to this one with Discord's, and applies what was edited or deleted.
// Without an answer that says how things are now, or when a change could not be stored, the comparison is left to the next
// run. An answer that leaves a doubt changes nothing: a deletion by mistake could not be taken back.
func (s *Service) compareUpTo(ctx context.Context, h DiscordHistoryBefore, t catchUpTarget, upTo string, began int) {
	asked := time.Now()
	if live, _ := s.liveSince(asked); !live || ctx.Err() != nil {
		return // away again
	}
	room, name := engine.RoomKey(t.guildID, t.channelID), "…"+t.channelID[max(0, len(t.channelID)-4):]
	before, _ := strconv.ParseUint(upTo, 10, 64) // a number: see owe
	page, err := h.HistoryBefore(ctx, t.channelID, strconv.FormatUint(before+1, 10), comparedMessages)
	if live, _ := s.liveSince(asked); !live || ctx.Err() != nil {
		return
	}
	var found missedChanges
	if err == nil {
		found, err = s.findMissedChanges(ctx, room, page, upTo)
	}
	if err != nil {
		s.Log.Info("discord: what was edited or deleted while the bot was away could not be looked up in a channel", "channel", name, "class", string(errclass.Of(err)))
		return
	}
	switch {
	case found.doubt != "":
		s.Log.Warn("discord: a channel's history does not fit what is stored of it; no edit or deletion is taken from it",
			"channel", name, "why", found.doubt, "compared", found.compared, "missing", len(found.deleted), "edited", len(found.edited))
	case len(found.deleted)+len(found.edited) > 0:
		if !s.whileCurrent(room, began, func() {}) {
			return
		}
		// one call for all: each of them keeps the chat and the search of every room waiting until it is stored
		err := s.MessagesDeleted(t.guildID, t.channelID, found.deleted)
		for _, m := range found.edited {
			err = errors.Join(err, s.MessageEdited(t.guildID, t.channelID, m.ID, m.Content, m.EditedAt))
		}
		if err != nil {
			return
		}
		s.Log.Info("discord: messages were edited or deleted while the bot was away", "channel", name, "deleted", len(found.deleted), "edited", len(found.edited))
	}
	s.closeComparison(room, upTo, began, asked)
}

// missedChanges is what a comparison found. doubt says why nothing may be taken from it.
type missedChanges struct {
	deleted  []string
	edited   []HistoryMessage
	compared int
	doubt    string
}

// findMissedChanges compares the page that ends with the message upTo with what is stored of the room between the page's
// oldest message and upTo.
func (s *Service) findMissedChanges(ctx context.Context, room string, page []HistoryMessage, upTo string) (found missedChanges, err error) {
	if len(page) == 0 {
		found.doubt = "empty" // also what Discord answers a bot that may not read the history
		return found, nil
	}
	posted, oldest := map[string]HistoryMessage{}, upTo
	for _, m := range page {
		if m.Unreadable || m.ID == "" {
			found.doubt = "unreadable" // it may be one of those that seem to be gone
			return found, nil
		}
		if idLess(m.ID, oldest) {
			oldest = m.ID
		}
		posted[m.ID] = m
	}
	db := s.Store.Reader()
	if len(page) < comparedMessages {
		// Discord has nothing older. When something older is stored, the page is not all there is.
		var older bool
		if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM memory_observations WHERE room=? AND platform='discord' AND deleted_at=''
			AND native_message_id<>'' AND (LENGTH(native_message_id),native_message_id)<(LENGTH(?),?))`, room, oldest, oldest).Scan(&older); err != nil {
			return found, err
		}
		if older {
			found.doubt = "too short"
			return found, nil
		}
	}
	// The room is indexed by time, which is compared as text, and an archive can have been written in another time zone.
	about := func(id string, days int) string {
		return snowflakeTime(id).UTC().AddDate(0, 0, days).Format("2006-01-02T15:04:05")
	}
	rows, err := db.QueryContext(ctx, `SELECT o.native_message_id,o.content,o.edited_at,COALESCE(k.at,'') FROM memory_observations o
		LEFT JOIN message_kept_revisions k ON k.native_id=o.native_message_id
		WHERE o.room=? AND o.parsed_time BETWEEN ? AND ? AND o.platform='discord' AND o.deleted_at='' AND o.native_message_id<>''
		AND (LENGTH(o.native_message_id),o.native_message_id) BETWEEN (LENGTH(?),?) AND (LENGTH(?),?)
		ORDER BY LENGTH(o.native_message_id),o.native_message_id`, room, about(oldest, -2), about(upTo, 2), oldest, oldest, upTo, upTo)
	if err != nil {
		return found, err
	}
	defer rows.Close()
	newer := func(m HistoryMessage, than string) bool {
		at, _ := time.Parse(time.RFC3339Nano, than)
		return m.EditedAt.After(at)
	}
	emptied := 0
	for rows.Next() {
		var id, content, editedAt, keptAt string
		if err := rows.Scan(&id, &content, &editedAt, &keptAt); err != nil {
			return found, err
		}
		found.compared++
		m, there := posted[id]
		switch {
		case !there:
			found.deleted = append(found.deleted, id)
		case m.Bot || !newer(m, editedAt) || !newer(m, keptAt):
		case m.Content != strings.TrimSpace(content) && s.remembersMessage(m.AuthorID, id):
			found.edited = append(found.edited, m)
			if m.Content == "" {
				emptied++
			}
		}
	}
	if gone := len(found.deleted) + emptied; gone > 5 && gone*2 > found.compared {
		found.doubt = "too much is missing"
	}
	return found, rows.Err()
}
