package application

import (
	"cmp"
	"context"
	"maps"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"masamong/internal/memory/engine"
	"masamong/internal/observability"
)

// The background index pass pays for embeddings and summaries with nobody watching. Two rules keep it small:
//   - all passes of 24 hours together stay within memory.index_budget_usd (0 = no limit);
//   - older work is finished only in the amount normal use makes (engine.AutoLimits). A mass of it waits for a person:
//     the room is remembered here and shown on the dashboard until the work is started on the memory blocks page.
//
// Work a person started (memory.blocks.prepare, memory.reindex) has its own budget; neither rule touches it.

const (
	// autoIndexJob starts the job id of a background pass, and so marks its calls in the ledger.
	autoIndexJob = "memory_index_"
	// autoIndexPeriod is the time that shares one memory.index_budget_usd.
	autoIndexPeriod = 24 * time.Hour
	// autoIndexFresh is how long after its end a conversation still counts as new: longer than the bot catches up on
	// after an outage (memory.backfill_days), so what it catches up on is indexed by itself.
	autoIndexFresh  = 14 * 24 * time.Hour
	autoIndexMargin = 7 * 24 * time.Hour
	// indexHeldKey keeps, by room, the older work that waits for a person.
	indexHeldKey = "index:held"
	// indexSpentKey keeps, by job id, what the background passes of the last autoIndexPeriod paid.
	indexSpentKey = "index:auto_spent"
	// autoSpentStep is how much a pass pays at most before the amount is written: a process that is killed forgets less.
	autoSpentStep = 0.01
)

// autoIndexSince parts older work from new for a background pass.
func (s *Service) autoIndexSince() time.Time {
	return s.Clock.Now().Add(-max(autoIndexFresh, s.Doc().Memory.Backfill()+autoIndexMargin))
}

// autoIndexOptions are the bounds of one background pass.
func (s *Service) autoIndexOptions(rooms []string) (engine.IndexOptions, error) {
	opts := engine.IndexOptions{Rooms: rooms, BudgetUSD: parseUSD(s.Doc().Memory.IndexBudgetUSD, 1.0),
		Auto: &engine.AutoLimits{Since: s.autoIndexSince()}}
	if opts.BudgetUSD <= 0 {
		return opts, nil
	}
	var err error
	opts.Auto.SpentUSD, err = s.autoIndexSpent()
	return opts, err
}

// autoSpend is what one background pass paid.
type autoSpend struct {
	At  time.Time `json:"at"` // its last paid call
	USD float64   `json:"usd"`
}

// autoSpends are the amounts of the passes, by job id. Each call is added at once (noteAutoSpend), and the amounts are
// written now and then and when a pass ends. The call ledger holds them too, but it is written a moment later and loses
// a row rather than hold up an answer. So for each pass the larger one counts.
type autoSpends struct {
	mu      sync.Mutex
	byJob   map[string]autoSpend // nil = not read yet
	unsaved float64              // added since the last write
}

// read gets the amounts of the process before this one. The caller holds a.mu.
func (a *autoSpends) read(s *Service) error {
	if a.byJob != nil {
		return nil
	}
	var kept map[string]autoSpend
	if _, err := s.kvGet(indexSpentKey, &kept); err != nil {
		return err
	}
	if a.byJob = kept; kept == nil {
		a.byJob = map[string]autoSpend{}
	}
	return nil
}

// forget drops the passes that no longer count. The caller holds a.mu.
func (a *autoSpends) forget(before time.Time) {
	maps.DeleteFunc(a.byJob, func(_ string, p autoSpend) bool { return p.At.Before(before) })
}

// noteAutoSpend counts a paid call of a background pass; other calls are none of its business.
func (s *Service) noteAutoSpend(ctx context.Context, usd float64) {
	job := observability.JobID(ctx)
	if usd <= 0 || !strings.HasPrefix(job, autoIndexJob) {
		return
	}
	a := &s.autoSpent
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.read(s); err != nil {
		return // only without a limit: a pass with one does not start before the amounts are read (autoIndexSpent)
	}
	a.byJob[job] = autoSpend{At: s.Clock.Now(), USD: a.byJob[job].USD + usd}
	if a.unsaved += usd; a.unsaved >= autoSpentStep {
		s.saveAutoSpent()
	}
}

// keepAutoSpent writes the amounts for the process after this one.
func (s *Service) keepAutoSpent() {
	s.autoSpent.mu.Lock()
	defer s.autoSpent.mu.Unlock()
	if s.autoSpent.unsaved > 0 {
		s.saveAutoSpent()
	}
}

// saveAutoSpent is keepAutoSpent for a caller that holds autoSpent.mu.
func (s *Service) saveAutoSpent() {
	a := &s.autoSpent
	a.forget(s.Clock.Now().Add(-autoIndexPeriod))
	if err := s.kvSet(indexSpentKey, a.byJob); err != nil {
		s.Log.Warn("memory: could not record what the index pass cost", "err", err)
		return
	}
	a.unsaved = 0
}

// autoIndexSpent is what the background passes of the last autoIndexPeriod paid together.
func (s *Service) autoIndexSpent() (float64, error) {
	since := s.Clock.Now().Add(-autoIndexPeriod)
	rows, err := s.Store.Reader().Query(`SELECT job_id,SUM(cost_usd) FROM llm_calls WHERE created_at>=? AND substr(job_id,1,?)=? GROUP BY job_id`,
		since.UTC().Format(time.RFC3339), len(autoIndexJob), autoIndexJob)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	spent := map[string]float64{}
	for rows.Next() {
		var job string
		var usd float64
		if err := rows.Scan(&job, &usd); err != nil {
			return 0, err
		}
		spent[job] = usd
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	a := &s.autoSpent
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.read(s); err != nil {
		return 0, err
	}
	a.forget(since)
	for job, p := range a.byJob {
		spent[job] = max(spent[job], p.USD)
	}
	var total float64
	for _, usd := range spent {
		total += usd
	}
	return total, nil
}

func (s *Service) heldWork() map[string]engine.HeldWork {
	held := map[string]engine.HeldWork{}
	if s.Store != nil {
		_, _ = s.kvGet(indexHeldKey, &held)
	}
	return held
}

// noteHeldWork records what a pass over the rooms left for a person, and forgets the rooms where nothing waits any more.
// A room the pass could not look at keeps its record.
func (s *Service) noteHeldWork(rooms []string, rep engine.IndexReport) {
	s.indexQueueMu.Lock()
	defer s.indexQueueMu.Unlock()
	was := s.heldWork()
	held := maps.Clone(was)
	for _, room := range rooms {
		if _, failed := rep.FailedRooms[room]; failed || slices.Contains(rep.BatchWaiting, room) {
			continue
		}
		if h, waits := rep.Held[room]; waits {
			held[room] = h
		} else {
			delete(held, room)
		}
	}
	if maps.Equal(was, held) {
		return
	}
	if err := s.kvSet(indexHeldKey, held); err != nil {
		s.Log.Warn("memory: could not record the older work that waits for the operator", "err", err)
		return
	}
	for room, h := range held {
		if _, known := was[room]; !known {
			s.Log.Warn("memory: a room has more older work than normal use makes; it waits for the operator to start it",
				"room", room, "leaves", h.Leaves, "messages", h.Messages, "usd_at_most", h.USD)
		}
	}
}

// recountHeldWork looks, after a person's run over the rooms, at what it left there. It pays nothing. A lot of older work
// waits for a person again, also in a room that no background pass has seen yet. A little is the background pass's to
// finish, unless the person stopped the run (finish false).
func (s *Service) recountHeldWork(ctx context.Context, finish bool, rooms ...string) {
	was := s.heldWork()
	rooms = slices.DeleteFunc(slices.Clone(rooms), func(room string) bool {
		_, known := was[room]
		return !known && !s.blockMeta(room).autoUpdate() // the background pass leaves the room alone: nobody is asked
	})
	if len(rooms) == 0 || !s.Doc().Memory.Embed {
		return
	}
	eng, err := s.MemoryEngine()
	var rep engine.IndexReport
	if err == nil {
		rep, err = eng.IndexRooms(ctx, engine.IndexOptions{Rooms: rooms, DryRun: true, Auto: &engine.AutoLimits{Since: s.autoIndexSince()}}, nil)
	}
	if err != nil {
		s.Log.Warn("memory: could not count the older work again", "err", err)
		return
	}
	s.noteHeldWork(rooms, rep)
	if !finish || rep.Pending == 0 && (rep.Estimate == nil || rep.Estimate.MessageEmbeds == 0) {
		return
	}
	for _, room := range rooms {
		if _, waits := rep.Held[room]; !waits {
			eng.MarkDirty(room)
		}
	}
	s.saveIndexQueue(eng)
}

// historyWaits is the older work that waits for a person now, over how many rooms, and what it costs at most.
func (s *Service) historyWaits() (pieces, rooms int, usd float64) {
	held := s.heldWork()
	if s.practice || !s.Doc().Memory.Embed || len(held) == 0 {
		return 0, 0, 0
	}
	jobs := s.latestJobs()
	for room, h := range held {
		if j, ok := jobs[room]; ok && activeJob(j) || !s.blockMeta(room).autoUpdate() {
			continue // already started, or a room the background pass leaves alone altogether
		}
		pieces, rooms, usd = pieces+h.Leaves+h.Messages, rooms+1, usd+h.USD
	}
	return pieces, rooms, usd
}

// indexFailingAlert is how long the background pass may fail before the operator is told. What fails for a moment (a
// provider that is overloaded) is made up for by the next passes.
const indexFailingAlert = time.Hour

// keepIndexState records how a background pass went, and since when they fail.
func (s *Service) keepIndexState(st scheduleState) {
	if !st.OK && st.Detail["stopped_by"] != "provider_not_configured" { // memory without a key is not set up, not broken
		var was scheduleState
		_, _ = s.kvGet("schedule:index", &was)
		st.FailingSince = cmp.Or(was.FailingSince, st.LastRun)
	}
	_ = s.kvSet("schedule:index", st)
}

// keepEmptyPass records a background pass that looked at no room: it failed before the first one, or there was nothing to
// do. The latter is worth a record only when it ends a failure.
func (s *Service) keepEmptyPass(started time.Time, err error) {
	var last scheduleState
	_, _ = s.kvGet("schedule:index", &last)
	if s.lifeErr() != nil || err == nil && (last.OK || last.LastRun == "") {
		return // the service is closing, or there is nothing to tell
	}
	st := scheduleState{LastRun: started.UTC().Format(time.RFC3339), OK: err == nil, DurationMS: s.Clock.Now().Sub(started).Milliseconds(),
		Detail: map[string]any{"rooms": 0}}
	if err != nil {
		s.Log.Warn("memory: index pass failed", "err", err)
		st.Error = err.Error()
	}
	if last.Detail["width_mixed"] == true {
		st.Detail["width_mixed"] = true // nobody looked again
	}
	s.keepIndexState(st)
}

// indexAttention tells the operator when new conversation does not get into memory search or not all of the old one:
// older work that waits for a person, passes that keep failing, and an amount that is used up. history is false when
// another item already asks for the same run.
func (s *Service) indexAttention(history bool) []attention {
	m := s.Doc().Memory
	if s.practice || !m.Embed {
		return nil
	}
	var att []attention
	var last scheduleState
	_, _ = s.kvGet("schedule:index", &last)
	if n, rooms, usd := s.historyWaits(); history && rooms > 0 {
		key := "memory_history_waits"
		if last.Detail["width_mixed"] == true {
			key = "memory_width_waits" // the old vectors are searched until they are made again, so new conversation is not found
		}
		att = append(att, attention{"warn", key,
			map[string]any{"n": n, "rooms": rooms, "usd": fmtUSD(math.Ceil(usd*100) / 100)}, "/blocks?filter=todo"})
	}
	if h := last.failingFor(); h >= indexFailingAlert {
		att = append(att, attention{"warn", "memory_index_failing", map[string]any{"hours": int(h.Hours())}, "/jobs"})
	}
	if last.Detail["stopped_by"] == "budget" {
		att = append(att, attention{"warn", "memory_day_budget", map[string]any{"budget": fmtUSD(parseUSD(m.IndexBudgetUSD, 1.0))}, "/usage"})
	}
	return att
}
