package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"masamong/internal/application"
	"masamong/internal/launcher"
)

// brokenInstance is an instance with one backup whose database file harm has been at since.
func brokenInstance(t *testing.T, harm func(t *testing.T, path string)) (root, backup string) {
	t.Helper()
	root = t.TempDir()
	if code, out, _ := command(t, root, true, "setup", "--instance", "moved"); code != 0 {
		t.Fatal(out)
	}
	_, _, made := command(t, root, false, "backup", "create")
	if backup, _ = made.Output["name"].(string); backup == "" {
		t.Fatalf("no backup: %+v", made)
	}
	harm(t, filepath.Join(root, "masamong.db"))
	return root, backup
}

func contentOf(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// A database that is damaged does not make the good backups useless: every command says what is wrong and what helps,
// the backups can be listed and checked, and the one that is named takes the place of the damaged files, which stay.
func TestABackupTakesThePlaceOfADamagedDatabase(t *testing.T) {
	onTerminal(t)
	for name, harm := range map[string]func(t *testing.T, path string){
		"other bytes": func(t *testing.T, path string) {
			if err := os.WriteFile(path, bytes.Repeat([]byte("this is no database\n"), 1000), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"cut short": func(t *testing.T, path string) {
			if err := os.Truncate(path, 3*4096); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			root, backup := brokenInstance(t, harm)
			db, config := filepath.Join(root, "masamong.db"), contentOf(t, filepath.Join(root, "config.yaml"))
			if err := launcher.WriteCrashNote(root, launcher.CrashNote{Reason: "exit status 65", Damaged: true, Restarts: 5, GaveUp: true}); err != nil {
				t.Fatal(err)
			}
			of := `masamong --data-root "` + root + `" `
			for _, args := range [][]string{{"doctor"}, {"config", "show"}, {"backup", "create"}} {
				code, printed, _ := command(t, root, true, args...)
				if code == 0 || !strings.Contains(printed, "The database is damaged") || !strings.Contains(printed, of+"backup list") {
					t.Errorf("%v: exit %d\n%s", args, code, printed)
				}
			}
			restore := fmt.Sprintf("backup restore --name %s --confirm %s", backup, backup)
			if code, printed, _ := command(t, root, true, "backup", "list"); code != 0 || !strings.Contains(printed, "The database is damaged") || !strings.Contains(printed, of+restore) {
				t.Errorf("backup list: exit %d\n%s", code, printed)
			}
			if _, raw, list := command(t, root, false, "backup", "list"); !list.OK || list.Output["damaged"] != true || !strings.Contains(raw, `"name":"`+backup+`"`) {
				t.Errorf("backup list in JSON: %s", raw)
			}
			for _, args := range [][]string{{"backup", "verify"}, {"backup", "restore-preview"}} {
				if _, raw, res := command(t, root, false, append(args, "--name", backup)...); !res.OK {
					t.Errorf("%v: %s", args, raw)
				}
			}
			broken := contentOf(t, db)
			for _, confirm := range [][]string{nil, {"--confirm", "yes"}} {
				if code, printed, _ := command(t, root, true, append([]string{"backup", "restore", "--name", backup}, confirm...)...); code == 0 || !bytes.Equal(contentOf(t, db), broken) {
					t.Fatalf("restored without the name as confirmation (%v): %s", confirm, printed)
				}
			}
			if code, printed, _ := command(t, root, true, "backup", "restore", "--name", "backup-20261224T000000Z", "--confirm", "backup-20261224T000000Z"); code == 0 || !bytes.Equal(contentOf(t, db), broken) {
				t.Fatalf("restored a backup that does not exist: %s", printed)
			}

			_, raw, done := command(t, root, false, strings.Fields(restore)...)
			kept, _ := done.Output["kept"].(string)
			message, _ := done.Output["message"].(string)
			if !done.OK || kept == "" || !strings.Contains(message, kept) || !strings.Contains(message, of+"start") {
				t.Fatalf("restore answered %s", raw)
			}
			whole := func(when string) {
				t.Helper()
				if !bytes.Equal(contentOf(t, filepath.Join(kept, "masamong.db")), broken) || !bytes.Equal(contentOf(t, filepath.Join(kept, "config.yaml")), config) {
					t.Errorf("%s the damaged files are not what they were", when)
				}
			}
			whole("after the restore")
			if code, printed, _ := command(t, root, true, "doctor"); code != 0 || strings.Contains(printed, "damaged") {
				t.Errorf("doctor after the restore: exit %d\n%s", code, printed)
			}
			if _, printed, _ := command(t, root, true, "status"); !strings.Contains(printed, "start it with") || strings.Contains(printed, "damaged") {
				t.Errorf("status after the restore: %s", printed)
			}
			// what a start and every hour removes are the leftovers of an operation, not these
			if left := application.CleanDataLeftovers(root); len(left) != 0 {
				t.Errorf("left over: %v", left)
			}
			whole("after the cleaning")
		})
	}
}

// Without a backup the list says where to put one.
func TestADamagedDatabaseWithoutABackup(t *testing.T) {
	onTerminal(t)
	root, backup := brokenInstance(t, func(t *testing.T, path string) {
		if err := os.WriteFile(path, []byte(strings.Repeat("no database", 1000)), 0o600); err != nil {
			t.Fatal(err)
		}
	})
	folder := filepath.Join(root, "backups", backup)
	for _, gone := range []string{filepath.Join(folder, "manifest.json"), folder} { // one that was never finished is none
		if err := os.RemoveAll(gone); err != nil {
			t.Fatal(err)
		}
		if code, printed, _ := command(t, root, true, "backup", "list"); code != 0 || !strings.Contains(printed, "there is no backup in "+filepath.Dir(folder)) {
			t.Errorf("without %s: exit %d: %s", gone, code, printed)
		}
	}
}

// A database that cannot be opened for another reason is not damaged: nothing is moved, and nobody is told to restore.
func TestOnlyADamagedDatabaseIsReplaced(t *testing.T) {
	onTerminal(t)
	root, backup := brokenInstance(t, func(t *testing.T, path string) { // a folder where the file was: it cannot be opened
		for _, side := range []string{"", "-wal", "-shm"} {
			if err := os.Rename(path+side, path+".away"+side); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
		}
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	})
	for _, args := range [][]string{{"doctor"}, {"backup", "list"}, {"backup", "restore", "--name", backup, "--confirm", backup}} {
		if code, printed, _ := command(t, root, true, args...); code == 0 || strings.Contains(printed, "damaged") {
			t.Errorf("%v: exit %d: %s", args, code, printed)
		}
	}
	if st, err := os.Stat(filepath.Join(root, "masamong.db")); err != nil || !st.IsDir() {
		t.Errorf("the database was replaced: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "damaged")); !os.IsNotExist(err) {
		t.Errorf("something was moved: %v", err)
	}
}

// After too many crashes in a row the service stays off. Status says so, why, and which command helps.
func TestStatusSaysWhyTheServiceStaysOff(t *testing.T) {
	onTerminal(t)
	for _, tc := range []struct {
		name string
		note launcher.CrashNote
		want []string
	}{
		{"damaged", launcher.CrashNote{Reason: "exit status 65", Detail: "open: file is not a database (26)", Damaged: true, Restarts: 5, GaveUp: true},
			[]string{"The database is damaged: Masamong stopped 5 times in a row", `" backup list`}},
		{"it said why", launcher.CrashNote{Reason: "exit status 1", Detail: "open: disk I/O error {522}", Restarts: 5, GaveUp: true},
			[]string{"stopped 5 times in a row", "(cause: open: disk I/O error {522})", `" doctor`}},
		{"killed", launcher.CrashNote{Reason: "signal: killed", Restarts: 7, GaveUp: true}, []string{"stopped 7 times in a row", "(cause: signal: killed)", `" doctor`}},
		{"started again since", launcher.CrashNote{Reason: "signal: killed", Restarts: 2}, []string{"masamong is not running (start it with: masamong start)"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if err := launcher.WriteCrashNote(root, tc.note); err != nil {
				t.Fatal(err)
			}
			_, printed, _ := command(t, root, true, "status")
			for _, want := range tc.want {
				if !strings.Contains(printed, want) {
					t.Errorf("status does not say %q: %s", want, printed)
				}
			}
			if strings.Count(strings.TrimSpace(printed), "\n") != 0 {
				t.Errorf("more than one line:\n%s", printed)
			}
			_, raw, res := command(t, root, false, "status")
			if message, _ := res.Output["message"].(string); res.Output["running"] != false || tc.note.GaveUp != (message != "" && res.Output["crash"] != nil) {
				t.Errorf("status in JSON: %s", raw)
			}
			if _, ok := launcher.ReadCrashNote(root); !ok {
				t.Error("looking took the record away from the next start")
			}
		})
	}
}
