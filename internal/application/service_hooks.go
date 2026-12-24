package application

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"masamong/internal/launcher"
	"masamong/internal/memory/engine"
	"masamong/internal/providers"
)

// serviceHooks are what a test injects into one service: shorter intervals, a function run at a point
// worth watching. Production leaves every field zero. Plain fields are set through the constructor
// (openHooked) or before the work that reads them starts, and not changed while it runs; atomic fields
// may change at any time. A test that shrinks an interval in one service leaves every other service in
// the process as it is.
type serviceHooks struct {
	// pendingPollMin and pendingPollMax bound the pending-event worker's idle poll (pending_events.go);
	// zero = pendingEventPollMin and pendingEventPollMax.
	pendingPollMin, pendingPollMax time.Duration
	// pendingStep runs at the start of every pending-event worker pass.
	pendingStep func()
	// eventRetryPauses replace the pauses before an event that was set aside is tried again (pending_events.go).
	eventRetryPauses []time.Duration
	// catchUpRetries replace the pauses before a channel's failed catch-up is tried again (backfill.go).
	catchUpRetries []time.Duration
	// pendingCount replaces the console's count of messages waiting for a vector (pending_count.go).
	pendingCount func(ctx context.Context, eng *engine.Engine, space string) (int, error)
	// schedulerStep runs at the start of each step of a scheduler minute, inside that step's guard
	// (schedule.go).
	schedulerStep func(step string)
	// statsDay runs after each finished day of the statistics rollup (a test stops a backfill midway);
	// a test may set and clear it while the service runs.
	statsDay atomic.Pointer[func(s *Service, ctx context.Context, group, day string)]
	// threads run inside the thread bookkeeping (threads.go).
	threads threadHooks
	// zodiac stop a zodiac request where another can slip in (fortune.go).
	zodiac zodiacHooks
	// imageConnectWait and imageConnectPoll shorten a picture job's wait for the gateway (imagequeue.go).
	imageConnectWait, imageConnectPoll time.Duration
	// imageTurnMargin shortens how long, beyond its turn's time limit, a finished picture waits for its
	// turn's reply (imagequeue.go).
	imageTurnMargin time.Duration
	// imageSceneSearch and imageSceneBudget shorten the time limits of a picture's scene details search and
	// of its search and brief together (image_scene.go).
	imageSceneSearch, imageSceneBudget time.Duration
	// chatDeadlines replace chatDeadline's limits for the roles they name (chat_input.go); a test may
	// change them while the service runs.
	chatDeadlines atomic.Pointer[map[string]time.Duration]
	// aheadToOwn has a turn make its calls ahead to a server of this machine too, where a test's models are (ahead.go);
	// a test may change it while the service runs.
	aheadToOwn atomic.Bool
	// search replaces defaultSearchLimits (features.go); a test may change it while the service runs.
	search atomic.Pointer[searchLimits]
	// turnLimit hears when a turn's own time limit starts, and when it ends (chat_turn.go).
	turnLimit func(message string, ends time.Time)
	// backfillPoll is how often a people backfill polls its batches (people_backfill_run.go); 0 = one minute.
	backfillPoll time.Duration
	// backfillWindowLines is the merged-line limit of a backfill's window (people_backfill.go); 0 =
	// peoplebackfill.MaxWindowLines.
	backfillWindowLines int
	// backfillOrigin is the one origin (scheme://host:port) a people backfill may reach besides Anthropic's own:
	// a test's fake host. Nothing in config or input can set it.
	backfillOrigin string
	// backfillBuilt runs after a backfill window's prompt is built and before it is checked and sent
	// (people_backfill_run.go).
	backfillBuilt func(windowID string)
	// kma replaces defaultKMALimits (kma_requests.go); a test may change it while the service runs.
	kma atomic.Pointer[kmaLimits]
	// fetchBase points TinyFish Fetch at a test server (registry.go); read when the fetcher is made.
	fetchBase atomic.Pointer[string]
	// probeTimeout shortens a connection check (Registry.Probe), in nanoseconds; 0 = probeTimeout.
	probeTimeout atomic.Int64
	// news replaces the release notes' pace and sends per tick (updatenews_announce.go).
	news atomic.Pointer[newsLimits]
	// updateAPI points the release check at a test server (updates.go).
	updateAPI atomic.Pointer[string]
	// downloads points release downloads at a test server (selfupdate.go).
	downloads atomic.Pointer[string]
	// redirectHost widens where a release download may be redirected (selfupdate.go).
	redirectHost atomic.Pointer[func(host string) bool]
	// oldEditsAtOnce settles old edits at the first idle pass instead of oldEditsDelay after the start.
	oldEditsAtOnce bool
	// version replaces the running version (Version, service.go); a test may change it while the service runs.
	version atomic.Pointer[string]
	// executable replaces the running program's path (selfExecutable, selfupdate.go).
	executable atomic.Pointer[func() (string, error)]
	// autostart replaces the look at the system for the dashboard's checklist (dashboard.go).
	autostart func() launcher.Autostart
	// statsMetrics are metrics a test declared for this service only (name → *statsMetric, stats_registry.go).
	statsMetrics sync.Map
	// credentials stand in for the process environment's variables (credential below).
	credentials credentialStandIns
}

// credentialStandIns point a credential reference at another one, per service: a test gives its
// service the key an environment variable would give it without touching the process environment,
// which every parallel test shares. Empty in production.
type credentialStandIns struct {
	refs sync.Map // reference as configured ("env:NAME") → reference to read instead ("file:PATH")
}

// credential reads the secret behind ref: the stand-in a test set for it, else the reference itself.
func (s *Service) credential(ref string) (providers.Credential, error) {
	return s.hooks.credentials.resolve(ref)
}

func (c *credentialStandIns) resolve(ref string) (providers.Credential, error) {
	asked := strings.TrimSpace(ref)
	if to, ok := c.refs.Load(asked); ok {
		cred, err := providers.Resolve(to.(string))
		cred.Ref = asked // callers see the reference that is configured
		return cred, err
	}
	return providers.Resolve(ref)
}

// version is the running version: the build's, or the one a test gave this service.
func (s *Service) version() string {
	if v := s.hooks.version.Load(); v != nil {
		return *v
	}
	return Version
}

// durationOr is d, or def when d is zero (an interval a test did not shrink).
func durationOr(d, def time.Duration) time.Duration {
	if d == 0 {
		return def
	}
	return d
}
