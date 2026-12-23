package application

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"masamong/internal/memory/engine"
	"masamong/internal/memory/store"
)

// Edits and deletions of captured Discord messages. The author's latest version is what the bot may
// remember: an edit replaces the stored text, a deletion removes it (engine.Edit / engine.Delete). The
// console's turn history drops the text of a deleted message the bot answered, and the rooms are
// resynced shortly after so search stops showing the old text.

// ErrServiceClosing reports an edit or deletion that arrived after shutdown began: nothing was applied, so the
// caller keeps it (the Discord gateway writes it to its reconciliation queue, applied on the next start).
var ErrServiceClosing = errors.New("application: service is closing; the change was not applied")

// resyncWaits are the waits before each try of a room's resync. The first gathers a burst of edits or deletions (a bulk
// delete, a user tidying up) into one; the others give what stands in the way time to pass. After the last the room is
// left to the index pass, which tries it every time.
var resyncWaits = []time.Duration{2 * time.Second, 10 * time.Second, time.Minute, 5 * time.Minute, 5 * time.Minute}

// resyncQueue holds the rooms waiting for a resync (Service.resync); Close stops its timer.
type resyncQueue struct {
	mu      sync.Mutex
	rooms   map[string]resyncRoom
	timer   *time.Timer
	stopped bool
	waits   []time.Duration // nil = resyncWaits; a test shortens them
}

// resyncRoom is one of them: when it is due, and how many tries failed since its last change.
type resyncRoom struct {
	due    time.Time
	failed int
}

func (q *resyncQueue) wait(failed int) (time.Duration, bool) {
	waits := q.waits
	if waits == nil {
		waits = resyncWaits
	}
	if failed >= len(waits) {
		return 0, false
	}
	return waits[failed], true
}

// arm sets the timer for the room that is due first; the caller holds q.mu.
func (q *resyncQueue) arm(run func()) {
	if q.timer != nil {
		q.timer.Stop()
		q.timer = nil
	}
	if q.stopped || len(q.rooms) == 0 {
		return
	}
	var first time.Time
	for _, r := range q.rooms {
		if first.IsZero() || r.due.Before(first) {
			first = r.due
		}
	}
	q.timer = time.AfterFunc(time.Until(first), run)
}

// stop cancels the pending resyncs.
func (q *resyncQueue) stop() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.stopped = true
	if q.timer != nil {
		q.timer.Stop()
	}
}

// scheduleResync resyncs the rooms a moment from now (engine.OnRevised).
func (s *Service) scheduleResync(rooms []string) {
	again := map[string]int{}
	for _, r := range rooms {
		again[r] = 0
	}
	s.queueResync(again)
}

// queueResync plans the next try of each room, by how many tries failed. A room that waits already keeps the earlier
// time: a change made while its last try ran, or a burst that began before.
func (s *Service) queueResync(rooms map[string]int) {
	s.lifeMu.Lock()
	defer s.lifeMu.Unlock()
	if s.closing {
		return
	}
	q := &s.resync
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.rooms == nil {
		q.rooms = map[string]resyncRoom{}
	}
	for room, failed := range rooms {
		wait, _ := q.wait(failed)
		next := resyncRoom{due: time.Now().Add(wait), failed: failed}
		if waits, ok := q.rooms[room]; !ok || next.due.Before(waits.due) {
			q.rooms[room] = next
		}
	}
	q.arm(s.runResync)
}

// runResync resyncs the rooms that are due.
func (s *Service) runResync() {
	q := &s.resync
	due := map[string]int{}
	q.mu.Lock()
	for room, r := range q.rooms {
		if !r.due.After(time.Now()) {
			due[room] = r.failed
			delete(q.rooms, room)
		}
	}
	q.arm(s.runResync)
	q.mu.Unlock()
	if len(due) == 0 {
		return
	}
	s.ownedGo("memory resync", func(context.Context) {
		eng, err := s.MemoryEngine()
		if err != nil {
			return
		}
		var failed *engine.ResyncError
		if err := eng.Resync(slices.Sorted(maps.Keys(due))); !errors.As(err, &failed) {
			return
		}
		again, left := map[string]int{}, 0
		for _, room := range failed.Rooms {
			if _, more := q.wait(due[room] + 1); more {
				again[room] = due[room] + 1
			} else {
				left++
			}
		}
		if left > 0 {
			s.Log.Warn("memory: rooms could not be resynced after an edit; the index pass goes on trying", "rooms", left, "err", failed.Err)
		}
		if len(again) > 0 {
			s.Log.Info("memory: resync after an edit is tried again", "rooms", len(again), "err", failed.Err)
			s.queueResync(again)
		}
	})
}

// SettledMark is the number a caller takes before it reads what a turn will come with (ChatInput.ReadFrom).
func (s *Service) SettledMark() int64 { return store.SettledMark(s.Store) }

// MessageEdited applies an author's edit of a Discord message the bot may have stored.
func (s *Service) MessageEdited(guildID, channelID, messageID, content string, at time.Time) error {
	ctx, done, ok := s.beginWork(context.Background())
	if !ok {
		return ErrServiceClosing
	}
	defer done()
	if s.Store == nil || messageID == "" {
		return nil
	}
	eng, err := s.MemoryEngine()
	if err != nil {
		return err
	}
	if at.IsZero() {
		at = s.Clock.Now()
	}
	if s.Store.IsSQLite() {
		// older than an edit that kept the words: those words stand, and what is built on them
		newer, err := store.KeptRevisionNewer(ctx, s.Store.Reader(), messageID, at)
		if err != nil || newer {
			return err
		}
		// the same event again: its job is in the queue or done, and doing it twice would take the replies that read
		// the new words
		recorded, err := store.EditRecorded(ctx, s.Store.Reader(), messageID, at)
		if err != nil || recorded {
			return err
		}
		// a delivery older than the newest revision: the job would take the replies on the newest words, and the live
		// line would go back to the old ones
		superseded, err := store.EditSuperseded(ctx, s.Store.Reader(), messageID, at)
		if err != nil || superseded {
			return err
		}
	}
	s.flights.edited(messageID, content, at) // before the intent: see turnFlights
	s.liveEdit(guildID, channelID, messageID, content)
	if err := eng.EditWaiting(messageID, content, at); err != nil {
		s.Log.Warn("memory: an edited message that was not stored yet will be missing", "err", err)
	}
	// The intent is on disk, and holds back what reads this room, before anything here waits for the database's writer.
	err = s.queueSourceChange(guildID, channelID, []string{messageID}, "edit", content, at)
	s.dropReminderContextMessages([]string{messageID}) // a reminder's copy would keep the old words
	if err != nil {
		s.Log.Warn("memory: edit intent not committed", "err", err)
		return err
	}
	changed, err := eng.EditContext(ctx, messageID, content, at)
	if err != nil {
		s.Log.Warn("memory: edit not applied", "err", err)
		return err
	}
	if changed {
		s.emit("memory", "edited", map[string]any{"channel": channelID})
	}
	if s.practice {
		s.drainRedactions(context.Background())
	}
	return nil
}

// MessageKeptItsWords takes an edit that left the words as they were and the files too (only the connector can say
// that): what was read of the message is still what the message says, so nothing built on it changes and only the
// stored revision moves. It reports false, changing nothing, unless the words are shown the same as the copy the bot
// holds, and the caller then applies the edit in full. So does a change of the message not finished yet: that one
// is decided by its own job, and these words may be the ones it replaces.
func (s *Service) MessageKeptItsWords(guildID, channelID, messageID, content string, at time.Time) (bool, error) {
	_, done, ok := s.beginWork(context.Background())
	if !ok {
		return false, ErrServiceClosing
	}
	defer done()
	content = strings.TrimSpace(content) // as the copies hold it (connectors' bodyOf)
	if s.Store == nil || s.practice || messageID == "" || content == "" {
		return false, nil
	}
	db, err := s.adminDB()
	if err != nil || !db.IsSQLite() {
		return false, err
	}
	if at.IsZero() {
		at = s.Clock.Now()
	}
	// the window keeps a clipped copy: a longer message cannot be compared with it
	windowSame := utf8.RuneCountInString(content) <= liveTextRunes && s.liveHasWords(guildID, channelID, messageID, content)
	kept := false
	err = db.WithWriter(func(tx *sql.Tx) error {
		// a change that does not say which messages it is about may be of this one
		if slices.ContainsFunc(store.WaitingChanges(s.Store), func(c store.WaitingChange) bool { return !c.Known() || slices.Contains(c.Messages, messageID) }) {
			return nil
		}
		waiting, err := sourcesInJobsAfter(tx, 0)
		if err != nil || waiting[messageID] {
			return err
		}
		kept, err = store.KeepMessageWords(tx, messageID, content, at.UTC().Format(time.RFC3339Nano), windowSame)
		if kept && err == nil {
			s.flights.keptWords(messageID, content, at) // in the transaction, as a turn commits in its own
		}
		return err
	})
	return kept, err
}

// MessagesDeleted applies the deletion of Discord messages: stored text, chat context and the text
// the console's turn history kept of them.
func (s *Service) MessagesDeleted(guildID, channelID string, messageIDs []string) error {
	ctx, done, ok := s.beginWork(context.Background())
	if !ok {
		return ErrServiceClosing
	}
	defer done()
	if s.Store == nil || len(messageIDs) == 0 {
		return nil
	}
	s.liveDelete(guildID, channelID, messageIDs)
	s.partForget(guildID, channelID, messageIDs)
	err := s.queueSourceChange(guildID, channelID, messageIDs, "delete", "", s.Clock.Now()) // first: see MessageEdited
	s.dropReminderContextMessages(messageIDs)
	s.pollMessagesDeleted(messageIDs)
	if err != nil {
		s.Log.Warn("memory: deletion intent not committed", "err", err)
		return err
	}
	eng, err := s.MemoryEngine()
	if err != nil {
		return err
	}
	n, err := eng.DeleteContext(ctx, messageIDs, s.Clock.Now())
	if err != nil {
		s.Log.Warn("memory: deletion not applied", "err", err)
		return err
	}
	if n > 0 {
		s.emit("memory", "deleted", map[string]any{"channel": channelID, "n": n})
	}
	if s.practice {
		s.drainRedactions(context.Background())
	}
	return nil
}

// queueSourceChange makes the erasure of every copy of these messages durable. It runs before the source
// is changed or deleted, because the legacy copies that kept only text are found by the source's text.
// The event path pays for two indexed lookups and one insert; the worker (evidence_index.go) does the
// rest without holding any lock a chat reply needs.
func (s *Service) queueSourceChange(guildID, channelID string, messageIDs []string, operation, content string, at time.Time) error {
	ctx, done, ok := s.beginWork(context.Background())
	if !ok {
		return errors.New("service closed")
	}
	defer done()
	return s.queueSourceChangeContext(ctx, guildID, channelID, messageIDs, operation, content, at)
}

func (s *Service) queueSourceChangeContext(ctx context.Context, guildID, channelID string, messageIDs []string, operation, content string, at time.Time) error {
	j := redactionJob{Guild: guildID, Channel: channelID, Messages: messageIDs, Operation: operation, Content: content, At: at.UTC().Format(time.RFC3339Nano)}
	id, err := s.changeEvent(j)
	if err != nil {
		return err
	}
	err = s.Store.ApplyEvent(ctx, "source-change", id, func() error {
		return s.commitSourceChange(ctx, guildID, channelID, messageIDs, operation, content, at)
	})
	if err != nil && triedLater(err) {
		s.startEventWorker()
		return err
	}
	if err != nil {
		// A rejected transaction preserves source text and tombstones together. Keep the intent for the
		// worker's next try rather than silently discard it or spin against a permanent SQL error.
		return errors.Join(err, s.Store.SuspendEvent("source-change", id))
	}
	return nil
}

func (s *Service) commitSourceChange(ctx context.Context, guildID, channelID string, messageIDs []string, operation, content string, at time.Time) error {
	db, err := s.adminDB()
	if err != nil {
		return err
	}
	j := redactionJob{Guild: guildID, Channel: channelID, Messages: messageIDs, Operation: operation, Content: content, At: at.UTC().Format(time.RFC3339Nano)}
	err = db.WithWriterContext(ctx, func(tx *sql.Tx) error {
		if operation == "edit" && len(messageIDs) == 1 && db.IsSQLite() {
			// a replay of an intent that was committed before the event could be marked done (MessageEdited)
			recorded, err := store.EditRecorded(ctx, tx, messageIDs[0], at)
			if err != nil || recorded {
				return err
			}
			// or of an edit a newer one overtook after MessageEdited looked: one that changed the words, or one that kept
			// them, which leaves no tombstone. The stored words refuse either, and the job must not take the replies on them.
			superseded, err := store.EditSuperseded(ctx, tx, messageIDs[0], at)
			if err != nil || superseded {
				return err
			}
			if superseded, err = store.KeptRevisionNewer(ctx, tx, messageIDs[0], at); err != nil || superseded {
				return err
			}
		}
		raw, _ := json.Marshal(messageIDs)
		rows, err := tx.Query(`SELECT observation_id,content FROM memory_observations WHERE platform='discord' AND native_message_id IN (SELECT value FROM json_each(?))`, string(raw))
		if err != nil {
			return err
		}
		for rows.Next() {
			var id, text string
			if err := rows.Scan(&id, &text); err != nil {
				rows.Close()
				return err
			}
			j.Obs = append(j.Obs, id)
			if len([]rune(text)) >= prefixRunes {
				j.Texts = append(j.Texts, clip(text, 80))
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		stored := len(j.Obs)
		obsJSON, _ := json.Marshal(j.Obs)
		rows, err = tx.Query(`SELECT DISTINCT l.leaf_id FROM memory_leaves l,json_each(l.observation_ids) x
			WHERE `+store.LeavesOfTheirRooms+` AND x.value IN (SELECT value FROM json_each(?))`, string(obsJSON), string(obsJSON))
		if err != nil {
			return err
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			j.Leaves = append(j.Leaves, id)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		// a copy that is gone counts too: what was made with it before the memory of the room was deleted names it
		j.Obs = uniqueStrings(append(j.Obs, store.LiveCopies(guildID, channelID, messageIDs)...))
		if err := s.enqueueRedactionTx(tx, j); err != nil {
			return err
		}
		// a stored pilot answer of the paid backfill that cites these lines is purged now, not at apply: only
		// the pilot windows holding them, and a failure there never holds back the deletion or the edit
		return s.pbRecheckSoftTx(tx, guildID, "source_change", stored, func() error { return s.pbRecheckLinesTx(tx, guildID, j.Obs) })
	})
	if err != nil {
		return err
	}
	s.kickRedaction()
	return s.applyPracticePrivacy(func(p *Service) error {
		var err error
		if operation == "edit" && len(messageIDs) > 0 {
			err = p.MessageEdited(guildID, channelID, messageIDs[0], content, at)
		} else {
			err = p.MessagesDeleted(guildID, channelID, messageIDs)
		}
		if errors.Is(err, ErrServiceClosing) {
			return nil // the practice copy is closing on its own; the change here is committed (as before)
		}
		return err
	})
}

// walkEvidence visits retrieval records in both turn hits and memory.search tool data.
func walkEvidence(v any, fn func(map[string]any, []string)) {
	switch x := v.(type) {
	case map[string]any:
		var ids []string
		for _, k := range []string{"visible_observation_ids", "observation_ids", "leaf_observation_ids", "observation_id"} {
			switch a := x[k].(type) {
			case string:
				ids = append(ids, a)
			case []any:
				for _, id := range a {
					if s, ok := id.(string); ok {
						ids = append(ids, s)
					}
				}
			}
		}
		if len(ids) > 0 || x["doc_id"] != nil && x["excerpt"] != nil {
			fn(x, uniqueStrings(ids))
			return
		}
		for _, child := range x {
			walkEvidence(child, fn)
		}
	case []any:
		for _, child := range x {
			walkEvidence(child, fn)
		}
	}
}

func (s *Service) referenceEvidence(body map[string]any) {
	walkEvidence(body, func(hit map[string]any, ids []string) {
		if len(ids) == 0 {
			var raw string
			if s.Store.Reader().QueryRow(`SELECT observation_ids FROM memory_leaves WHERE leaf_id=?`, hit["doc_id"]).Scan(&raw) == nil {
				_ = json.Unmarshal([]byte(raw), &ids)
				hit["observation_ids"] = ids
			}
		}
		delete(hit, "excerpt")
		delete(hit, "summary")
		delete(hit, "speakers")
		// Keep one-way speaker references too, for consent withdrawal after a source was removed.
		var refs, native []string
		for _, id := range ids {
			var account string
			var messageID *string
			if s.Store.Reader().QueryRow(`SELECT actor_account, native_message_id FROM memory_observations WHERE observation_id=?`, id).Scan(&account, &messageID) == nil {
				if ref := personRef(account); ref != "" {
					refs = append(refs, ref)
				}
				if messageID != nil {
					native = append(native, *messageID)
				}
			}
		}
		hit["speaker_refs"], hit["message_ids"] = uniqueStrings(refs), uniqueStrings(native)
	})
}

func (s *Service) resolveEvidence(body map[string]any) {
	walkEvidence(body, func(hit map[string]any, ids []string) {
		var lines, speakers []string
		if len(ids) == 0 {
			var raw string
			if s.Store.Reader().QueryRow(`SELECT observation_ids FROM memory_leaves WHERE leaf_id=?`, hit["doc_id"]).Scan(&raw) == nil {
				_ = json.Unmarshal([]byte(raw), &ids)
			}
		}
		// Visible IDs describe the packed excerpt; fall back to all IDs for older records.
		if v, ok := hit["visible_observation_ids"].([]any); ok && len(v) > 0 {
			ids = nil
			for _, id := range v {
				if str, ok := id.(string); ok {
					ids = append(ids, str)
				}
			}
		}
		for _, id := range ids {
			var content, speaker, account, native string
			if s.Store.Reader().QueryRow(`SELECT content, actor_label, actor_account, COALESCE(native_message_id,'') FROM memory_observations WHERE observation_id=? AND deleted_at=''`, id).
				Scan(&content, &speaker, &account, &native) != nil || !s.remembersMessage(account, native) {
				continue
			}
			lines = append(lines, speaker+": "+content)
			speakers = append(speakers, speaker)
		}
		hit["excerpt"], hit["speakers"] = clip(strings.Join(lines, "\n"), 1200), uniqueStrings(speakers)
	})
}

func evidenceTextMatches(v any, texts []string) bool {
	switch x := v.(type) {
	case string:
		for _, text := range texts {
			if strings.Contains(x, strings.TrimSuffix(text, "…")) {
				return true
			}
		}
	case []any:
		for _, c := range x {
			if evidenceTextMatches(c, texts) {
				return true
			}
		}
	case map[string]any:
		for _, c := range x {
			if evidenceTextMatches(c, texts) {
				return true
			}
		}
	}
	return false
}

func evidenceMatches(v any, keys map[string]bool) bool {
	switch x := v.(type) {
	case string:
		return keys[x]
	case []any:
		for _, c := range x {
			if evidenceMatches(c, keys) {
				return true
			}
		}
	case map[string]any:
		for _, c := range x {
			if evidenceMatches(c, keys) {
				return true
			}
		}
	}
	return false
}
