package store

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"masamong/internal/memory/leaves"
)

// The leaf numbers come from an index alone: a leaf's row holds its vectors, and the console's first page after a start
// waited until all of them were read from the disk. The numbers are those of the rows, whatever a leaf is.
func TestLeafCountsAreThoseOfTheRows(t *testing.T) {
	st := openStore(t)
	const other, gone = "discord:1:3", "discord:1:4"
	for _, room := range []string{msgRoom, other, gone} {
		seedMsgs(t, st, room, 40, time.Now().Add(-48*time.Hour)) // closed leaves
	}
	seedMsgs(t, st, "discord:1:5", 9, time.Now().Add(-9*time.Minute)) // an open tail
	if n, err := st.DB.DB.Exec(`UPDATE memory_leaves SET recipe='archived' WHERE rowid%7=0`); err != nil {
		t.Fatal(n, err)
	}
	for i, q := range []string{
		`UPDATE memory_leaves SET leaf_vec=x'01', embed_space='a' WHERE rowid%2=0`,
		`UPDATE memory_leaves SET leaf_vec=x'01', embed_space='b' WHERE rowid%5=0`,
		`UPDATE memory_leaves SET embed_space='a' WHERE rowid%3=0`, // named without a vector
		`UPDATE memory_leaves SET summary='s' WHERE rowid%4=0`,
		`UPDATE memory_leaves SET closed=2 WHERE rowid%11=0`, // neither closed nor open: the table allows it
		`DELETE FROM memory_rooms WHERE room='` + gone + `'`, // leaves of a room that is not registered
	} {
		if _, err := st.DB.DB.Exec(q); err != nil {
			t.Fatal(i, err)
		}
	}
	for _, space := range []string{"a", "b", "", "none"} {
		counts, inSpace, err := st.CountsIn(space)
		if err != nil {
			t.Fatal(err)
		}
		var n, closed, embedded, summaries, in, messages int
		if err := st.DB.DB.QueryRow(`SELECT COUNT(*), SUM(closed=1), SUM(leaf_vec IS NOT NULL), SUM(summary<>''), SUM(leaf_vec IS NOT NULL AND embed_space=?),
			(SELECT COUNT(*) FROM memory_observations WHERE deleted_at='') FROM memory_leaves NOT INDEXED WHERE `+activeLeaves, space).Scan(&n, &closed, &embedded, &summaries, &in, &messages); err != nil {
			t.Fatal(err)
		}
		want := fmt.Sprint(map[string]int{"leaves": n, "leaves_closed": closed, "leaves_embedded": embedded, "summaries": summaries, "observations": messages, "embed_cache": 0})
		if fmt.Sprint(counts) != want || inSpace != in {
			t.Fatalf("space %q: %v and %d in it, want %s and %d", space, counts, inSpace, want, in)
		}
		if n == 0 || closed == n || embedded == 0 || embedded == n || summaries == 0 {
			t.Fatalf("the fixture has no leaf of some kind: %s", want)
		}
	}
	rooms, err := st.Rooms()
	if err != nil || len(rooms) != 3 {
		t.Fatalf("%d rooms %v", len(rooms), err)
	}
	for _, r := range rooms {
		var n, embedded, open int
		if err := st.DB.DB.QueryRow(`SELECT COUNT(*), SUM(leaf_vec IS NOT NULL), SUM(closed=0) FROM memory_leaves NOT INDEXED WHERE room=? AND recipe=?`,
			r.Room.Room, leaves.DefaultRecipe().Version()).Scan(&n, &embedded, &open); err != nil {
			t.Fatal(err)
		}
		if n == 0 || r.Leaves != n || r.Embedded != embedded || r.Open != open {
			t.Fatalf("%s: %d leaves, %d with a vector, %d open; want %d, %d, %d", r.Room.Room, r.Leaves, r.Embedded, r.Open, n, embedded, open)
		}
	}
}

// The index is there for counting only. A query that looks up a room's leaves keeps the index it had, and so the order
// it reads them in.
func TestTheCountIndexServesOnlyTheCounts(t *testing.T) {
	st := openStore(t)
	seedMsgs(t, st, msgRoom, 60, time.Now().Add(-48*time.Hour))
	const index = "idx_memory_leaves_count"
	for range 2 {
		if p := queryPlan(t, st, leafGroupsSQL); !strings.Contains(p, index) || strings.Contains(p, "TEMP B-TREE") {
			t.Errorf("the counts read the rows: %s", p)
		}
		for _, q := range []string{
			`SELECT leaf_id FROM memory_leaves WHERE room=? AND recipe='r'`,
			`SELECT leaf_id FROM memory_leaves WHERE room=?`,
			`SELECT leaf_id FROM memory_leaves WHERE room=? AND ` + activeLeaves + ` AND closed=1 AND leaf_vec IS NOT NULL`,
			`DELETE FROM memory_leaves WHERE room=?`,
		} {
			if p := queryPlan(t, st, q, msgRoom); strings.Contains(p, index) {
				t.Errorf("%s: %s", q, p)
			}
		}
		if _, err := st.DB.DB.Exec(`ANALYZE`); err != nil { // the plans a long-running database gets
			t.Fatal(err)
		}
	}
}

func queryPlan(t *testing.T, st *Store, q string, args ...any) string {
	t.Helper()
	rows, err := st.DB.DB.Query(`EXPLAIN QUERY PLAN `+q, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var a, b, c int
		var detail string
		if err := rows.Scan(&a, &b, &c, &detail); err != nil {
			t.Fatal(err)
		}
		out = append(out, detail)
	}
	return strings.Join(out, " | ")
}

// The leaves of a message's room are found by an index of the rooms, also where there are few rooms and SQLite has
// numbers about the table.
func TestTheLeavesOfARoomAreFoundByItsIndex(t *testing.T) {
	st := openStore(t)
	for i := range 5 {
		seedMsgs(t, st, fmt.Sprintf("discord:1:%d", i), 200, time.Now().Add(-48*time.Hour))
	}
	for _, when := range []string{"a new database", "after ANALYZE"} {
		for _, q := range []string{
			`SELECT leaf_id FROM memory_leaves WHERE ` + LeavesOfTheirRooms,
			`SELECT DISTINCT l.leaf_id FROM memory_leaves l,json_each(l.observation_ids) j WHERE ` + LeavesOfTheirRooms + ` AND j.value='a'`,
			`UPDATE memory_leaves SET body='' WHERE ` + LeavesOfTheirRooms + ` AND instr(observation_ids,'a')>0`,
		} {
			if p := queryPlan(t, st, q, `["a"]`); !strings.Contains(p, "USING INDEX idx_memory_leaves_room") || !strings.Contains(p, "(room=?)") {
				t.Errorf("%s: %s: %s", when, q, p)
			}
		}
		if _, err := st.DB.DB.Exec(`ANALYZE`); err != nil {
			t.Fatal(err)
		}
	}
}

// A change to one room's messages looks through that room's leaves alone. The leaf of the other room here cannot be read
// at all, and it is the pass over every leaf, inside the only writer, that would trip over it.
func TestAChangeReadsOnlyTheLeavesOfItsRoom(t *testing.T) {
	st := openStore(t)
	const other = "discord:1:3"
	obs := seedMsgs(t, st, msgRoom, 40, time.Now().Add(-48*time.Hour))
	seedMsgs(t, st, other, 10, time.Now().Add(-48*time.Hour))
	if _, err := st.DB.DB.Exec(`UPDATE memory_leaves SET observation_ids='no list' WHERE room=?`, other); err != nil {
		t.Fatal(err)
	}
	blank := func() (n int) {
		t.Helper()
		if err := st.DB.DB.QueryRow(`SELECT COUNT(*) FROM memory_leaves WHERE body='' AND room=?`, msgRoom).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	at := time.Now().UTC().Format(time.RFC3339)
	if _, ok, err := st.EditMessage("discord", obs[2].NativeMessageID, "other words", at); err != nil || !ok || blank() != 1 {
		t.Fatalf("one edit: %v %v, %d leaves without their old words", ok, err, blank())
	}
	if gone, err := st.DeleteMessages("discord", []string{obs[20].NativeMessageID}, at); err != nil || len(gone) != 1 || blank() != 2 {
		t.Fatalf("one deletion: %d %v, %d leaves without their old words", len(gone), err, blank())
	}
	var many []string // more than a few: the pass for a bulk change
	for _, o := range obs[24:40] {
		many = append(many, o.NativeMessageID)
	}
	if gone, err := st.DeleteMessages("discord", many, at); err != nil || len(gone) != 16 || blank() != 4 {
		t.Fatalf("many deletions: %d %v, %d leaves without their old words", len(gone), err, blank())
	}
}
