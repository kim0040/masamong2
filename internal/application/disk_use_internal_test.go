package application

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"masamong/internal/action"
)

// The Maintenance page says what takes the disk: the database with the space deleted rows left in it, the backups by
// kind and every other file, without reading the tables for it.
func TestStorageStatusSaysWhatTakesTheDisk(t *testing.T) {
	t.Parallel()
	s := privacyService(t)
	free := map[string]uint64{s.DataRoot: 40 << 30, s.backupDir(): 40<<30 - 4096}
	s.freeBytes = func(path string) (uint64, error) {
		if n, ok := free[path]; ok {
			return n, nil
		}
		return 0, errors.New("no such disk: " + path)
	}
	file := func(name string, size int) {
		t.Helper()
		path := filepath.Join(s.DataRoot, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	file("backups/backup-20261001T000000Z-1-a-auto/masamong.db", 3000)
	file("backups/backup-20261001T000000Z-1-a-auto/manifest.json", 24)
	file("backups/backup-20261002T000000Z-2-b-auto/masamong.db", 4000)
	file("backups/backup-20261003T000000Z-3-c/masamong.db", 5000)
	file("backups/.backup-staging-9/masamong.db", 700)
	file("logs/a/daemon.log", 10)
	file("imports/chat.txt", 20)
	file("rag_staging/x.png", 5)
	if _, err := s.Store.DB.Exec(`CREATE TABLE junk(b BLOB)`); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`INSERT INTO junk SELECT randomblob(100000) FROM (SELECT 1 UNION ALL SELECT 2 UNION ALL SELECT 3)`, `DELETE FROM junk`} {
		if _, err := s.Store.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	status := func(in string) map[string]any {
		t.Helper()
		r := s.Execute(context.Background(), action.Request{Action: "storage.status", Input: json.RawMessage(in)})
		if !r.OK {
			t.Fatalf("storage.status: %+v", r.Error)
		}
		return r.Output
	}
	out := status(`{"counts": false}`)
	if out["tables"] != nil || out["rows"] != nil {
		t.Fatal("the tables were counted though nobody asked")
	}
	disk := out["disk"].(map[string]any)
	backups := disk["backups"].(map[string]any)
	kinds := backups["kinds"].(map[string]kindUse)
	if backups["count"] != 4 || backups["bytes"] != int64(12724) || kinds["auto"] != (kindUse{2, 7024}) || kinds["manual"] != (kindUse{1, 5000}) || kinds[""] != (kindUse{1, 700}) {
		t.Fatalf("backups: %v", backups)
	}
	files := disk["files"].(map[string]int64)
	if files["logs"] < 10 || files["imports"] != 25 || files["images"] != 0 {
		t.Fatalf("files: %v", files)
	}
	if disk["database_bytes"].(int64)+disk["wal_bytes"].(int64) < 300000 || disk["reusable_bytes"].(int64) < 290000 {
		t.Fatalf("database: %v, reusable %v", disk["database_bytes"], disk["reusable_bytes"])
	}
	if disk["free_bytes"] != uint64(40<<30) || disk["backup_free_bytes"] != nil {
		t.Fatalf("one disk: %v and %v", disk["free_bytes"], disk["backup_free_bytes"])
	}
	free[s.backupDir()] = 900 << 30
	if disk = status(`{}`)["disk"].(map[string]any); disk["backup_free_bytes"] != uint64(900<<30) {
		t.Fatalf("the backups' own disk: %v", disk["backup_free_bytes"])
	}
	if status(`{}`)["tables"].(map[string]int64)["config_revisions"] == 0 {
		t.Fatal("the counts are part of the answer unless counts=false")
	}
}

// A disk that fills up is told before a backup is refused or a write fails, in the console and to the operators.
func TestADiskThatFillsUpIsAnAttentionItem(t *testing.T) {
	t.Parallel()
	s := privacyService(t)
	free := map[string]uint64{}
	s.freeBytes = func(path string) (uint64, error) { return free[path], nil }
	need := s.backupNeed(context.Background())
	for _, c := range []struct {
		name            string
		data, backup    uint64
		making          bool
		low, noRoomLeft bool
	}{
		{name: "room for both", data: 2 << 30, backup: need},
		{name: "a separate backup disk is full", data: 2 << 30, backup: need - 1, noRoomLeft: true},
		{name: "a backup is taking the room now", data: 2 << 30, backup: need - 1, making: true},
		{name: "the database's disk is full", data: dataDiskLow - 1, backup: dataDiskLow - 1, low: true},
	} {
		free[s.DataRoot], free[s.backupDir()] = c.data, c.backup
		if err := os.MkdirAll(s.backupDir(), 0o700); err != nil {
			t.Fatal(err)
		}
		if c.making {
			s.backupNow.Store(&backupRun{kind: backupAuto, phase: backupCopying, started: s.Clock.Now()})
		}
		list := bothAttention(t, s)
		s.backupNow.Store(nil)
		if hasAttention(list, "disk_low", "danger") != c.low || hasAttention(list, "backup_no_room", "warn") != c.noRoomLeft {
			t.Errorf("%s: %v", c.name, list)
		}
	}
	free[s.backupDir()] = need - 1
	if _, _, err := s.createBackupLocked(backupManual); err == nil || !strings.Contains(err.Error(), "not enough disk space") {
		t.Fatalf("a backup without room: %v", err)
	}
	for n, want := range map[uint64]string{500: "500 B", 3 << 20: "3.0 MB", 45 << 30: "45 GB", 1<<30 + 1<<29: "1.5 GB"} {
		if got := sizeText(n); got != want {
			t.Errorf("%d: %q, want %q", n, got, want)
		}
	}
}
