package application

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"masamong/internal/action"
	"masamong/internal/errcode"
	"masamong/internal/memory/engine"
	"masamong/internal/memory/store"
)

// An edit or a deletion the database does not hold yet (store.WaitingChanges): until it does, what is stored still says
// the old words. A turn or a view that could show them waits a moment for an ordinary change to be applied, and is
// refused while one stays; every other room goes on as ever. Here is what each of them can show.

// turnReads reports whether a chat turn in this channel can show such words: from its own conversation and lines, or
// from the rooms its memory is read in (a thread and its channel, attached blocks).
func (s *Service) turnReads(guildID, channelID string) func(store.Affected) bool {
	return func(a store.Affected) bool {
		if a.Turns(channelID) {
			return true // before the policy and the rooms, which can need a database that is busy with this very change
		}
		if s.channelPolicy(guildID, channelID).MemoryUse == "off" {
			return false
		}
		rooms := s.channelRooms(guildID, channelID)
		return len(rooms) > 0 && a.Rooms(rooms...)
	}
}

// turnRefused reports whether a change the database refused holds this channel's turns back: waiting for it, or for a
// place in the channel, would not help.
func (s *Service) turnRefused(ctx context.Context, in ChatInput) bool {
	return s.Store != nil && store.LookAtChanges(ctx, s.Store, s.turnReads(in.GuildID, in.ChannelID)) == store.ChangesRefused
}

// errTurnHeldBack is ErrChatBusy for a turn that a change held back before it read anything.
var errTurnHeldBack = errors.New("chat: a changed message is not in the database yet")

// noteHeldBack records a turn that a waiting change held back since started, so the turn log says why somebody got no
// answer. It keeps no words, and nobody waits for it: the database may be what is busy.
func (s *Service) noteHeldBack(in ChatInput, started time.Time) {
	if in.ChannelID == "" {
		return
	}
	t := TurnRecord{ID: newID("turn_"), GuildID: in.GuildID, ChannelID: in.ChannelID, SpeakerID: in.SpeakerID, Outcome: "limited",
		LatencyMS: int(time.Since(started).Milliseconds()), Lab: in.DryRun, Fragments: in.Fragments, Trigger: turnTrigger(in),
		Body: map[string]any{"message_id": in.MessageID, "held_back": true}}
	s.ownedGo("held back turn", func(context.Context) { s.recordTurn(t) })
}

// awaitTurnChanges lets a turn go on once no change waits that touches what it reads, else it is errTurnHeldBack. left
// is what remains of the time the turn may wait for changes in all (store.ChangeWait).
func (s *Service) awaitTurnChanges(ctx context.Context, in ChatInput, left *time.Duration) error {
	if s.Store == nil {
		return nil
	}
	started, waited := time.Now(), in.step("change_wait")
	ok := store.AwaitChanges(ctx, s.Store, *left, s.turnReads(in.GuildID, in.ChannelID))
	waited()
	*left = max(0, *left-time.Since(started))
	switch {
	case ok:
		return nil
	case ctx.Err() != nil:
		return ctx.Err()
	}
	return errTurnHeldBack
}

// changeBarrier holds an Action back while a change waits that touches what the Action shows or copies; nil lets it
// through. It is asked for every Action, so the usual case costs one look at an empty directory.
func (s *Service) changeBarrier(ctx context.Context, req action.Request) *action.Result {
	if s.Store == nil || !s.Store.HasPendingEvents("source-change") {
		return nil
	}
	reads := s.actionReads(ctx, req)
	if reads == nil || store.AwaitChanges(ctx, s.Store, store.ChangeWait, reads) {
		return nil
	}
	if req.Action == "turns.list" && strVal(inputMap(req), "channel_id", "") == "" {
		return nil // the list of all rooms leaves out the turns a change touches, and says so (turnsAction)
	}
	res := s.changeWaits(req)
	return &res
}

// changeWaits is the refusal of an Action that a waiting change holds back.
func (s *Service) changeWaits(req action.Request) action.Result {
	key := "error.change_waiting_console"
	switch {
	case req.Action == "backup.create":
		key = "error.change_waiting_backup"
	case req.Invoker != nil && req.Invoker.UserID != "":
		key = "error.change_waiting"
	}
	res := action.Fail(req, errcode.ChangePending, key, s.msg(req, key), nil)
	res.Error.Retryable = true
	return res
}

// actionReads reports what of the stored messages an Action shows, copies or works on; nil when that is nothing. An
// Action of these groups that is not named here counts as one that may show any room.
func (s *Service) actionReads(ctx context.Context, req action.Request) func(store.Affected) bool {
	switch group, rest, _ := strings.Cut(req.Action, "."); group {
	case "messages", "memory", "chat", "trace", "turns", "lab", "eval", "summaries", "backup", "events":
	case "room":
		if !strings.HasPrefix(rest, "style.") {
			return nil // a tool of the operator's own can have such a name
		}
	default:
		return nil
	}
	in := inputMap(req)
	guild, channel := strVal(in, "guild_id", ""), strVal(in, "channel_id", "")
	rooms := func(rooms ...string) func(store.Affected) bool { // none = any room
		return func(a store.Affected) bool { return a.Rooms(rooms...) }
	}
	switch req.Action {
	case "memory.blocks.list", "memory.blocks.show", "memory.blocks.update", "memory.blocks.delete", "memory.backfill",
		"turns.mark", "turns.marks", "memory.changes.retry":
		return nil // names, counts and settings
	case "memory.mine.forget", "memory.person.hide", "memory.episodes.forget":
		return nil // they only take something away
	case "backup.list", "backup.verify", "backup.restoreDryRun", "backup.restore", "backup.delete":
		// The changes that wait lie beside the database, not in it: they stay where they are when a backup takes its
		// place, and are applied to it at the next start. A new backup (backup.create) would hold the old words with
		// nothing that says they are to go, and a later restore would bring them back.
		return nil
	case "messages.search", "memory.search", "events.timeline":
		wanted := strSlice(in, "rooms")
		if channel != "" {
			wanted = append(wanted, s.channelRooms(guild, channel)...)
		}
		return rooms(wanted...)
	case "memory.reindex", "memory.summaries.rewrite":
		return rooms(strSlice(in, "rooms")...)
	case "memory.blocks.prepare", "memory.episodes.extract":
		if block, ok := s.resolveBlockRoom(in); ok && block.SourceRoom != "" {
			return rooms(block.SourceRoom)
		}
	case "memory.state.show":
		return rooms(engine.RoomKey(guild, channel))
	case "room.style.show", "room.style.build", "room.style.preview", "room.style.decide":
		// a version is made of the room's own messages and quotes them; approving one puts its words to use, in place of
		// the version used until then
		return rooms(engine.RoomKey(guild, channel))
	case "summaries.channel":
		if req.Invoker != nil && req.Invoker.ChannelID != "" {
			guild, channel = req.Invoker.GuildID, req.Invoker.ChannelID
		}
		return rooms(engine.RoomKey(guild, channel))
	case "memory.episodes.list":
		switch room := strVal(in, "room", ""); {
		case room != "":
			return rooms(room)
		case channel != "":
			return rooms(channel)
		case guild != "":
			return func(a store.Affected) bool { return a.Guild(guild) }
		}
	case "memory.episodes.show":
		return s.roomOfRow(ctx, `SELECT room FROM channel_episode WHERE id=?`, strVal(in, "id", strVal(in, "episode_id", "")))
	case "memory.review":
		return s.roomOfRow(ctx, `SELECT room FROM memory_leaves WHERE leaf_id=?`, strVal(in, "leaf_id", ""))
	case "memory.mine.show":
		if req.Invoker != nil && req.Invoker.UserID != "" && req.Invoker.GuildID != "" {
			guild = req.Invoker.GuildID
		}
		return func(a store.Affected) bool { return a.Guild(guild) }
	case "memory.people.backfill", "memory.people.backfill.review":
		if guild != "" {
			return func(a store.Affected) bool { return a.Guild(guild) }
		}
	case "chat.respond":
		return s.turnReads(strVal(in, "guild_id", "0"), channel)
	case "turns.list":
		return func(a store.Affected) bool {
			return channel == "" && a.Anywhere() || channel != "" && s.affectedRecords(ctx, a).channel(channel)
		}
	case "turns.get":
		return func(a store.Affected) bool {
			var channel string
			err := s.Store.Reader().QueryRowContext(ctx, `SELECT channel_id FROM turn_log WHERE id=?`, strVal(in, "id", "")).Scan(&channel)
			if errors.Is(err, sql.ErrNoRows) {
				return false
			}
			return err != nil || s.affectedRecords(ctx, a).channel(channel)
		}
	}
	return rooms()
}

// roomOfRow reads the room of one stored row, for an Action that names the row. No such row shows nothing.
func (s *Service) roomOfRow(ctx context.Context, query, id string) func(store.Affected) bool {
	return func(a store.Affected) bool {
		var room string
		err := s.Store.Reader().QueryRowContext(ctx, query, id).Scan(&room)
		if errors.Is(err, sql.ErrNoRows) {
			return false
		}
		return err != nil || a.Rooms(room)
	}
}

// turnRecords is where the console's turn history keeps words of changed messages.
type turnRecords struct {
	affected store.Affected
	all      bool // not known: everywhere
	channels map[string]bool
}

func (r turnRecords) channel(id string) bool {
	return r.all || r.affected.Turns(id) || r.channels[id]
}

// affectedRecords finds the turns that answered one of the messages or read one, wherever they were held. A turn that
// does not say what it read (evidence_index.go) counts as one that did.
func (s *Service) affectedRecords(ctx context.Context, a store.Affected) turnRecords {
	r := turnRecords{affected: a, channels: map[string]bool{}}
	if !a.Anywhere() {
		return r
	}
	everywhere := turnRecords{all: true}
	sources, known := a.Sources()
	raw, err := json.Marshal(sources)
	if !known || err != nil {
		return everywhere
	}
	// from the messages to the turns, not through every turn there is; the last part has an index of its own
	// (idx_turn_log_evidence), which needs its condition written as it is there
	rows, err := s.Store.Reader().QueryContext(ctx, `SELECT t.channel_id FROM json_each(?) j
			CROSS JOIN evidence_sources s ON s.source_id=j.value
			CROSS JOIN evidence_links l ON l.source=s.id
			CROSS JOIN evidence_holders h ON h.id=l.holder
			CROSS JOIN turn_log t ON t.id=h.holder_id
			WHERE h.holder_kind IN (?,?)
		UNION SELECT channel_id FROM turn_log WHERE evidence_state<>1`, string(raw), holderTurnEvidence, holderTurnMessage)
	if err != nil {
		return everywhere
	}
	defer rows.Close()
	for rows.Next() {
		var channel string
		if rows.Scan(&channel) != nil {
			return everywhere
		}
		r.channels[channel] = true
	}
	if rows.Err() != nil {
		return everywhere
	}
	return r
}
