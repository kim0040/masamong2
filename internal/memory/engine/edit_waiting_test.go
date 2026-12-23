package engine

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"masamong/internal/memory/store"
	"masamong/internal/testutil"
)

// A person edits a message while it waits for the database's writer, and the edit gets the writer first: the old words are
// refused, and the message is stored with the new ones all the same.
func TestAnEditOvertakesTheMessageItIsAbout(t *testing.T) {
	e, _ := newEngine(t, false)
	posted := time.Now().Add(-time.Minute)
	m := LiveMessage{GuildID: "1", ChannelID: "9", MessageID: "100100000000000701", AuthorID: "100100000000000101", AuthorName: "member", Content: "the old words", At: posted}
	done := make(chan error, 1)
	if err := e.Store.DB.WithWriter(func(tx *sql.Tx) error {
		go func() {
			_, err := e.Capture(m)
			done <- err
		}()
		testutil.WaitFor(t, 5*time.Second, "the message to be on its way", func() bool { _, ok := e.storing.Load(m.MessageID); return ok })
		edited := posted.Add(5 * time.Second)
		if err := e.EditWaiting(m.MessageID, "the new words", edited); err != nil {
			return err
		}
		return store.Tombstone(tx, "message", m.MessageID, edited.Format(time.RFC3339Nano))
	}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	words := func() (out string) {
		t.Helper()
		if err := e.Store.DB.DB.QueryRow(`SELECT COALESCE(MAX(content),'') FROM memory_observations WHERE native_message_id=?`, m.MessageID).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if got := words(); got != "" {
		t.Fatalf("stored with %q", got)
	}
	if err := e.RetryCaptures(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := words(); got != "the new words" {
		t.Fatalf("stored with %q, want the new words", got)
	}
	// an edit of a message that is stored, or that never was on its way, leaves nothing in the queue
	for _, id := range []string{m.MessageID, "100100000000000702"} {
		if err := e.EditWaiting(id, "other words", time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if e.Store.DB.HasPendingEvents("capture") {
		t.Fatal("something waits to be stored")
	}
}
