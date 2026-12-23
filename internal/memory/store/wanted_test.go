package store

import (
	"database/sql"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"masamong/internal/memory/leaves"
)

// A result waits for the database like every other write. Whether it is still wanted is asked when its turn has come and
// nobody else can write; asked before, the answer says nothing about what is stored in the meantime.
func TestAResultNobodyWantsAnyMoreIsNotStored(t *testing.T) {
	st := openStore(t)
	seedMsgs(t, st, msgRoom, 8, time.Now().Add(-48*time.Hour))
	recipe := leaves.DefaultRecipe().Version()
	pieces, err := st.Pending([]string{msgRoom}, msgSpace, true, 0, recipe)
	if err != nil || len(pieces) != 1 {
		t.Fatal(pieces, err)
	}
	messages, err := st.PendingMessages([]string{msgRoom}, msgSpace, 0, recipe)
	if err != nil || len(messages) != 8 {
		t.Fatal(messages, err)
	}
	p, vec := pieces[0], []byte{1, 2}
	for _, c := range []struct {
		name, stored string
		save         func(wanted func() bool) error
	}{
		{"piece", `SELECT COUNT(*) FROM memory_leaves WHERE leaf_vec IS NOT NULL`,
			func(wanted func() bool) error { return st.SaveLeafVector(wanted, p.LeafID, msgSpace, vec, p.Body) }},
		{"summary", `SELECT COUNT(*) FROM memory_leaves WHERE summary_vec IS NOT NULL`,
			func(wanted func() bool) error {
				return st.SaveSummary(wanted, p.LeafID, "주말 캠핑 약속", vec, p.Body)
			}},
		{"message", `SELECT COUNT(*) FROM memory_message_vectors`, func(wanted func() bool) error {
			_, err := st.SaveMessageVectors(wanted, []MessageVector{{ObservationID: messages[0].ObservationID, Space: msgSpace, TextHash: messages[0].TextHash, Vec: vecOf(0.5)}})
			return err
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			stored := func() (n int) {
				t.Helper()
				if err := st.DB.DB.QueryRow(c.stored).Scan(&n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			var between atomic.Bool
			ended := make(chan error, 1)
			err := c.save(func() bool {
				go func() { ended <- st.DB.WithWriter(func(*sql.Tx) error { between.Store(true); return nil }) }()
				time.Sleep(20 * time.Millisecond)
				if between.Load() {
					t.Error("another write came between the question and the result")
				}
				return false
			})
			if !errors.Is(err, ErrTooLate) || stored() != 0 {
				t.Fatalf("%d stored (%v)", stored(), err)
			}
			if err := <-ended; err != nil {
				t.Fatal(err)
			}
			if err := c.save(func() bool { return true }); err != nil || stored() != 1 {
				t.Fatalf("%d stored (%v)", stored(), err)
			}
		})
	}
}
