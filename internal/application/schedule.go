package application

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"masamong/internal/action"
	"masamong/internal/config"
	"masamong/internal/errcode"
	"masamong/internal/launcher"
)

// The scheduler runs time-based work inside the daemon: the automatic backup with its retention, the
// backup a new version owes (upgrade_backup.go), the daily pruning of old operational records (usage_gc,
// retention.go) and a heartbeat for the uptime history. Every run leaves its state in admin_state so the
// console shows the next run, the last result and its error, and can run a task now.

type scheduleState struct {
	LastRun    string         `json:"last_run,omitempty"`
	OK         bool           `json:"ok"`
	Error      string         `json:"error,omitempty"`
	DurationMS int64          `json:"duration_ms,omitempty"`
	Detail     map[string]any `json:"detail,omitempty"`
	// FailingSince is the first of the failures in a row that LastRun is the latest of (the index pass keeps it).
	FailingSince string `json:"failing_since,omitempty"`
}

// failingFor is how long every run has failed; 0 when the last one was fine.
func (s scheduleState) failingFor() time.Duration {
	from, err := time.Parse(time.RFC3339, s.FailingSince)
	if err != nil {
		return 0
	}
	last, err := time.Parse(time.RFC3339, s.LastRun)
	if err != nil {
		return 0
	}
	return last.Sub(from)
}

// RunScheduler blocks until ctx ends. The daemon starts it once per process.
func (s *Service) RunScheduler(ctx context.Context) {
	ctx, done, ok := s.beginWork(ctx)
	if !ok {
		return
	}
	defer done()
	if s.Store == nil {
		return
	}
	s.noteRestoreResult()
	s.ownedGo("maintenance leftovers", func(context.Context) { s.cleanDataLeftovers() })
	s.ownedGo("evidence redaction", func(ctx context.Context) {
		if s.afterUpgradeCopy(ctx) {
			s.kickRedaction() // jobs a crash left, and turns written before the evidence index
		}
	})
	s.noteUptime("start", "")
	s.recoverReminders()
	m := &minuteState{started: s.Clock.Now()}
	m.lastClean = m.started
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	s.step("scheduled backup", func() { s.schedulerTickContext(ctx) })
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.minuteTick(ctx, m)
		}
	}
}

// minuteState is what the scheduler remembers between two minutes.
type minuteState struct {
	started   time.Time
	lastClean time.Time // the last try to remove leftover files
	lastAlert time.Time // the last time the operator alerts were compared
}

// minuteTick runs the steps of one minute. Each has its own guard (background_steps.go): one that fails
// is logged, the others run, and the next minute tries again. What people wait for comes first, so
// nothing that is slow or broken holds up a reminder or a warning.
func (s *Service) minuteTick(ctx context.Context, m *minuteState) {
	s.step("reminders", func() {
		if !s.runs.reminders.Load() { // an earlier minute's pass may still be sending
			s.ownedGo("reminders", func(ctx context.Context) { s.deliverReminders(ctx) })
		}
	})
	s.step("disaster alerts", func() { s.startDisasterTick(ctx) })
	s.step("scheduled backup", func() { s.schedulerTickContext(ctx) })
	s.step("action statistics", func() { s.statsFlushTick(ctx) })
	s.step("fortune briefings", func() {
		if !s.runs.morning.Load() {
			s.ownedGo("fortune briefings", func(ctx context.Context) { s.runFortuneMorning(ctx) })
		}
	})
	s.step("room styles", func() {
		if s.runs.styles.CompareAndSwap(false, true) {
			s.ownedGo("room styles", func(ctx context.Context) { defer s.runs.styles.Store(false); s.refreshRoomStyles(ctx) })
		}
	})
	s.step("participation", s.sweepCollectNext) // collected moments whose follow-up window ended with nothing happening
	s.step("idle threads", func() {
		if s.runs.idleThreads.CompareAndSwap(false, true) {
			s.ownedGo("idle threads", func(ctx context.Context) { defer s.runs.idleThreads.Store(false); s.closeIdleThreads(ctx) })
		}
	})
	s.step("notices", func() {
		if s.runs.noticesTick.CompareAndSwap(false, true) {
			s.ownedGo("notices", func(ctx context.Context) { defer s.runs.noticesTick.Store(false); s.noticesTick(ctx) })
		}
	})
	s.step("usage_gc", func() {
		if s.retentionDue(s.Clock.Now(), m.started) {
			s.startRetentionPass(ctx)
		}
	})
	s.step("update check", func() {
		if s.updateDue() && s.runs.updateCheck.CompareAndSwap(false, true) {
			s.ownedGo("update check", func(ctx context.Context) { defer s.runs.updateCheck.Store(false); s.checkUpdate(ctx) })
		}
	})
	s.step("update news", func() {
		if !s.runs.updateNews.Load() {
			s.ownedGo("update news", func(ctx context.Context) { s.updateNewsTick(ctx) })
		}
	})
	s.step("maintenance leftovers", func() {
		if now := s.Clock.Now(); now.Sub(m.lastClean) >= time.Hour && len(s.leftoverList()) > 0 {
			m.lastClean = now
			s.ownedGo("maintenance leftovers", func(context.Context) { s.cleanDataLeftovers() })
		}
	})
	s.step("operator alerts", func() {
		// beside the minute: a message that Discord takes long to accept must not delay the next one
		if now := s.Clock.Now(); now.Sub(m.started) >= alertStartDelay && now.Sub(m.lastAlert) >= alertEvery &&
			s.ownedSingleFlight(ctx, &s.runs.alertTick, "operator alerts", s.alertTick) {
			m.lastAlert = now
		}
	})
}

func (s *Service) schedulerTick() { s.schedulerTickContext(context.Background()) }

// startDisasterTick runs one disaster-alert tick while none is under way. The flag is the service's
// own, like the other passes': a refused worker admission resets it, and another service's tick
// never holds it.
func (s *Service) startDisasterTick(parent context.Context) bool {
	return s.ownedSingleFlight(parent, &s.runs.disasterTick, "disaster alerts", s.disasterTick)
}

func (s *Service) schedulerTickContext(ctx context.Context) {
	now := s.Clock.Now()
	_ = s.recordUptimeHeartbeat(now)
	s.startUpgradeBackup(ctx, now)
	pol := s.Doc().Backup
	if pol.Schedule == "off" || pol.Schedule == "" {
		return
	}
	var st scheduleState
	_, _ = s.kvGet("schedule:backup", &st)
	slot, ok := lastBackupSlot(now, pol, s.instanceZone())
	if !ok {
		return
	}
	if last, err := time.Parse(time.RFC3339, st.LastRun); err == nil && !last.Before(slot) {
		return
	}
	// a slot missed while the service was off runs now
	s.startScheduledBackup(ctx)
}

func (s *Service) startScheduledBackup(parent context.Context) {
	s.ownedSingleFlight(parent, &s.backupRunning, "scheduled backup", func(ctx context.Context) {
		s.runScheduledBackup(ctx)
	})
}

// runScheduledBackup makes an automatic backup and prunes old ones.
func (s *Service) runScheduledBackup(ctx context.Context) scheduleState {
	started := s.Clock.Now()
	st := scheduleState{LastRun: started.UTC().Format(time.RFC3339)}
	unlock, err := lockMaintenanceContext(ctx, s.DataRoot, false)
	name, manifest := "", map[string]any(nil)
	if err == nil {
		defer unlock()
		name, manifest, err = s.createBackupLockedContext(ctx, backupAuto)
	}
	st.DurationMS = s.Clock.Now().Sub(started).Milliseconds()
	if err != nil {
		st.Error = err.Error()
		if s.closedOn(ctx) {
			return st
		}
		s.Log.Warn("scheduled backup failed", "err", err)
	} else {
		st.OK = true
		st.Detail = map[string]any{"name": name, "copy_ms": manifest["copy_ms"], "check_ms": manifest["check_ms"]}
		if ctx.Err() == nil {
			if removed := s.pruneKindLocked(backupAuto, s.Doc().Backup.Keep, name); len(removed) > 0 {
				st.Detail["pruned"] = removed
			}
		}
		s.Log.Info("scheduled backup", "name", name)
	}
	_ = s.kvSet("schedule:backup", st)
	s.emit("audit", "backup.schedule", nil)
	return st
}

// lastBackupSlot is the most recent scheduled time at or before now.
func lastBackupSlot(now time.Time, p config.Backup, loc *time.Location) (time.Time, bool) {
	local := now.In(loc)
	slot := time.Date(local.Year(), local.Month(), local.Day(), p.Hour, 0, 0, 0, loc)
	switch p.Schedule {
	case "daily":
		if slot.After(local) {
			slot = slot.AddDate(0, 0, -1)
		}
	case "weekly":
		back := (int(local.Weekday()) - p.Weekday + 7) % 7
		slot = slot.AddDate(0, 0, -back)
		if slot.After(local) {
			slot = slot.AddDate(0, 0, -7)
		}
	default:
		return time.Time{}, false
	}
	return slot, true
}

// nextBackup is the first scheduled time after now.
func nextBackup(now time.Time, p config.Backup, loc *time.Location) (time.Time, bool) {
	last, ok := lastBackupSlot(now, p, loc)
	if !ok {
		return time.Time{}, false
	}
	if p.Schedule == "daily" {
		return last.AddDate(0, 0, 1), true
	}
	return last.AddDate(0, 0, 7), true
}

func (s *Service) schedulesAction(ctx context.Context, req action.Request) action.Result {
	if _, err := s.adminDB(); err != nil {
		return s.failErr(req, errcode.IO, "error.storage", err, nil)
	}
	switch req.Action {
	case "schedules.run":
		switch strVal(inputMap(req), "id", "") {
		case "backup":
			wctx, done, ok := s.detachedWork(ctx)
			if !ok {
				return action.Fail(req, errcode.IO, "generic.error", "service is shutting down", nil)
			}
			defer done()
			st := s.runScheduledBackup(wctx)
			if !st.OK { // st.Error is the Go error's text: the person gets the sentence, the log has the text
				return s.failErr(req, errcode.IO, "error.file", errors.New(st.Error), nil)
			}
			return action.OK(req, map[string]any{"state": st})
		case "usage_gc":
			// one pass at a time: this run and the scheduler's (startRetentionPass) share the mark
			if !s.runs.retention.CompareAndSwap(false, true) {
				return action.Fail(req, errcode.ActionUnavailable, "generic.error", "a usage_gc pass is already running", nil)
			}
			defer s.runs.retention.Store(false)
			// the pass finishes statistics first, which can take a while: it follows the service's
			// lifetime like a backup, not the request's
			wctx, done, ok := s.detachedWork(ctx)
			if !ok {
				return action.Fail(req, errcode.IO, "generic.error", "service is shutting down", nil)
			}
			defer done()
			st := s.runScheduledRetention(wctx)
			if !st.OK {
				return s.failErr(req, errcode.IO, "error.storage", errors.New(st.Error), nil)
			}
			return action.OK(req, map[string]any{"state": st})
		}
		return action.Fail(req, errcode.InvalidInput, "generic.error", "id must be backup or usage_gc", nil)
	}
	now := s.Clock.Now()
	loc := s.instanceZone()
	var backup, index scheduleState
	_, _ = s.kvGet("schedule:backup", &backup)
	_, _ = s.kvGet("schedule:index", &index)
	items := []map[string]any{}
	b := map[string]any{"id": "backup", "on": s.Doc().Backup.Schedule != "off", "schedule": s.Doc().Backup.Schedule,
		"hour": s.Doc().Backup.Hour, "weekday": s.Doc().Backup.Weekday, "keep": s.Doc().Backup.Keep, "state": backup, "runnable": true, "route": "/maintenance"}
	if next, ok := nextBackup(now, s.Doc().Backup, loc); ok && s.Doc().Backup.Schedule != "off" {
		b["next_run"] = next.UTC().Format(time.RFC3339)
	}
	items = append(items, b)
	ix := map[string]any{"id": "index", "on": s.Doc().Memory.Embed, "every_min": max(1, s.Doc().Memory.IndexIntervalMin), "state": index, "route": "/blocks?view=settings"}
	if last, err := time.Parse(time.RFC3339, index.LastRun); err == nil && s.Doc().Memory.Embed {
		ix["next_run"] = last.Add(time.Duration(max(1, s.Doc().Memory.IndexIntervalMin)) * time.Minute).UTC().Format(time.RFC3339)
	}
	items = append(items, ix)
	var gc scheduleState
	_, _ = s.kvGet("schedule:usage_gc", &gc)
	g := map[string]any{"id": "usage_gc", "on": true, "schedule": "daily", "state": gc, "runnable": true, "route": "/usage",
		"retention_days": s.Doc().Retention.Days()}
	if last, err := time.Parse(time.RFC3339, gc.LastRun); err == nil {
		g["next_run"] = last.Add(retentionEvery).UTC().Format(time.RFC3339)
	}
	items = append(items, g)
	return action.OK(req, map[string]any{"schedules": items, "timezone": loc.String()})
}

// ---------------------------------------------------------------------------
// uptime history
// ---------------------------------------------------------------------------

type uptimeEvent struct {
	At      string `json:"at"`
	Kind    string `json:"kind"` // start | stop | restart | crash
	Version string `json:"version,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

const maxUptimeEvents = 400

const (
	uptimeHeartbeatEvery = 10 * time.Minute
	// the scheduler ticks once a minute (plus jitter); a tick that skips because the last write is a
	// hair too young would push the next write a whole tick later, so the age that triggers a write is
	// one tick plus slack below the interval, and the stored time is never more than ten minutes old
	uptimeHeartbeatSlack = time.Minute + 10*time.Second
)

// recordUptimeHeartbeat persists the scheduler's clock at most about every ten minutes (a commit and
// fsync each minute, forever, is a lot for an SD card). noteUptime reads it only when the previous
// run never recorded a stop, to date the crash; a clean stop records its own event, so NoteStop does
// not flush it. A clock that moved backwards writes at once, or the value would stay in the future.
func (s *Service) recordUptimeHeartbeat(now time.Time) error {
	s.uptimeMu.Lock()
	defer s.uptimeMu.Unlock()
	if s.Store == nil || s.practice {
		return nil
	}
	now = now.UTC()
	if age := now.Sub(s.uptimeWritten); !s.uptimeWritten.IsZero() && age >= 0 && age < uptimeHeartbeatEvery-uptimeHeartbeatSlack {
		return nil
	}
	if err := s.kvSet("uptime:heartbeat", now.Format(time.RFC3339)); err != nil {
		return err
	}
	s.uptimeWritten = now
	return nil
}

func (s *Service) noteUptime(kind, reason string) {
	if s.Store == nil || s.practice {
		return
	}
	var ev []uptimeEvent
	_, _ = s.kvGet("uptime:events", &ev)
	now := s.Clock.Now().UTC().Format(time.RFC3339)
	if kind == "start" {
		// the supervisor (masamongd --supervise) says why the previous run ended, when it ended badly
		note, noted := launcher.TakeCrashNote(s.DataRoot)
		if len(ev) > 0 && ev[len(ev)-1].Kind == "start" {
			// the previous run never recorded a stop: it ended without a clean shutdown
			var hb string
			_, _ = s.kvGet("uptime:heartbeat", &hb)
			if hb == "" {
				hb = ev[len(ev)-1].At
			}
			ev = append(ev, uptimeEvent{At: hb, Kind: "crash", Reason: crashReason(note, noted)})
			s.queueAlert(alertCrash, map[string]any{"reason": note.Reason, "gave_up": note.GaveUp})
		}
	}
	ev = append(ev, uptimeEvent{At: now, Kind: kind, Version: s.version(), Reason: reason})
	if len(ev) > maxUptimeEvents {
		ev = ev[len(ev)-maxUptimeEvents:]
	}
	_ = s.kvSet("uptime:events", ev)
}

// crashReason is what the uptime history shows for an abnormal end.
func crashReason(n launcher.CrashNote, ok bool) string {
	if !ok {
		return ""
	}
	r := n.Reason
	if n.Detail != "" {
		r += " — " + n.Detail
	}
	if n.GaveUp {
		r += fmt.Sprintf(" (%d times in a row; not restarted)", n.Restarts)
	}
	return r
}

// NoteStop records a clean shutdown (restart = the daemon re-executes itself right after). The stop
// event is what tells the next start the run ended cleanly; the heartbeat is not needed for that.
func (s *Service) NoteStop(restart bool) {
	kind := "stop"
	if restart {
		kind = "restart"
	}
	s.noteUptime(kind, "")
}

func (s *Service) runtimeHistory(req action.Request) action.Result {
	var ev []uptimeEvent
	now := s.Clock.Now()
	started := startedAt
	if s.practice {
		// the practice instance is not a process of its own: it shows a sample history instead
		ev, started = practiceUptime(now, s.version())
	} else {
		_, _ = s.kvGet("uptime:events", &ev)
	}
	days := min(max(intVal(inputMap(req), "days", 30), 1), 90)
	since := now.AddDate(0, 0, -days)
	// intervals: start → next stop/restart/crash (or now for the running process)
	type span struct{ From, To time.Time }
	var spans []span
	var open *time.Time
	for _, e := range ev {
		at, err := time.Parse(time.RFC3339, e.At)
		if err != nil {
			continue
		}
		switch e.Kind {
		case "start":
			t := at
			open = &t
		default:
			if open != nil {
				spans = append(spans, span{*open, at})
				open = nil
			}
		}
	}
	if open != nil {
		spans = append(spans, span{*open, now})
	}
	var up time.Duration
	outSpans := []map[string]any{}
	for _, sp := range spans {
		from, to := sp.From, sp.To
		if to.Before(since) {
			continue
		}
		if from.Before(since) {
			from = since
		}
		up += to.Sub(from)
		outSpans = append(outSpans, map[string]any{"from": from.UTC().Format(time.RFC3339), "to": to.UTC().Format(time.RFC3339)})
	}
	crashes := 0
	list := []uptimeEvent{}
	for i := len(ev) - 1; i >= 0; i-- {
		if at, err := time.Parse(time.RFC3339, ev[i].At); err == nil && at.After(since) {
			if ev[i].Kind == "crash" {
				crashes++
			}
			list = append(list, ev[i])
		}
	}
	window, from := now.Sub(since), since
	if len(ev) > 0 {
		if first, err := time.Parse(time.RFC3339, ev[0].At); err == nil && first.After(since) {
			window, from = now.Sub(first), first // history started inside the window
		}
	}
	pct := 0.0
	if window > 0 {
		pct = min(100, 100*up.Seconds()/window.Seconds())
	}
	// window_from is where the timeline starts: a history younger than the range is drawn from its
	// first event, not as weeks of nothing before it
	return action.OK(req, map[string]any{"events": list, "spans": outSpans, "uptime_pct": pct, "crashes": crashes,
		"days": days, "since": since.UTC().Format(time.RFC3339), "window_from": from.UTC().Format(time.RFC3339),
		"started_at": started.UTC().Format(time.RFC3339), "sample": s.practice})
}

// autostartFailure names the sentence for a failed change of starting at login and the values it needs.
func autostartFailure(err error) (string, []any) {
	var ae *launcher.AutostartError
	if !errors.As(err, &ae) {
		return "autostart.failed", nil
	}
	switch ae.Reason {
	case "no_systemd":
		return "autostart.no_systemd", []any{"line", ae.Command}
	case "no_session":
		return "autostart.no_session", nil
	}
	return "autostart.failed", nil
}

// inWSL reports whether this runs under Windows Subsystem for Linux; tests replace it.
var inWSL = detectWSL

func detectWSL() bool {
	if os.Getenv("WSL_DISTRO_NAME") != "" {
		return true
	}
	raw, err := os.ReadFile("/proc/sys/kernel/osrelease")
	return err == nil && strings.Contains(strings.ToLower(string(raw)), "microsoft")
}

// autostartAction reads or changes starting at login for this data folder (current OS user only).
func (s *Service) autostartAction(req action.Request) action.Result {
	if s.practice {
		return s.refuse(req, errcode.InvalidInput, "practice.blocked")
	}
	if req.Action == "runtime.autostart.set" {
		in := inputMap(req)
		if _, ok := in["enabled"]; !ok {
			return action.Fail(req, errcode.InvalidInput, "generic.error", "enabled (true or false) required", nil)
		}
		st, err := launcher.SetAutostart(s.DataRoot, boolVal(in, "enabled"))
		s.startup.drop()
		if err != nil {
			key, pairs := autostartFailure(err)
			s.Log.Error("start at login was not changed", "key", key, "err", err) // the sentence points to the log
			return s.refuse(req, errcode.IO, key, pairs...)
		}
		return s.autostartResult(req, st)
	}
	return s.autostartResult(req, launcher.AutostartStatus(s.DataRoot))
}

// autostartResult says, on a server, what the registration alone does not do.
func (s *Service) autostartResult(req action.Request, st launcher.Autostart) action.Result {
	out := map[string]any{"autostart": st}
	c := uiCatalog()
	locale := c.Resolve(orDefault(req.Locale, s.alertLocale()))
	switch {
	case st.Enabled && st.Method == "systemd" && st.Linger != "off":
		out["message"] = c.T(locale, "autostart.on_server")
	case st.Enabled:
		out["message"] = c.T(locale, "autostart.on_desktop")
	default:
		out["message"] = c.T(locale, "autostart.is_off", "command", launcher.CommandFor(s.DataRoot, "autostart on"))
	}
	var notices []string
	if st.Enabled {
		switch st.Linger {
		case "off":
			notices = append(notices, c.T(locale, "maint.autostart_linger")+" "+launcher.LingerCommand())
		case "unknown":
			notices = append(notices, c.T(locale, "maint.autostart_linger_unknown")+" loginctl show-user --property=Linger $USER")
		}
	}
	if inWSL() {
		notices = append(notices, c.T(locale, "autostart.wsl"))
	}
	if len(notices) > 0 {
		out["notice"] = strings.Join(notices, " ")
	}
	return action.OK(req, out)
}
