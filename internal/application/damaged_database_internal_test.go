package application

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"masamong/internal/action"
	"masamong/internal/storage"
)

// damagedInstance is an instance whose settings changed after its only backup and whose database file broke then. file
// is the name of the database in the data folder ("" = the usual one). damage is what opening it says, and live what
// a restore replaces: the database, what a crash leaves beside it, and the settings.
func damagedInstance(t *testing.T, file string) (root, backup string, damage error, live map[string]string) {
	t.Helper()
	root = t.TempDir()
	if file == "" {
		file = "masamong.db"
	} else if err := storage.SaveSettings(root, storage.Settings{Backend: "sqlite", SQLiteFile: file}); err != nil {
		t.Fatal(err)
	}
	s, err := Open(root, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	maintenanceAction(t, s, "setup.resume", map[string]any{"instance": "maintenance-test"})
	backup = maintenanceAction(t, s, "backup.create", nil).Output["name"].(string)
	maintenanceAction(t, s, "config.patch", map[string]any{"ops": []any{map[string]any{"path": []any{"limits", "monthly_budget_usd"}, "value": "7.00"}}})
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, file), bytes.Repeat([]byte("this is no database\n"), 1000), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, damage = Open(root, nil, false); !storage.IsDamaged(damage) {
		t.Fatalf("opening it says %v", damage)
	}
	live = map[string]string{}
	for _, side := range []string{"-wal", "-shm", "-journal"} {
		if err := os.WriteFile(filepath.Join(root, file+side), []byte("what the crash left: "+side), 0o600); err != nil {
			t.Fatal(err)
		}
		live[file+side] = ""
	}
	live[file], live["config.yaml"] = "", ""
	return root, backup, damage, contentsOf(t, root, live)
}

// contentsOf reads the files in dir that have those names.
func contentsOf(t *testing.T, dir string, names map[string]string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for name := range names {
		if raw, err := os.ReadFile(filepath.Join(dir, name)); err == nil {
			out[name] = string(raw)
		} else if !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	return out
}

// restoreDamaged asks for a restore when opening the database said damage.
func restoreDamaged(t *testing.T, root, backup string, damage error) action.Result {
	t.Helper()
	input, _ := json.Marshal(map[string]any{"name": backup, "confirm": backup})
	res, ok := DamagedAnswer(context.Background(), root, action.Request{Action: "backup.restore", Input: input, Locale: "en"}, damage)
	if !ok {
		t.Fatal("nobody answers for the damaged database")
	}
	return res
}

// keptFolders are the folders with damaged files in dir.
func keptFolders(t *testing.T, dir string) []string {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(dir, damagedFiles, "*"))
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// restored checks that the backup is in place, with its own settings.
func restored(t *testing.T, root string) *Service {
	t.Helper()
	s, err := Open(root, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if got := s.Doc().Limits.MonthlyBudgetUSD; got != "10.00" {
		t.Fatalf("the settings are not the backup's: %s", got)
	}
	return s
}

// The damaged files survive the restore whole and together, wherever it is stopped on the way, and a restore that was
// stopped goes on at the next start.
func TestARestoreKeepsTheDamagedFilesWhereverItStops(t *testing.T) {
	// sequential: it sets the package's maintenance hook
	for _, point := range []string{"", "requested", "restore:before-copy", "restore:copy", "prepared", "quarantine", "quarantine:0", "quarantine:1", "quarantine:4",
		"install", "install:0", "install:4", "verify", "committed"} {
		t.Run("stopped at "+point, func(t *testing.T) {
			root, backup, damage, live := damagedInstance(t, "")
			if point != "" {
				interruptMaintenance(t, point)
			}
			res := restoreDamaged(t, root, backup, damage)
			if res.OK != (point == "") {
				t.Fatalf("%+v", res)
			}
			maintenanceHook = nil
			if point != "" {
				if state, _ := res.Error.Args["recovery_commands"].([]string); point != "requested" && len(state) == 0 {
					t.Errorf("nothing says how to go on: %+v", res.Error)
				}
				if err := RecoverMaintenance(root, slog.Default()); err != nil {
					t.Fatal(err)
				}
			}
			kept := keptFolders(t, root)
			if len(kept) != 1 || !maps.Equal(contentsOf(t, kept[0], live), live) {
				t.Fatalf("the damaged files are not in one folder as they were: %v", kept)
			}
			if point == "" && res.Output["kept"] != kept[0] {
				t.Errorf("the answer names %v, the files are in %s", res.Output["kept"], kept[0])
			}
			if left := append(recoveryLeftovers(root), CleanDataLeftovers(root)...); len(left) > 0 {
				t.Errorf("left over: %v", left)
			}
			s := restored(t, root)
			s.noteRestoreResult()
			if last, _ := s.backupList()["last_restore"].(map[string]any); last["ok"] != true || last["kept"] != kept[0] {
				t.Errorf("what the console shows of the restore: %v", last)
			}
			if !maps.Equal(contentsOf(t, kept[0], live), live) {
				t.Error("the first start changed the damaged files")
			}
		})
	}
}

// A restore that cannot be finished puts everything back as it was, the damaged files too.
func TestARestoreThatFailsPutsTheDamagedFilesBack(t *testing.T) {
	// sequential: it sets the package's maintenance hook
	for _, point := range []string{"restore:copy", "prepared", "quarantine:0", "install:0", "verify"} {
		t.Run("fails at "+point, func(t *testing.T) {
			root, backup, damage, live := damagedInstance(t, "")
			failed := false
			t.Cleanup(func() { maintenanceHook = nil })
			maintenanceHook = func(p string) error {
				if p == point && !failed {
					failed = true
					return errors.New("the disk is full")
				}
				return nil
			}
			res := restoreDamaged(t, root, backup, damage)
			maintenanceHook = nil
			if res.OK || res.Error.MessageKey != "backup.restore.failed" || !failed {
				t.Fatalf("%+v", res)
			}
			if !maps.Equal(contentsOf(t, root, live), live) {
				t.Error("the files are not what they were")
			}
			if _, err := os.Stat(filepath.Join(root, damagedFiles)); !os.IsNotExist(err) {
				t.Errorf("an empty folder stays: %v", err)
			}
			if maintenanceNeeded(root) {
				t.Error("the next start is no ordinary one")
			}
			if res = restoreDamaged(t, root, backup, damage); !res.OK {
				t.Errorf("the next attempt: %+v", res.Error)
			}
		})
	}
	t.Run("rolled back by hand", func(t *testing.T) {
		root, backup, damage, live := damagedInstance(t, "")
		interruptMaintenance(t, "install:0")
		restoreDamaged(t, root, backup, damage)
		maintenanceHook = nil
		if err := RollbackMaintenance(root); err != nil {
			t.Fatal(err)
		}
		if !maps.Equal(contentsOf(t, root, live), live) || len(keptFolders(t, root)) != 0 {
			t.Error("the files are not what and where they were")
		}
	})
}

// A restore that took place is told as one, also when its report for the console cannot be written.
func TestARestoreWithoutItsReportStillTookPlace(t *testing.T) {
	t.Parallel()
	root, backup, damage, live := damagedInstance(t, "")
	if err := os.MkdirAll(filepath.Join(root, restoreResult, "in the way"), 0o700); err != nil {
		t.Fatal(err)
	}
	res := restoreDamaged(t, root, backup, damage)
	if kept := keptFolders(t, root); !res.OK || len(kept) != 1 || res.Output["kept"] != kept[0] || !maps.Equal(contentsOf(t, kept[0], live), live) {
		t.Fatalf("kept in %v: %+v %+v", kept, res.Output, res.Error)
	}
	restored(t, root)
}

// The database may be in a folder of its own, perhaps on another disk: its files stay on theirs. A reset erases them,
// there and beside the settings, because they hold what people said.
func TestADamagedDatabaseIsKeptBesideItAndErasedByAReset(t *testing.T) {
	t.Parallel()
	root, backup, damage, live := damagedInstance(t, filepath.Join("db", "own.db"))
	if res := restoreDamaged(t, root, backup, damage); !res.OK {
		t.Fatalf("%+v", res.Error)
	}
	data, settings := keptFolders(t, filepath.Join(root, "db")), keptFolders(t, root)
	if len(data) != 1 || len(settings) != 1 {
		t.Fatalf("kept in %v and %v", data, settings)
	}
	for name, content := range live {
		in := settings[0]
		if name != "config.yaml" {
			in = data[0]
		}
		if raw, err := os.ReadFile(filepath.Join(in, filepath.Base(name))); err != nil || string(raw) != content {
			t.Errorf("%s: %v", name, err)
		}
	}
	s := restored(t, root)
	s.Daemon = true
	maintenanceAction(t, s, "instance.reset", map[string]any{"confirm": "reset", "backup": false})
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := RecoverMaintenance(root, slog.Default()); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{root, filepath.Join(root, "db")} {
		if _, err := os.Stat(filepath.Join(dir, damagedFiles)); !os.IsNotExist(err) {
			t.Errorf("a reset leaves the damaged files in %s: %v", dir, err)
		}
	}
}

// A database can open and be damaged further in. The safety backup fails then: the restore keeps the files instead.
// An error of checking the copy is not the database's, and the restore does not begin.
func TestARestoreOfADatabaseThatCannotBeCopied(t *testing.T) {
	// sequential: it sets the package's maintenance hook
	s := maintenanceService(t, false)
	backup := maintenanceAction(t, s, "backup.create", nil).Output["name"].(string)
	maintenanceAction(t, s, "config.patch", map[string]any{"ops": []any{map[string]any{"path": []any{"limits", "monthly_budget_usd"}, "value": "7.00"}}})
	for _, q := range []string{
		`CREATE TABLE zz_filler(x)`,
		`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<400) INSERT INTO zz_filler SELECT randomblob(3000) FROM n`,
	} {
		if _, err := s.Store.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	root, db := s.DataRoot, s.Store.Path()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(db, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := f.Stat()
	if _, err := f.WriteAt(bytes.Repeat([]byte{0xA5}, 50*4096), st.Size()-100*4096); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	open := func() *Service {
		t.Helper()
		s, err := Open(root, nil, false)
		if err != nil {
			t.Fatalf("it does not open any more: %v", err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	input, _ := json.Marshal(map[string]any{"name": backup, "confirm": backup})
	ask := func(s *Service) action.Result {
		return s.Execute(context.Background(), action.Request{Action: "backup.restore", Input: input, Locale: "en"})
	}
	s = open()
	if r := s.Execute(context.Background(), action.Request{Action: "backup.create", Locale: "en"}); r.OK {
		t.Fatal("the damaged database can be copied: the test is broken")
	}
	res := ask(s)
	folder, _ := res.Output["kept"].(string)
	if !res.OK || folder == "" || res.Output["safety_backup"] != "" || !strings.Contains(res.Output["message"].(string), folder) || !strings.Contains(res.Output["message"].(string), "start") {
		t.Fatalf("%+v %+v", res.Output, res.Error)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := CancelMaintenance(root); err != nil { // nothing has moved: the request can be taken back
		t.Fatal(err)
	}
	s = open()
	s.Daemon = true
	if res = ask(s); !res.OK || res.Output["restarting"] != true || strings.Contains(res.Output["message"].(string), "run:") {
		t.Fatalf("%+v %+v", res.Output, res.Error)
	}
	folder = res.Output["kept"].(string)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	broken, err := fileSHA256(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := RecoverMaintenance(root, slog.Default()); err != nil {
		t.Fatal(err)
	}
	if !hashMatches(filepath.Join(folder, "masamong.db"), broken) {
		t.Error("the damaged database is not what it was")
	}
	s = restored(t, root)

	maintenanceHook = func(p string) error {
		if p == "backup:check" {
			return codedError(11)
		}
		return nil
	}
	defer func() { maintenanceHook = nil }()
	if res = ask(s); res.OK || res.Error.MessageKey != "backup.safety_failed" || maintenanceNeeded(root) {
		t.Errorf("a copy that is damaged: %+v %+v", res.Output, res.Error)
	}
}

// codedError is an error with the code of a database error.
type codedError int

func (e codedError) Error() string { return "coded" }
func (e codedError) Code() int     { return int(e) }

// Where the damaged files go is read from a file at the next start: nothing but the name of such a folder is taken.
func TestAJournalCannotSendTheFilesElsewhere(t *testing.T) {
	t.Parallel()
	s, _ := stageRestoreTest(t)
	path := filepath.Join(s.DataRoot, maintenancePending)
	j, err := readMaintenance(path, s.DataRoot)
	if err != nil {
		t.Fatal(err)
	}
	for _, kept := range []string{"..", "../../elsewhere", "20261224", "x"} {
		j.Kept = kept
		if err := saveMaintenance(path, j, "requested"); err != nil {
			t.Fatal(err)
		}
		if _, err := readMaintenance(path, s.DataRoot); err == nil {
			t.Errorf("%q is taken for a folder", kept)
		}
	}
}
