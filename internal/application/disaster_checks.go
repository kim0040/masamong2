package application

import (
	"context"
	"sync"
	"time"

	"masamong/internal/config"
	"masamong/internal/errclass"
)

// Whether the disaster alerts' own checks reach KMA. An outage ends by itself, but until then nobody is
// warned. So the console shows when each check last succeeded, the log gets a line when one starts to fail,
// one an hour while that goes on and one when it works again, and the operators are told after half an hour.
//
// A check that succeeds writes nothing (each write is a commit and fsync, forever, on an SD card): its time
// stays in memory. The state is stored only when a row of failures begins and ends, with the hourly line in
// between, and when something was announced.

const (
	// checkFailuresMany failures in a row are an outage: the warnings are then asked for every second minute.
	checkFailuresMany = 5
	checkLogEvery     = time.Hour
	// checkStale is how long after its last success a check no longer counts as working.
	checkStale = 15 * time.Minute
	// checkTold is how long a check fails before the operators are told.
	checkTold = 30 * time.Minute
	// checkPause is how long the checks may stand still (the bot was off, or its alerts were) before the
	// next failure begins a new row instead of continuing the old one.
	checkPause = 2 * time.Hour
)

// The two checks by the names the log, the console and the texts use.
const (
	earthquakeCheck = "earthquake"
	warningCheck    = "warning"
)

// disasterCheck is how one check is doing.
type disasterCheck struct {
	LastOKAt     time.Time `json:"last_ok_at,omitzero"`
	Failures     int       `json:"failures,omitempty"`     // in a row; the others below belong to them
	FailingSince time.Time `json:"failing_since,omitzero"` // the first one
	LastError    string    `json:"last_error,omitempty"`
	LastErrorAt  time.Time `json:"last_error_at,omitzero"`
	ErrorClass   string    `json:"error_class,omitempty"`
	// BackAt is when the last row of failures ended.
	BackAt time.Time `json:"back_at,omitzero"`

	// in memory only
	triedAt   time.Time // the minute of the last check
	loggedAt  time.Time // when the log last got a line about a failure
	logged    bool      // whether this row of failures has a line
	notLogged int       // the failures since loggedAt that have none
}

// fail records a failed check. began says it is the first of a row, line that the log gets one: the first
// failure does, unless failures come and go and the last line is less than an hour old. Such a row gets its
// line once it is an outage.
func (c *disasterCheck) fail(at time.Time, err error) (began, line bool) {
	if c.Failures > 0 && at.Sub(c.LastErrorAt) > checkPause {
		c.Failures, c.logged = 0, false
	}
	c.Failures++
	if began = c.Failures == 1; began {
		c.FailingSince = at
	}
	c.LastError, c.LastErrorAt, c.ErrorClass = clip(err.Error(), 500), at, string(errclass.Of(err))
	line = at.Sub(c.loggedAt) >= checkLogEvery || !c.logged && c.Failures >= checkFailuresMany
	if line {
		c.loggedAt, c.logged = at, true
	}
	return began, line
}

// succeed records a successful check and returns the row of failures it ended (Failures is 0 without one).
func (c *disasterCheck) succeed(at time.Time) (ended disasterCheck) {
	ended = *c
	c.LastOKAt = at
	if ended.Failures > 0 {
		c.BackAt = at
	}
	c.Failures, c.FailingSince, c.LastError, c.LastErrorAt, c.ErrorClass, c.logged = 0, time.Time{}, "", time.Time{}, "", false
	return ended
}

// due says whether a check that runs every five minutes runs in the minute now. After a failure it does not
// wait that long.
func (c disasterCheck) due(now time.Time) bool {
	every := warningEvery
	switch {
	case c.Failures >= checkFailuresMany:
		every = 2 * time.Minute
	case c.Failures > 0:
		every = time.Minute
	}
	return now.Sub(c.triedAt) >= every-5*time.Second
}

// status is the check in one word: "ok" while the last success is recent (one failed minute is no news: the
// next one makes up for it), "failing" when it is not and the check keeps failing, and "never" when none has
// got through or failed yet since the bot started or a long pause ended.
func (c disasterCheck) status(now time.Time) string {
	switch {
	case now.Sub(c.LastOKAt) < checkStale:
		return "ok"
	case c.Failures > 0 && now.Sub(c.LastErrorAt) <= checkPause:
		return "failing"
	}
	return "never"
}

// disasterCheckView is a check as disasters.alerts returns it.
type disasterCheckView struct {
	Status string `json:"status"`
	disasterCheck
}

func (c disasterCheck) view(now time.Time) disasterCheckView {
	return disasterCheckView{Status: c.status(now), disasterCheck: c}
}

// disasterState is what the checks leave: how each is doing and what was announced last.
type disasterState struct {
	Earthquake    disasterCheck `json:"earthquake,omitzero"`
	Warning       disasterCheck `json:"warning,omitzero"`
	LastSentAt    string        `json:"last_sent_at,omitempty"`
	LastSentKind  string        `json:"last_sent_kind,omitempty"`
	LastSentCount int           `json:"last_sent_channels,omitempty"`
}

func (st *disasterState) check(name string) *disasterCheck {
	if name == warningCheck {
		return &st.Warning
	}
	return &st.Earthquake
}

// disasterChecks are the checks that run with these settings.
func disasterChecks(cfg config.DisasterAlerts) []string {
	if cfg.WarningsOn() {
		return []string{earthquakeCheck, warningCheck}
	}
	return []string{earthquakeCheck}
}

// disasterMem holds the state while the bot runs. Only a check changes it, and one runs at a time.
type disasterMem struct {
	mu     sync.Mutex
	loaded bool // state holds what an earlier run stored
	state  disasterState
}

// disasterState is the state now; the first call reads what an earlier run stored.
func (s *Service) disasterState() disasterState {
	m := &s.disaster
	m.mu.Lock()
	st, loaded := m.state, m.loaded
	m.mu.Unlock()
	if loaded {
		return st
	}
	st = disasterState{}
	_, _ = s.kvGet("disaster:state", &st)
	for _, c := range []*disasterCheck{&st.Earthquake, &st.Warning} {
		if c.Failures == 0 {
			c.LastOKAt = time.Time{} // later successes were not stored: unknown until the first check of this run
		} else {
			c.logged = true // the earlier run's log has the line, so the end gets one too
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.loaded {
		m.state, m.loaded = st, true
	}
	return m.state
}

// runDisasterCheck runs one check in the scheduler's minute now and records how it went. run returns how
// many messages it sent.
func (s *Service) runDisasterCheck(ctx context.Context, now time.Time, name string, run func() (int, error)) {
	s.disasterState() // what an earlier run left comes first
	started := time.Now()
	sent, err := run()
	if err != nil && ctx.Err() != nil {
		return // the bot is stopping: that says nothing about KMA
	}
	took := time.Since(started)
	at := s.Clock.Now().UTC().Truncate(time.Second)

	m := &s.disaster
	m.mu.Lock()
	c := m.state.check(name)
	c.triedAt = now
	var ended disasterCheck
	began, line, left := false, false, 0
	if err != nil {
		if began, line = c.fail(at, err); line {
			left, c.notLogged = c.notLogged, 0
		} else {
			c.notLogged++
		}
	} else {
		ended = c.succeed(at)
	}
	if sent > 0 {
		m.state.LastSentAt, m.state.LastSentKind, m.state.LastSentCount = at.Format(time.RFC3339), name, sent
	}
	st, is := m.state, *c
	m.mu.Unlock()

	if line {
		s.Log.Warn("disaster alerts: check failed", "check", name, "failures", is.Failures, "since", is.FailingSince.Format(time.RFC3339),
			"not_logged", left, "took_ms", took.Milliseconds(), "err", err)
	}
	if ended.logged {
		s.Log.Info("disaster alerts: check works again", "check", name, "failures", ended.Failures, "lasted", at.Sub(ended.FailingSince).String())
	}
	if began || line || ended.Failures > 0 || sent > 0 {
		if err := s.kvSet("disaster:state", st); err != nil {
			s.Log.Warn("disaster alerts: could not store how the checks are doing", "err", err)
		}
	}
}

// checkAttention is one item for the operators once a check has failed for half an hour.
func (s *Service) checkAttention(doc config.Document) []attention {
	if s.disasterWaiting(doc) != "" {
		return nil // nothing is checked, and the console says why
	}
	st, now := s.disasterState(), s.Clock.Now()
	var since time.Time
	var failing []string
	for _, name := range disasterChecks(doc.DisasterAlerts) {
		c := st.check(name)
		if c.status(now) != "failing" {
			continue
		}
		failing = append(failing, name)
		if since.IsZero() || c.FailingSince.Before(since) {
			since = c.FailingSince
		}
	}
	if len(failing) == 0 || now.Sub(since) < checkTold {
		return nil
	}
	which := failing[0]
	if len(failing) > 1 {
		which = "both"
	}
	return []attention{{"warn", "disaster_checks_failing", map[string]any{"check": which, "since": s.clockTime(since)}, "/tools/disasters.query?tab=ops"}}
}

// disasterChecksBack is the end of the item above, which the operators got at told: the sentence that says
// since when the checks work again. ok is false while one of them fails, and when none has failed since: the
// item also goes away when the alerts are turned off.
func (s *Service) disasterChecksBack(told time.Time) (key string, args map[string]any, ok bool) {
	st := s.disasterState()
	var back time.Time
	for _, name := range disasterChecks(s.Doc().DisasterAlerts) {
		c := st.check(name)
		if c.Failures > 0 {
			return "", nil, false
		}
		if c.BackAt.After(back) {
			back = c.BackAt
		}
	}
	if back.IsZero() || back.Before(told) {
		return "", nil, false
	}
	return "disaster_checks_back", map[string]any{"at": s.clockTime(back)}, true
}

// clockTime is a moment as a message names it: the time on the instance's clock, with the date when it was
// another day.
func (s *Service) clockTime(at time.Time) string {
	zone := s.instanceZone()
	at = at.In(zone)
	if now := s.Clock.Now().In(zone); at.Format(time.DateOnly) == now.Format(time.DateOnly) {
		return at.Format("15:04")
	}
	return at.Format("01-02 15:04")
}
