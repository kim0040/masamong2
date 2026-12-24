package application

import (
	"sync"
	"sync/atomic"
)

// runFlags are the service's "one at a time" marks for background passes. Each is set while its pass
// runs (or is claimed) and belongs to one service: the real instance and the practice instance in the
// same process never block each other.
type runFlags struct {
	retention    atomic.Bool // a usage_gc pass is running, scheduled or run from the console (retention.go)
	statsRollup  atomic.Bool // the statistics rollup is running (statsClaim, stats_rollup.go)
	morning      atomic.Bool // the morning fortune post is running (fortune.go)
	reminders    atomic.Bool // the reminder pass is running (reminders.go)
	styles       atomic.Bool // the room style refresh is running (roomstyle.go)
	idleThreads  atomic.Bool // closing idle threads is running (threads.go)
	notices      atomic.Bool // the notice pass is running (notices.go)
	noticesTick  atomic.Bool // the scheduler's notice tick is running (schedule.go)
	disasterTick atomic.Bool // the scheduler's disaster tick is running (schedule.go)
	indexLoad    atomic.Bool // the memory index's first load for a chat turn is running (chat_turn_read.go)
	alertTick    atomic.Bool // the scheduler's operator alerts are being compared and sent (schedule.go)
	updateNews   atomic.Bool // the release notes announcement is running (updatenews_announce.go)
	updateCheck  atomic.Bool // the update check is running (updates.go)
	updateApply  atomic.Bool // a program update is being installed (selfupdate.go)
	rewrite      sync.Mutex  // cut summaries are being written again; a job waits for it (memory_rewrite.go)
}
