package application

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"masamong/internal/action"
	"masamong/internal/storage"
)

// preparedDatabase is a database with all its tables and nothing else, as the first setup makes it before it stores the
// first configuration. Making the tables is most of what a setup does (about 60 of 70 ms), and nearly every test here sets
// a service up; writing this file takes under a millisecond.
var preparedDatabase = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "masamong-prepared-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "masamong.db")
	st, err := storage.OpenOptions(storage.Options{Backend: storage.BackendSQLite, SQLitePath: path})
	if err != nil {
		return nil, err
	}
	if err = migrateMemory(st); err == nil {
		err = migrateAdmin(st)
	}
	if err == nil {
		_, err = st.DB.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	}
	if closed := st.Close(); err == nil {
		err = closed
	}
	if err != nil {
		return nil, err
	}
	if wal, err := os.Stat(path + "-wal"); err == nil && wal.Size() > 0 {
		return nil, fmt.Errorf("the prepared database still has %d bytes in its log", wal.Size())
	}
	return os.ReadFile(path)
})

// PrepareDatabaseForTest puts that database in place for a service that was opened on an empty folder and is not set up
// yet. The setup that follows runs all of its own steps, on tables that are there already. A test about the first setup
// itself, a migration, a restore or a reset does not call it.
func (s *Service) PrepareDatabaseForTest(t testing.TB) {
	t.Helper()
	path := filepath.Join(s.DataRoot, "masamong.db")
	if _, err := os.Stat(path); s.Store != nil || err == nil || os.Getenv("MASAMONG_DB_BACKEND") != "" {
		return
	}
	raw, err := preparedDatabase()
	if err == nil {
		err = os.WriteFile(path, raw, 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// preparedVaries finds what is different in every setup: a time.
var preparedVaries = regexp.MustCompile(`^\d{4}-\d\d-\d\d[T ]\d\d:\d\d`)

// A service set up on the prepared database is the same as one whose setup made the tables: every table and index, every
// row, every file of the folder.
func TestAPreparedDatabaseIsWhatASetupMakes(t *testing.T) {
	t.Parallel()
	dump := func(prepared bool) (rows, files []string) {
		s, err := Open(t.TempDir(), nil, false)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		if prepared {
			s.PrepareDatabaseForTest(t)
		}
		if r := s.Execute(context.Background(), action.Request{Action: "setup.resume", Input: []byte(`{"instance":"prepared"}`)}); !r.OK {
			t.Fatal(r.Error)
		}
		db, err := s.adminDB()
		if err != nil {
			t.Fatal(err)
		}
		read := func(q string, each func(*sql.Rows) error) {
			t.Helper()
			r, err := db.DB.Query(q)
			if err != nil {
				t.Fatalf("%s: %v", q, err)
			}
			defer r.Close()
			for r.Next() {
				if err := each(r); err != nil {
					t.Fatal(err)
				}
			}
			if err := r.Err(); err != nil {
				t.Fatal(err)
			}
		}
		var tables []string
		read(`SELECT type,name,COALESCE(sql,'') FROM sqlite_master`, func(r *sql.Rows) error {
			var kind, name, def string
			err := r.Scan(&kind, &name, &def)
			rows = append(rows, kind+" "+name+": "+def)
			if kind == "table" && !strings.HasPrefix(def, "CREATE VIRTUAL") {
				tables = append(tables, name)
			}
			return err
		})
		for _, table := range tables {
			read(`SELECT * FROM "`+table+`"`, func(r *sql.Rows) error {
				cols, err := r.Columns()
				if err != nil {
					return err
				}
				vals := make([]any, len(cols))
				for i := range vals {
					vals[i] = new(any)
				}
				if err := r.Scan(vals...); err != nil {
					return err
				}
				line := table
				for i, c := range cols {
					v := strings.ReplaceAll(fmt.Sprint(*vals[i].(*any)), s.DataRoot, "<folder>")
					if c != "content_hash" && !preparedVaries.MatchString(v) { // the hash is of a text that names the folder
						line += " " + c + "=" + v
					}
				}
				rows = append(rows, line)
				return nil
			})
		}
		entries, err := os.ReadDir(s.DataRoot)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			files = append(files, e.Name())
		}
		slices.Sort(rows)
		return rows, files
	}
	fresh, freshFiles := dump(false)
	prepared, preparedFiles := dump(true)
	if !slices.Equal(fresh, prepared) {
		for _, r := range fresh {
			if !slices.Contains(prepared, r) {
				t.Errorf("only after a real setup: %.300s", r)
			}
		}
		for _, r := range prepared {
			if !slices.Contains(fresh, r) {
				t.Errorf("only with the prepared database: %.300s", r)
			}
		}
	}
	if !slices.Equal(freshFiles, preparedFiles) {
		t.Errorf("files after a setup %v, with the prepared database %v", freshFiles, preparedFiles)
	}
}
