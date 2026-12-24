package application

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"masamong/internal/action"
	"masamong/internal/clock"
	"masamong/internal/testutil"
)

// steppedClock is a clock a test moves while the service's goroutines read it.
type steppedClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *steppedClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *steppedClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// openVersion opens the instance as the daemon of a version does.
func openVersion(t *testing.T, dir string, clk clock.Clock, version string) *Service {
	t.Helper()
	s, err := openService(dir, clk, false, true, nil, func(h *serviceHooks) { h.version.Store(&version) })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// instanceOf is the data folder of an instance that version set up and ran.
func instanceOf(t *testing.T, version string) string {
	t.Helper()
	dir := t.TempDir()
	s, err := openHooked(dir, func(h *serviceHooks) { h.version.Store(&version) })
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if r := s.Execute(context.Background(), action.Request{Action: "setup.resume", Input: []byte(`{"instance":"old"}`)}); !r.OK {
		t.Fatal(r.Error)
	}
	if got := ranVersion(t, s); got != version {
		t.Fatalf("setup recorded version %q", got)
	}
	return dir
}

func ranVersion(t *testing.T, s *Service) string {
	t.Helper()
	var v string
	if _, err := s.kvGet("runtime:version", &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func upgradeBackups(t *testing.T, s *Service) []string {
	t.Helper()
	entries, err := os.ReadDir(s.backupDir())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "backup-") && strings.HasSuffix(e.Name(), "-upgrade") {
			out = append(out, e.Name())
		}
	}
	return out
}

func attentionKeys(s *Service) (keys []string) {
	for _, a := range s.opsAttention() {
		keys = append(keys, a.Severity+" "+a.Key)
	}
	return keys
}

func TestFirstStartOfANewVersionTakesABackup(t *testing.T) {
	t.Parallel()
	dir := instanceOf(t, "0.2.0")
	start := func(version string) *Service {
		s := openVersion(t, dir, nil, version)
		s.schedulerTickContext(context.Background())
		testutil.WaitFor(t, 30*time.Second, version+" on record", func() bool { return ranVersion(t, s) == version && !s.backupRunning.Load() })
		return s
	}
	s := start("0.2.0") // the version setup ran with: nothing to back up
	if got := upgradeBackups(t, s); len(got) != 0 {
		t.Fatalf("a new instance's first start is not an upgrade: %v", got)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 { // the second start of the same version owes nothing
		s = start("0.3.0")
		s.schedulerTickContext(context.Background())
		made := upgradeBackups(t, s)
		if len(made) != 1 {
			t.Fatalf("upgrade backups: %v, want one", made)
		}
		if _, err := verifyBackupDir(filepath.Join(s.backupDir(), made[0])); err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}

	// a version the console installed was backed up right before
	s = openVersion(t, dir, nil, "0.3.0")
	if err := s.kvSet("updates:applied", map[string]string{"to": "0.4.0"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openVersion(t, dir, nil, "0.4.0")
	if s.upgradeCopyPending() {
		t.Fatal("work waits for a backup nobody makes")
	}
	s.schedulerTickContext(context.Background())
	if got := upgradeBackups(t, s); ranVersion(t, s) != "0.4.0" || len(got) != 1 {
		t.Fatalf("ran %s, upgrade backups %v", ranVersion(t, s), got)
	}
}

// Without a readable record nothing says which version ran here before: the copy is made rather than skipped.
func TestAVersionRecordThatCannotBeReadOwesABackup(t *testing.T) {
	t.Parallel()
	dir := instanceOf(t, "0.2.0")
	s := openVersion(t, dir, nil, "0.2.0")
	if _, err := s.Store.DB.Exec(`UPDATE admin_state SET v='{' WHERE k='runtime:version'`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openVersion(t, dir, nil, "0.3.0")
	if !s.upgradeCopyPending() {
		t.Error("nothing waits for the copy")
	}
	s.schedulerTickContext(context.Background())
	testutil.WaitFor(t, 30*time.Second, "the tick's work to end", func() bool { return !s.backupRunning.Load() })
	if got := upgradeBackups(t, s); len(got) != 1 {
		t.Fatalf("upgrade backups: %v, want one", got)
	}
	if got := ranVersion(t, s); got != "0.3.0" {
		t.Fatalf("%s is on record after the backup", got)
	}
}

// A command on the same data folder makes no backup and waits for none: it leaves both to the daemon.
func TestACommandLeavesTheUpgradeBackupToTheDaemon(t *testing.T) {
	t.Parallel()
	dir, version := instanceOf(t, "0.2.0"), "0.3.0"
	s, err := openHooked(dir, func(h *serviceHooks) { h.version.Store(&version) })
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.upgradeCopyPending() || !s.afterUpgradeCopy(context.Background()) {
		t.Fatal("a command waits for a backup that only the daemon makes")
	}
	s.schedulerTickContext(context.Background())
	if got := upgradeBackups(t, s); len(got) != 0 || ranVersion(t, s) != "0.2.0" {
		t.Fatalf("backups %v, ran %s", got, ranVersion(t, s))
	}
}

// The scheduler goes on at once. What would remove or rewrite rows of the previous version, or read the whole
// file, starts when the copy is done, and does not wait for the check, which can take an hour.
func TestWorkWaitsForTheUpgradeCopyAndNotForItsCheck(t *testing.T) {
	// sequential: it sets the package's maintenance hook
	dir := instanceOf(t, "0.2.0")
	{ // a turn that an older release wrote: the first pass after a start puts it into the evidence index
		s, err := Open(dir, nil, false)
		if err != nil {
			t.Fatal(err)
		}
		db, err := s.adminDB()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.DB.Exec(`INSERT INTO turn_log(id,at,day,hour,guild_id,channel_id,outcome,body,evidence_state)
			VALUES('turn_old','2026-10-01T00:00:00Z','2026-10-01',0,'100100000000000101','100100000000000201','answered','{}',0)`); err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
	var log bytes.Buffer
	var logMu sync.Mutex
	version := "0.3.0"
	s, err := openService(dir, nil, false, true, slog.New(slog.NewTextHandler(&lockedBuffer{b: &log, mu: &logMu}, nil)), func(h *serviceHooks) { h.version.Store(&version) })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	logged := func(text string) bool {
		logMu.Lock()
		defer logMu.Unlock()
		return strings.Contains(log.String(), text)
	}
	stop := stopBackupsAt(t, s, "backup:snapshot", "backup:check")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.RunMemoryWorker(ctx)
	go s.RunScheduler(ctx)
	s.goJob("job_of_a_test") // a queued job: it is looked up when it runs
	retention := ask(ctx, s, t, "schedules.run", map[string]any{"id": "usage_gc"})
	reindex := ask(ctx, s, t, "memory.reindex", nil)
	stop.wait(t, "backup:snapshot")

	state := func() (running []string) {
		if eng, err := s.MemoryEngine(); err != nil {
			t.Fatal(err)
		} else if eng.Index() != nil {
			running = append(running, "index load")
		}
		if logged("job_of_a_test") {
			running = append(running, "job")
		}
		var classified int
		if err := s.Store.Reader().QueryRow(`SELECT evidence_state FROM turn_log WHERE id='turn_old'`).Scan(&classified); err != nil {
			t.Fatal(err)
		}
		if classified != 0 {
			running = append(running, "old turns")
		}
		if len(retention) > 0 {
			running = append(running, "retention")
		}
		if len(reindex) > 0 {
			running = append(running, "an index pass the operator asked for")
		}
		return running
	}
	time.Sleep(300 * time.Millisecond)
	if got := state(); len(got) != 0 {
		t.Fatalf("started before the copy was done: %v", got)
	}
	if done, err := s.settleOldEdits(ctx); done || err != nil {
		t.Fatalf("old edits: %v %v", done, err)
	}
	// people do not wait: the console reads and writes, and the operator sees what goes on
	if r := answer(t, "dashboard.overview", ask(ctx, s, t, "dashboard.overview", nil), 10*time.Second); !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	if got := attentionKeys(s); !slices.Contains(got, "info upgrade_backup_running") {
		t.Fatalf("attention: %v", got)
	}
	if got := ranVersion(t, s); got != "0.2.0" {
		t.Fatalf("%s is on record before it has its backup", got)
	}

	stop.goOn(t, nil)
	stop.wait(t, "backup:check")
	testutil.WaitFor(t, 20*time.Second, "the work that waited for the copy", func() bool { return len(state()) == 5 })
	if done, err := s.settleOldEdits(ctx); !done || err != nil {
		t.Fatalf("old edits after the copy: %v %v", done, err)
	}
	if r := answer(t, "schedules.run", retention, 10*time.Second); !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	if r := answer(t, "memory.reindex", reindex, 10*time.Second); !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	if got := upgradeBackups(t, s); len(got) != 0 || ranVersion(t, s) != "0.2.0" {
		t.Fatalf("unchecked: listed %v, version %s on record", got, ranVersion(t, s))
	}
	stop.goOn(t, nil)
	testutil.WaitFor(t, 20*time.Second, "the version on record", func() bool { return ranVersion(t, s) == "0.3.0" })
	if got := upgradeBackups(t, s); len(got) != 1 {
		t.Fatalf("upgrade backups: %v", got)
	}
	for _, line := range []string{"backup copied", "backup checked", "backup on upgrade"} {
		if !logged(line) {
			t.Errorf("the log lacks %q", line)
		}
	}
	testutil.WaitFor(t, 10*time.Second, "the attention item to go", func() bool {
		return !slices.ContainsFunc(attentionKeys(s), func(k string) bool { return strings.Contains(k, "upgrade_backup") })
	})
}

type lockedBuffer struct {
	b  *bytes.Buffer
	mu *sync.Mutex
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func TestAFailedUpgradeBackupIsMadeAnHourLater(t *testing.T) {
	// sequential: it sets the package's maintenance hook
	dir := instanceOf(t, "0.2.0")
	clk := &steppedClock{t: time.Date(2026, 10, 14, 9, 0, 0, 0, time.UTC)}
	s := openVersion(t, dir, clk, "0.3.0")
	doc := s.Doc()
	doc.Backup.Schedule = "off" // only the upgrade's backup is made here
	s.SetDocForTest(doc)
	// three good copies of earlier upgrades: a try that fails must cost none of them
	var old []string
	for range 3 {
		name, _, err := s.createBackup(backupUpgrade)
		if err != nil {
			t.Fatal(err)
		}
		old = append(old, name)
		clk.add(time.Second)
	}
	s.upgrade = upgradeBackup{copied: make(chan struct{})} // those copies were not this version's
	stop := stopBackupsAt(t, s, "backup:snapshot", "backup:check")
	ctx := context.Background()
	idle := func() {
		t.Helper()
		testutil.WaitFor(t, 20*time.Second, "the try to end", func() bool { return !s.backupRunning.Load() })
	}
	quiet := func(when string) {
		t.Helper()
		s.schedulerTickContext(ctx)
		select {
		case p := <-stop.reached:
			t.Fatalf("%s: a try started (%s)", when, p)
		case <-time.After(150 * time.Millisecond):
		}
	}
	owed := func(when string, wantErr string) {
		t.Helper()
		if got := upgradeBackups(t, s); !slices.Equal(got, old) {
			t.Fatalf("%s: upgrade backups %v, want the old ones %v", when, got, old)
		}
		if left := stagingFolders(t, s); len(left) != 0 {
			t.Fatalf("%s: left behind %v", when, left)
		}
		if got := ranVersion(t, s); got != "0.2.0" {
			t.Fatalf("%s: %s is on record without a backup", when, got)
		}
		if got := attentionKeys(s); !slices.Contains(got, "warn upgrade_backup_failed") {
			t.Fatalf("%s: the operator is not told: %v", when, got)
		}
		_, out := listedBackups(t, s)
		if st, _ := out["upgrade_state"].(scheduleState); st.OK || !strings.Contains(st.Error, wantErr) {
			t.Fatalf("%s: the list says %+v", when, out["upgrade_state"])
		}
	}

	s.schedulerTickContext(ctx)
	stop.wait(t, "backup:snapshot")
	if !s.upgradeCopyPending() {
		t.Fatal("nothing waits for the copy")
	}
	stop.goOn(t, errors.New("the disk is full"))
	idle()
	owed("after the first try", "the disk is full")
	if s.upgradeCopyPending() {
		t.Fatal("work still waits after the backup failed")
	}
	quiet("a minute later")
	clk.add(59 * time.Minute)
	quiet("59 minutes later")

	// the second try copies, and its check finds the copy damaged
	clk.add(time.Minute)
	s.schedulerTickContext(ctx)
	stop.wait(t, "backup:snapshot")
	stop.goOn(t, nil)
	stop.wait(t, "backup:check")
	stop.goOn(t, errors.New("the copy is damaged"))
	idle()
	owed("after the second try", "the copy is damaged")
	quiet("right after the second try")

	// the third one is whole. Only now does the oldest of four go, as with every upgrade
	clk.add(time.Hour)
	s.schedulerTickContext(ctx)
	stop.wait(t, "backup:snapshot")
	stop.goOn(t, nil)
	stop.wait(t, "backup:check")
	stop.goOn(t, nil)
	idle()
	if got := ranVersion(t, s); got != "0.3.0" {
		t.Fatalf("%s is on record after a good backup", got)
	}
	got := upgradeBackups(t, s)
	if len(got) != updateBackupsKept || !slices.Equal(got[:2], old[1:]) {
		t.Fatalf("upgrade backups %v, want the new one after %v", got, old[1:])
	}
	if _, err := verifyBackupDir(filepath.Join(s.backupDir(), got[2])); err != nil {
		t.Fatal(err)
	}
	if got := attentionKeys(s); slices.ContainsFunc(got, func(k string) bool { return strings.Contains(k, "upgrade_backup") }) {
		t.Fatalf("the operator is still told: %v", got)
	}
	clk.add(2 * time.Hour)
	quiet("after the good one")
}

// Shutdown in the middle ends the copy, leaves nothing half made and starts none of the work that waited for
// it. The next start makes the backup.
func TestAnUpgradeBackupStoppedHalfwayIsOwedToTheNextStart(t *testing.T) {
	// sequential: it sets the package's maintenance hook
	dir := instanceOf(t, "0.2.0")
	for _, point := range []string{"backup:snapshot", "backup:check"} {
		s := openVersion(t, dir, nil, "0.3.0")
		stop := stopBackupsAt(t, s, point)
		waited := make(chan bool, 1)
		s.ownedGo("a test's work", func(ctx context.Context) { waited <- s.afterUpgradeCopy(ctx) })
		s.schedulerTickContext(context.Background())
		stop.wait(t, point)
		if point == "backup:check" && !<-waited {
			t.Fatal("the copy is there, and the work that waited for it did not begin")
		}
		closed := make(chan error, 1)
		go func() { closed <- s.Close() }()
		select {
		case err := <-closed:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(20 * time.Second):
			t.Fatal("Close waited for the backup")
		}
		if point == "backup:snapshot" && <-waited {
			t.Fatal("the backup was stopped, and the work that waited for the copy began")
		}
		if left, made := stagingFolders(t, s), upgradeBackups(t, s); len(left) != 0 || len(made) != 0 {
			t.Fatalf("stopped at %s: left %v, listed %v", point, left, made)
		}
	}
	// a killed process cleans nothing up: the next try makes the room itself
	dead := filepath.Join(dir, "backups", ".backup-staging-dead")
	if err := os.MkdirAll(dead, 0o700); err != nil {
		t.Fatal(err)
	}
	maintenanceHook = nil
	s := openVersion(t, dir, nil, "0.3.0")
	if got := ranVersion(t, s); got != "0.2.0" {
		t.Fatalf("%s is on record without a backup", got)
	}
	if got := attentionKeys(s); slices.Contains(got, "warn upgrade_backup_failed") {
		t.Fatalf("a stop was recorded as a failure: %v", got)
	}
	s.schedulerTickContext(context.Background())
	testutil.WaitFor(t, 30*time.Second, "the version on record", func() bool { return ranVersion(t, s) == "0.3.0" })
	if left, made := stagingFolders(t, s), upgradeBackups(t, s); len(left) != 0 || len(made) != 1 {
		t.Fatalf("the next start: left %v, made %v", left, made)
	}
}

// The work's own context ends a moment after the service's. A backup that fell in between was written down as a failed
// one: the operator was told so, and the work that waited for the copy began in the middle of the shutdown.
func TestABackupStoppedByTheCloseIsNotAFailedOne(t *testing.T) {
	// sequential: it sets the package's maintenance hook
	s := openVersion(t, instanceOf(t, "0.2.0"), nil, "0.3.0")
	s.ownedGo("a test's work", func(context.Context) {}) // the service's lifetime begins with its first work
	old := maintenanceHook
	t.Cleanup(func() { maintenanceHook = old })
	maintenanceHook = func(point string) error {
		if point == "backup:snapshot" {
			s.lifeMu.Lock()
			s.lifeCancel()
			s.lifeMu.Unlock()
		}
		return nil
	}
	s.runUpgradeBackup(context.Background(), "0.2.0") // the context that has not heard of it yet
	if _, tried := s.upgradeBackupState(); tried || !s.upgradeCopyPending() {
		t.Fatalf("written down as a try: %v; the waiting work may begin: %v", tried, !s.upgradeCopyPending())
	}
	if st := s.runScheduledBackup(context.Background()); st.OK {
		t.Fatal("the automatic backup went on")
	}
	var kept scheduleState
	if ok, _ := s.kvGet("schedule:backup", &kept); ok {
		t.Fatalf("a stopped automatic backup was written down: %+v", kept)
	}
}

// A panic in the backup is a failure like any other: the waiting work must not wait forever.
func TestAnUpgradeBackupThatCrashesCountsAsFailed(t *testing.T) {
	// sequential: it sets the package's maintenance hook
	dir := instanceOf(t, "0.2.0")
	s := openVersion(t, dir, nil, "0.3.0")
	old := maintenanceHook
	maintenanceHook = func(point string) error {
		if point == "backup:snapshot" {
			panic("made up")
		}
		return nil
	}
	defer func() { maintenanceHook = old }()
	s.schedulerTickContext(context.Background())
	testutil.WaitFor(t, 20*time.Second, "the waiting work to go on", func() bool { return !s.upgradeCopyPending() })
	testutil.WaitFor(t, 20*time.Second, "the try to end", func() bool { return !s.backupRunning.Load() })
	if got := attentionKeys(s); !slices.Contains(got, "warn upgrade_backup_failed") {
		t.Fatalf("attention: %v", got)
	}
	if s.backupNow.Load() != nil {
		t.Fatal("a backup that crashed is still shown as running")
	}
	if unlock, err := lockMaintenanceContext(context.Background(), s.DataRoot, false); err != nil {
		t.Fatalf("the maintenance lock stayed: %v", err)
	} else {
		unlock()
	}
}

func TestTheNextTryOfAnUpgradeBackup(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 10, 14, 9, 0, 0, 0, time.UTC)
	var u upgradeBackup
	if !u.due(at) {
		t.Error("the first try waits")
	}
	u.failed(at)
	for d, want := range map[time.Duration]bool{0: false, 59 * time.Minute: false, time.Hour: true, 24 * time.Hour: true, -time.Second: true} {
		if u.due(at.Add(d)) != want {
			t.Errorf("%v after a failure: due = %v", d, !want)
		}
	}
	u.settle()
	if u.due(at.Add(24 * time.Hour)) {
		t.Error("a made backup is owed again")
	}
}
