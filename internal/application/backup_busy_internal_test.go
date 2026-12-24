package application

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"masamong/internal/action"
	"masamong/internal/errcode"
	"masamong/internal/hostprofile"
	"masamong/internal/testutil"
)

// backupStop holds every backup and every asked-for check at a point until the test lets it go on.
type backupStop struct {
	reached chan string
	resume  chan error
}

// stopBackupsAt sets the package's maintenance hook, so the test must be sequential. Every arrival at a point
// is sent on reached and waits for a value on resume (an error fails the backup there).
func stopBackupsAt(t *testing.T, s *Service, points ...string) *backupStop {
	t.Helper()
	b := &backupStop{reached: make(chan string, 8), resume: make(chan error)}
	old := maintenanceHook
	maintenanceHook = func(point string) error {
		for _, p := range points {
			if p != point {
				continue
			}
			b.reached <- point
			select {
			case err := <-b.resume:
				return err
			case <-lifetime(s).Done():
				return nil
			}
		}
		return nil
	}
	t.Cleanup(func() { maintenanceHook = old })
	return b
}

// lifetime is the context every work of the service follows.
func lifetime(s *Service) context.Context {
	s.lifeMu.Lock()
	defer s.lifeMu.Unlock()
	return s.lifeCtx
}

func (b *backupStop) wait(t *testing.T, point string) {
	t.Helper()
	select {
	case got := <-b.reached:
		if got != point {
			t.Fatalf("reached %s, want %s", got, point)
		}
	case <-time.After(20 * time.Second):
		t.Fatalf("%s was not reached", point)
	}
}

func (b *backupStop) goOn(t *testing.T, err error) {
	t.Helper()
	select {
	case b.resume <- err:
	case <-time.After(20 * time.Second):
		t.Fatal("nobody waits at a point")
	}
}

// ask runs an action in the background; its result arrives on the channel.
func ask(ctx context.Context, s *Service, t *testing.T, name string, in map[string]any) chan action.Result {
	t.Helper()
	req := action.Request{Action: name, Locale: "en"}
	if in != nil {
		req.Input = testutil.MustJSON(t, in)
	}
	out := make(chan action.Result, 1)
	go func() { out <- s.Execute(ctx, req) }()
	return out
}

func answer(t *testing.T, what string, out chan action.Result, within time.Duration) action.Result {
	t.Helper()
	select {
	case r := <-out:
		return r
	case <-time.After(within):
		t.Fatalf("%s did not answer", what)
		return action.Result{}
	}
}

func listedBackups(t *testing.T, s *Service) (names []string, out map[string]any) {
	t.Helper()
	r := answer(t, "backup.list", ask(context.Background(), s, t, "backup.list", nil), 5*time.Second)
	if !r.OK {
		t.Fatalf("backup.list: %+v", r.Error)
	}
	list, _ := r.Output["backups"].([]map[string]any)
	for _, b := range list {
		names = append(names, b["name"].(string))
	}
	return names, r.Output
}

func stagingFolders(t *testing.T, s *Service) []string {
	t.Helper()
	left, err := filepath.Glob(filepath.Join(s.backupDir(), ".backup-staging-*"))
	if err != nil {
		t.Fatal(err)
	}
	return left
}

// Every backup action used to wait for the maintenance lock that a running backup holds, so the console
// showed no backups at all for as long as one was made.
func TestTheBackupListAnswersWhileABackupIsMade(t *testing.T) {
	// sequential: it sets the package's maintenance hook
	s, _ := deliveryService(t)
	first := answer(t, "backup.create", ask(context.Background(), s, t, "backup.create", nil), 30*time.Second)
	if !first.OK {
		t.Fatalf("%+v", first.Error)
	}
	old := first.Output["name"].(string)

	stop := stopBackupsAt(t, s, "backup:snapshot", "backup:check")
	making := ask(context.Background(), s, t, "backup.create", nil)
	for _, step := range []struct{ point, phase string }{{"backup:snapshot", "copying"}, {"backup:check", "checking"}} {
		stop.wait(t, step.point)
		names, out := listedBackups(t, s)
		if len(names) != 1 || names[0] != old {
			t.Fatalf("while %s: listed %v, want the finished one %s", step.phase, names, old)
		}
		run, _ := out["running"].(map[string]any)
		if run["kind"] != "manual" || run["phase"] != step.phase || run["started_at"] == nil {
			t.Fatalf("while %s: running = %v", step.phase, out["running"])
		}
		stop.goOn(t, nil)
	}
	made := answer(t, "backup.create", making, 30*time.Second)
	if !made.OK {
		t.Fatalf("%+v", made.Error)
	}
	names, out := listedBackups(t, s)
	if len(names) != 2 || out["running"] != nil {
		t.Fatalf("after it: listed %v, running %v", names, out["running"])
	}
}

// A second request does not join, cancel or damage the first one: it waits its turn and makes its own.
func TestABackupAskedForWhileOneRunsIsMadeAfterIt(t *testing.T) {
	// sequential: it sets the package's maintenance hook
	s, _ := deliveryService(t)
	stop := stopBackupsAt(t, s, "backup:snapshot")
	first := ask(context.Background(), s, t, "backup.create", nil)
	stop.wait(t, "backup:snapshot")
	second := ask(context.Background(), s, t, "backup.create", nil)
	given, giveUp := context.WithCancel(context.Background())
	third := ask(given, s, t, "backup.create", nil)
	select {
	case r := <-second:
		t.Fatalf("the second one did not wait: %+v", r)
	case p := <-stop.reached:
		t.Fatalf("the second one is copying beside the first (%s)", p)
	case <-time.After(300 * time.Millisecond):
	}
	giveUp() // whoever gives up while waiting gets no backup later
	if r := answer(t, "the one given up", third, 10*time.Second); r.OK {
		t.Fatal("a request that was given up in the queue made a backup")
	}
	stop.goOn(t, nil)
	a := answer(t, "the first", first, 30*time.Second)
	stop.wait(t, "backup:snapshot")
	stop.goOn(t, nil)
	b := answer(t, "the second", second, 30*time.Second)
	if !a.OK || !b.OK || a.Output["name"] == b.Output["name"] {
		t.Fatalf("first %+v, second %+v", a, b)
	}
	for _, r := range []action.Result{a, b} {
		target, err := s.backupPath(r.Output["name"].(string))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := verifyBackupDir(target); err != nil {
			t.Errorf("%s: %v", r.Output["name"], err)
		}
	}
	if left := stagingFolders(t, s); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
}

// A reset or an update asked for while a backup runs waits for it. Whoever gives up waiting, or stops the service,
// must not get it afterwards: a reset would erase the instance minutes after the page was closed.
func TestAResetOrUpdateGivenUpWhileABackupRunsDoesNotHappenLater(t *testing.T) {
	// sequential: it sets the package's maintenance hook
	s, _ := deliveryService(t)
	s.Daemon = true
	stop := stopBackupsAt(t, s, "backup:snapshot")
	making := ask(context.Background(), s, t, "backup.create", nil)
	stop.wait(t, "backup:snapshot")
	for name, in := range map[string]map[string]any{
		"instance.reset": {"confirm": "reset", "backup": false},
		"updates.apply":  {"confirm": "9.9.9"},
	} {
		ctx, giveUp := context.WithCancel(context.Background())
		asked := ask(ctx, s, t, name, in)
		select {
		case r := <-asked:
			t.Errorf("%s did not wait for the backup: %+v %+v", name, r.Output, r.Error)
		case <-time.After(150 * time.Millisecond):
			giveUp()
			select {
			case r := <-asked:
				if r.OK {
					t.Errorf("%s went through after it was given up", name)
				}
			case <-time.After(5 * time.Second):
				t.Errorf("%s still waits after it was given up", name)
			}
		}
		giveUp()
	}
	stop.goOn(t, nil)
	if r := answer(t, "backup.create", making, 30*time.Second); !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	time.Sleep(200 * time.Millisecond) // long enough for a request that is still in the queue
	select {
	case l := <-s.LifecycleRequests():
		t.Fatalf("the service is asked to %s", l)
	default:
	}
	if maintenanceNeeded(s.DataRoot) {
		t.Fatal("the next start would erase the instance")
	}
}

// The reset's own backup can take many minutes as well. Whoever gives up in the meantime, or stops the service, keeps
// the instance, and the backup besides.
func TestAResetGivenUpDuringItsBackupErasesNothing(t *testing.T) {
	// sequential: it sets the package's maintenance hook
	for _, point := range []string{"backup:snapshot", "backup:check"} {
		s, _ := deliveryService(t)
		s.Daemon = true
		stop := stopBackupsAt(t, s, point)
		ctx, giveUp := context.WithCancel(context.Background())
		reset := ask(ctx, s, t, "instance.reset", map[string]any{"confirm": "reset"})
		stop.wait(t, point)
		var closed chan error
		if point == "backup:snapshot" {
			giveUp()
			stop.goOn(t, nil)
		} else { // the request is still there, and the service ends
			closed = make(chan error, 1)
			go func() { closed <- s.Close() }()
		}
		if r := answer(t, "instance.reset", reset, 30*time.Second); r.OK || r.Error.MessageKey != "reset.failed" {
			t.Errorf("given up at %s: %+v %+v", point, r.Output, r.Error)
		}
		giveUp()
		if closed != nil {
			if err := <-closed; err != nil {
				t.Error(err)
			}
		}
		select {
		case l := <-s.LifecycleRequests():
			t.Errorf("given up at %s: the service is asked to %s", point, l)
		default:
		}
		if maintenanceNeeded(s.DataRoot) {
			t.Errorf("given up at %s: the next start would erase the instance", point)
		}
		kept, err := filepath.Glob(filepath.Join(s.backupDir(), "backup-*-"+backupPreReset))
		if err != nil || len(kept) != 1 {
			t.Fatalf("given up at %s: the backups are %v %v", point, kept, err)
		}
		if _, err := verifyBackupDir(kept[0]); err != nil {
			t.Error(err)
		}
	}
}

// The check of a large backup takes minutes. A console that was closed, or a proxy that gave up, used to end
// it, and a good backup was then reported as one that failed its check.
func TestACheckGoesOnWhenItsRequestEnds(t *testing.T) {
	// sequential: it sets the package's maintenance hook
	s, _ := deliveryService(t)
	made := answer(t, "backup.create", ask(context.Background(), s, t, "backup.create", nil), 30*time.Second)
	name, _ := made.Output["name"].(string)
	in := map[string]any{"name": name}
	stop := stopBackupsAt(t, s, "backup:check")

	ctx, cancel := context.WithCancel(context.Background())
	asked := ask(ctx, s, t, "backup.verify", in)
	stop.wait(t, "backup:check")
	cancel()
	r := answer(t, "backup.verify", asked, 10*time.Second)
	if !r.OK || r.Output["checking"] != true || r.Output["ok"] != nil || !strings.Contains(anyString(r.Output["message"]), "still being checked") {
		t.Fatalf("a request that ended says %+v %+v", r.Output, r.Error)
	}
	state := func() any {
		_, out := listedBackups(t, s)
		check, _ := out["backups"].([]map[string]any)[0]["check"].(map[string]any)
		return check["state"]
	}
	if got := state(); got != "checking" {
		t.Fatalf("the list says %v while it is checked", got)
	}
	// the restore dialog's preview joins the same check; it has nothing to show before the end
	cut, end := context.WithCancel(context.Background())
	preview := ask(cut, s, t, "backup.restoreDryRun", in)
	time.Sleep(50 * time.Millisecond)
	end()
	if r := answer(t, "backup.restoreDryRun", preview, 10*time.Second); r.OK || r.Error.Code == errcode.BackupVerifyFailed || !r.Error.Retryable {
		t.Fatalf("a preview whose request ended says %+v %+v", r.Output, r.Error)
	}
	// the console asks without waiting, and somebody else waits: one check serves them all
	if r := answer(t, "backup.verify", ask(context.Background(), s, t, "backup.verify", map[string]any{"name": name, "wait": false}), 5*time.Second); !r.OK || r.Output["checking"] != true {
		t.Fatalf("without waiting: %+v %+v", r.Output, r.Error)
	}
	waiting := ask(context.Background(), s, t, "backup.verify", in)
	select {
	case r := <-waiting:
		t.Fatalf("answered before the check ended: %+v", r)
	case <-time.After(100 * time.Millisecond):
	}
	stop.goOn(t, nil)
	if r := answer(t, "backup.verify", waiting, 30*time.Second); !r.OK || r.Output["ok"] != true {
		t.Fatalf("a healthy backup: %+v %+v", r.Output, r.Error)
	}
	if got := state(); got != "ok" {
		t.Fatalf("the list says %v after a passed check", got)
	}
	if len(stop.reached) != 0 {
		t.Fatal("the check ran more than once")
	}
}

// A check that shutdown ends says nothing about the backup, whatever SQLite calls the interruption.
func TestACheckEndedByShutdownIsNoFailedBackup(t *testing.T) {
	// sequential: it sets the package's maintenance hook
	s, _ := deliveryService(t)
	made := answer(t, "backup.create", ask(context.Background(), s, t, "backup.create", nil), 30*time.Second)
	name, _ := made.Output["name"].(string)
	reached := make(chan struct{})
	old := maintenanceHook
	maintenanceHook = func(point string) error {
		if point != "backup:check" {
			return nil
		}
		close(reached)
		<-lifetime(s).Done()
		time.Sleep(50 * time.Millisecond) // the check's own context ends a moment after the service's
		return errors.New("SQLite integrity check did not pass: interrupted (9)")
	}
	defer func() { maintenanceHook = old }()
	asked := ask(context.Background(), s, t, "backup.verify", map[string]any{"name": name})
	select {
	case <-reached:
	case <-time.After(20 * time.Second):
		t.Fatal("the check did not start")
	}
	closed := make(chan error, 1)
	go func() { closed <- s.Close() }()
	r := answer(t, "backup.verify", asked, 10*time.Second)
	if r.OK || r.Error.Code == errcode.BackupVerifyFailed {
		t.Fatalf("a check ended by shutdown says %+v %+v", r.Output, r.Error)
	}
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Close waited for the check")
	}
	if state := s.checks.describe(name); state != nil {
		t.Fatalf("the list would say %v", state)
	}
	if _, err := verifyBackupDir(filepath.Join(s.backupDir(), name)); err != nil {
		t.Fatalf("the backup was damaged: %v", err)
	}
}

// Checks no longer hold the maintenance lock, so nothing else would keep the files of a checked backup.
func TestABackupBeingCheckedIsNotDeleted(t *testing.T) {
	// sequential: it sets the package's maintenance hook
	s, _ := deliveryService(t)
	var names []string
	for range 2 {
		unlock, err := lockMaintenance(s.DataRoot, false)
		if err != nil {
			t.Fatal(err)
		}
		name, _, err := s.createBackupLocked(backupAuto)
		unlock()
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	stop := stopBackupsAt(t, s, "backup:check")
	asked := ask(context.Background(), s, t, "backup.verify", map[string]any{"name": names[0]})
	stop.wait(t, "backup:check")
	if r := answer(t, "backup.delete", ask(context.Background(), s, t, "backup.delete", map[string]any{"name": names[0]}), 10*time.Second); r.OK || r.Error.MessageKey != "backup.busy" {
		t.Fatalf("deleting it says %+v %+v", r.Output, r.Error)
	}
	if removed := s.pruneKind(backupAuto, 1); len(removed) != 0 {
		t.Fatalf("pruned %v while it is checked", removed)
	}
	stop.goOn(t, nil)
	if r := answer(t, "backup.verify", asked, 30*time.Second); !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	if removed := s.pruneKind(backupAuto, 1); len(removed) != 1 || removed[0] != names[0] {
		t.Fatalf("pruned %v after the check, want %s", removed, names[0])
	}
	// the list no longer waits for a deletion either: a folder that is half gone is not shown
	end, free := s.checks.beginDelete(names[1])
	if left, _ := listedBackups(t, s); !free || len(left) != 0 {
		t.Fatalf("listed %v while it is deleted", left)
	}
	end()
	if left, _ := listedBackups(t, s); len(left) != 1 {
		t.Fatalf("listed %v after a deletion that failed", left)
	}
	if r := answer(t, "backup.delete", ask(context.Background(), s, t, "backup.delete", map[string]any{"name": names[1]}), 10*time.Second); !r.OK {
		t.Fatalf("%+v", r.Error)
	}
}

// A file system that ignores capitals (Windows, macOS) opens a backup by other names than its own. A check that ran
// under one of those was not seen by a deletion or by the pruning, which took the files it read. Where capitals count,
// the other name stands for nothing: the answer is a refusal on every system.
func TestABackupAnswersOnlyToItsOwnName(t *testing.T) {
	// sequential: it sets the package's maintenance hook
	s, _ := deliveryService(t)
	r := answer(t, "backup.create", ask(context.Background(), s, t, "backup.create", nil), 30*time.Second)
	if !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	name, _ := r.Output["name"].(string)
	other := strings.Replace(name, "T", "t", 1)
	if other == name {
		t.Fatalf("%s has no capital to change", name)
	}
	stop := stopBackupsAt(t, s, "backup:check") // a check that is accepted all the same goes on until the end of the test
	for _, act := range []string{"backup.verify", "backup.restoreDryRun", "backup.restore", "backup.delete"} {
		in := map[string]any{"name": other, "confirm": other, "wait": false}
		if r := answer(t, act, ask(context.Background(), s, t, act, in), 30*time.Second); r.OK || r.Error.Retryable {
			t.Errorf("%s of %s: %+v %+v", act, other, r.Output, r.Error)
		}
	}
	if len(stop.reached) != 0 {
		t.Errorf("%s is checked under the name %s", name, other)
	}
	if left, _ := listedBackups(t, s); len(left) != 1 || left[0] != name {
		t.Errorf("listed %v, want %s", left, name)
	}
	if maintenanceNeeded(s.DataRoot) {
		t.Error("a restore was staged")
	}
}

// The clock of a small computer goes back when it starts without the network. The pruning went by the dates in the
// names, so it removed the backup that was just made and kept the older ones.
func TestAClockThatWentBackCostsNoNewBackup(t *testing.T) {
	t.Parallel()
	const keep = 3
	clk := testutil.NewClock(time.Date(2026, 10, 14, 9, 0, 0, 0, time.UTC))
	s := openVersion(t, instanceOf(t, "0.2.0"), clk, "0.2.0")
	doc := s.Doc()
	doc.Backup.Keep = keep
	s.SetDocForTest(doc)
	ctx := context.Background()
	for kind, backUp := range map[string]func() string{
		backupAuto: func() string { return anyString(s.runScheduledBackup(ctx).Detail["name"]) },
		backupUpgrade: func() string {
			detail := map[string]any{}
			if err := s.makeUpgradeBackup(ctx, detail); err != nil {
				t.Error(err)
			}
			return anyString(detail["name"])
		},
	} {
		var made []string
		for i := range 8 {
			switch i {
			case 3:
				clk.Add(-24 * time.Hour) // the three there are from tomorrow now
			case 6:
				clk.Add(30 * 24 * time.Hour) // the network is back
			}
			clk.Add(time.Minute)
			made = append(made, backUp())
			left, _ := listedBackups(t, s)
			left = slices.DeleteFunc(left, func(name string) bool { return backupKindOf(name, nil) != kind })
			want := slices.Clone(made[max(0, len(made)-keep):])
			slices.Sort(left)
			slices.Sort(want)
			if !slices.Equal(left, want) {
				t.Fatalf("%s: after number %d the backups are\n%v, want the newest\n%v", kind, i+1, left, want)
			}
		}
	}
}

// Names of earlier releases have no number, only the date. A folder a person renamed is nobody's to remove.
func TestTheOrderOfBackupNames(t *testing.T) {
	t.Parallel()
	s, _ := deliveryService(t)
	folders := []string{ // as they were made
		"backup-20261010T020000Z-auto",
		"backup-20261011T020000Z-01791684000000000000-1-auto",
		"backup-20261012T020000Z-auto",
		"backup-20261009T020000Z-01791770400000000001-2-auto", // the clock went back
		"backup-20261010T020000Z-01791770400000000002-3-auto",
	}
	others := []string{"backup-before-the-move-auto", "backup-20261001T020000Z-01790820000000000000-4", "backup-20261001T020000Z-01790820000000000000-5-upgrade"}
	for _, name := range append(slices.Clone(others), folders...) {
		if err := os.MkdirAll(filepath.Join(s.backupDir(), name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for keep := len(folders) - 1; keep > 0; keep-- {
		if got, want := s.pruneKind(backupAuto, keep), folders[len(folders)-keep-1]; !slices.Equal(got, []string{want}) {
			t.Fatalf("keep %d: removed %v, want %s", keep, got, want)
		}
	}
	left, _ := listedBackups(t, s)
	want := append(slices.Clone(others), folders[len(folders)-1])
	slices.Sort(left)
	slices.Sort(want)
	if !slices.Equal(left, want) {
		t.Fatalf("left %v, want %v", left, want)
	}
	// the next one is the newest, whatever the clock says
	clock := time.Date(2026, 10, 9, 3, 0, 0, 0, time.UTC)
	if got := newBackupName(s.backupDir(), clock); got != "backup-20261009T030000Z-01791770400000000003" {
		t.Errorf("the clock is behind: %s", got)
	}
	if got := newBackupName(s.backupDir(), clock.AddDate(0, 0, 7)); got != "backup-20261016T030000Z-01792119600000000000" {
		t.Errorf("the clock is right: %s", got)
	}
}

// Copying and checking are told apart: on a slow disk one takes seconds and the other an hour.
func TestABackupReportsItsTwoSteps(t *testing.T) {
	t.Parallel()
	s, _ := deliveryService(t)
	r := answer(t, "backup.create", ask(context.Background(), s, t, "backup.create", nil), 30*time.Second)
	m, _ := r.Output["manifest"].(map[string]any)
	for _, k := range []string{"copy_ms", "check_ms"} {
		if v, ok := r.Output[k].(int64); !ok || v < 0 || m[k] != r.Output[k] {
			t.Errorf("backup.create %s = %v (manifest %v)", k, r.Output[k], m[k])
		}
	}
	r = answer(t, "schedules.run", ask(context.Background(), s, t, "schedules.run", map[string]any{"id": "backup"}), 30*time.Second)
	st, _ := r.Output["state"].(scheduleState)
	for _, k := range []string{"copy_ms", "check_ms"} {
		if v, ok := st.Detail[k].(int64); !ok || v < 0 {
			t.Errorf("the scheduled backup's %s = %v", k, st.Detail[k])
		}
	}
	target, err := s.backupPath(st.Detail["name"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := verifyBackupDir(target); err != nil {
		t.Fatal(err)
	}
}

// A damaged copy is still refused, and the list keeps saying so.
func TestADamagedBackupFailsItsCheck(t *testing.T) {
	t.Parallel()
	s, _ := deliveryService(t)
	r := answer(t, "backup.create", ask(context.Background(), s, t, "backup.create", nil), 30*time.Second)
	name, _ := r.Output["name"].(string)
	db := filepath.Join(s.backupDir(), name, "masamong.db")
	raw, err := os.ReadFile(db)
	if err != nil {
		t.Fatal(err)
	}
	for i := len(raw) / 2; i < len(raw)/2+4096; i++ {
		raw[i] ^= 0xff
	}
	if err := os.WriteFile(db, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, act := range []string{"backup.verify", "backup.restoreDryRun"} {
		if r := answer(t, act, ask(context.Background(), s, t, act, map[string]any{"name": name}), 30*time.Second); r.OK || r.Error.Code != errcode.BackupVerifyFailed {
			t.Errorf("%s of a damaged copy: %+v %+v", act, r.Output, r.Error)
		}
	}
	_, out := listedBackups(t, s)
	if check, _ := out["backups"].([]map[string]any)[0]["check"].(map[string]any); check["state"] != "failed" {
		t.Errorf("the list says %v", check)
	}
	// the integrity check itself finds it too, without a checksum to compare
	if _, _, err := snapshotConfigContext(context.Background(), db, "masamong.db", true); err == nil {
		t.Error("the integrity check passed a damaged file")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := readThrough(ctx, db); !errors.Is(err, context.Canceled) {
		t.Errorf("reading ahead ignored the end of its work: %v", err)
	}
}

// The check gets more of SQLite's page cache than the live database has, within what the machine can spare.
func TestTheCheckHasARoomyPageCache(t *testing.T) {
	t.Parallel()
	const mib = 1 << 20
	for _, c := range []struct {
		memory uint64
		cache  int // the live database's cache of that tier
		want   int
	}{
		{0, 2000, 16 << 10},                  // unknown
		{64 * mib, 2000, 2 << 10},            // never less than the live database has
		{32 * mib, 2000, 2000},               //
		{512 * mib, 2000, 16 << 10},          //
		{1024 * mib, 2000, 32 << 10},         //
		{8 * 1024 * mib, 32 << 10, 64 << 10}, // the most
	} {
		if got := checkCacheKiB(hostprofile.Profile{MemoryBytes: c.memory, SQLiteCacheKiB: c.cache}); got != c.want {
			t.Errorf("%d MiB: %d KiB, want %d", c.memory>>20, got, c.want)
		}
	}
	s, _ := deliveryService(t)
	r := answer(t, "backup.create", ask(context.Background(), s, t, "backup.create", nil), 30*time.Second)
	db, err := openSnapshot(filepath.Join(r.Output["path"].(string), "masamong.db"), 12345)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var pages int
	if err := db.QueryRow("PRAGMA cache_size").Scan(&pages); err != nil || pages != -12345 {
		t.Fatalf("cache_size %d %v", pages, err)
	}
	if _, err := db.Exec("CREATE TABLE x(a)"); err == nil {
		t.Fatal("a copy opened for its check can be written to")
	}
}
