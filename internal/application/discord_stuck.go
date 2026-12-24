package application

import "time"

const (
	// stuckKey is when the service last restarted because of its connection to Discord.
	stuckKey   = "discord:stuck"
	stuckEvery = time.Hour
)

// RestartStuckDiscord restarts the service, because its connection to Discord hangs in a way that only a new process gets
// out of, and has the operators told. It does so once an hour at most: the time is in the database, so a restart does not
// make it forget the last one.
func (s *Service) RestartStuckDiscord() {
	now := s.Clock.Now()
	var last time.Time
	if _, err := s.kvGet(stuckKey, &last); err != nil {
		s.Log.Warn("discord: when the service last restarted for the connection could not be read", "err", err)
		return
	}
	if since := now.Sub(last); since >= 0 && since < stuckEvery {
		return
	}
	if err := s.kvSet(stuckKey, now.UTC()); err != nil {
		s.Log.Warn("discord: the connection hangs, but the restart could not be written down, so there is none", "err", err)
		return
	}
	s.Log.Warn("discord: the connection hangs and cannot be opened again in this process; restarting the service")
	s.queueAlert(alertStuck, map[string]any{"at": s.clockTime(now)})
	s.requestLifecycle(lifecycleRestart)
}
