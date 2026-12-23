package application

import (
	"context"
	"maps"
	"math"
	"slices"
	"time"

	"masamong/internal/memory/engine"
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
)

// autoIndexSince parts older work from new for a background pass.
func (s *Service) autoIndexSince() time.Time {
	return s.Clock.Now().Add(-max(autoIndexFresh, s.Doc().Memory.Backfill()+autoIndexMargin))
}

// autoIndexOptions are the bounds of one background pass. The amount already spent comes from the call ledger, so a
// restart does not start a new amount (a kill in the middle of a pass loses at most memoryLedgerCheckpointAge of it).
func (s *Service) autoIndexOptions(rooms []string) (engine.IndexOptions, error) {
	opts := engine.IndexOptions{Rooms: rooms, BudgetUSD: parseUSD(s.Doc().Memory.IndexBudgetUSD, 1.0),
		Auto: &engine.AutoLimits{Since: s.autoIndexSince()}}
	if opts.BudgetUSD <= 0 {
		return opts, nil
	}
	since := s.Clock.Now().Add(-autoIndexPeriod).UTC().Format(time.RFC3339)
	err := s.Store.Reader().QueryRow(`SELECT COALESCE(SUM(cost_usd),0) FROM llm_calls WHERE created_at>=? AND substr(job_id,1,?)=?`,
		since, len(autoIndexJob), autoIndexJob).Scan(&opts.Auto.SpentUSD)
	return opts, err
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

// recountHeldWork looks again at the rooms with waiting work after a person's run (no rooms = every room). It pays nothing.
func (s *Service) recountHeldWork(ctx context.Context, rooms ...string) {
	var again []string
	for room := range s.heldWork() {
		if len(rooms) == 0 || slices.Contains(rooms, room) {
			again = append(again, room)
		}
	}
	if len(again) == 0 {
		return
	}
	eng, err := s.MemoryEngine()
	var rep engine.IndexReport
	if err == nil {
		rep, err = eng.IndexRooms(ctx, engine.IndexOptions{Rooms: again, DryRun: true, Auto: &engine.AutoLimits{Since: s.autoIndexSince()}}, nil)
	}
	if err != nil {
		s.Log.Warn("memory: could not count the older work again", "err", err)
		return
	}
	s.noteHeldWork(again, rep)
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

// indexAttention tells the operator when the background pass left work: older work that waits for a person, and an
// amount that is used up. history is false when another item already asks for the same run.
func (s *Service) indexAttention(history bool) []attention {
	m := s.Doc().Memory
	if s.practice || !m.Embed {
		return nil
	}
	var att []attention
	if n, rooms, usd := s.historyWaits(); history && rooms > 0 {
		att = append(att, attention{"warn", "memory_history_waits",
			map[string]any{"n": n, "rooms": rooms, "usd": fmtUSD(math.Ceil(usd*100) / 100)}, "/blocks?filter=todo"})
	}
	var last scheduleState
	if ok, _ := s.kvGet("schedule:index", &last); ok && last.Detail["stopped_by"] == "budget" {
		att = append(att, attention{"warn", "memory_day_budget", map[string]any{"budget": fmtUSD(parseUSD(m.IndexBudgetUSD, 1.0))}, "/usage"})
	}
	return att
}
