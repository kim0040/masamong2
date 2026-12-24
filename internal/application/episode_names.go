package application

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"masamong/internal/memory/episodes"
	"masamong/internal/memory/store"
	"masamong/internal/storage"
)

// Notes of before v1.14 can say "p3 brings the tent": the model had left out the braces around a person, and the number
// its prompt gave them was stored as a word. Nobody can tell who that is, neither the answer that reads the note nor a
// deletion that looks for the person. New answers are read right (episodes.Prompt); nameOldEpisodes gives the old notes
// their people back, once, without a model.

// episodeNamesKey (admin_state) is set when the old notes were looked at.
const episodeNamesKey = "episodes:names"

// noteRow is one stored item of an episode.
type noteRow struct {
	id, text, at string
	evidence, by []string
	active       bool
}

// nameOldEpisodes looks at every episode that has such a number and writes the names that are certain. It changes
// nothing else and deletes nothing.
func (s *Service) nameOldEpisodes(ctx context.Context, db *storage.Store) error {
	var done int
	if ok, err := s.kvGet(episodeNamesKey, &done); ok || err != nil {
		return err
	}
	rows, err := db.Reader().QueryContext(ctx, `SELECT DISTINCT episode_id FROM episode_item WHERE text GLOB '*p[0-9]*' ORDER BY episode_id`)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			break
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err = cmp.Or(err, rows.Err()); err != nil {
		return err
	}
	bot := s.liveBotRef(nil)
	var sum namedNotes
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return err // the next pass starts again; a note that has its names is not found by it
		}
		n, err := s.nameEpisode(ctx, db, id, bot)
		if err != nil {
			return err
		}
		sum.items, sum.titles, sum.called = sum.items+n.items, sum.titles+n.titles, sum.called || n.called
	}
	if sum.items+sum.titles > 0 {
		s.Log.Info("memory: people were named again in older notes", "episodes_read", len(ids), "items", sum.items, "titles", sum.titles)
	}
	if bot == "" && sum.called {
		return nil // not connected yet: whether it was the bot that was called there is known at a later pass
	}
	return s.kvSet(episodeNamesKey, 1)
}

// namedNotes is what was named; called is set when a call (@) of somebody who had not written ended a count.
type namedNotes struct {
	items, titles int
	called        bool
}

// nameEpisode names the people of one episode's items and title. A number is taken for a person only where two
// records agree: the order in which the conversation's people first wrote, which is how the prompt counted them, and
// the item's own speakers. The title has no speakers; it is named when the items it was written with settle its numbers.
func (s *Service) nameEpisode(ctx context.Context, db *storage.Store, id, bot string) (namedNotes, error) {
	var sum namedNotes
	var r memRoom
	var title, segment string
	err := db.Reader().QueryRowContext(ctx, `SELECT guild_id, channel_id, room, source, title, segment FROM channel_episode WHERE id=?`, id).
		Scan(&r.guild, &r.channel, &r.room, &r.source, &title, &segment)
	if err != nil {
		return sum, err
	}
	var ids []string
	if json.Unmarshal([]byte(segment), &ids) != nil || len(ids) == 0 {
		return sum, nil
	}
	lines, err := s.linesByID(db, ids)
	if err != nil || len(lines) < len(ids) { // a message that is gone may have been its writer's first
		return sum, err
	}
	notes, err := episodeNotes(ctx, db, id)
	if err != nil || len(notes) == 0 {
		return sum, err
	}
	first := slices.MinFunc(notes, func(a, b noteRow) int { return strings.Compare(a.at, b.at) }).at
	var order map[string]string
	order, sum.called = countedPeople(r, lines, bot)
	known := map[string]string{}
	named, once := map[string]string{}, true // item → its text with names
	for _, n := range notes {
		if n.at != first {
			once = false // an update counted the people of its own part of the conversation
			continue
		}
		refs := map[string]string{}
		for _, tok := range episodes.BareTokens(n.text) {
			refs[tok] = order[tok]
		}
		if !n.active || len(refs) == 0 || !sameSet(refs, n.by) {
			continue
		}
		named[n.id] = episodes.NameTokens(n.text, refs)
		for tok, ref := range refs {
			known[tok] = ref
		}
	}
	newTitle := title
	if toks := episodes.BareTokens(title); once && len(toks) > 0 && !slices.ContainsFunc(toks, func(t string) bool { return known[t] == "" }) {
		newTitle = episodes.NameTokens(title, known)
	}
	if len(named) == 0 {
		return sum, nil
	}
	err = db.WithWriterContext(ctx, func(tx *sql.Tx) error {
		sum.items, sum.titles = 0, 0
		out := map[string]bool{} // people who may not be named: they withdrew
		for _, n := range notes {
			text := named[n.id]
			if text == "" {
				continue
			}
			blocked := false
			for _, ref := range n.by {
				b, err := store.PersonBlocked(tx, ref, n.evidence)
				if err != nil {
					return err
				}
				blocked, out[ref] = blocked || b, out[ref] || b
			}
			if blocked {
				continue
			}
			res, err := tx.ExecContext(ctx, `UPDATE episode_item SET text=? WHERE id=? AND text=? AND state='active'`, text, n.id, n.text)
			if err != nil {
				return err
			}
			if c, _ := res.RowsAffected(); c > 0 {
				sum.items++
			}
		}
		if newTitle == title || slices.ContainsFunc(episodes.TextRefs(newTitle), func(ref string) bool { return out[ref] }) {
			return nil
		}
		res, err := tx.ExecContext(ctx, `UPDATE channel_episode SET title=? WHERE id=? AND title=?`, newTitle, id, title)
		if err != nil {
			return err
		}
		if c, _ := res.RowsAffected(); c > 0 {
			sum.titles++
		}
		return nil
	})
	return sum, err
}

// countedPeople are the people of a conversation by the numbers its prompt gave them: in the order in which they first
// wrote. It ends at the first line that calls (@) somebody who has not written yet: they may have been counted too.
func countedPeople(r memRoom, lines []roomLine, bot string) (order map[string]string, called bool) {
	order = map[string]string{}
	seen := map[string]bool{}
	for _, l := range lines {
		if !l.Bot {
			if ref := personRefOf(r, l.Message); !seen[ref] {
				seen[ref] = true
				order["p"+strconv.Itoa(len(seen))] = ref
			}
		}
		for _, m := range mentionPattern.FindAllStringSubmatch(l.Text, -1) {
			if ref := store.PersonRef(m[1]); !seen[ref] && ref != bot {
				return order, true
			}
		}
	}
	return order, false
}

func episodeNotes(ctx context.Context, db *storage.Store, id string) ([]noteRow, error) {
	rows, err := db.Reader().QueryContext(ctx, `SELECT id, text, evidence, by_refs, state, created_at FROM episode_item WHERE episode_id=?`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []noteRow
	for rows.Next() {
		var n noteRow
		var evidence, by, state string
		if err := rows.Scan(&n.id, &n.text, &evidence, &by, &state, &n.at); err != nil {
			return nil, err
		}
		if json.Unmarshal([]byte(evidence), &n.evidence) != nil || json.Unmarshal([]byte(by), &n.by) != nil {
			n.by = nil // unreadable: nothing confirms its numbers
		}
		n.active = state == "active"
		out = append(out, n)
	}
	return out, rows.Err()
}

// sameSet reports whether the people of refs, each known and no two the same, are exactly those of by.
func sameSet(refs map[string]string, by []string) bool {
	seen := map[string]bool{}
	for _, ref := range refs {
		if ref == "" || seen[ref] || !slices.Contains(by, ref) {
			return false
		}
		seen[ref] = true
	}
	return len(seen) == len(uniqueStrings(slices.Clone(by)))
}
