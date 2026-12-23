package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"masamong/internal/storage"
)

// DeleteObservationsContext erases one bounded withdrawal batch, with one leaf invalidation pass.
func (s *Store) DeleteObservationsContext(ctx context.Context, ids []string, at string) ([]Revision, error) {
	var out []Revision
	if len(ids) == 0 {
		return out, nil
	}
	err := s.DB.WithWriterContext(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT observation_id,room FROM memory_observations WHERE observation_id IN (`+strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")+`) AND deleted_at=''`, toAny(ids)...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var r Revision
			if err := rows.Scan(&r.ObservationID, &r.Room); err != nil {
				rows.Close()
				return err
			}
			r.Deleted = true
			out = append(out, r)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		for _, r := range out {
			if _, err := tx.ExecContext(ctx, `DELETE FROM chat_turns WHERE native_id IN (SELECT native_message_id FROM memory_observations WHERE observation_id=?)`, r.ObservationID); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE memory_observations SET content='',deleted_at=? WHERE observation_id=?`, at, r.ObservationID); err != nil {
				return err
			}
		}
		if err := s.invalidateLeaves(tx, ids...); err != nil {
			return err
		}
		if err := s.reviseRooms(ctx, tx, out); err != nil {
			return err
		}
		return ctx.Err()
	})
	return out, err
}

// Privacy tombstones outlive cleanup jobs. They contain identifiers only and retention prunes them
// once no pending cleanup can need them. Consent remains authoritative after speaker tombstones expire.
func MigratePrivacy(db *storage.Store) error {
	if !db.IsSQLite() {
		return nil
	}
	for _, q := range []string{
		`CREATE TABLE IF NOT EXISTS privacy_tombstones(kind TEXT NOT NULL, source_id TEXT NOT NULL, at TEXT NOT NULL, PRIMARY KEY(kind,source_id)) WITHOUT ROWID`,
		// see SettleSources. Any tombstone written after an edit settled means the source changed again.
		`CREATE TABLE IF NOT EXISTS privacy_settled(seq INTEGER PRIMARY KEY AUTOINCREMENT, source_id TEXT NOT NULL UNIQUE)`,
		`CREATE TRIGGER IF NOT EXISTS privacy_settled_insert AFTER INSERT ON privacy_tombstones BEGIN DELETE FROM privacy_settled WHERE source_id=NEW.source_id; END`,
		`CREATE TRIGGER IF NOT EXISTS privacy_settled_update AFTER UPDATE ON privacy_tombstones BEGIN DELETE FROM privacy_settled WHERE source_id=NEW.source_id; END`,
		// the newest edit that left a message's words as they were (KeepMessageWords): no tombstone, nothing changed,
		// but an older edit arriving late is still older than it; or the edit a message already had when it was stored
		`CREATE TABLE IF NOT EXISTS message_kept_revisions(native_id TEXT PRIMARY KEY, at TEXT NOT NULL)`,
	} {
		if _, err := db.DB.Exec(q); err != nil {
			return err
		}
	}
	return migrateEvidenceRefs(db)
}

// Summary caches from the old release were untyped blobs with no source references. Discard that
// cache once rather than retain untraceable copied text; persisted leaf vectors and summaries stay.
func (s *Store) migrateSummaryCache() error {
	if s.tidb() {
		return nil
	}
	if _, err := s.DB.DB.Exec(`CREATE TABLE IF NOT EXISTS memory_privacy_migration(id INTEGER PRIMARY KEY,done INTEGER NOT NULL)`); err != nil {
		return err
	}
	var done int
	if s.DB.DB.QueryRow(`SELECT done FROM memory_privacy_migration WHERE id=1`).Scan(&done) == nil && done == 1 {
		return nil
	}
	for {
		res, err := s.DB.DB.Exec(`DELETE FROM memory_embed_cache WHERE cache_key IN (SELECT cache_key FROM memory_embed_cache WHERE kind='' LIMIT 400)`)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			break
		}
	}
	_, err := s.DB.DB.Exec(`INSERT OR REPLACE INTO memory_privacy_migration VALUES(1,1)`)
	return err
}

// Summaries written while the summary model spent its whole output budget thinking hold the body's opening instead
// (postmortem 0005). A store that has them keeps them: this step once cleared them, which queued every such leaf to be
// summarized and embedded again on the next pass, paid for by whoever upgraded. No release, restart or upgrade does that
// (docs/MAINTAINING.md; internal/memory/engine/no_reprocess_test.go). Only the marker is left, so a database that passed
// here looks the same as ever. A cached stand-in is still ignored by the indexer, and PutSummaryText replaces it.
func (s *Store) migrateFallbackSummaries() error {
	if s.tidb() {
		return nil
	}
	if _, err := s.DB.DB.Exec(`CREATE TABLE IF NOT EXISTS memory_privacy_migration(id INTEGER PRIMARY KEY,done INTEGER NOT NULL)`); err != nil {
		return err
	}
	_, err := s.DB.DB.Exec(`INSERT OR REPLACE INTO memory_privacy_migration VALUES(2,1)`)
	return err
}

// expectedBody identifies the snapshot the model saw. A summary finishing after invalidation or
// re-cutting cannot overwrite the current leaf, even when its stable leaf ID was reused.
func leafSnapshotCurrent(tx *sql.Tx, id string, expected []string) (bool, error) {
	var body string
	err := tx.QueryRow(`SELECT body FROM memory_leaves WHERE leaf_id=?`, id).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if len(expected) > 0 {
		if body == "" || body != expected[0] {
			return false, nil
		}
		rows, err := tx.Query(`SELECT value FROM memory_leaves l,json_each(l.observation_ids) WHERE l.leaf_id=?`, id)
		if err != nil {
			return false, err
		}
		var ids []string
		for rows.Next() {
			var source string
			if err := rows.Scan(&source); err != nil {
				rows.Close()
				return false, err
			}
			ids = append(ids, source)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return false, err
		}
		for _, source := range ids {
			current, err := ObservationCurrent(tx, source)
			if err != nil || !current {
				return false, err
			}
		}
		return true, nil
	}
	blocked, err := SourceBlocked(tx, id)
	return body != "" && !blocked, err
}

func (s *Store) PutSummaryText(key, leaf, body, summary string) error {
	return s.DB.WithWriter(func(tx *sql.Tx) error { return s.putSummaryTextTx(tx, key, leaf, body, summary) })
}

func (s *Store) putSummaryTextTx(tx *sql.Tx, key, leaf, body, summary string) error {
	ok, err := leafSnapshotCurrent(tx, leaf, []string{body})
	if err != nil || !ok {
		return err
	}
	var ids string
	if err := tx.QueryRow(`SELECT observation_ids FROM memory_leaves WHERE leaf_id=?`, leaf).Scan(&ids); err != nil {
		return err
	}
	// a newer summary of the same body replaces the old one (an earlier release cached the body's opening
	// when the model answered nothing)
	if _, err := tx.Exec(`INSERT INTO memory_embed_cache(cache_key,vec,created_at,kind) VALUES(?,?,?,'summary_text')
		ON CONFLICT(cache_key) DO UPDATE SET vec=excluded.vec, created_at=excluded.created_at WHERE memory_embed_cache.kind='summary_text'`, key, []byte(summary), s.now()); err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT OR IGNORE INTO evidence_refs(source_id,holder_kind,holder_id) SELECT value,'cache',? FROM json_each(?) UNION SELECT ?,'cache',?`, key, ids, leaf, key)
	return err
}

// tombstoneTime is how a tombstone's time is written: one width, so they compare as text.
const tombstoneTime = "2006-01-02T15:04:05.000000000Z"

func Tombstone(tx *sql.Tx, kind, id, at string) error {
	if id == "" {
		return nil
	}
	if parsed, err := time.Parse(time.RFC3339Nano, at); err == nil {
		at = parsed.UTC().Format(tombstoneTime)
	}
	_, err := tx.Exec(`INSERT INTO privacy_tombstones(kind,source_id,at) VALUES(?,?,?) ON CONFLICT(kind,source_id) DO UPDATE SET at=MAX(privacy_tombstones.at,excluded.at)`, kind, id, at)
	return err
}

func currentMessageRevision(tx *sql.Tx, native, at string) (bool, error) {
	wanted, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return true, nil
	}
	newer, err := KeptRevisionNewer(context.Background(), tx, native, wanted)
	if err != nil || newer {
		return false, err
	}
	var raw string
	err = tx.QueryRow(`SELECT at FROM privacy_tombstones WHERE kind='message' AND source_id=?`, native).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	latest, err := time.Parse(time.RFC3339Nano, raw)
	return err != nil || !latest.After(wanted), nil
}

// revisedTurnRefused reports whether a turn holding the words of revision at (ChatTurn.Revision) is out of date: its
// message was deleted, or has a newer revision whose words the turn does not hold.
func revisedTurnRefused(tx *sql.Tx, native, at string) (bool, error) {
	var erased int
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM privacy_tombstones WHERE kind='erased' AND source_id=?)`, native).Scan(&erased); err != nil || erased > 0 {
		return erased > 0, err
	}
	current, err := currentMessageRevision(tx, native, at)
	return !current, err
}

// messageRevisionRecorded reports whether the message's tombstone already is this revision: the intent
// wrote it before the source was changed, and the worker may have finished the edit since.
func messageRevisionRecorded(tx *sql.Tx, native, at string) (bool, error) {
	wanted, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return false, nil
	}
	var raw string
	err = tx.QueryRow(`SELECT at FROM privacy_tombstones WHERE kind='message' AND source_id=?`, native).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	latest, err := time.Parse(time.RFC3339Nano, raw)
	return err == nil && latest.Equal(wanted), nil
}

// ObservationCurrent also closes the interval between a committed intent and source replay.
// An edited observation becomes usable again only after the corresponding revision has committed.
func ObservationCurrent(tx *sql.Tx, id string) (bool, error) {
	var deleted, account, native, edited string
	err := tx.QueryRow(`SELECT deleted_at,actor_account,COALESCE(native_message_id,''),edited_at FROM memory_observations WHERE observation_id=?`, id).Scan(&deleted, &account, &native, &edited)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil || deleted != "" {
		return false, err
	}
	blocked, err := AccountBlocked(tx, native, account)
	if err != nil || blocked {
		return false, err
	}
	var raw string
	err = tx.QueryRow(`SELECT at FROM privacy_tombstones WHERE kind='message' AND source_id=?`, native).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	latest, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return false, err
	}
	applied, err := time.Parse(time.RFC3339Nano, edited)
	return err == nil && !applied.Before(latest), nil
}

func SourceBlocked(tx *sql.Tx, id string) (bool, error) {
	var n int
	err := tx.QueryRow(`SELECT COUNT(*) FROM privacy_tombstones WHERE source_id=? AND kind IN ('source','message')`, id).Scan(&n)
	return n > 0, err
}

// sourceChunk keeps each batched lookup well under SQLite's bound-variable limit.
const sourceChunk = 500

// SourcesBlocked is SourceBlocked for a whole list at once. A source list can be thousands of IDs (older
// rows are flat), and this runs while the one write connection is held: one statement per chunk, not
// per ID. A link to a chat turn whose index entries are gone, or going (PruneChatHolders), also blocks: nothing could
// follow it. A turn removed because it read a changed message keeps its entries while something links to it, and for
// as long as a turn can run, so a reply that read only that turn is not refused, and a withdrawal still reaches it
// (see ChatReaders).
func SourcesBlocked(tx *sql.Tx, keys []string) (bool, error) {
	return sourcesBlocked(tx, keys, `t.kind IN ('source','message')`)
}

// SourcesBlockedAsOf is SourcesBlocked for a turn that took SettledMark before reading anything: a source
// whose edit settled by then does not block it, because what the turn read is the edited text. A person who agreed
// again (ReopenPerson) blocks only a turn that began before that: it may have read what they withdrew.
func SourcesBlockedAsOf(tx *sql.Tx, keys []string, asOf int64) (bool, error) {
	return sourcesBlocked(tx, keys, `t.kind IN ('source','message') AND NOT EXISTS(SELECT 1 FROM privacy_settled d WHERE d.source_id=t.source_id AND d.seq<=?)
		OR t.kind='`+agreedMark+`' AND EXISTS(SELECT 1 FROM privacy_settled d WHERE d.source_id=t.source_id AND d.seq>?)`, asOf, asOf)
}

func sourcesBlocked(tx *sql.Tx, keys []string, blocks string, args ...any) (bool, error) {
	for lo := 0; lo < len(keys); lo += sourceChunk {
		chunk := keys[lo:min(len(keys), lo+sourceChunk)]
		var n int
		err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM privacy_tombstones t WHERE t.kind IN ('source','message','`+agreedMark+`') AND t.source_id IN (`+strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")+`)
			AND (`+blocks+`))`, append(toAny(chunk), args...)...).Scan(&n)
		if err != nil || n > 0 {
			return n > 0, err
		}
	}
	return chatLinkGone(tx, keys)
}

// Settling an edit. A tombstone says a source changed; it does not say whether a reader saw the text
// before or after the change. For a deletion that does not matter: nothing may be built on the message from
// then on. An edit leaves a message to read, and a reply on the new text is an ordinary reply. Comparing
// times cannot tell the two apart: an edit's time is Discord's clock, not this computer's, and a turn can
// start after the intent is committed and still read the old text, until the source is changed.
//
// So order is taken from the database instead. When the worker has finished everything an edit asks for (the
// source changed, every reply that read the old text removed), it writes the source here, in a transaction
// after all of that. A turn reads the highest number before it reads anything. A settled number at or below
// the turn's therefore means every read of that turn came after the edit was finished, whatever the clocks
// say; a higher one, or none, leaves the tombstone blocking as before.
//
//   - Any later tombstone of the source removes it (the triggers in MigratePrivacy), so a turn is never
//     excused by an edit that has since been followed by another change.
//   - A source that was deleted or withdrawn is never written ('erased' tombstones): only an edit has a text
//     left to read. The tombstones stay, because they also keep a late capture from bringing old text back.
//   - AUTOINCREMENT never reuses a number, so a removed row cannot be mistaken for a later one.

// SettledMark is the number a turn takes before it reads anything: 0 when it cannot be read, which excuses
// nothing.
func SettledMark(db *storage.Store) int64 {
	if db == nil || !db.IsSQLite() {
		return 0
	}
	var mark int64
	if err := db.Reader().QueryRow(`SELECT COALESCE(MAX(seq),0) FROM privacy_settled`).Scan(&mark); err != nil {
		return 0
	}
	return mark
}

// SettleSources records that the edits of these sources are finished. Replacing a row gives it a new
// number, so a turn already under way stays blocked.
func SettleSources(tx *sql.Tx, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT OR REPLACE INTO privacy_settled(source_id) SELECT DISTINCT value FROM json_each(?) WHERE value<>'' AND value NOT IN (SELECT source_id FROM privacy_tombstones WHERE kind='erased')`, string(raw))
	return err
}

// TurnsBeforeTombstone reports whether every user turn of the message was written before the message's tombstone,
// as a turn an edit left is. One written after it is not what an edit left, and which change it followed is not known.
// A time that cannot be read says no.
func TurnsBeforeTombstone(tx *sql.Tx, native string) (bool, error) {
	var raw string
	if err := tx.QueryRow(`SELECT at FROM privacy_tombstones WHERE kind='message' AND source_id=?`, native).Scan(&raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) { // retention took it after the batch was read
			return false, nil
		}
		return false, err
	}
	tombstone, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return false, nil
	}
	rows, err := tx.Query(`SELECT created_at FROM chat_turns WHERE native_id=? AND role='user'`, native)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var created string
		if err := rows.Scan(&created); err != nil {
			return false, err
		}
		at, err := time.Parse(time.RFC3339Nano, created)
		if err != nil || at.After(tombstone) {
			return false, nil
		}
	}
	return true, rows.Err()
}

// KeepMessageWords records a revision of a message whose words are those the bot holds: the stored message's, or
// when the channel stores none, those of every turn of the message (a merged or described turn holds more than the
// message, and is not the same), or, with no turn either, the window's (windowSame). Only the stored revision moves.
// It reports false, changing nothing, when no copy shows the words to be the same.
func KeepMessageWords(tx *sql.Tx, native, content, at string, windowSame bool) (bool, error) {
	var observation, old, edited string
	err := tx.QueryRow(`SELECT observation_id,content,edited_at FROM memory_observations WHERE platform='discord' AND native_message_id=? AND deleted_at=''`, native).Scan(&observation, &old, &edited)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		var turns, same int
		err := tx.QueryRow(`SELECT COUNT(*), COALESCE(SUM(content=?),0) FROM chat_turns WHERE native_id=? AND role='user'`, content, native).Scan(&turns, &same)
		if err != nil {
			return false, err
		}
		kept := windowSame
		if turns > 0 {
			kept = turns == same
		}
		if !kept {
			return false, nil
		}
		return true, recordKeptRevision(tx, native, at)
	case err != nil:
		return false, err
	case old != content:
		return false, nil
	}
	if err := recordKeptRevision(tx, native, at); err != nil {
		return false, err
	}
	current, err := currentMessageRevision(tx, native, at)
	if err != nil || !current || revisionOlder(at, edited) {
		return err == nil, err // an old event, its words the same as the newer ones: nothing to move
	}
	_, err = tx.Exec(`UPDATE memory_observations SET edited_at=? WHERE observation_id=?`, at, observation)
	return err == nil, err
}

// recordKeptRevision remembers the newest revision that kept the words, or that a stored copy came with. A channel without
// capture has no other place for it, and with capture the revision checks read the tombstone first and find none.
func recordKeptRevision(tx *sql.Tx, native, at string) error {
	if parsed, err := time.Parse(time.RFC3339Nano, at); err == nil {
		at = parsed.UTC().Format("2006-01-02T15:04:05.000000000Z")
	}
	_, err := tx.Exec(`INSERT INTO message_kept_revisions(native_id,at) VALUES(?,?) ON CONFLICT(native_id) DO UPDATE SET at=MAX(at,excluded.at)`, native, at)
	return err
}

// EditRecorded reports whether the message's tombstone already is this revision: its intent has been committed, and
// its job is in the queue or done. A second delivery of the same event has nothing to add, and writing the tombstone
// again would undo the settling and take a new number (SettleSources). q is a connection or a transaction.
func EditRecorded(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, native string, at time.Time) (bool, error) {
	var raw string
	err := q.QueryRowContext(ctx, `SELECT at FROM privacy_tombstones WHERE kind='message' AND source_id=?`, native).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	latest, err := time.Parse(time.RFC3339Nano, raw)
	return err == nil && latest.Equal(at), nil
}

// EditSuperseded reports whether the message has a newer revision than at (a later edit, or its deletion), so that a
// delivery of at comes too late: the stored words refuse it (currentMessageRevision), and the reply on the newest words,
// the live window and the queue must too. q is a connection or a transaction.
func EditSuperseded(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, native string, at time.Time) (bool, error) {
	var raw string
	err := q.QueryRowContext(ctx, `SELECT at FROM privacy_tombstones WHERE kind='message' AND source_id=?`, native).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	latest, err := time.Parse(time.RFC3339Nano, raw)
	return err == nil && latest.After(at), nil
}

// KeptRevisionNewer reports whether an edit that kept the message's words is newer than at, so that a change at
// at comes too late to be applied. q is a connection or a transaction.
func KeptRevisionNewer(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, native string, at time.Time) (bool, error) {
	var raw string
	err := q.QueryRowContext(ctx, `SELECT at FROM message_kept_revisions WHERE native_id=?`, native).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	kept, err := time.Parse(time.RFC3339Nano, raw)
	return err == nil && kept.After(at), nil
}

// revisionOlder reports whether at is before the stored revision; a time that cannot be read is not.
func revisionOlder(at, stored string) bool {
	a, errA := time.Parse(time.RFC3339Nano, at)
	b, errB := time.Parse(time.RFC3339Nano, stored)
	return errA == nil && errB == nil && a.Before(b)
}

// EditFinished reports whether this revision of the message was settled and nothing has changed the message since
// (any later tombstone removes the settled row). at is the job's revision.
func EditFinished(db *storage.Store, message, at string) (bool, error) {
	wanted, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return false, nil
	}
	var raw string
	err = db.Reader().QueryRow(`SELECT t.at FROM privacy_settled d JOIN privacy_tombstones t ON t.kind='message' AND t.source_id=d.source_id WHERE d.source_id=?`, message).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	latest, err := time.Parse(time.RFC3339Nano, raw)
	return err == nil && latest.Equal(wanted), nil
}

// chatLinkGone reports whether any of the keys is a link to a chat turn that nothing can be followed through: the turn
// is not there, and its index entries are not either or are about to go (a mark of PruneChatHolders), or the link cannot
// be read.
func chatLinkGone(tx *sql.Tx, keys []string) (bool, error) {
	var links []string
	for _, key := range keys {
		digits, ok := strings.CutPrefix(key, chatHolderPrefix)
		if !ok {
			continue
		}
		if _, err := strconv.ParseInt(digits, 10, 64); err != nil {
			return true, nil
		}
		links = append(links, key)
	}
	if len(links) == 0 {
		return false, nil
	}
	raw, err := json.Marshal(links)
	if err != nil {
		return false, err
	}
	var gone bool
	err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM json_each(?) j
		WHERE NOT EXISTS(SELECT 1 FROM chat_turns t WHERE t.id=CAST(substr(j.value,6) AS INTEGER))
			AND (NOT EXISTS(SELECT 1 FROM evidence_holders h WHERE h.holder_id=j.value AND h.holder_kind='chat')
				OR EXISTS(SELECT 1 FROM privacy_tombstones m WHERE m.kind='`+pruningMark+`' AND m.source_id=j.value)))`, string(raw)).Scan(&gone)
	return gone, err
}

// chatHolderPrefix names a chat turn as a holder in evidence_refs, and as a source of a later turn.
const chatHolderPrefix = "chat:"

// ChatLink is what a turn built on a chat turn holds instead of a copy of that turn's sources.
func ChatLink(id int64) string { return chatHolderPrefix + strconv.FormatInt(id, 10) }

// ChatLineage closes the link graph for a withdrawal: every chat turn built on any of the keys, directly or through other
// turns, however long ago those turns left the kept window (their index entries stay while anything
// links to them, see PruneChatHolders). Call it in a write transaction and tombstone the result there:
// a turn committed before that transaction is found here, and one committed after it sees the tombstone
// of the turn it links to and refuses itself.
func ChatLineage(tx *sql.Tx, keys []string) ([]string, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(keys)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(`WITH RECURSIVE walk(name) AS (
			SELECT value FROM json_each(?)
			UNION
			SELECT h.holder_id FROM walk
				CROSS JOIN evidence_sources s ON s.source_id=walk.name
				CROSS JOIN evidence_links l ON l.source=s.id
				CROSS JOIN evidence_holders h ON h.id=l.holder
				WHERE h.holder_kind IN ('chat','chat_from')
		) SELECT name FROM walk WHERE name GLOB 'chat:*'`, string(raw))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ChatReaders lists the chat turns that read any of the keys themselves: the keys are in what they hold. A turn that
// only read such a turn is not among them. Its reader's words may carry what it read over, and that is what stays
// until it leaves the context (the user's decision of 2026-11-08, see the privacy page). A withdrawal has ChatLineage
// instead, and that walk goes on through these turns after they are removed: they stay indexed while anything links to
// them (PruneChatHolders). A copy of a reader (a thread's seed) holds its words and goes with it ('chat_from').
//
// Call it in a write transaction: a reply committed before it is found here, and one committed after it that read a
// key refuses itself on the key's own tombstone.
func ChatReaders(tx *sql.Tx, keys []string) ([]string, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(keys)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(`WITH RECURSIVE readers(name) AS (
			SELECT h.holder_id FROM json_each(?) j
				CROSS JOIN evidence_sources s ON s.source_id=j.value
				CROSS JOIN evidence_links l ON l.source=s.id
				CROSS JOIN evidence_holders h ON h.id=l.holder
				WHERE h.holder_kind IN ('chat','chat_from')
			UNION
			SELECT h.holder_id FROM readers
				CROSS JOIN evidence_sources s ON s.source_id=readers.name
				CROSS JOIN evidence_links l ON l.source=s.id
				CROSS JOIN evidence_holders h ON h.id=l.holder
				WHERE h.holder_kind='chat_from'
		) SELECT name FROM readers`, string(raw))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// TombstoneSources tombstones many sources in one statement.
func TombstoneSources(tx *sql.Tx, ids []string, at string) error {
	return tombstoneAs(tx, "source", ids, at)
}

// MarkChatTurnsGoing says these turns read a changed message and are about to be removed or rewritten: nothing reads
// them until then (RecentChatTurns). Unlike a source's tombstone it refuses no reply that has read them already: such
// a reply did not read the message, and PruneChatHolders leaves their entries for as long as one can still be running.
func MarkChatTurnsGoing(tx *sql.Tx, links []string, at string) error {
	return tombstoneAs(tx, "going", links, at)
}

func tombstoneAs(tx *sql.Tx, kind string, ids []string, at string) error {
	if len(ids) == 0 {
		return nil
	}
	if parsed, err := time.Parse(time.RFC3339Nano, at); err == nil {
		at = parsed.UTC().Format(tombstoneTime)
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO privacy_tombstones(kind,source_id,at) SELECT ?,value,? FROM json_each(?) WHERE true ON CONFLICT(kind,source_id) DO UPDATE SET at=MAX(privacy_tombstones.at,excluded.at)`, kind, at, string(raw))
	return err
}

// pruningMark is the tombstone kind of a gone chat turn whose index entries are being taken (PruneChatHolders). It says
// nothing about the source's words: only chatLinkGone reads it.
const pruningMark = "pruning"

// PruneChatHolders removes the index entries of chat turns that are gone and that nothing still kept builds on. A turn
// past the kept window stays indexed while a later turn links to it (the promise is that a withdrawal reaches every
// reply built on it, however old), so the entries of one chain go when its last reply goes.
//
// The order is what keeps that promise against a reply committing meanwhile, which may link to a turn that is gone as
// long as the turn is indexed (chatLinkGone). The set is computed and marked in one write transaction: a reply that
// committed before it is seen by the computation and keeps what it links to, and one that commits after it finds the
// mark and refuses itself, however few entries have been taken yet. The batches then take their time, and a mark goes
// only with the last entry of its turn, so a pass that stops anywhere is finished by the next one.
//
// A turn removed by a deletion is held out, and what it links to with it, while its 'going' tombstone is at or after
// goingFrom: a reply that read it before it went may still be running, and it read no deleted word (MarkChatTurnsGoing).
func (s *Store) PruneChatHolders(ctx context.Context, batch int, goingFrom time.Time) (int64, error) {
	if err := s.markChatHolders(ctx, goingFrom); err != nil {
		return 0, err
	}
	return s.takeMarkedChatHolders(ctx, batch)
}

// markChatHolders holds the write connection for the whole of the walk: 0.7 s on one core for a chain of 20,000 replies
// (postmortem 0006, BenchmarkMarkChatHolders), once a day. Walking from each kept turn is a few indexed lookups: the join
// order is fixed, because scanning every chat link for each of them is quadratic in the chain (postmortem 0004).
func (s *Store) markChatHolders(ctx context.Context, goingFrom time.Time) error {
	held := goingFrom.UTC().Format(tombstoneTime)
	return s.DB.WithWriterContext(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `WITH RECURSIVE kept(name) AS (
				SELECT src.source_id FROM evidence_sources src
					CROSS JOIN evidence_links l ON l.source=src.id
					CROSS JOIN evidence_holders h ON h.id=l.holder
					WHERE src.source_id GLOB 'chat:*' AND (h.holder_kind NOT IN ('chat','chat_from')
						OR EXISTS (SELECT 1 FROM chat_turns t WHERE t.id=CAST(substr(h.holder_id,6) AS INTEGER))
						OR EXISTS (SELECT 1 FROM privacy_tombstones g WHERE g.kind='going' AND g.source_id=h.holder_id AND g.at>=?))
				UNION
				SELECT src.source_id FROM kept
					CROSS JOIN evidence_holders h ON h.holder_id=kept.name AND h.holder_kind IN ('chat','chat_from')
					CROSS JOIN evidence_links l ON l.holder=h.id
					CROSS JOIN evidence_sources src ON src.id=l.source
					WHERE src.source_id GLOB 'chat:*'
			) INSERT INTO privacy_tombstones(kind,source_id,at)
			SELECT '`+pruningMark+`',h.holder_id,? FROM evidence_holders h
				WHERE h.holder_kind IN ('chat','chat_from')
					AND NOT EXISTS (SELECT 1 FROM chat_turns t WHERE t.id=CAST(substr(h.holder_id,6) AS INTEGER))
					AND NOT EXISTS (SELECT 1 FROM privacy_tombstones g WHERE g.kind='going' AND g.source_id=h.holder_id AND g.at>=?)
					AND h.holder_id NOT IN (SELECT name FROM kept)
			ON CONFLICT(kind,source_id) DO NOTHING`, held, s.nowT().UTC().Format(tombstoneTime), held)
		return err
	})
}

// takeMarkedChatHolders removes the entries of the marked turns, and each mark once its turn has none left. It reads
// the marks, not this pass's set: what an earlier pass left is finished here. A mark stays until then whatever has
// happened since: part of that turn's entries may be gone, and a link to it could no longer be followed.
func (s *Store) takeMarkedChatHolders(ctx context.Context, batch int) (int64, error) {
	rows, err := s.DB.Reader().QueryContext(ctx, `SELECT h.id FROM privacy_tombstones m
		CROSS JOIN evidence_holders h ON h.holder_id=m.source_id
		WHERE m.kind='`+pruningMark+`' AND h.holder_kind IN ('chat','chat_from')`)
	if err != nil {
		return 0, err
	}
	var holders []any
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		holders = append(holders, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return 0, err
	}
	var total int64
	for lo := 0; lo < len(holders); lo += sourceChunk {
		chunk := holders[lo:min(len(holders), lo+sourceChunk)]
		// bounded by rows, not holders: a holder written by an earlier release has thousands of entries
		query := `DELETE FROM evidence_links WHERE (source,holder) IN (SELECT source,holder FROM evidence_links WHERE holder IN (` + strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",") + `) LIMIT ?)`
		for {
			res, err := s.DB.DB.ExecContext(ctx, query, append(append([]any{}, chunk...), batch)...)
			if err != nil {
				return total, err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return total, err
			}
			total += n
			if n < int64(batch) {
				break
			}
			select {
			case <-ctx.Done():
				return total, ctx.Err()
			case <-time.After(50 * time.Millisecond): // others get the write connection in between
			}
		}
	}
	// the last entry of a turn takes its holder with it (evidence_links_cleanup), so an entry left keeps its mark
	_, err = s.DB.DB.ExecContext(ctx, `DELETE FROM privacy_tombstones WHERE kind='`+pruningMark+`'
		AND NOT EXISTS (SELECT 1 FROM evidence_holders h WHERE h.holder_id=privacy_tombstones.source_id AND h.holder_kind IN ('chat','chat_from'))`)
	return total, err
}

// uniqueSources joins source lists, in first-seen order, without repeats or empty IDs.
func uniqueSources(lists ...[]string) []string {
	seen := map[string]bool{}
	var out []string
	for _, list := range lists {
		for _, id := range list {
			if id != "" && !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	return out
}

// MessageBlocked reports whether a message must not be stored, shown or built upon: it was edited or deleted since the
// copy at hand was read, or its author withdrew their consent (AccountBlocked).
func MessageBlocked(tx *sql.Tx, native, account string) (bool, error) {
	var n int
	err := tx.QueryRow(`SELECT COUNT(*) FROM privacy_tombstones WHERE kind='message' AND source_id=? AND source_id<>''`, native).Scan(&n)
	if err != nil || n > 0 {
		return n > 0, err
	}
	return AccountBlocked(tx, native, account)
}

// copyBlocked is MessageBlocked for a copy of a message that is about to be stored and has the words of its author's edit
// at edited (RFC 3339, "" when it does not say). An edit's tombstone keeps the words from before the edit out, and a copy at
// least as new as the edit has none of them: it was read after it, or was given its words while it waited. revision is then
// what the row says it was edited at, so that it counts as up to date (ObservationCurrent). A deletion is final.
func copyBlocked(tx *sql.Tx, native, account, edited string) (revision string, blocked bool, err error) {
	var raw string
	var erased bool
	err = tx.QueryRow(`SELECT t.at,EXISTS(SELECT 1 FROM privacy_tombstones e WHERE e.kind='erased' AND e.source_id=t.source_id)
		FROM privacy_tombstones t WHERE t.kind='message' AND t.source_id=? AND t.source_id<>''`, native).Scan(&raw, &erased)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return "", false, err
	default:
		changed, errChanged := time.Parse(time.RFC3339Nano, raw)
		holds, errHolds := time.Parse(time.RFC3339Nano, edited)
		if erased || errChanged != nil || errHolds != nil || holds.Before(changed) {
			return "", true, nil
		}
		revision = edited
	}
	blocked, err = AccountBlocked(tx, native, account)
	return revision, blocked, err
}

// When a person withdraws their consent, their account gets a tombstone. It refuses what they wrote up to its time,
// however late that arrives: a message on its way, a waiting event, a page of the channel's history, a crash replayed, a
// backup put back. While they do not consent, it refuses everything else of theirs too. When they agree again its time
// moves to that moment (AgreeAgain), so what they wrote in between stays out for good as well, and what they write from
// then on is theirs to have remembered.
//
// The time compared is the one at which the message was written, which its Discord ID holds. When it arrived says nothing,
// and a message without such an ID is refused.

// AccountBlocked reports whether the account's tombstone refuses this message of theirs.
func AccountBlocked(tx *sql.Tx, native, account string) (bool, error) {
	if account == "" {
		return false, nil
	}
	var raw string
	err := tx.QueryRow(`SELECT at FROM privacy_tombstones WHERE kind='account' AND source_id=?`, account).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	until, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil || !WrittenAfter(native, until) {
		return true, nil
	}
	return memoryWithdrawn(tx, account)
}

// AccountCoversSQL is the same rule of time for a statement over many rows, native and account being its columns: true
// for what was written up to the account's tombstone, and wherever that cannot be told. Consent is not looked at.
func AccountCoversSQL(native, account string) string {
	return `EXISTS(SELECT 1 FROM privacy_tombstones w WHERE w.kind='account' AND w.source_id=` + account + ` AND w.source_id<>''
		AND NOT COALESCE(w.at GLOB '[0-9][0-9][0-9][0-9]-*T*Z' AND w.at < (SELECT strftime('%Y-%m-%dT%H:%M:%S',ms/1000,'unixepoch')||printf('.%03d000000Z',ms%1000)
			FROM (SELECT (CAST(id AS INTEGER)>>22)+` + strconv.FormatInt(discordEpoch, 10) + ` AS ms FROM (SELECT CASE WHEN substr(` + native + `,1,3)='dc:' THEN substr(` + native + `,4) ELSE ` + native + ` END AS id)
				WHERE id NOT GLOB '*[^0-9]*' AND length(id)<=19 AND CAST(id AS INTEGER) BETWEEN 4194304 AND 9223372036854775806)),0))`
}

// memoryWithdrawn reports whether the person does not consent to being remembered right now. A store that is used without
// the service has no consents, and nobody who withdrew one.
func memoryWithdrawn(tx *sql.Tx, account string) (bool, error) {
	var kept, out bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='consent_state')`).Scan(&kept); err != nil || !kept {
		return false, err
	}
	err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM consent_state WHERE user_id=? AND scope='memory' AND status='withdrawn')`, account).Scan(&out)
	return out, err
}

// discordEpoch is the first moment a Discord ID can name, in milliseconds.
const discordEpoch = 1420070400000

// MessageTime is when a message was written, as its Discord ID says. The ID of a command, "dc:" and Discord's number, is
// of the same kind. ok is false for an ID that holds no time.
func MessageTime(native string) (at time.Time, ok bool) {
	n, err := strconv.ParseUint(strings.TrimPrefix(native, "dc:"), 10, 63)
	if err != nil || n < 1<<22 {
		return time.Time{}, false
	}
	return time.UnixMilli(int64(n>>22) + discordEpoch), true
}

// WrittenAfter reports whether the message was certainly written after t.
func WrittenAfter(native string, t time.Time) bool {
	at, ok := MessageTime(native)
	return ok && at.After(t)
}

// ConsentTime is how the time of a person's decision about consent is written: as precise as the clock, in one width.
func ConsentTime(at time.Time) string { return at.UTC().Format(tombstoneTime) }

// AgreedSince reads the time a person agreed at. Only what was written after it counts (WrittenAfter). An earlier release
// wrote it down in whole seconds, which does not say when in that second it was: it counts from the end of it.
func AgreedSince(stored string) (time.Time, error) {
	at, err := time.Parse(time.RFC3339Nano, stored)
	if err == nil && !strings.Contains(stored, ".") {
		at = at.Add(time.Second - time.Millisecond) // the last one Discord can name in that second
	}
	return at, err
}

// AgreeAgain moves the account's tombstone to the moment the person agreed again, whichever of the two is later by the
// clocks: from now on it refuses what they wrote up to then.
func AgreeAgain(tx *sql.Tx, account string, at time.Time) error {
	if account == "" {
		return nil
	}
	_, err := tx.Exec(`INSERT INTO privacy_tombstones(kind,source_id,at) VALUES('account',?,?) ON CONFLICT(kind,source_id) DO UPDATE SET at=excluded.at`,
		account, at.UTC().Format(tombstoneTime))
	return err
}

// agreedMark is the tombstone kind that takes the place of a person's own ('source' and 'erased' on their reference) once
// they agreed again and nothing of them is left to erase. Its time is that of the account's tombstone.
const agreedMark = "agreed"

// ReopenPerson lets what is about the person be kept again: their conversation with the bot, what it notes about them.
// Call it when everything their withdrawal erases is gone. Like a settled edit it takes a number, so that a turn that
// began before it, and may have read what is gone, is still refused (SourcesBlockedAsOf).
func ReopenPerson(tx *sql.Tx, account string) error {
	ref := PersonRef(account)
	if ref == "" {
		return nil
	}
	if _, err := tx.Exec(`DELETE FROM privacy_tombstones WHERE kind IN ('source','erased') AND source_id=?`, ref); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO privacy_tombstones(kind,source_id,at) SELECT '`+agreedMark+`',?,at FROM privacy_tombstones WHERE kind='account' AND source_id=?
		ON CONFLICT(kind,source_id) DO UPDATE SET at=excluded.at`, ref, account); err != nil {
		return err
	}
	return SettleSources(tx, []string{ref})
}

// PersonBlocked is SourceBlocked for a person, asked for something about them that rests on these stored messages. After
// they agreed again it still refuses what rests only on messages from before that, whoever wrote them.
func PersonBlocked(tx *sql.Tx, ref string, observations []string) (bool, error) {
	if blocked, err := SourceBlocked(tx, ref); err != nil || blocked {
		return blocked, err
	}
	var raw string
	err := tx.QueryRow(`SELECT at FROM privacy_tombstones WHERE kind='`+agreedMark+`' AND source_id=?`, ref).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	agreed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return true, nil
	}
	ids, err := json.Marshal(observations)
	if err != nil {
		return false, err
	}
	rows, err := tx.Query(`SELECT COALESCE(native_message_id,'') FROM memory_observations WHERE observation_id IN (SELECT value FROM json_each(?))`, string(ids))
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var native string
		if err := rows.Scan(&native); err != nil {
			return false, err
		}
		if WrittenAfter(native, agreed) {
			return false, nil
		}
	}
	return true, rows.Err()
}

// PersonRef is the same one-way account reference used by every holder of source text.
func PersonRef(account string) string {
	if account == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("masamong-person:" + account))
	return hex.EncodeToString(sum[:8])
}

func IndexSourceRefs(tx *sql.Tx, kind, id string, keys []string) error {
	keys = append([]string{}, keys...)
	raw, _ := json.Marshal(keys)
	rows, err := tx.Query(`SELECT value FROM memory_leaves l,json_each(l.observation_ids) WHERE l.leaf_id IN (SELECT value FROM json_each(?))`, string(raw))
	if err != nil {
		return err
	}
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			rows.Close()
			return err
		}
		keys = append(keys, key)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	raw, _ = json.Marshal(keys)
	_, err = tx.Exec(`INSERT OR IGNORE INTO evidence_refs(source_id,holder_kind,holder_id) SELECT value,?,? FROM json_each(?) WHERE value<>''`, kind, id, string(raw))
	return err
}
