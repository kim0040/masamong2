package store

import "strings"

// summarizedLeaves are the searched leaves of a recipe and a space that have a summary.
const summarizedLeaves = `summary<>'' AND closed=1 AND leaf_vec IS NOT NULL AND embed_space=? AND recipe=? AND ` + activeLeaves

// StoredSummary is a leaf's summary without the leaf's text.
type StoredSummary struct{ LeafID, Room, Summary string }

// SummariesAfter reads the next summaries of a space and a recipe, in the order of their leaf ids. Fewer than limit
// means there are no more. It takes no rooms: with them the database would read and sort the rooms again for every page.
func (s *Store) SummariesAfter(after string, limit int, space, recipe string) ([]StoredSummary, error) {
	rows, err := s.DB.Reader().Query(`SELECT leaf_id, room, summary FROM memory_leaves WHERE leaf_id>? AND `+summarizedLeaves+`
		ORDER BY leaf_id LIMIT ?`, after, space, recipe, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StoredSummary
	for rows.Next() {
		var l StoredSummary
		if err := rows.Scan(&l.LeafID, &l.Room, &l.Summary); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// SummarizedLeaf is a leaf with the summary it has now.
type SummarizedLeaf struct {
	LeafID, Room, Body, Summary string
	VecLen                      int // the size of the leaf's vector in bytes; its summary's has the same
}

// SummarizedLeaves reads the named leaves, at most a few hundred, in the order of their ids. One that has no summary in
// this space and recipe any more is left out.
func (s *Store) SummarizedLeaves(ids []string, space, recipe string) ([]SummarizedLeaf, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	args := append(toAny(ids), space, recipe)
	rows, err := s.DB.Reader().Query(`SELECT leaf_id, room, body, summary, length(leaf_vec) FROM memory_leaves
		WHERE leaf_id IN (`+strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")+`) AND `+summarizedLeaves+` ORDER BY leaf_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SummarizedLeaf
	for rows.Next() {
		var l SummarizedLeaf
		if err := rows.Scan(&l.LeafID, &l.Room, &l.Body, &l.Summary, &l.VecLen); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}
