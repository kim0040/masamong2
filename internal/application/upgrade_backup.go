package application

import (
	"context"
	"strings"
	"sync"
	"time"

	"masamong/internal/crash"
)

// The first start of a new version takes a backup (kind upgrade), so going back to the previous version always
// has a copy to restore: the database only ever moves forward. A version the console installed has one already,
// made right before (kind preupdate). Schema changes add tables and columns only, so a copy taken after the
// database was opened still holds everything the previous version wrote.
//
// On a large database and a slow disk the copy and its check take many minutes, so everything starts first
// and the scheduler makes the backup beside it. What removes or rewrites the previous version's rows, or
// prepares memory in bulk, waits until the copy is done (afterUpgradeCopy), and so does the first load of the
// memory index, which reads the whole file like the copy. Answers, capture, reminders, alerts and the
// deletions people ask for do not wait. A backup that fails lets the waiting work go on, shows up in the
// console's attention list and is tried again after upgradeRetry.
//
// runtime:version names the last version that has its backup, or owed none. It is written only after the backup
// passed its check: one that failed or was stopped halfway is still owed at the next start.

const (
	upgradeStateKey = "schedule:upgrade_backup" // the last try's result (scheduleState)
	upgradeRetry    = time.Hour
)

// upgradeBackup is what this process knows of the backup its version owes.
type upgradeBackup struct {
	// copied is closed when the waiting work may start; nil = nothing waits. Set before any worker starts.
	copied chan struct{}
	once   sync.Once

	mu       sync.Mutex
	settled  bool      // made, or none was owed
	failedAt time.Time // the last try that failed
}

func (u *upgradeBackup) release() {
	if u.copied != nil {
		u.once.Do(func() { close(u.copied) })
	}
}

func (u *upgradeBackup) settle() {
	u.mu.Lock()
	u.settled = true
	u.mu.Unlock()
	u.release()
}

func (u *upgradeBackup) failed(at time.Time) {
	u.mu.Lock()
	u.failedAt = at
	u.mu.Unlock()
	u.release()
}

// due reports whether the backup may still be owed and a try can start. A clock that was set back does not
// push the next try further away.
func (u *upgradeBackup) due(now time.Time) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return !u.settled && (u.failedAt.IsZero() || now.Sub(u.failedAt) >= upgradeRetry || now.Before(u.failedAt))
}

// versionChange compares the running version with the one that ran here before (from; "" = older than the
// record): first says this is another version's first start, owed that it needs a backup of its own. A version
// the console installed was backed up right before, and a new instance has nothing to go back to. A record that
// cannot be read says neither, so the backup is owed.
func (s *Service) versionChange() (from string, first, owed bool) {
	_, unread := s.kvGet("runtime:version", &from)
	if unread == nil && from == s.version() {
		return from, false, false
	}
	var applied struct {
		To string `json:"to"`
	}
	_, _ = s.kvGet("updates:applied", &applied)
	// a release is "1.2.3" where the console installs it, and "v1.2.3" to itself
	backedUp := applied.To != "" && strings.TrimPrefix(applied.To, "v") == strings.TrimPrefix(s.version(), "v")
	return from, true, !backedUp && (from != "" || s.Revision() > 1 || unread != nil)
}

// makesUpgradeBackups is false where no scheduler would make one (the command line, practice) and for
// development builds, whose version says nothing.
func (s *Service) makesUpgradeBackups() bool {
	return s.Daemon && !s.practice && s.Ready() && !devBuild(s.version())
}

// holdForUpgradeBackup makes afterUpgradeCopy wait when this start owes a backup. Call it before any worker
// starts.
func (s *Service) holdForUpgradeBackup() {
	if !s.makesUpgradeBackups() {
		return
	}
	if _, _, owed := s.versionChange(); owed {
		s.upgrade.copied = make(chan struct{})
	}
}

// afterUpgradeCopy waits until the backup of a new version's first start has copied the database, or has
// failed. Every other start has nothing to wait for. It returns false when ctx ended first.
func (s *Service) afterUpgradeCopy(ctx context.Context) bool {
	if s.upgrade.copied == nil {
		return true
	}
	select {
	case <-s.upgrade.copied:
		return true
	case <-ctx.Done():
		return false
	}
}

// upgradeCopyPending is afterUpgradeCopy for work that looks again later instead of waiting.
func (s *Service) upgradeCopyPending() bool {
	if s.upgrade.copied == nil {
		return false
	}
	select {
	case <-s.upgrade.copied:
		return false
	default:
		return true
	}
}

// startUpgradeBackup starts the backup the running version owes. The scheduler calls it every minute.
func (s *Service) startUpgradeBackup(ctx context.Context, now time.Time) {
	if !s.makesUpgradeBackups() || !s.upgrade.due(now) {
		return
	}
	from, first, owed := s.versionChange()
	if owed {
		s.ownedSingleFlight(ctx, &s.backupRunning, "upgrade backup", func(ctx context.Context) { s.runUpgradeBackup(ctx, from) })
		return
	}
	if first {
		_ = s.kvSet("runtime:version", s.version())
	}
	s.upgrade.settle()
}

// runUpgradeBackup makes one try and records how it ended. A try that shutdown stopped is not recorded: the
// next start owes the backup as before.
func (s *Service) runUpgradeBackup(ctx context.Context, from string) {
	started := s.Clock.Now()
	st := scheduleState{LastRun: started.UTC().Format(time.RFC3339), Detail: map[string]any{"version": s.version(), "from": from}}
	var err error
	if crashed := crash.Run(s.Log, "upgrade backup", func() { err = s.makeUpgradeBackup(ctx, st.Detail) }); crashed != nil {
		err = crashed
	}
	if err != nil && s.closedOn(ctx) {
		return
	}
	st.OK, st.DurationMS = err == nil, s.Clock.Now().Sub(started).Milliseconds()
	if err != nil {
		st.Error = err.Error()
		s.Log.Warn("backup on upgrade failed; it is tried again in an hour", "from", from, "to", s.version(), "err", err)
		_ = s.kvSet(upgradeStateKey, st)
		s.upgrade.failed(s.Clock.Now())
	} else {
		s.Log.Info("backup on upgrade", "from", from, "to", s.version(), "backup", st.Detail["name"])
		if err := s.kvSet("runtime:version", s.version()); err != nil {
			s.Log.Warn("backup on upgrade not recorded; the next start makes another", "err", err)
		}
		_ = s.kvSet(upgradeStateKey, st)
		s.upgrade.settle()
	}
	s.emit("audit", "backup.upgrade", nil)
}

func (s *Service) makeUpgradeBackup(ctx context.Context, detail map[string]any) error {
	if len(stagingLeftovers(s.DataRoot)) > 0 {
		s.cleanDataLeftovers() // a try that was killed left a copy as large as the database, and this one needs the space
	}
	unlock, err := lockMaintenanceContext(ctx, s.DataRoot, false)
	if err != nil {
		return err
	}
	defer unlock()
	name, manifest, err := s.createBackupLockedContext(ctx, backupUpgrade)
	if err != nil {
		return err
	}
	detail["name"], detail["copy_ms"], detail["check_ms"] = name, manifest["copy_ms"], manifest["check_ms"]
	if removed := s.pruneKindLocked(backupUpgrade, updateBackupsKept, name); len(removed) > 0 {
		detail["pruned"] = removed
	}
	return nil
}

// upgradeBackupState is the last try's result while it says something about the running version.
func (s *Service) upgradeBackupState() (scheduleState, bool) {
	var st scheduleState
	ok, _ := s.kvGet(upgradeStateKey, &st)
	return st, ok && st.Detail["version"] == s.version()
}

// upgradeBackupAttention tells the operator that the backup of a new version runs, and that it failed (until
// a later try succeeds).
func (s *Service) upgradeBackupAttention() []attention {
	var att []attention
	if st, ok := s.upgradeBackupState(); ok && !st.OK {
		att = append(att, attention{"warn", "upgrade_backup_failed", map[string]any{"version": s.version(), "error": st.Error}, "/maintenance"})
	}
	if run := s.backupNow.Load(); run != nil && run.kind == backupUpgrade {
		att = append(att, attention{"info", "upgrade_backup_running", map[string]any{"version": s.version(), "min": 1 + int(s.Clock.Now().Sub(run.started).Minutes())}, "/maintenance"})
	}
	return att
}
