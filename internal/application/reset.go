package application

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"masamong/internal/action"
	"masamong/internal/config"
	"masamong/internal/errcode"
	"masamong/internal/fsutil"
	"masamong/internal/launcher"
	"masamong/internal/secrets"
	"masamong/internal/storage"
)

// instance.reset starts the instance over, as if it had just been installed: the database (memory,
// conversations, people, settings history), config.yaml and the practice instance go; the next start
// opens the first-run setup. Like a restore it is staged: the Action writes maintenance-operation.json and
// restarts, and the daemon clears the files before it opens the database again.
//
// What stays: the backups folder (by default a backup is taken first, so the reset can be undone with
// a restore), the logs and the console sign-in. Saved keys stay unless delete_keys is set; then the
// key files the console wrote and this instance's keychain entries go too. Keys read from environment
// variables or other files are never touched.

const (
	resetPending   = "reset-pending.json"
	backupPreReset = "prereset"
	resetConfirm   = "reset" // the word the request must carry, whatever the console's language
)

func (s *Service) instanceReset(ctx context.Context, req action.Request) action.Result {
	if !s.Daemon {
		return action.Fail(req, errcode.InvalidInput, "generic.error", "the service does not run in this process: reset from the console", nil)
	}
	// a running backup can hold the lock for many minutes: whoever gives up waiting must not find the instance
	// erased later
	unlock, err := lockMaintenanceContext(ctx, s.DataRoot, false)
	if err != nil {
		return s.failErr(req, errcode.IO, "reset.failed", err, nil)
	}
	defer unlock()
	in := inputMap(req)
	if strVal(in, "confirm", "") != resetConfirm {
		return action.Fail(req, errcode.InvalidInput, "generic.error", `confirm must be "reset"`, nil)
	}
	backup := ""
	if _, given := in["backup"]; !given || boolVal(in, "backup") { // a backup unless asked not to
		name, _, err := s.createBackupLocked(backupPreReset)
		if err != nil {
			return s.failErr(req, errcode.IO, "reset.backup_failed", err, nil)
		}
		backup = name
	}
	j, err := newMaintenance(s.DataRoot, "reset")
	if err != nil {
		return s.failErr(req, errcode.IO, "reset.failed", err, nil)
	}
	opt, err := storage.OptionsFromEnv(s.DataRoot, storage.Settings{})
	if err != nil {
		return s.failErr(req, errcode.IO, "reset.failed", err, nil)
	}
	j.DBPath, err = filepath.Abs(opt.SQLitePath)
	if err != nil {
		return s.failErr(req, errcode.IO, "reset.failed", err, nil)
	}
	deleteKeys := boolVal(in, "delete_keys")
	j.DeleteKeys, j.Safety = deleteKeys, backup
	j.Instance = s.Doc().Instance.ID
	j.Targets = resetTargets(j.Root, j.DBPath, deleteKeys)
	if deleteKeys {
		doc := s.Doc()
		own := secrets.InstanceAccount(doc.Instance.ID, "")
		refs := []string{doc.Discord.TokenRef}
		for _, p := range doc.Providers {
			refs = append(refs, p.CredentialRef)
		}
		for _, ref := range append(refs, s.savedKeyRefs()...) {
			acct, ok := strings.CutPrefix(ref, "keychain:")
			if ok && strings.HasPrefix(acct, own) && acct != own && !slices.Contains(j.KeyAccounts, acct) {
				j.KeyAccounts = append(j.KeyAccounts, acct)
			}
		}
	}
	if err := validateMaintenance(&j); err != nil {
		return s.failErr(req, errcode.IO, "reset.failed", err, nil)
	}
	// The backup can take many minutes, and nobody may find the instance erased who closed the page or stopped the
	// service in the meantime. The backup is whole and stays.
	if s.closedOn(ctx) {
		return s.failErr(req, errcode.IO, "reset.failed", errors.New("the request ended before the reset was staged"), nil)
	}
	if err := saveMaintenance(filepath.Join(s.DataRoot, maintenancePending), &j, "requested"); err != nil {
		return s.failErr(req, errcode.IO, "reset.failed", err, nil)
	}
	s.Log.Info("reset requested; restarting", "backup", backup, "delete_keys", deleteKeys)
	s.requestLifecycle(lifecycleRestart)
	return action.OK(req, map[string]any{"pending": true, "backup": backup, "delete_keys": deleteKeys, "restarting": true, "message": s.msg(req, "reset.pending")})
}

// savedKeyRefs are the keychain references in the settings as they were saved. s.Doc() leaves out what only a newer
// version knows (config.ParseCommitted), and once the database is erased nothing says that such a key is in the
// keychain. Nothing checked these when the settings were read: one that cannot name an entry is not returned, because
// the reset would refuse its whole plan.
func (s *Service) savedKeyRefs() []string {
	raw, _ := s.revisionContent(s.Revision())
	tree, err := config.Tree(raw)
	if err != nil {
		return nil
	}
	var refs []string
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			for _, e := range v {
				walk(e)
			}
		case []any:
			for _, e := range v {
				walk(e)
			}
		case string:
			if secrets.Scheme(v) == "keychain" && secrets.ValidRef(v) {
				refs = append(refs, v)
			}
		}
	}
	walk(tree)
	return refs
}

// dataRootEntries classifies every top-level entry the product creates under a data root: erased by a
// reset, or kept (and why). TestEveryDataRootEntryIsClassified fails when code starts using a name that is
// listed in neither, so a new folder cannot silently survive "erase everything".
var dataRootEntries = map[string]string{
	// erased by instance.reset
	"masamong.db": "erase", "config.yaml": "erase", storage.SettingsName: "erase", "imports": "erase",
	"rag_staging": "erase", "rag": "erase", "memory": "erase", "images": "erase", "notices": "erase",
	"practice": "erase", restorePending: "erase", restoreResult: "erase",
	pendingEvents: "erase", discordQueue: "erase", discordQueueFile: "erase", damagedFiles: "erase",
	// erased only with delete_keys
	"secrets": "erase-with-keys",
	// kept: backups are how a reset is undone; logs and the console sign-in are not instance data
	"backups": "keep", "logs": "keep", "admin": "keep", "sessions.json": "keep", "daemon.json": "keep",
	"tray.lock": "keep", "daemon.lock": "keep", "maintenance.lock": "keep", maintenancePending: "keep",
	"maintenance-refused-*.json": "keep", // a record moved aside for the operator to look at (moveJournalAside)
	".maintenance-id-*":          "keep", // empty, and removed as soon as it has given its name (newMaintenance)
}

// What the database has not taken yet: messages, edits and deletions, with their words. The next database would take
// them as its own, so they go with the one they waited for.
const (
	pendingEvents    = "pending-events"                      // beside the database (storage.EnqueueEvent)
	discordQueue     = "discord-message-reconciliation"      // the Discord connection's
	discordQueueFile = "discord-message-reconciliation.json" // the first format of that one
)

func resetTargets(root, dbPath string, deleteKeys bool) []string {
	targets := []string{dbPath, dbPath + "-wal", dbPath + "-shm", dbPath + "-journal"}
	for _, name := range []string{"config.yaml", storage.SettingsName, "imports", "rag_staging", "memory", "images", filepath.Base(PracticeRoot(root)), restorePending, restoreResult} {
		targets = append(targets, filepath.Join(root, name))
	}
	if deleteKeys {
		targets = append(targets, filepath.Join(root, "secrets"))
	}
	// Added after the first release of the journal: an older journal is a prefix of this list (see
	// validateMaintenance), so it resumes and then also erases what it did not know of.
	for _, name := range []string{"rag", "notices"} {
		targets = append(targets, filepath.Join(root, name))
	}
	return append(targets, filepath.Join(filepath.Dir(dbPath), pendingEvents), filepath.Join(root, discordQueue), filepath.Join(root, discordQueueFile),
		filepath.Join(filepath.Dir(dbPath), damagedFiles), filepath.Join(root, damagedFiles))
}

// eraseTarget removes one entry of the plan. RemoveAll does not follow a directory symlink; linked source files outside
// these owned folders are never traversed or added from the DB's references.
func eraseTarget(target string) error {
	dir, name := filepath.Split(target)
	if name == discordQueueFile {
		// one that could not be read was set aside as <name>.<...>.corrupt: it holds messages too, and while it may
		// hide a deletion the edits of the next instance would wait for it
		entries, err := os.ReadDir(dir)
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), name+".") {
				err = errors.Join(err, os.RemoveAll(filepath.Join(dir, e.Name())))
			}
		}
		if err != nil {
			return err
		}
	}
	return os.RemoveAll(target)
}

func applyReset(path string, j *maintenanceJournal) error {
	if err := validateMaintenance(j); err != nil {
		return err
	}
	if j.Phase == "committed" {
		for _, target := range j.Targets {
			if _, err := os.Lstat(target); !os.IsNotExist(err) {
				j.Next = 0
				if err := saveMaintenance(path, j, "erase"); err != nil {
					return err
				}
				break
			}
		}
	}
	if j.Phase != "committed" {
		if j.Phase == "requested" {
			if err := saveMaintenance(path, j, "erase"); err != nil {
				return err
			}
		}
		for j.Next < len(j.Targets) {
			target := j.Targets[j.Next]
			if err := ownedPath(j.Root, target); err != nil {
				return err
			}
			if err := eraseTarget(target); err != nil {
				return err
			}
			if err := fsutil.SyncDir(filepath.Dir(target)); err != nil && !os.IsNotExist(err) {
				return err
			}
			if err := maintenancePoint(fmt.Sprintf("erase:%d", j.Next)); err != nil {
				return err
			}
			j.Next++
			if err := saveMaintenance(path, j, "erase"); err != nil {
				return err
			}
		}
		for _, acct := range j.KeyAccounts {
			// settings from another computer can name entries of its keychain: a system without one has none to delete
			if err := secrets.KeychainDelete(acct); err != nil && !errors.Is(err, secrets.ErrKeychainUnavailable) {
				return err
			}
		}
		if err := saveMaintenance(path, j, "committed"); err != nil {
			return err
		}
	}
	return fsutil.RemoveDurable(path)
}

// ApplyPendingReset retains the historical bool API; startup uses RecoverMaintenance
// for an explicit error and never opens the bot on an unfinished reset.
func ApplyPendingReset(dataRoot string, log *slog.Logger) bool {
	unlock, err := lockMaintenance(dataRoot, true)
	if err != nil {
		log.Error("reset incomplete", "err", err)
		return false
	}
	defer unlock()
	path := filepath.Join(dataRoot, maintenancePending)
	j, err := readMaintenance(path, dataRoot)
	if err != nil || j.Kind != "reset" {
		return false
	}
	if err := applyReset(path, j); err != nil {
		log.Error("reset incomplete", "err", err)
	}
	return true
}

// RecoverMaintenance must succeed before opening any live database or starting workers.
func RecoverMaintenance(dataRoot string, log *slog.Logger) error {
	unlock, err := lockMaintenance(dataRoot, true)
	if err != nil {
		return err
	}
	defer unlock()
	path := filepath.Join(dataRoot, maintenancePending)
	j, err := readMaintenance(path, dataRoot)
	if os.IsNotExist(err) {
		for _, legacy := range []string{resetPending, restorePending} {
			if _, err := os.Lstat(filepath.Join(dataRoot, legacy)); !os.IsNotExist(err) {
				return fmt.Errorf("unversioned maintenance marker %s: inspect it, then use masamongd --maintenance cancel", legacy)
			}
		}
		return nil
	}
	if err != nil {
		return err
	}
	switch j.Kind {
	case "reset":
		return applyReset(path, j)
	case "restore":
		res := applyPendingRestoreLocked(dataRoot, log)
		if _, err := os.Lstat(path); os.IsNotExist(err) {
			return nil
		}
		if res.RollbackError != "" {
			return fmt.Errorf("restore incomplete: %s; rollback also failed: %s", res.Error, res.RollbackError)
		}
		return fmt.Errorf("restore incomplete: %s", res.Error)
	default:
		return fmt.Errorf("unexpected data maintenance kind %s", j.Kind)
	}
}

// Situations the maintenance status tells apart. Each one lists only the commands that can work in it
// (the console page and masamongd --maintenance status print exactly these, in this order).
const (
	caseRestoreRequested = "restore_requested" // asked for, nothing moved
	caseRestoreStarted   = "restore_started"   // live files were set aside
	caseResetRequested   = "reset_requested"
	caseResetStarted     = "reset_started"
	caseUpdateResumable  = "update_resumable"
	caseUpdateStuck      = "update_stuck" // the programs are not the ones the update expected
	caseJournalInvalid   = "journal_invalid"
	caseJournalMoved     = "journal_invalid_started" // unreadable, and recovery files show live data was moved
	caseLegacyMarker     = "legacy_marker"
	caseOther            = "other"
)

// MaintenanceCase names the situation and lists the commands that can work in it.
func MaintenanceCase(dataRoot string) (string, []string) {
	if _, pj, perr := pendingProgramMaintenance(); !os.IsNotExist(perr) {
		if perr != nil {
			return caseUpdateStuck, []string{"abandon-update"}
		}
		switch classifyUpdate(pj) {
		case updateStuck:
			return caseUpdateStuck, []string{"abandon-update"}
		case updateNewPair, updateOldPair:
			return caseUpdateResumable, []string{"retry"}
		}
		return caseUpdateResumable, []string{"retry", "rollback"}
	}
	j, err := readMaintenance(filepath.Join(dataRoot, maintenancePending), dataRoot)
	switch {
	case err == nil:
		started := j.Phase != "requested"
		switch j.Kind {
		case "reset":
			if !started {
				return caseResetRequested, []string{"retry", "cancel"}
			}
			return caseResetStarted, []string{"retry"}
		case "restore":
			switch j.Phase {
			case "requested":
				return caseRestoreRequested, []string{"retry", "cancel"}
			case "committed", "rolled_back":
				return caseRestoreStarted, []string{"retry"}
			}
			return caseRestoreStarted, []string{"retry", "rollback"}
		}
	case os.IsNotExist(err):
		for _, name := range []string{resetPending, restorePending} {
			if _, err := os.Lstat(filepath.Join(dataRoot, name)); !os.IsNotExist(err) {
				return caseLegacyMarker, []string{"cancel"}
			}
		}
		return caseOther, []string{"retry"}
	default:
		if len(recoveryLeftovers(dataRoot)) > 0 {
			return caseJournalMoved, nil // cancelling would hide set-aside live data: inspect by hand
		}
		return caseJournalInvalid, []string{"cancel"}
	}
	return caseOther, []string{"retry"}
}

// MaintenanceStatus is readable without opening or migrating the live database. What each command does is
// said in locale.
func MaintenanceStatus(dataRoot, locale string) map[string]any {
	out := map[string]any{"maintenance": maintenanceNeeded(dataRoot), "bot_running": false, "schedulers_running": false}
	kind, commands := MaintenanceCase(dataRoot)
	out["case"] = kind
	if _, program, err := pendingProgramMaintenance(); !os.IsNotExist(err) {
		out["maintenance"] = true
		out["operation"] = "update"
		if err == nil {
			out["phase"] = program.Phase
		}
	}
	if j, err := readMaintenance(filepath.Join(dataRoot, maintenancePending), dataRoot); err == nil {
		out["operation"], out["phase"], out["completed_targets"] = j.Kind, j.Phase, j.Next
	}
	var recovery []string
	var steps []map[string]string
	for _, command := range commands {
		line := fmt.Sprintf("masamongd --data-root \"%s\" --maintenance %s", dataRoot, command)
		recovery = append(recovery, line)
		steps = append(steps, map[string]string{"name": command, "command": line,
			"effect": maintenanceCatalog.T(locale, "maintenance.effect."+command+"."+effectVariant(kind, command))})
	}
	out["recovery_commands"], out["recovery"] = recovery, steps
	out["recovery_requires_stopped_daemon"] = true
	return out
}

// MaintenanceAnswer is the reply to req while a staged or unfinished operation keeps the database closed:
// doctor and status describe the operation, everything else is refused. stopped says that a service has
// already stopped over it. Without one, a restore that was only staged is no failure to recover from: nothing
// was moved, and the next start loads the backup.
func MaintenanceAnswer(dataRoot string, req action.Request, stopped bool) action.Result {
	st := MaintenanceStatus(dataRoot, req.Locale)
	key := "maintenance.page.title"
	msg := maintenanceCatalog.T(req.Locale, key)
	if st["case"] == caseRestoreRequested && !stopped {
		key = "backup.restore.waiting"
		msg = maintenanceCatalog.T(req.Locale, key, "command", launcher.CommandFor(dataRoot, "start"))
		st["waiting_for_start"], st["message"] = true, msg
	}
	if req.Action == "runtime.doctor" || req.Action == "runtime.status" {
		return action.OK(req, st)
	}
	return action.Fail(req, errcode.IO, key, msg, st)
}

// effectVariant picks the sentence that says what a command does in this situation: cancelling an
// intent that never started forgets it, cancelling an unreadable record only moves it aside.
func effectVariant(kind, command string) string {
	if command == "cancel" && (kind == caseJournalInvalid || kind == caseLegacyMarker) {
		return "aside"
	}
	return "default"
}

// moveJournalAside renames a maintenance record next to the data (maintenance-refused-*.json) instead
// of deleting it, so it can still be inspected.
func moveJournalAside(dataRoot, path string) error {
	f, err := os.CreateTemp(dataRoot, "maintenance-refused-*.json")
	if err != nil {
		return err
	}
	dst := f.Name()
	if err := f.Close(); err != nil {
		return err
	}
	return fsutil.RenameDurable(path, dst)
}

// CancelMaintenance cancels only intent that has not touched live data. A malformed journal is
// quarantined for inspection, rather than interpreted as deletion consent, and only while nothing shows
// that live data was already set aside: with recovery files present, cancelling would leave the data
// moved aside and the next start would open a first-run setup, as if the data were gone.
func CancelMaintenance(dataRoot string) error {
	unlock, err := lockMaintenance(dataRoot, true)
	if err != nil {
		return err
	}
	defer unlock()
	if _, _, err := pendingProgramMaintenance(); !os.IsNotExist(err) {
		return fmt.Errorf("a program update cannot be cancelled: use retry or rollback, or abandon-update if the programs were reinstalled")
	}
	path := filepath.Join(dataRoot, maintenancePending)
	j, err := readMaintenance(path, dataRoot)
	if err == nil && j.Phase != "requested" {
		return fmt.Errorf("maintenance has started and live files were moved; use retry or rollback instead")
	}
	if err != nil && !os.IsNotExist(err) {
		if left := recoveryLeftovers(dataRoot); len(left) > 0 {
			return fmt.Errorf("the maintenance record is unreadable and %d recovery file(s) such as %s show that live data was set aside; cancelling would hide it. Inspect the record and those files first", len(left), left[0])
		}
	}
	for _, name := range []string{maintenancePending, resetPending, restorePending} {
		p := filepath.Join(dataRoot, name)
		if _, err := os.Lstat(p); os.IsNotExist(err) {
			continue
		}
		if err := moveJournalAside(dataRoot, p); err != nil {
			return err
		}
	}
	return nil
}

func RollbackMaintenance(dataRoot string) error {
	unlock, err := lockMaintenance(dataRoot, true)
	if err != nil {
		return err
	}
	defer unlock()
	path := filepath.Join(dataRoot, maintenancePending)
	j, err := readMaintenance(path, dataRoot)
	if err != nil {
		return err
	}
	if j.Kind != "restore" || j.Phase == "requested" || j.Phase == "committed" {
		return fmt.Errorf("this operation cannot roll back; retry or cancel")
	}
	return rollbackPair(path, j)
}
