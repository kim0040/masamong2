package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// StoredLeaf is a leaf with its vectors (ScanLeafVectorBatches).
type StoredLeaf struct {
	LeafID              string
	LeafVec, SummaryVec []byte
}

// PendingLeaf is a closed leaf still missing a summary and/or vectors.
type PendingLeaf struct {
	LeafID     string
	Room       string
	EndTime    string // time of its last message, as stored
	Body       string
	Summary    string
	NeedLeaf   bool
	NeedSumm   bool
	NeedSumVec bool
	// RefreshLeaf bypasses same-space caches while repairing a changed provider width.
	RefreshLeaf bool
}

// Pending lists closed leaves of the rooms that still need work for this embedding space.
func (s *Store) Pending(rooms []string, space string, withSummaries bool, limit int, recipe ...string) ([]PendingLeaf, error) {
	return s.PendingAtWidth(rooms, space, withSummaries, limit, 0, recipe...)
}

// PendingAtWidth also queues vectors unlike the target leaf width. Zero preserves usual pending rules.
func (s *Store) PendingAtWidth(rooms []string, space string, withSummaries bool, limit, dims int, recipe ...string) ([]PendingLeaf, error) {
	return s.pendingAtWidth(rooms, space, withSummaries, limit, dims, nil, recipe...)
}

// PendingAmong is PendingAtWidth restricted to the leaves named in among, without a limit: the pending
// work of a set chosen earlier (a batch preparation's workset). Other leaves are skipped as they are read.
func (s *Store) PendingAmong(rooms []string, space string, withSummaries bool, among map[string]bool, dims int, recipe ...string) ([]PendingLeaf, error) {
	return s.pendingAtWidth(rooms, space, withSummaries, 0, dims, func(p PendingLeaf) bool { return among[p.LeafID] }, recipe...)
}

// PendingWhere is PendingAtWidth without a limit, restricted to the leaves keep accepts. A refused leaf is dropped as
// it is read, so a long listing that is only counted is never held in memory.
func (s *Store) PendingWhere(rooms []string, space string, withSummaries bool, dims int, keep func(PendingLeaf) bool, recipe ...string) ([]PendingLeaf, error) {
	return s.pendingAtWidth(rooms, space, withSummaries, 0, dims, keep, recipe...)
}

func (s *Store) pendingAtWidth(rooms []string, space string, withSummaries bool, limit, dims int, keep func(PendingLeaf) bool, recipe ...string) ([]PendingLeaf, error) {
	if len(rooms) == 0 {
		return nil, nil
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(rooms)), ",")
	needLeaf := `leaf_vec IS NULL OR embed_space<>?`
	args := []any{space}
	refresh := `0`
	if dims > 0 {
		needLeaf += ` OR length(leaf_vec)<>?`
		args = append(args, 2*dims)
		refresh = `leaf_vec IS NOT NULL AND embed_space=? AND length(leaf_vec)<>?`
		args = append(args, space, 2*dims)
	}
	for _, r := range rooms {
		args = append(args, r)
	}
	// a summary vector of another length than the leaf's is from an earlier dimensionality
	q := `SELECT leaf_id, room, end_time, body, summary, ` + needLeaf + `, ` + refresh + `,
		CASE WHEN summary_vec IS NULL OR length(summary_vec)<>length(leaf_vec) THEN 1 ELSE 0 END
		FROM memory_leaves WHERE ` + activeLeaves + ` AND closed=1 AND room IN (` + ph + `) AND (` + needLeaf
	args = append(args, space)
	if dims > 0 {
		args = append(args, 2*dims)
	}
	if withSummaries {
		q += ` OR summary='' OR summary_vec IS NULL OR length(summary_vec)<>length(leaf_vec)`
	}
	q += `)`
	if len(recipe) > 0 {
		q += ` AND recipe=?`
		args = append(args, recipe[0])
	}
	q += ` ORDER BY room, leaf_id`
	if limit > 0 {
		q += fmt.Sprintf(" LIMIT %d", limit)
	}
	rows, err := s.DB.Reader().Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PendingLeaf
	for rows.Next() {
		var p PendingLeaf
		var needLeaf, needSumVec bool
		if err := rows.Scan(&p.LeafID, &p.Room, &p.EndTime, &p.Body, &p.Summary, &needLeaf, &p.RefreshLeaf, &needSumVec); err != nil {
			return nil, err
		}
		p.NeedLeaf = needLeaf
		p.NeedSumm = withSummaries && p.Summary == ""
		p.NeedSumVec = withSummaries && (needSumVec || p.NeedSumm)
		if keep != nil && !keep(p) {
			continue
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ErrTooLate is a result that was not stored, because nobody wanted it any more when its turn came.
var ErrTooLate = errors.New("memory: the result is of no use any more")

// writeWanted runs a write unless wanted (nil: always) says no. It is asked when nobody else can write: a result that was
// of use when it arrived may have waited for the database until something newer was stored.
func (s *Store) writeWanted(wanted func() bool, write func(*sql.Tx) error) error {
	return s.DB.WithWriter(func(tx *sql.Tx) error {
		if wanted != nil && !wanted() {
			return ErrTooLate
		}
		return write(tx)
	})
}

// SaveLeafVector stores a leaf vector (float16) for the space, if it is still wanted (writeWanted). A vector from another
// space is moved to the embedding cache first (switching the model back reuses it without paying again), and the
// leaf's summary vector, which belongs to the old space, is dropped so the next pass re-embeds it.
func (s *Store) SaveLeafVector(wanted func() bool, id, space string, vec []byte, expectedBody ...string) error {
	return s.writeWanted(wanted, func(tx *sql.Tx) error {
		_, err := s.saveLeafVectorTx(tx, id, space, vec, expectedBody)
		return err
	})
}

// saveLeafVectorTx is SaveLeafVector in tx; written is false when the leaf is gone or its text changed.
func (s *Store) saveLeafVectorTx(tx *sql.Tx, id, space string, vec []byte, expectedBody []string) (written bool, err error) {
	if len(expectedBody) > 0 {
		ok, err := leafSnapshotCurrent(tx, id, expectedBody)
		if err != nil || !ok {
			return false, err
		}
	}
	var old, body, summary string
	var oldVec, oldSum []byte
	q := `SELECT embed_space, body, summary, leaf_vec, summary_vec FROM memory_leaves WHERE leaf_id=?`
	if s.tidb() {
		q += ` FOR UPDATE`
	}
	err = tx.QueryRow(q, id).
		Scan(&old, &body, &summary, &oldVec, &oldSum)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if old != space {
		archive := map[string][]byte{}
		if old != "" && len(oldVec) > 0 {
			archive[CacheKey(old, "document", body)] = oldVec
		}
		if old != "" && summary != "" && len(oldSum) > 0 {
			archive[CacheKey(old, "document", summary)] = oldSum
		}
		if err := s.putCachedTx(tx, archive, ""); err != nil {
			return false, err
		}
		oldSum = nil
	}
	if _, err = tx.Exec(`UPDATE memory_leaves SET leaf_vec=?, summary_vec=?, embed_space=?, updated_at=? WHERE leaf_id=?`, vec, oldSum, space, s.now(), id); err != nil {
		return false, err
	}
	return true, nil
}

// SharedLeaf is another leaf with the same text that already has vectors in the space.
type SharedLeaf struct {
	LeafVec    []byte
	Summary    string
	SummaryVec []byte
}

// LeafWithBody finds a leaf of the same text embedded in the space (a leaf re-cut by another recipe or
// re-imported): its vectors are reused instead of embedding the text again.
func (s *Store) LeafWithBody(body, space, except string) (SharedLeaf, bool) {
	var l SharedLeaf
	err := s.DB.Reader().QueryRow(`SELECT leaf_vec, summary, summary_vec FROM memory_leaves
		WHERE body_hash=? AND embed_space=? AND leaf_vec IS NOT NULL AND leaf_id<>? LIMIT 1`, hashText(body), space, except).
		Scan(&l.LeafVec, &l.Summary, &l.SummaryVec)
	return l, err == nil && len(l.LeafVec) > 0
}

// ShrinkSpace moves leaves embedded in a larger space of the same model to the target space by
// keeping each vector's first components (Matryoshka/MRL, the same truncation fitDims applies to fresh
// embeddings), so lowering models.embed.dimensions needs no paid re-embedding. It returns the leaves
// moved.
func (s *Store) ShrinkSpace(from, to string, shrink func([]byte) []byte) (int, error) {
	if from == to {
		return 0, nil
	}
	moved := 0
	for {
		rows, err := s.DB.Reader().Query(`SELECT leaf_id, leaf_vec, summary_vec FROM memory_leaves
			WHERE embed_space=? AND leaf_vec IS NOT NULL LIMIT 500`, from)
		if err != nil {
			return moved, err
		}
		type upd struct {
			id       string
			leaf, sm []byte
		}
		var batch []upd
		for rows.Next() {
			var u upd
			if err := rows.Scan(&u.id, &u.leaf, &u.sm); err != nil {
				rows.Close()
				return moved, err
			}
			u.leaf = shrink(u.leaf)
			if len(u.sm) > 0 {
				u.sm = shrink(u.sm)
			}
			batch = append(batch, u)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return moved, err
		}
		if len(batch) == 0 {
			return moved, nil
		}
		err = s.DB.WithWriter(func(tx *sql.Tx) error {
			for _, u := range batch {
				if _, err := tx.Exec(`UPDATE memory_leaves SET leaf_vec=?, summary_vec=?, embed_space=?, updated_at=? WHERE leaf_id=? AND embed_space=?`,
					u.leaf, u.sm, to, s.now(), u.id, from); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return moved, err
		}
		moved += len(batch)
	}
}

// Spaces lists the embedding spaces leaves are stored in.
func (s *Store) Spaces() ([]string, error) {
	rows, err := s.DB.Reader().Query(`SELECT DISTINCT embed_space FROM memory_leaves WHERE embed_space<>''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var sp string
		if err := rows.Scan(&sp); err != nil {
			return nil, err
		}
		out = append(out, sp)
	}
	return out, rows.Err()
}

// SaveSummary stores a summary and (optionally) its vector, if they are still wanted (writeWanted).
func (s *Store) SaveSummary(wanted func() bool, id, summary string, vec []byte, expectedBody ...string) error {
	_, err := s.ReplaceSummary(wanted, id, summary, vec, expectedBody...)
	return err
}

// ReplaceSummary is SaveSummary; written is false when the leaf is gone or its text changed.
func (s *Store) ReplaceSummary(wanted func() bool, id, summary string, vec []byte, expectedBody ...string) (written bool, err error) {
	err = s.writeWanted(wanted, func(tx *sql.Tx) error {
		written, err = s.saveSummaryTx(tx, id, summary, vec, expectedBody)
		return err
	})
	return written && err == nil, err
}

// saveSummaryTx is SaveSummary in tx; written is false when the leaf is gone or its text changed.
func (s *Store) saveSummaryTx(tx *sql.Tx, id, summary string, vec []byte, expectedBody []string) (written bool, err error) {
	ok, err := leafSnapshotCurrent(tx, id, expectedBody)
	if err != nil || !ok {
		return false, err
	}
	if _, err = tx.Exec(`UPDATE memory_leaves SET summary=?, summary_vec=?, updated_at=? WHERE leaf_id=?`, summary, vec, s.now(), id); err != nil {
		return false, err
	}
	return true, nil
}

// LeafMeta is a searchable leaf without its vectors. The two lists are JSON as stored: an index is built from every leaf
// of a history, and nearly all of the lists say what it knows already.
type LeafMeta struct {
	LeafID, Room, Body, BodyHash, Summary string
	First                                 string // the first of its messages
	N                                     int
	ObservationIDs, Speakers              string
	LeafLen, SummaryLen                   int // the vectors' sizes in bytes
}

// ScanLeafMeta reads every leaf of the rooms that has a vector in the space (the searchable set) without the vectors:
// rebuilding the index fetches only those it does not already hold (LeafVectors), instead of reading every vector of
// the history again, which over a network (TiDB) is hundreds of MB per rebuild for a long history.
func (s *Store) ScanLeafMeta(rooms []string, space, recipe string, fn func(LeafMeta)) error {
	if len(rooms) == 0 {
		return nil
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(rooms)), ",")
	args := []any{space}
	for _, r := range rooms {
		args = append(args, r)
	}
	rows, err := s.DB.Reader().Query(`SELECT leaf_id, room, first_observation_id, n, observation_ids, body, body_hash, speakers, summary,
		length(leaf_vec), COALESCE(length(summary_vec), 0)
		FROM memory_leaves WHERE leaf_vec IS NOT NULL AND embed_space=? AND room IN (`+ph+`) AND `+activeLeaves+` AND recipe=?`, append(args, recipe)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var l LeafMeta
		if err := rows.Scan(&l.LeafID, &l.Room, &l.First, &l.N, &l.ObservationIDs, &l.Body, &l.BodyHash, &l.Speakers, &l.Summary,
			&l.LeafLen, &l.SummaryLen); err != nil {
			return err
		}
		fn(l)
	}
	return rows.Err()
}

// LeafVectors returns the leaf and summary vectors of the given leaves, keyed by leaf ID.
func (s *Store) LeafVectors(ids []string) (map[string][2][]byte, error) {
	out := make(map[string][2][]byte, len(ids))
	for lo := 0; lo < len(ids); lo += 500 {
		chunk := ids[lo:min(len(ids), lo+500)]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		ph := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		rows, err := s.DB.Reader().Query(`SELECT leaf_id, leaf_vec, summary_vec FROM memory_leaves WHERE leaf_id IN (`+ph+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			var lv, sv []byte
			if err := rows.Scan(&id, &lv, &sv); err != nil {
				rows.Close()
				return nil, err
			}
			out[id] = [2][]byte{lv, sv}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// EmbeddedElsewhere reports whether there are messages and leaves with a vector, but none in space (the
// embedding space search reads): the embedding model changed, and search finds nothing by meaning until the
// leaves are embedded again. It stops at the first rows that answer it, where counting reads every leaf.
func (s *Store) EmbeddedElsewhere(space string) (bool, error) {
	var here, elsewhere bool
	if err := s.DB.Reader().QueryRow(`SELECT EXISTS(SELECT 1 FROM memory_leaves WHERE leaf_vec IS NOT NULL AND embed_space=? AND `+activeLeaves+`)`, space).
		Scan(&here); err != nil || here {
		return false, err
	}
	err := s.DB.Reader().QueryRow(`SELECT EXISTS(SELECT 1 FROM memory_leaves WHERE leaf_vec IS NOT NULL AND ` + activeLeaves + `)
		AND EXISTS(SELECT 1 FROM memory_observations WHERE deleted_at='')`).Scan(&elsewhere)
	return elsewhere, err
}

// RoomText is how much embedded text a room holds.
type RoomText struct {
	Leaves int
	Chars  int64
}

// EmbeddedRooms returns, per room, the leaves that have a vector and the characters of their bodies
// and summaries: what another embedding model would have to embed again.
func (s *Store) EmbeddedRooms() (map[string]RoomText, error) {
	rows, err := s.DB.Reader().Query(`SELECT room, COUNT(*), COALESCE(SUM(LENGTH(body)+LENGTH(summary)),0) FROM memory_leaves WHERE leaf_vec IS NOT NULL AND ` + activeLeaves + ` GROUP BY room`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]RoomText{}
	for rows.Next() {
		var room string
		var t RoomText
		if err := rows.Scan(&room, &t.Leaves, &t.Chars); err != nil {
			return nil, err
		}
		out[room] = t
	}
	return out, rows.Err()
}

// LeafVectorWidths reads the range of active float16 widths without fetching vector BLOBs or
// allocating the history's metadata. Both are zero before the first embedded leaf.
func (s *Store) LeafVectorWidths(space, recipe string) (lo, hi int, err error) {
	err = s.DB.Reader().QueryRow(`SELECT COALESCE(MIN(length(leaf_vec)),0), COALESCE(MAX(length(leaf_vec)),0)
		FROM memory_leaves WHERE embed_space=? AND recipe=? AND `+activeLeaves+`
		AND leaf_vec IS NOT NULL AND length(leaf_vec)>0 AND length(leaf_vec)%2=0`, space, recipe).Scan(&lo, &hi)
	return lo / 2, hi / 2, err
}

// LeafVectorMode chooses the most common active width; ties choose the smaller width consistently.
func (s *Store) LeafVectorMode(space, recipe string) (int, error) {
	var bytes int
	err := s.DB.Reader().QueryRow(`SELECT length(leaf_vec) FROM memory_leaves
		WHERE embed_space=? AND recipe=? AND `+activeLeaves+`
		AND leaf_vec IS NOT NULL AND length(leaf_vec)>0 AND length(leaf_vec)%2=0
		GROUP BY length(leaf_vec) ORDER BY COUNT(*) DESC, length(leaf_vec) LIMIT 1`, space, recipe).Scan(&bytes)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return bytes / 2, err
}

// LeafWidthRepairRooms reads only room names, so background passes can repair quiet rooms too.
func (s *Store) LeafWidthRepairRooms(space, recipe string, dims int) ([]string, error) {
	rows, err := s.DB.Reader().Query(`SELECT DISTINCT room FROM memory_leaves
		WHERE embed_space=? AND recipe=? AND `+activeLeaves+`
		AND closed=1 AND leaf_vec IS NOT NULL AND length(leaf_vec)<>? ORDER BY room`, space, recipe, 2*dims)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var rooms []string
	for rows.Next() {
		var room string
		if err := rows.Scan(&room); err != nil {
			return nil, err
		}
		rooms = append(rooms, room)
	}
	return rooms, rows.Err()
}

// LeafVectorDims is the uniform active leaf width. With mixed widths no message space is comparable
// to all leaves, so it returns zero rather than choosing a differently ordered first row.
func (s *Store) LeafVectorDims(space, recipe string) (int, error) {
	lo, hi, err := s.LeafVectorWidths(space, recipe)
	if lo != hi {
		return 0, err
	}
	return lo, err
}
