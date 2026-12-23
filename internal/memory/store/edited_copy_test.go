package store

import (
	"database/sql"
	"strconv"
	"testing"
	"time"

	"masamong/internal/memory/corpus"
)

// An edit's tombstone keeps the words from before the edit out, and only those: a copy that is as new as the edit is
// stored, as the revision it is. One that does not say, or says it in a way that cannot be read, may have any words.
func TestOnlyACopyAsNewAsTheEditIsStored(t *testing.T) {
	const native, author = "100100000000000601", "100100000000000101"
	edit := time.Date(2026, 12, 1, 10, 0, 0, 123e6, time.UTC)
	stamp := edit.Format(time.RFC3339Nano)
	changed := `INSERT INTO privacy_tombstones(kind,source_id,at) VALUES('message','` + native + `','` + edit.Format(tombstoneTime) + `')`
	for _, c := range []struct {
		name, copy string
		before     []string // what the store knows of the message
		stored     bool
		editedAt   string // what the row says then
	}{
		{"no edit known", "", nil, true, ""},
		{"no edit known, the copy has one", stamp, nil, true, ""},
		{"the copy does not say", "", []string{changed}, false, ""},
		{"the copy is older", edit.Add(-time.Millisecond).Format(time.RFC3339Nano), []string{changed}, false, ""},
		{"the copy has the edit", stamp, []string{changed}, true, stamp},
		{"the copy has the edit, in another zone", "2026-12-01T19:00:00.123+09:00", []string{changed}, true, "2026-12-01T19:00:00.123+09:00"},
		{"the copy has a later edit", edit.Add(time.Hour).Format(time.RFC3339Nano), []string{changed}, true, edit.Add(time.Hour).Format(time.RFC3339Nano)},
		{"the copy says it unreadably", "just now", []string{changed}, false, ""},
		{"the tombstone cannot be read", stamp, []string{`INSERT INTO privacy_tombstones(kind,source_id,at) VALUES('message','` + native + `','at some time')`}, false, ""},
		{"deleted since", edit.Add(time.Hour).Format(time.RFC3339Nano), []string{changed, `INSERT INTO privacy_tombstones(kind,source_id,at) VALUES('erased','` + native + `','2026-12-01T10:00:01.000000000Z')`}, false, ""},
		{"its author withdrew", stamp, []string{changed, `INSERT INTO privacy_tombstones(kind,source_id,at) VALUES('account','` + author + `','2026-12-01T10:00:01.000000000Z')`}, false, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			st := openStore(t)
			for _, q := range c.before {
				if _, err := st.DB.DB.Exec(q); err != nil {
					t.Fatal(err)
				}
			}
			res, err := st.InsertObservations([]corpus.Observation{{ObservationID: "o1", Platform: "discord", Collection: "discord", SourceRoom: "discord:1:2", NativeMessageID: native,
				ActorLabel: "member", ActorAccount: author, Content: "the words", ParsedTime: "2026-12-01T09:59:00+00:00", RecordKind: corpus.HumanText, EditedAt: c.copy}}, nil)
			if err != nil || (res.Inserted == 1) != c.stored {
				t.Fatalf("%+v, err=%v, want stored=%v", res, err, c.stored)
			}
			if !c.stored {
				return
			}
			var editedAt string
			if err := st.DB.DB.QueryRow(`SELECT edited_at FROM memory_observations WHERE observation_id='o1'`).Scan(&editedAt); err != nil || editedAt != c.editedAt {
				t.Fatalf("the row says it was edited at %q, want %q (%v)", editedAt, c.editedAt, err)
			}
			inWriter(t, st, func(tx *sql.Tx) error {
				if current, err := ObservationCurrent(tx, "o1"); err != nil || !current {
					t.Errorf("the stored copy does not count as up to date (%v)", err)
				}
				return nil
			})
		})
	}
}

// A copy can be newer than an edit that is still to be applied: the author went on editing while the bot was away, and the
// last edit may never be delivered. The older words do not go over the newer ones then, whether the older edit has left its
// tombstone yet or not. The copy's own edit and a later one are applied as always.
func TestAnOlderEditDoesNotGoOverANewerCopy(t *testing.T) {
	const native = "100100000000000602"
	first := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	at := func(minutes int) string {
		return first.Add(time.Duration(minutes) * time.Minute).Format(time.RFC3339Nano)
	}
	for _, noted := range []bool{true, false} {
		t.Run("its tombstone is there: "+strconv.FormatBool(noted), func(t *testing.T) {
			st := openStore(t)
			if noted {
				inWriter(t, st, func(tx *sql.Tx) error { return Tombstone(tx, "message", native, at(0)) })
			}
			if res, err := st.InsertObservations([]corpus.Observation{{ObservationID: "o1", Platform: "discord", Collection: "discord", SourceRoom: "discord:1:2", NativeMessageID: native,
				ActorLabel: "member", ActorAccount: "100100000000000101", Content: "the second edit", ParsedTime: "2026-12-01T09:59:00+00:00", RecordKind: corpus.HumanText, EditedAt: at(2)}}, nil); err != nil || res.Inserted != 1 {
				t.Fatalf("%+v, err=%v", res, err)
			}
			for _, e := range []struct {
				words   string
				minutes int
				want    string
			}{
				{"the first edit", 0, "the second edit"},
				{"the second edit", 2, "the second edit"},
				{"the third edit", 3, "the third edit"},
			} {
				if _, _, err := st.EditMessage("discord", native, e.words, at(e.minutes)); err != nil {
					t.Fatal(err)
				}
				var got string
				if err := st.DB.DB.QueryRow(`SELECT content FROM memory_observations WHERE observation_id='o1'`).Scan(&got); err != nil || got != e.want {
					t.Fatalf("after %q the message says %q, want %q (%v)", e.words, got, e.want, err)
				}
			}
			inWriter(t, st, func(tx *sql.Tx) error {
				if current, err := ObservationCurrent(tx, "o1"); err != nil || !current {
					t.Errorf("the message does not count as up to date (%v)", err)
				}
				return nil
			})
		})
	}
}
