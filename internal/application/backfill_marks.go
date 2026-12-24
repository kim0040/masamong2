package application

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"masamong/internal/memory/engine"
	"masamong/internal/memory/store"
)

// From where a channel may miss messages is kept in the database. The newest stored message cannot say it: the first
// live message after the bot is back is newer than everything it missed. So a channel with a gap has a mark, the
// message up to which it is complete. The mark is set before live capture can store anything (before the first
// connection opens, and as of the moment a connection was lost), a run moves it on with every page it has stored, and
// it goes when a run has read the channel to its end. A failed page, a stopped run, a restart and the page limit leave
// it where it is, and the next run goes on from there.

// catchUpKey is the admin_state record of the channels that are not simply "captures, misses nothing"
// (map[string]catchUpRoom, by room).
const catchUpKey = "backfill:rooms"

// catchUpKeep is how long the note of a switch-on matters: longer than the widest window (memory.backfill_days).
const catchUpKeep = 31 * 24 * time.Hour

// comparisonsKept is how many comparisons a channel can owe. A connection that comes and goes adds one each time it is lost
// before a run got to the channel, if something was stored in between.
const comparisonsKept = 5

// catchUpRoom is one channel's entry.
type catchUpRoom struct {
	// From is the mark: messages after this ID may be missing.
	From string `json:"from,omitempty"`
	// Lost is the lost connection that set From, in Unix nanoseconds: the same session, resumed, takes it back.
	Lost int64 `json:"lost,omitempty"`
	// Owed are the comparisons with Discord's history that are still to be made, the oldest gap first: people can have
	// edited or deleted messages from before it (missed_changes.go).
	Owed []owedComparison `json:"owed,omitempty"`
	// Off means the channel does not capture.
	Off bool `json:"off,omitempty"`
	// On is when capture was switched on after it had been off, as a message ID. What was posted before is not read
	// back, although it is newer than the newest stored message. That holds while OnLast still is that message: one
	// stored since is where to read on from, whether it came live or with an archive the operator imported.
	On     string `json:"on,omitempty"`
	OnLast string `json:"on_last,omitempty"`
}

// owedComparison is one of them. It is owed until an answer of Discord was used for it: a run that is cut short leaves it
// to the next one.
type owedComparison struct {
	// UpTo is the newest message that was stored when the connection was lost.
	UpTo string `json:"up_to"`
	// Lost is that loss, as in catchUpRoom.
	Lost int64 `json:"lost"`
}

// owe adds the comparison for a lost connection. One that is owed for the same message already will find what was changed
// in this gap, too.
func (r *catchUpRoom) owe(upTo string, lost int64) {
	if _, err := strconv.ParseUint(upTo, 10, 64); err != nil || slices.ContainsFunc(r.Owed, func(c owedComparison) bool { return c.UpTo == upTo }) {
		return // "" when nothing is stored
	}
	if r.Owed = append(r.Owed, owedComparison{UpTo: upTo, Lost: lost}); len(r.Owed) > comparisonsKept {
		r.Owed = slices.Delete(r.Owed, 1, 2) // neither the oldest gap nor the newest ones
	}
}

// dropOwed takes comparisons off the list.
func (r *catchUpRoom) dropOwed(these func(owedComparison) bool) {
	if r.Owed = slices.DeleteFunc(r.Owed, these); len(r.Owed) == 0 {
		r.Owed = nil // as it is read back from the record
	}
}

// catchUpState is the catch-up's bookkeeping in this process.
type catchUpState struct {
	// mu orders the changes that come from outside a run (settings, a lost or resumed connection, the deletion of a
	// room's memory) and the steps of the runs (whileCurrent), and has a run wait for the marks of the loss before it.
	mu sync.Mutex
	// ended counts for each room how often its memory was deleted or its capture switched off. A run that began before
	// is over for the room: the messages it holds were posted before, too. A restart ends every run, so this is not
	// stored. Guarded by mu.
	ended map[string]int
	// comparing is held by the run that asks for a channel's comparisons. Another run waits, and finds them made or makes
	// them itself. Nothing that ends a run waits for it.
	comparing sync.Mutex
	// onAway holds the rooms whose memory starts from a moment when the bot was away from Discord, with that moment as a
	// message ID; "" is every room. A session that goes on brings what was posted before it, too (postedBeforeStart).
	onAway sync.Map
	// allOff says that the memory of every room was off when the settings were last looked at. Guarded by mu.
	allOff bool
	// warned holds the rooms whose unread gap is in the log already.
	warned sync.Map
	// stop ends the retries of the last run after a connect.
	stopMu sync.Mutex
	stop   context.CancelFunc
}

// retry ends the retries that are waiting and keeps how to end the next ones (nil = there are none).
func (c *catchUpState) retry(stop context.CancelFunc) {
	c.stopMu.Lock()
	defer c.stopMu.Unlock()
	if c.stop != nil {
		c.stop()
	}
	c.stop = stop
}

// end ends the runs on a room; the caller holds mu.
func (c *catchUpState) end(room string) {
	if c.ended == nil {
		c.ended = map[string]int{}
	}
	c.ended[room]++
}

// whileCurrent takes one step of a run that began when the room's runs had been ended so many times. It reports false,
// and does nothing, when the run is over. What ends a run waits for the step, and never for a request to Discord.
func (s *Service) whileCurrent(room string, began int, step func()) bool {
	s.catchUp.mu.Lock()
	defer s.catchUp.mu.Unlock()
	if s.catchUp.ended[room] != began || !s.capturesRoom(room) || !s.catchesUp() {
		return false
	}
	step()
	return true
}

// DiscordSession is implemented by a gateway that knows which session delivers its messages.
type DiscordSession interface {
	// Session is since when the running session has delivered every message, and when its connection was lost (zero
	// while it is up). A session that was resumed goes on as if its connection had never been lost.
	Session() (since, lost time.Time)
}

// liveSince reports whether every message posted from t on has reached the bot live. If not, lost is the lost
// connection since which messages are missing, and zero when some from before that are too: a new session began after
// t. A gateway that does not know its sessions counts as live.
func (s *Service) liveSince(t time.Time) (live bool, lost time.Time) {
	g, ok := s.Discord().(DiscordSession)
	if !ok {
		return true, time.Time{}
	}
	since, lost := g.Session()
	if t.Before(since) {
		return false, time.Time{}
	}
	return lost.IsZero(), lost
}

// catchesUp reports whether missed messages are read back at all.
func (s *Service) catchesUp() bool {
	doc := s.Doc()
	return s.Store != nil && doc.Memory.Backfill() > 0 && doc.Discord.MessageContent
}

func (s *Service) catchUpRooms() (map[string]catchUpRoom, error) {
	rooms := map[string]catchUpRoom{}
	found, err := s.kvGet(catchUpKey, &rooms)
	if found && err != nil {
		return map[string]catchUpRoom{}, nil // not a record this version can read: start over, as changeCatchUp does
	}
	return rooms, err
}

// changeCatchUp changes the record in one transaction. Entries that say nothing any more are dropped.
func (s *Service) changeCatchUp(change func(rooms map[string]catchUpRoom)) error {
	return kvUpdate(s, catchUpKey, func(rooms map[string]catchUpRoom) map[string]catchUpRoom {
		if rooms == nil {
			rooms = map[string]catchUpRoom{}
		}
		change(rooms)
		maps.DeleteFunc(rooms, func(_ string, r catchUpRoom) bool { return reflect.DeepEqual(r, catchUpRoom{}) })
		return rooms
	})
}

// newestStored is the newest message ID stored of a room, of those older than the ID before ("" = of all), or "".
func (s *Service) newestStored(ctx context.Context, room, before string) (string, error) {
	if s.Store.IsSQLite() {
		// the memory tables come with their first use, which may be after the first connection
		var ready bool
		if err := s.Store.Reader().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='memory_observations')`).Scan(&ready); err != nil || !ready {
			return "", err
		}
	}
	return store.LatestNativeIDBefore(ctx, s.Store.Reader(), room, before)
}

// startsNow is the entry of a channel whose missed messages count from now on only. While the bot is away, one that is
// caught up on gets its mark as well: what is posted from now on until the bot is back is missing.
func (s *Service) startsNow(ctx context.Context, room string, caughtUp bool) (is catchUpRoom, err error) {
	live, lost := s.liveSince(time.Now()) // before the time that counts: a session that begins in between misses nothing
	is.OnLast, err = s.newestStored(ctx, room, "")
	is.On = snowflakeAt(s.Clock.Now())
	if !live {
		s.catchUp.onAway.Store(room, is.On)
	}
	if caughtUp && !live {
		is.From = is.On
		if !lost.IsZero() {
			is.Lost = lost.UnixNano()
		}
	}
	return is, err
}

// noteCapture brings the record in line with the settings. It runs around every settings change, so that it knows
// what was off before; a change it did not see (the file edited while the bot was stopped) is noted at the next
// start, lost connection or run.
func (s *Service) noteCapture() {
	if s.Store == nil || s.practice {
		return
	}
	s.catchUp.mu.Lock()
	defer s.catchUp.mu.Unlock()
	if err := s.noteCaptureLocked(context.Background()); err != nil {
		s.Log.Warn("discord: which channels are caught up on could not be noted; it is noted at the next connection", "err", err)
	}
}

// noteCaptureLocked is noteCapture with mu held. A channel that stopped capturing or is no longer set up loses its
// mark: nothing is read back for it. One that captures again starts from now.
func (s *Service) noteCaptureLocked(ctx context.Context) error {
	rooms, err := s.catchUpRooms()
	if err != nil {
		return err
	}
	doc, reads := s.Doc(), s.catchesUp()
	if s.catchUp.allOff && doc.Memory.Capture {
		if live, _ := s.liveSince(time.Now()); !live {
			s.catchUp.onAway.Store("", snowflakeAt(s.Clock.Now()))
		}
	}
	s.catchUp.allOff = !doc.Memory.Capture
	oldest := snowflakeAt(s.Clock.Now().Add(-catchUpKeep))
	set, setUp := map[string]catchUpRoom{}, map[string]bool{}
	note := func(room string, captures, caughtUp bool) error {
		was := rooms[room]
		is := was
		switch {
		case !captures:
			is = catchUpRoom{Off: true}
			if !was.Off {
				s.catchUp.end(room)
			}
		case was.Off:
			var err error
			if is, err = s.startsNow(ctx, room, caughtUp); err != nil {
				return err
			}
		case !caughtUp:
			is.From, is.Lost, is.Owed = "", 0, nil
		}
		if is.On != "" && idLess(is.On, oldest) {
			is.On, is.OnLast = "", ""
		}
		if !reflect.DeepEqual(is, was) {
			set[room] = is
		}
		return nil
	}
	for g, gs := range doc.Guilds {
		for c := range gs.Channels {
			room := engine.RoomKey(g, c)
			setUp[room] = true
			if err := note(room, doc.Memory.Capture && s.roomCapturesNow(g, c), reads); err != nil {
				return err
			}
		}
	}
	for room := range rooms { // a channel without settings of its own captures, but is not caught up on
		if !setUp[room] {
			if err := note(room, doc.Memory.Capture, false); err != nil {
				return err
			}
		}
	}
	if len(set) == 0 {
		return nil
	}
	return s.changeCatchUp(func(rooms map[string]catchUpRoom) { maps.Copy(rooms, set) })
}

// postedBeforeStart says that a message was posted before the memory of its room, of the channel that a thread belongs to, or
// of every room was switched on or deleted, while the bot was away: Discord delivers it only now, with the session that goes
// on.
func (s *Service) postedBeforeStart(guildID, channelID, messageID string, place ChannelPlace) bool {
	away := false
	s.catchUp.onAway.Range(func(any, any) bool { away = true; return false })
	if !away {
		return false // nearly always
	}
	rooms := []string{"", engine.RoomKey(guildID, channelID), engine.RoomKey(guildID, s.parentOf(guildID, channelID, place))}
	return slices.ContainsFunc(rooms, func(room string) bool {
		start, ok := s.catchUp.onAway.Load(room)
		return ok && idLess(messageID, start.(string))
	})
}

// awayIsOver forgets what postedBeforeStart goes by, once the bot is back and Discord has delivered what was posted
// meanwhile: a clock that was wrong when a memory was switched on keeps nothing out any longer.
func (s *Service) awayIsOver() {
	s.catchUp.mu.Lock()
	defer s.catchUp.mu.Unlock()
	if live, _ := s.liveSince(time.Now()); live {
		s.catchUp.onAway.Clear()
	}
}

// MarkDiscordGap notes from where messages may be missing, for every channel that is caught up on: the connector
// calls it before the first connection opens and whenever a connection is lost, with that moment. A channel whose
// last gap was not read yet keeps the older mark. Nothing is noted when the same session was resumed meanwhile.
func (s *Service) MarkDiscordGap(ctx context.Context, lost time.Time) {
	ctx, done, ok := s.beginWork(ctx)
	if !ok {
		return
	}
	defer done()
	if !s.catchesUp() {
		return
	}
	s.catchUp.mu.Lock()
	defer s.catchUp.mu.Unlock()
	if err := s.markGapLocked(ctx, lost); err != nil && ctx.Err() == nil {
		s.Log.Warn("discord: where to catch up from could not be noted; a message that comes in first may hide missed ones", "err", err)
	}
}

func (s *Service) markGapLocked(ctx context.Context, lost time.Time) error {
	if err := s.noteCaptureLocked(ctx); err != nil {
		return err
	}
	rooms, err := s.catchUpRooms()
	if err != nil {
		return err
	}
	// the note may be late, after the next session stored its first messages: only what was there at the loss counts
	before := snowflakeAt(lost)
	if g, ok := s.Discord().(DiscordSession); ok {
		if since, _ := g.Session(); since.IsZero() {
			before = "" // no session has begun yet, and the clock of a small board can still be behind
		}
	}
	from, stored := map[string]string{}, map[string]string{}
	for _, t := range s.capturingChannels() {
		room := engine.RoomKey(t[0], t[1])
		newest, err := s.newestStored(ctx, room, before)
		if err != nil {
			return err
		}
		stored[room] = newest
		if r := rooms[room]; r.On != "" && r.OnLast == newest {
			newest = r.On
		}
		if newest != "" {
			from[room] = newest
		}
	}
	if len(from) == 0 {
		return nil
	}
	return s.changeCatchUp(func(rooms map[string]catchUpRoom) {
		if _, ok := s.Discord().(DiscordSession); ok {
			if live, _ := s.liveSince(lost); live {
				return // resumed since: nothing was missed
			}
		}
		for room, id := range from {
			r := rooms[room]
			if r.Off {
				continue
			}
			r.owe(stored[room], lost.UnixNano())
			if r.From == "" {
				r.From, r.Lost = id, lost.UnixNano()
			}
			rooms[room] = r
		}
	})
}

// DiscordResumed takes back the marks of a lost connection whose session was resumed: Discord has sent everything
// that was posted in between.
func (s *Service) DiscordResumed(ctx context.Context, lost time.Time) {
	_, done, ok := s.beginWork(ctx)
	if !ok {
		return
	}
	defer done()
	if lost.IsZero() || !s.catchesUp() {
		return
	}
	// an older gap goes on: what was edited or deleted in it is still to be looked up
	ofThisLoss := func(c owedComparison) bool { return c.Lost == lost.UnixNano() }
	s.catchUp.mu.Lock()
	defer s.catchUp.mu.Unlock()
	rooms, err := s.catchUpRooms()
	if err == nil && !anyRoom(rooms, func(r catchUpRoom) bool {
		return r.Lost == lost.UnixNano() || slices.ContainsFunc(r.Owed, ofThisLoss)
	}) {
		return
	}
	if err := s.changeCatchUp(func(rooms map[string]catchUpRoom) {
		for room, r := range rooms {
			if r.Lost == lost.UnixNano() {
				r.From, r.Lost = "", 0
			}
			r.dropOwed(ofThisLoss)
			rooms[room] = r
		}
	}); err != nil {
		s.Log.Warn("discord: a resumed session's catch-up marks were not taken back; the next catch-up reads those messages again", "err", err)
	}
}

func anyRoom(rooms map[string]catchUpRoom, is func(catchUpRoom) bool) bool {
	for _, r := range rooms {
		if is(r) {
			return true
		}
	}
	return false
}

// forgetRoom deletes what is stored of a room, on purpose. So nothing posted before is stored in it again: not by a run
// that reads it right now, not by a later one, and not from the messages that wait for another try.
func (s *Service) forgetRoom(eng *engine.Engine, room string) (removed int, err error) {
	s.catchUp.mu.Lock()
	defer s.catchUp.mu.Unlock()
	if err := s.dropWaitingCaptures(room); err != nil {
		s.Log.Warn("memory: messages of a deleted room still wait to be stored", "err", err)
	}
	removed, err = eng.Store.DeleteRoom(room)
	if err == nil || errors.Is(err, store.ErrNoRoom) {
		s.catchUp.end(room)
		s.restartCatchUpLocked(room)
	}
	return removed, err
}

// dropWaitingCaptures gives up the messages of a room that could not be stored yet (engine.Engine.CaptureContext).
func (s *Service) dropWaitingCaptures(room string) error {
	events, err := s.Store.WaitingEvents("capture")
	for _, event := range events {
		var m engine.LiveMessage
		if json.Unmarshal(event.Payload, &m) != nil || engine.RoomKey(m.GuildID, m.ChannelID) != room {
			continue
		}
		// done without storing anything; if the worker is storing it right now, that ends first
		err = errors.Join(err, s.Store.ResumeEvent("capture", event.ID),
			s.Store.ApplyEvent(context.Background(), "capture", event.ID, func() error { return nil }))
	}
	return err
}

// restartCatchUpLocked forgets what a channel missed until now; the caller holds mu.
func (s *Service) restartCatchUpLocked(room string) {
	if !strings.HasPrefix(room, "discord:") {
		return
	}
	now, err := s.startsNow(context.Background(), room, true)
	if err == nil {
		err = s.changeCatchUp(func(rooms map[string]catchUpRoom) {
			was, is := rooms[room], now
			if was.Off {
				return
			}
			if was.From == "" { // it misses nothing, or is not caught up on
				is.From, is.Lost = "", 0
			}
			rooms[room] = is
		})
	}
	if err != nil {
		s.Log.Warn("memory: the catch-up mark of a deleted room was not removed", "err", err)
	}
}

// catchUpFrom is the message a channel's run reads on after, and whether that is the channel's mark. "" means the
// channel is not read: nothing of it was ever stored.
func (s *Service) catchUpFrom(ctx context.Context, room string) (from string, marked bool, err error) {
	rooms, err := s.catchUpRooms()
	if err != nil {
		return "", false, err
	}
	r := rooms[room]
	if r.From != "" {
		return r.From, true, nil
	}
	newest, err := s.newestStored(ctx, room, "")
	if err == nil && r.On != "" && r.OnLast == newest {
		return r.On, false, nil
	}
	return newest, false, err
}

// moveGap notes how far a run that started at from has read a channel: the rest may be missing. It also gives a
// channel without a mark one, when a run could not finish it. As in closeGap, a mark that could not be written stays
// where it was: the next run reads the same messages again and stores none of them twice.
func (s *Service) moveGap(room, from, to string) {
	s.settleGap(room, from, func(r *catchUpRoom) { r.From, r.Lost = to, 0 })
}

// closeGap ends a run that started at from and read the channel to its end with a page asked for at asked. The mark
// goes, unless the gateway was away at some moment since: messages posted after that page may be missing then, and the
// mark moves to the page's end.
func (s *Service) closeGap(room, from, to string, asked time.Time) {
	s.settleGap(room, from, func(r *catchUpRoom) {
		if r.From == "" {
			return
		}
		live, lost := s.liveSince(asked)
		r.From, r.Lost = "", 0
		if !live {
			r.From = to
		}
		if !lost.IsZero() {
			r.Lost = lost.UnixNano() // the session may still be resumed, and then nothing is missing
		}
	})
}

// dropGap removes the mark of a channel Discord no longer has.
func (s *Service) dropGap(room string) {
	s.settleGap(room, "", func(r *catchUpRoom) { r.From, r.Lost, r.Owed = "", 0, nil })
}

// owedComparisons are the messages up to which a channel is still to be compared. began is for whileCurrent.
func (s *Service) owedComparisons(room string) (upTo []string, began int) {
	s.catchUp.mu.Lock()
	defer s.catchUp.mu.Unlock()
	rooms, _ := s.catchUpRooms() // when it cannot be read, they stay for the next run
	for _, c := range rooms[room].Owed {
		upTo = append(upTo, c.UpTo)
	}
	return upTo, s.catchUp.ended[room]
}

// closeComparison ends a comparison whose answer was asked for at asked and used. When the connection was lost since then,
// it stays: that loss found it on the list and left it at that, so it is for the new gap as well.
func (s *Service) closeComparison(room, upTo string, began int, asked time.Time) {
	s.whileCurrent(room, began, func() {
		if live, _ := s.liveSince(asked); live {
			s.settleGap(room, "", func(r *catchUpRoom) {
				r.dropOwed(func(c owedComparison) bool { return c.UpTo == upTo })
			})
		}
	})
}

// settleGap changes a room's entry after a run that started at from ("" = whatever the mark is). A channel that stopped
// capturing meanwhile gets no mark, and a mark older than the run's start is not the run's to move.
func (s *Service) settleGap(room, from string, change func(r *catchUpRoom)) {
	err := s.changeCatchUp(func(rooms map[string]catchUpRoom) {
		r := rooms[room]
		if r.Off || from != "" && r.From != "" && idLess(r.From, from) {
			return
		}
		change(&r)
		rooms[room] = r
	})
	if err != nil {
		s.Log.Debug("discord: a channel's catch-up mark was not written", "err", err)
	}
}

// noteUnread says once per channel, until its gap is read, that missed messages could not all be read back.
func (s *Service) noteUnread(room, channelID, class string) {
	if _, said := s.catchUp.warned.LoadOrStore(room, true); !said {
		s.Log.Warn("discord: a channel's missed messages could not all be read back; the rest is read by a later catch-up",
			"channel", "…"+channelID[max(0, len(channelID)-4):], "class", class)
	}
}
