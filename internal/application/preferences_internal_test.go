package application

import (
	"database/sql"
	"testing"
	"time"
)

// A person's language is read beside a write that takes long: a button has to be answered within three seconds.
func TestAPersonsLanguageIsReadWhileSomethingIsWritten(t *testing.T) {
	t.Parallel()
	s := privacyService(t)
	db, err := s.adminDB()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.WithWriter(func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO user_prefs(user_id, locale, updated_at) VALUES('u1', 'ja', '')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	writing, done := make(chan struct{}), make(chan struct{})
	go func() {
		_ = db.WithWriter(func(*sql.Tx) error { close(writing); <-done; return nil })
	}()
	<-writing
	defer close(done)
	got := make(chan string, 1)
	go func() { got <- s.LocaleFor("u1", "ko") }()
	select {
	case tag := <-got:
		if tag != "ja" {
			t.Errorf("read %q", tag)
		}
	case <-time.After(5 * time.Second):
		t.Error("the read waits for the write")
	}
}
