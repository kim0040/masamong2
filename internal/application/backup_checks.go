package application

import (
	"context"
	"errors"
	"io"
	"os"
	"sync"
	"time"

	"masamong/internal/action"
	"masamong/internal/crash"
	"masamong/internal/errcode"
	"masamong/internal/hostprofile"
	"masamong/internal/storage"
)

// What the console and the CLI can see of backups at work: the one being made now, and the checks of
// finished ones. Both can take minutes on a large database and a slow disk.

// The two long steps of a backup. Copying reads the live database; checking reads only the copy, and on
// a hard disk it can take many times as long.
const (
	backupCopying  = "copying"
	backupChecking = "checking"
)

// backupRun is the backup being made now, of any kind (Service.backupNow, nil = none). There is one at
// a time: they all hold the maintenance lock. It is replaced whole, never edited in place.
type backupRun struct {
	kind    string
	phase   string
	started time.Time
}

// setBackupRun changes what is being made now and tells the console, whose list and attention items
// follow it.
func (s *Service) setBackupRun(r *backupRun) {
	s.backupNow.Store(r)
	s.emit("audit", "backup", nil)
}

// backupChecks are the checks of finished backups that someone asked for (backup.verify,
// backup.restoreDryRun), by backup name. A check belongs to the service, not to the request that asked for
// it: it reads the whole copy, and a page that was closed or a proxy that gave up must neither stop it nor
// make a good backup look like a bad one.
type backupChecks struct {
	mu       sync.Mutex
	byName   map[string]*backupCheck // the check that runs, or the last one since the start
	deleting map[string]bool         // no check of these starts, and the list leaves them out
	turn     chan struct{}           // one check reads the disk at a time
}

// backupCheck is one check. The fields below done are set before it closes.
type backupCheck struct {
	started  time.Time
	done     chan struct{}
	ended    time.Time
	manifest map[string]any
	err      error
}

func (c *backupCheck) running() bool {
	select {
	case <-c.done:
		return false
	default:
		return true
	}
}

// startBackupCheck starts the check of a backup, or joins the one that runs. nil = the backup is being
// deleted, or the service closes.
func (s *Service) startBackupCheck(name, target string) *backupCheck {
	c := &s.checks
	c.mu.Lock()
	defer c.mu.Unlock()
	if old := c.byName[name]; old != nil && old.running() {
		return old
	}
	if c.deleting[name] {
		return nil
	}
	if c.byName == nil {
		c.byName, c.turn = map[string]*backupCheck{}, make(chan struct{}, 1)
	}
	run := &backupCheck{started: s.Clock.Now(), done: make(chan struct{})}
	if !s.ownedGoContext("backup check", context.Background(), func(ctx context.Context) { s.runBackupCheck(ctx, run, name, target) }) {
		return nil
	}
	c.byName[name] = run
	return run
}

func (s *Service) runBackupCheck(ctx context.Context, run *backupCheck, name, target string) {
	var took time.Duration
	err := crash.Run(s.Log, "backup check", func() {
		select {
		case s.checks.turn <- struct{}{}:
			defer func() { <-s.checks.turn }()
		case <-ctx.Done():
			run.err = ctx.Err()
			return
		}
		started := time.Now()
		if run.err = maintenancePoint("backup:check"); run.err == nil {
			run.manifest, run.err = verifyBackupDirContext(ctx, target, false)
		}
		took = time.Since(started)
	})
	if err != nil {
		run.err = err
	}
	if run.err != nil && ctx.Err() != nil {
		run.err = ctx.Err() // shutdown ended it, whatever the reader said: nothing is known about the backup
	}
	run.ended = s.Clock.Now()
	switch {
	case run.err == nil:
		s.Log.Info("backup checked", "backup", name, "check_ms", took.Milliseconds())
	case ctx.Err() == nil:
		s.Log.Warn("backup failed its check", "backup", name, "check_ms", took.Milliseconds(), "err", run.err)
	}
	close(run.done)
	s.emit("audit", "backup.verify", nil)
}

// describe is a backup's check for backup.list: its state (checking, ok, failed) and when. nil = nobody
// asked since the start (every listed backup passed the same check when it was made).
func (c *backupChecks) describe(name string) map[string]any {
	c.mu.Lock()
	run := c.byName[name]
	c.mu.Unlock()
	switch {
	case run == nil:
		return nil
	case run.running():
		return map[string]any{"state": "checking", "at": run.started.UTC().Format(time.RFC3339)}
	case errors.Is(run.err, context.Canceled): // the service closed in the middle: nothing is known
		return nil
	case run.err != nil:
		return map[string]any{"state": "failed", "at": run.ended.UTC().Format(time.RFC3339)}
	}
	return map[string]any{"state": "ok", "at": run.ended.UTC().Format(time.RFC3339)}
}

// beginDelete keeps checks away from a backup while its folder goes (false: one reads it now, and it must
// stay). The caller calls the returned function when the folder is gone or stays after all.
func (c *backupChecks) beginDelete(name string) (func(), bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if run := c.byName[name]; run != nil && run.running() {
		return nil, false
	}
	if c.deleting == nil {
		c.deleting = map[string]bool{}
	}
	c.deleting[name] = true
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.deleting, name)
		delete(c.byName, name)
	}, true
}

// isDeleting keeps a backup whose files are going away out of the list.
func (c *backupChecks) isDeleting(name string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.deleting[name]
}

// checkedBackup answers backup.verify and backup.restoreDryRun with the result of a check. When the
// request ends first, or asked not to wait ("wait": false, the console), the check goes on and the answer
// is that it does; backup.list has the result afterwards.
func (s *Service) checkedBackup(ctx context.Context, req action.Request) action.Result {
	in := inputMap(req)
	name := strVal(in, "name", strVal(in, "path", ""))
	target, err := s.backupPath(name)
	if err != nil {
		return s.failErr(req, errcode.InvalidInput, "backup.invalid_name", err, nil)
	}
	failed := func(err error) action.Result {
		return s.failErr(req, errcode.BackupVerifyFailed, "backup.verify_failed", err, map[string]any{"name": name})
	}
	if _, err := os.Lstat(target); err != nil {
		return failed(err) // nothing to check, and nothing to remember under this name
	}
	run := s.startBackupCheck(name, target)
	if run == nil {
		return action.Fail(req, errcode.IO, "generic.error", "the backup is being deleted or the service is shutting down", nil)
	}
	if _, given := in["wait"]; !given || boolVal(in, "wait") {
		select {
		case <-run.done:
		case <-ctx.Done():
			if s.lifeErr() != nil {
				<-run.done // shutdown ends the check too, so it does not go on without the request
			}
		}
	}
	started := run.started.UTC().Format(time.RFC3339)
	switch {
	case run.running():
		if req.Action != "backup.verify" { // a preview has nothing to show yet
			res := action.Fail(req, errcode.ActionUnavailable, "backup.checking", s.msg(req, "backup.checking"), map[string]any{"name": name, "checking": true})
			res.Error.Retryable = true
			return res
		}
		return action.OK(req, map[string]any{"name": name, "checking": true, "started_at": started, "message": s.msg(req, "backup.checking")})
	case errors.Is(run.err, context.Canceled):
		return action.Fail(req, errcode.IO, "generic.error", "service is shutting down", nil)
	case run.err != nil:
		return failed(run.err)
	}
	out := map[string]any{"ok": true, "name": name, "started_at": started, "manifest": run.manifest}
	if req.Action == "backup.restoreDryRun" {
		m := run.manifest
		out["applied"], out["dry_run"], out["message"] = false, true, s.msg(req, "backup.dry_run.ok")
		out["would_replace"] = []string{"database", "config.yaml"}
		out["would_keep"] = []string{"storage backend", "credential references", "secrets"}
		out["restore_scope"] = "database_config"
		backend := storage.BackendSQLite
		if s.Store != nil { // nil: the live database is a damaged file (DamagedAnswer)
			backend = s.Store.Backend
		}
		out["method"] = restoreMethod(anyString(m["db_file"]), backend)
		out["backup_revision"], out["current_revision"] = m["config_revision"], s.Revision()
	}
	return action.OK(req, out)
}

// readThrough reads a file from start to end and keeps nothing: the system's cache holds it afterwards.
func readThrough(ctx context.Context, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	buf := make([]byte, 1<<20)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := f.Read(buf); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
	}
}

// checkCacheKiB is SQLite's page cache for one integrity check, held only while it runs: 64 MB, or a
// thirty-second of a smaller machine's memory (16 MB of 512 MB). A machine whose memory is not known
// gets what a small one can spare.
func checkCacheKiB(p hostprofile.Profile) int {
	const most, unknown = 64 << 10, 16 << 10
	if p.MemoryBytes == 0 {
		return unknown
	}
	return max(p.SQLiteCacheKiB, int(min(p.MemoryBytes>>10/32, most)))
}
