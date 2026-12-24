package storage

import (
	"bytes"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// Only a broken file is damaged. A restore moves the live files away for it, so an error that passes by itself, or
// that the operator can put right, must never count as one.
func TestOnlyABrokenFileIsDamaged(t *testing.T) {
	made := func(t *testing.T) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "masamong.db")
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		return path
	}
	reopen := func(path string) error {
		s, err := Open(path)
		if err == nil {
			_ = s.Close()
		}
		return err
	}
	exec := func(t *testing.T, path string, statements ...string) (err error) {
		t.Helper()
		db, openErr := sql.Open("sqlite", path)
		if openErr != nil {
			t.Fatal(openErr)
		}
		defer db.Close()
		db.SetMaxOpenConns(1)
		for _, q := range statements {
			if _, err = db.Exec(q); err != nil {
				return err
			}
		}
		return nil
	}
	for _, tc := range []struct {
		name    string
		damaged bool
		err     func(t *testing.T) error
	}{
		{"other bytes", true, func(t *testing.T) error {
			path := made(t)
			if err := os.WriteFile(path, bytes.Repeat([]byte("this is no database\n"), 1000), 0o600); err != nil {
				t.Fatal(err)
			}
			return reopen(path)
		}},
		{"cut short", true, func(t *testing.T) error {
			path := made(t)
			if err := os.Truncate(path, 3*4096); err != nil {
				t.Fatal(err)
			}
			return reopen(path)
		}},
		{"locked by another program", false, func(t *testing.T) error {
			path := made(t)
			other, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			defer other.Close()
			other.SetMaxOpenConns(1)
			if _, err := other.Exec("BEGIN IMMEDIATE"); err != nil {
				t.Fatal(err)
			}
			return exec(t, path, "CREATE TABLE x(a)")
		}},
		{"may only be read", false, func(t *testing.T) error {
			return exec(t, "file:"+filepath.ToSlash(made(t))+"?mode=ro", "CREATE TABLE x(a)")
		}},
		{"cannot be opened", false, func(t *testing.T) error { return exec(t, t.TempDir(), "CREATE TABLE x(a)") }},
		{"no room", false, func(t *testing.T) error {
			return exec(t, filepath.Join(t.TempDir(), "small.db"), "PRAGMA max_page_count=3", "CREATE TABLE x(a)", "INSERT INTO x VALUES (zeroblob(100000))")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.err(t)
			if err == nil {
				t.Fatal("there is no error to look at")
			}
			if IsDamaged(err) != tc.damaged || IsDamaged(fmt.Errorf("while opening: %w", err)) != tc.damaged {
				t.Errorf("%v: damaged %v, want %v", err, IsDamaged(err), tc.damaged)
			}
		})
	}
	if IsDamaged(nil) || IsDamaged(os.ErrPermission) {
		t.Error("an error that is not the database's own counts as damage")
	}
}
