package application

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"masamong/internal/action"
	"masamong/internal/errcode"
	"masamong/internal/fsutil"
	"masamong/internal/launcher"
	"masamong/internal/storage"
)

// A database file can break: a disk fault, a copy that was cut short. It cannot be copied then, so the safety backup
// that a restore begins with cannot be made. The restore keeps the damaged files themselves instead, in a folder with
// the time in its name. Only a reset deletes them: somebody may still get messages out of them that no backup has.

const (
	damagedFiles = "damaged"          // holds those folders, beside each file that moves there
	keptLayout   = "20060102T150405Z" // the name of such a folder
)

// errLiveCopy marks an error of reading the live database for a backup. One of checking the copy says nothing about it.
var errLiveCopy = errors.New("copying the live database")

// oldName is where the operation sets a live file aside: under a name that goes when it is done, or in the folder that
// keeps a damaged database.
func (j *maintenanceJournal) oldName(target string) string {
	if j.Kept == "" {
		return recoveryName(target, "old", j.ID)
	}
	return filepath.Join(filepath.Dir(target), damagedFiles, j.Kept, filepath.Base(target))
}

// keptFolder is where the damaged database is after the restore, or "" when the replaced one was not damaged.
func (j *maintenanceJournal) keptFolder() string {
	if j.Kept == "" {
		return ""
	}
	return filepath.Dir(j.oldName(j.DBPath))
}

func (j *maintenanceJournal) validKept() error {
	if j.Kept == "" {
		return nil
	}
	if _, err := time.Parse(keptLayout, j.Kept); err != nil || j.Kind != "restore" {
		return fmt.Errorf("invalid folder for damaged files %q", j.Kept)
	}
	return nil
}

// makeKept makes the folders that the planned files move to.
func (j *maintenanceJournal) makeKept() error {
	if j.Kept == "" {
		return nil
	}
	for _, f := range j.Entries {
		dir := filepath.Dir(f.Old)
		if err := errors.Join(fsutil.PrivateDir(dir), fsutil.SyncDir(filepath.Dir(dir)), fsutil.SyncDir(filepath.Dir(f.Target))); err != nil {
			return err
		}
	}
	return nil
}

// dropKept removes those folders again when the operation did not take place. One that holds a file stays.
func (j *maintenanceJournal) dropKept() {
	if j.Kept == "" {
		return
	}
	for _, target := range []string{j.DBPath, filepath.Join(j.Root, "config.yaml")} {
		dir := filepath.Dir(j.oldName(target))
		_ = os.Remove(dir)
		_ = os.Remove(filepath.Dir(dir))
	}
}

// keepLive is how a restore keeps what it replaces: with a safety backup or, when the database is damaged, with the
// folder its files will be kept in.
func (s *Service) keepLive(ctx context.Context) (safety, kept string, err error) {
	if s.Store != nil { // nil: it could not even be opened (DamagedAnswer)
		if safety, _, err = s.createBackupLockedContext(ctx, backupPreRestore); !errors.Is(err, errLiveCopy) || !storage.IsDamaged(err) {
			return safety, "", err
		}
		s.Log.Warn("backup: the database is damaged and cannot be copied; the restore keeps its files", "err", err)
	}
	return "", s.Clock.Now().UTC().Format(keptLayout), nil
}

// databasePath is the file of the live database, whether it is open or not.
func (s *Service) databasePath() (string, error) {
	if s.Store != nil {
		return filepath.Abs(s.Store.Path())
	}
	opt, err := storage.OptionsFromEnv(s.DataRoot, storage.Settings{})
	if err != nil {
		return "", err
	}
	return filepath.Abs(opt.SQLitePath)
}

// restoreNow carries out the restore that was just requested. No service runs on a database that cannot be opened, so
// there is no restart to wait for, and whoever asked hears at once how it went.
func (s *Service) restoreNow(req action.Request, j *maintenanceJournal) action.Result {
	r := applyPendingRestoreLocked(s.DataRoot, s.Log)
	switch {
	case maintenanceNeeded(s.DataRoot): // it stopped halfway
		return MaintenanceAnswer(s.DataRoot, req, true)
	case r.Kept == "": // rolled back, or it never began
		return s.failErr(req, errcode.IO, "backup.restore.failed", errors.New(r.Error), map[string]any{"name": j.Name, "detail": r.Error})
	}
	if note, ok := launcher.ReadCrashNote(s.DataRoot); ok && note.Damaged { // the next start still tells the operators of it
		note.Mended = true
		_ = launcher.WriteCrashNote(s.DataRoot, note)
	}
	return action.OK(req, map[string]any{"restored": true, "name": j.Name, "kept": r.Kept,
		"message": s.msg(req, "backup.restore.damaged_done", "folder", r.Kept, "command", launcher.CommandFor(s.DataRoot, "start"))})
}

// DamagedAnswer is the reply to req when Open failed with err because the live database is damaged; ok is false when
// err says something else. Finished backups can be listed and checked without it, and one of them can take its place.
// Everything else is refused, with the command to go on with.
func DamagedAnswer(ctx context.Context, dataRoot string, req action.Request, err error) (res action.Result, ok bool) {
	if !storage.IsDamaged(err) {
		return action.Result{}, false
	}
	s := newService(dataRoot, nil, false, false, nil, nil)
	defer s.Close()
	switch req.Action {
	case "backup.verify", "backup.restoreDryRun", "backup.restore":
		return s.backup(ctx, req), true
	case "backup.list":
		res = s.backup(ctx, req)
		for _, about := range []string{"policy", "next_backup_at"} { // nothing makes backups now
			delete(res.Output, about)
		}
		res.Output["damaged"], res.Output["message"] = true, s.msg(req, "backup.list.damaged_none", "folder", s.backupDir())
		for _, b := range res.Output["backups"].([]map[string]any) { // the newest comes first
			if b["created_at"] != nil { // nil: a folder that is no finished backup
				res.Output["message"] = s.msg(req, "backup.list.damaged", "command",
					launcher.CommandFor(dataRoot, fmt.Sprintf("backup restore --name %[1]s --confirm %[1]s", b["name"])))
				break
			}
		}
		return res, true
	}
	return s.refuse(req, errcode.IO, "error.damaged", "command", launcher.CommandFor(dataRoot, "backup list"), "damaged", true, "detail", err.Error()), true
}
