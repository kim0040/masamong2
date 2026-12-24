package application

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"masamong/internal/action"
	"masamong/internal/errclass"
	"masamong/internal/errcode"
	"masamong/internal/features/privacy"
	"masamong/internal/memory/engine"
	"masamong/internal/memory/store"
)

// Catching up on Discord messages posted while the bot was away (docs/wiki/보류-중인-결정 #7). Live
// capture only sees messages while connected; after a restart or a new gateway session the gap is read
// back from the Discord API, per channel that captures, from the channel's mark on (backfill_marks.go: the
// newest message stored when the bot went away) — at most memory.backfill_days back. A channel never
// captured before is not read (that would be importing its history, which is the operator's decision), and
// neither is a time in which its capture was off. Caught-up messages are stored, never answered.

// HistoryMessage is one message read back from a channel's history.
type HistoryMessage struct {
	ID, AuthorID, AuthorName, Content string
	At                                time.Time
	EditedAt                          time.Time // its author's last edit; zero when there is none
	Bot                               bool
	Unreadable                        bool // the connector could not decode it: only its ID is known
}

// DiscordHistory is implemented by a gateway that can read channel history.
type DiscordHistory interface {
	// History returns up to limit messages posted after afterID (any order), and fewer only when there are no
	// more. A channel Discord no longer has is ErrChannelGone.
	History(ctx context.Context, channelID, afterID string, limit int) ([]HistoryMessage, error)
}

// ErrChannelGone means Discord no longer has the channel.
var ErrChannelGone = errors.New("discord: the channel no longer exists")

// catchUpRetries are the pauses after which a channel whose run failed is read again. What is still missing
// after the last one is read at the next connection.
var catchUpRetries = []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute}

// backfillPages is how many 100-message pages one channel's catch-up may read (memory.backfill_max_messages).
func (s *Service) backfillPages() int {
	return max(1, (s.Doc().Memory.BackfillMax()+99)/100)
}

// BackfillChannel is one channel's catch-up result.
type BackfillChannel struct {
	GuildID   string `json:"guild_id"`
	ChannelID string `json:"channel_id"`
	Read      int    `json:"read"`
	Stored    int    `json:"stored"`
	Skipped   string `json:"skipped,omitempty"` // never_captured | no_history | error text
	Truncated bool   `json:"truncated,omitempty"`
	// Unreadable counts the messages the connector could not decode (HistoryMessage.Unreadable)
	Unreadable int `json:"unreadable,omitempty"`
}

// BackfillReport is one catch-up run.
type BackfillReport struct {
	At       string            `json:"at"`
	Trigger  string            `json:"trigger"` // connect | manual
	Days     int               `json:"days"`
	Channels []BackfillChannel `json:"channels"`
	Stored   int               `json:"stored"`
	ran      bool              // false when the run was refused before it began
}

// discordEpoch is Discord's snowflake epoch (2015-01-01T00:00:00Z) in milliseconds.
const discordEpoch = 1420070400000

// snowflakeAt is the smallest message ID Discord could assign at t.
func snowflakeAt(t time.Time) string {
	ms := t.UnixMilli() - discordEpoch
	if ms < 0 {
		ms = 0
	}
	return strconv.FormatUint(uint64(ms)<<22, 10)
}

// idLess orders snowflakes as numbers (they are decimal strings without leading zeros).
func idLess(a, b string) bool {
	if len(a) != len(b) {
		return len(a) < len(b)
	}
	return a < b
}

// laterID returns the larger of two snowflakes.
func laterID(a, b string) string {
	if idLess(a, b) {
		return b
	}
	return a
}

// capturingChannels are the configured channels whose messages are stored (instance and channel on).
func (s *Service) capturingChannels() [][2]string {
	doc := s.Doc()
	if !doc.Memory.Capture {
		return nil
	}
	var out [][2]string
	for g, gs := range doc.Guilds {
		for c := range gs.Channels {
			if s.roomCapturesNow(g, c) { // a configured thread follows its parent's capture off too
				out = append(out, [2]string{g, c})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i][0]+":"+out[i][1] < out[j][0]+":"+out[j][1] })
	return out
}

// catchUpTarget is a channel to read, in at most pages requests.
type catchUpTarget struct {
	guildID, channelID string
	pages              int
}

// Backfill catches up on the capturing channels (all of them, or the one given). trigger is "connect"
// or "manual".
func (s *Service) Backfill(ctx context.Context, trigger, guildID, channelID string) (BackfillReport, error) {
	var targets []catchUpTarget
	if channelID != "" {
		targets = []catchUpTarget{{guildID: guildID, channelID: channelID, pages: s.backfillPages()}}
	} else {
		targets = s.catchUpTargets()
	}
	rep, _, err := s.catchUpOn(ctx, trigger, targets)
	if rep.ran {
		s.keepBackfillReport(rep, rep.Stored)
	}
	return rep, err
}

// catchUpTargets is every capturing channel, with a full run's pages.
func (s *Service) catchUpTargets() []catchUpTarget {
	var out []catchUpTarget
	pages := s.backfillPages()
	for _, t := range s.capturingChannels() {
		out = append(out, catchUpTarget{guildID: t[0], channelID: t[1], pages: pages})
	}
	return out
}

// keepBackfillReport is what the console shows of the last run; stored is what this pass added to memory.
func (s *Service) keepBackfillReport(rep BackfillReport, stored int) {
	_ = s.kvSet("backfill:last", rep)
	if stored > 0 {
		s.emit("memory", "backfill", map[string]any{"stored": stored})
	}
}

// catchUpOn reads the targets one after another. failed are those that stopped early, with the pages they may still
// take: a gap costs no more requests than one run may make, however often it is tried again.
func (s *Service) catchUpOn(ctx context.Context, trigger string, targets []catchUpTarget) (rep BackfillReport, failed []catchUpTarget, err error) {
	doc := s.Doc()
	window := doc.Memory.Backfill()
	rep = BackfillReport{At: s.Clock.Now().UTC().Format(time.RFC3339), Trigger: trigger, Days: int(window / (24 * time.Hour)), Channels: []BackfillChannel{}}
	if window == 0 {
		return rep, nil, errors.New("memory.backfill_days is off")
	}
	if !doc.Discord.MessageContent {
		return rep, nil, errors.New("reading message text needs the message content intent (discord.message_content)")
	}
	h, ok := s.Discord().(DiscordHistory)
	if s.Discord() == nil || !ok || !s.Discord().Connected() {
		return rep, nil, errors.New("discord is not connected")
	}
	eng, err := s.MemoryEngine()
	if err != nil {
		return rep, nil, err
	}
	s.catchUp.mu.Lock() // also waits for the marks of the loss this run follows
	err = s.noteCaptureLocked(ctx)
	s.catchUp.mu.Unlock()
	if err != nil {
		return rep, nil, err // without knowing which channels were off, their messages from then could be read
	}
	rep.ran = true
	cutoff := snowflakeAt(s.Clock.Now().Add(-window))
	for _, t := range targets {
		if ctx.Err() != nil {
			break
		}
		if !s.roomCapturesNow(t.guildID, t.channelID) {
			// checked again here for a named room: a thread under a channel with capture off is never read
			rep.Channels = append(rep.Channels, BackfillChannel{GuildID: t.guildID, ChannelID: t.channelID, Skipped: "capture_off"})
			continue
		}
		ch, used, err := s.backfillChannel(ctx, eng, h, t, cutoff)
		rep.Stored += ch.Stored
		rep.Channels = append(rep.Channels, ch)
		room := engine.RoomKey(t.guildID, t.channelID)
		switch {
		case ctx.Err() != nil: // stopped, not failed: the mark stays
		case err != nil:
			s.noteUnread(room, t.channelID, string(errclass.Of(err)))
			if t.pages -= used; t.pages > 0 {
				failed = append(failed, t)
			}
		case ch.Truncated:
			s.noteUnread(room, t.channelID, "page_limit")
			s.applyMissedChanges(ctx, t)
		default:
			s.catchUp.warned.Delete(room)
			s.applyMissedChanges(ctx, t)
		}
	}
	return rep, failed, ctx.Err()
}

// backfillChannel reads one channel from where it is complete to its end. used is how many requests it took. An
// error is why it stopped early; what it did not reach stays marked as missing.
func (s *Service) backfillChannel(ctx context.Context, eng *engine.Engine, h DiscordHistory, t catchUpTarget, cutoff string) (out BackfillChannel, used int, err error) {
	out = BackfillChannel{GuildID: t.guildID, ChannelID: t.channelID}
	room := engine.RoomKey(t.guildID, t.channelID)
	s.catchUp.mu.Lock()
	began := s.catchUp.ended[room]
	from, marked, err := s.catchUpFrom(ctx, room)
	s.catchUp.mu.Unlock()
	if err != nil {
		out.Skipped = err.Error()
		return out, 0, err
	}
	if from == "" {
		out.Skipped = "never_captured"
		return out, 0, nil
	}
	after := laterID(from, cutoff)
	read := from // the channel is complete up to here
	// over ends a run that has nothing more to do here (whileCurrent): what is left of its page is not stored
	over := func() (BackfillChannel, int, error) {
		if !s.capturesRoom(room) {
			out.Skipped = "capture_off" // switched off during the run
		}
		return out, used, nil
	}
	fail := func(err error) (BackfillChannel, int, error) {
		if !s.whileCurrent(room, began, func() { s.moveGap(room, from, read) }) {
			return over()
		}
		out.Skipped = err.Error()
		return out, used, err
	}
	agreed, again := map[string]time.Time{}, false
pages:
	for used < t.pages {
		if !s.whileCurrent(room, began, func() {}) {
			return over()
		}
		used++
		asked := time.Now()
		batch, err := h.History(ctx, t.channelID, after, 100)
		if errors.Is(err, ErrChannelGone) {
			out.Skipped = err.Error()
			s.whileCurrent(room, began, func() { s.dropGap(room) })
			return out, used, nil
		}
		if err != nil {
			return fail(err)
		}
		sort.Slice(batch, func(i, j int) bool { return idLess(batch[i].ID, batch[j].ID) })
		for _, m := range batch {
			wanted, err := s.wantsHistory(m, agreed)
			if err != nil {
				return fail(err)
			}
			if wanted {
				var stored bool
				if !s.whileCurrent(room, began, func() {
					stored, err = eng.Capture(engine.LiveMessage{GuildID: t.guildID, ChannelID: t.channelID, MessageID: m.ID, AuthorID: m.AuthorID,
						AuthorName: m.AuthorName, Content: m.Content, At: m.At, EditedAt: m.EditedAt})
				}) {
					return over()
				}
				if err != nil {
					return fail(err)
				}
				if stored {
					out.Stored++
				} else if !again {
					// edited since Discord put this page together: from here on it is read once more, with the new words
					if again, err = store.EditSuperseded(ctx, s.Store.Reader(), m.ID, m.EditedAt); err != nil {
						return fail(err)
					}
					if again {
						continue pages
					}
				}
			}
			out.Read++
			if m.Unreadable {
				out.Unreadable++
			}
			after = laterID(after, m.ID)
			read = after
		}
		if len(batch) < 100 {
			if marked {
				s.whileCurrent(room, began, func() { s.closeGap(room, from, read, asked) })
			}
			if out.Read == 0 {
				// read from where capture was switched on, and nothing was said since
				if newest, err := s.newestStored(ctx, room, ""); err == nil && newest == "" {
					out.Skipped = "never_captured"
				}
			}
			return out, used, nil
		}
		if marked {
			s.whileCurrent(room, began, func() { s.moveGap(room, from, read) })
		}
	}
	if !s.whileCurrent(room, began, func() { s.moveGap(room, from, read) }) {
		return over()
	}
	out.Truncated = true
	return out, used, nil
}

// wantsHistory reports whether a message read back is stored as memory: what live capture would have stored, and
// nothing a person wrote before they agreed again after withdrawing. agreed keeps the answers of one run.
func (s *Service) wantsHistory(m HistoryMessage, agreed map[string]time.Time) (bool, error) {
	if m.Unreadable || m.Bot || strings.TrimSpace(m.Content) == "" || !s.MemoryAllowed(m.AuthorID) {
		return false, nil
	}
	since, known := agreed[m.AuthorID]
	if !known {
		st, err := s.consentState(m.AuthorID, privacy.Memory)
		if err != nil {
			return false, err
		}
		if st.WithdrawnAt != "" {
			since, _ = store.AgreedSince(st.GrantedAt)
		}
		agreed[m.AuthorID] = since
	}
	return since.IsZero() || m.At.After(since), nil
}

// BackfillAfterConnect is what the gateway runs when a new session is ready.
func (s *Service) BackfillAfterConnect(ctx context.Context) {
	s.awayIsOver()
	if s.Store == nil || s.Doc().Memory.Backfill() == 0 {
		return
	}
	s.catchUpNow(ctx, s.catchUpTargets())
}

// catchUpNow reads the targets, and once more after a while those that failed.
func (s *Service) catchUpNow(ctx context.Context, targets []catchUpTarget) {
	if len(targets) == 0 {
		return
	}
	s.catchUp.retry(nil) // this run reads what an earlier one's retries were waiting for
	rep, failed, err := s.catchUpOn(ctx, "connect", targets)
	if rep.ran {
		s.keepBackfillReport(rep, rep.Stored)
	}
	if err != nil && ctx.Err() == nil {
		s.Log.Warn("discord: catch-up skipped", "err", err)
		return
	}
	s.Log.Info("discord: caught up on missed messages", "channels", len(rep.Channels), "stored", rep.Stored)
	if len(failed) > 0 && ctx.Err() == nil {
		rctx, cancel := context.WithCancel(context.Background())
		s.catchUp.retry(cancel)
		if !s.ownedGoContext("catch-up retry", rctx, func(ctx context.Context) {
			defer cancel()
			s.retryCatchUp(ctx, rep, failed)
		}) {
			cancel()
		}
	}
}

// BackfillAfterResume is what the gateway runs when a session goes on after a lost connection. Discord brings what was posted
// in between, but the loss may have cut off the run that read an older gap: for the rooms it did not finish, it goes on here.
func (s *Service) BackfillAfterResume(ctx context.Context) {
	s.awayIsOver()
	if s.Store == nil || s.Doc().Memory.Backfill() == 0 {
		return
	}
	rooms, err := s.catchUpRooms()
	if err != nil {
		s.Log.Warn("discord: catch-up skipped", "err", err)
		return
	}
	s.catchUpNow(ctx, slices.DeleteFunc(s.catchUpTargets(), func(t catchUpTarget) bool {
		r := rooms[engine.RoomKey(t.guildID, t.channelID)]
		return r.From == "" && len(r.Owed) == 0
	}))
}

// retryCatchUp reads failed channels again after a growing pause. rep is the run they failed in: the console goes on
// showing that one, with what the retries added.
func (s *Service) retryCatchUp(ctx context.Context, rep BackfillReport, failed []catchUpTarget) {
	pauses := s.hooks.catchUpRetries
	if pauses == nil {
		pauses = catchUpRetries
	}
	for _, pause := range pauses {
		timer := time.NewTimer(pause)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		again, still, err := s.catchUpOn(ctx, "connect", failed)
		if again.ran {
			rep.add(again)
			s.keepBackfillReport(rep, again.Stored)
			failed = still
		}
		if ctx.Err() != nil || len(failed) == 0 {
			return
		}
		if err != nil {
			s.Log.Debug("discord: catch-up retry put off", "err", err) // away again, for example
		}
	}
}

// add counts a later pass over some of the run's channels into it.
func (r *BackfillReport) add(again BackfillReport) {
	r.At = again.At
	r.Stored += again.Stored
	r.Channels = append([]BackfillChannel(nil), r.Channels...)
	for _, ch := range again.Channels {
		for i, was := range r.Channels {
			if was.GuildID == ch.GuildID && was.ChannelID == ch.ChannelID {
				ch.Read, ch.Stored, ch.Unreadable = ch.Read+was.Read, ch.Stored+was.Stored, ch.Unreadable+was.Unreadable
				r.Channels[i] = ch
			}
		}
	}
}

// memoryBackfill is the memory.backfill Action: catch up now (one channel or all) and show the last run.
func (s *Service) memoryBackfill(ctx context.Context, req action.Request) action.Result {
	in := inputMap(req)
	if boolVal(in, "status") {
		var last BackfillReport
		ok, _ := s.kvGet("backfill:last", &last)
		out := map[string]any{"days": int(s.Doc().Memory.Backfill() / (24 * time.Hour)), "channels": len(s.capturingChannels())}
		if ok {
			out["last"] = last
		}
		return action.OK(req, out)
	}
	channelID := strVal(in, "channel_id", "")
	guildID := strVal(in, "guild_id", "")
	if channelID != "" && guildID == "" {
		return action.Fail(req, errcode.InvalidInput, "generic.error", "guild_id required with channel_id", nil)
	}
	if channelID != "" && !s.roomCapturesNow(guildID, channelID) {
		return action.Fail(req, errcode.InvalidInput, "generic.error", "this channel does not capture messages", nil)
	}
	rep, err := s.Backfill(ctx, "manual", guildID, channelID)
	if err != nil {
		return s.failErr(req, errcode.InvalidInput, "backfill.failed", err, map[string]any{"report": rep})
	}
	return action.OK(req, map[string]any{"report": rep})
}
