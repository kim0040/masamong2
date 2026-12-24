package engine

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"masamong/internal/crash"
	"masamong/internal/lang"
	"masamong/internal/memory/search"
	"masamong/internal/memory/store"
	"masamong/internal/providers/openai"
)

// IndexOptions bound one indexing pass.
type IndexOptions struct {
	Rooms     []string // empty = every registered room
	BudgetUSD float64  // stop starting new paid calls once spent (cache hits are free)
	DryRun    bool     // sync leaves and count work, but make no paid calls
	Limit     int      // max leaves to process this pass (0 = all pending)
	// spent is what this preparation already paid before the pass (a batch's applied results): the pass
	// stops starting paid calls once spent plus its own calls reach BudgetUSD. Live passes leave it 0.
	spent float64
	// workset, set by a batch preparation's live remainder, limits the pass to the leaves and messages
	// the preparation selected (in place of Limit), so the remainder does no work the batch did not plan
	workset *BatchWorkset
	// Auto is set on a pass nobody started (auto.go); nil for work a person asked for.
	Auto *AutoLimits
}

// pendingFor is the pass's pending leaves: the workset's, an automatic pass's own part (older, auto.go), or up to Limit.
func (e *Engine) pendingFor(opts IndexOptions, rooms []string, space string, withSummaries bool, leafDims int, older *olderWork) ([]store.PendingLeaf, error) {
	recipe := e.Settings.Recipe.Version()
	if w := opts.workset; w != nil {
		return e.Store.PendingAmong(rooms, space, withSummaries, w.leafSet(), leafDims, recipe)
	}
	if older == nil {
		return e.Store.PendingAtWidth(rooms, space, withSummaries, opts.Limit, leafDims, recipe)
	}
	return readAuto(e.Store, older, func() ([]store.PendingLeaf, error) {
		return e.Store.PendingWhere(rooms, space, withSummaries, leafDims, func(p store.PendingLeaf) bool {
			return older.keep(p.Room, p.EndTime, func(w *work) {
				if p.NeedLeaf {
					w.embed(p)
				}
				w.summary(p)
			})
		}, recipe)
	}, func(p store.PendingLeaf) (string, string) { return p.Room, p.EndTime })
}

// pendingMessagesFor is the pass's pending messages: the workset's when it selected them, an automatic pass's own part
// (older, auto.go), or up to Limit.
func (e *Engine) pendingMessagesFor(opts IndexOptions, rooms []string, space string, older *olderWork) ([]store.PendingMessage, error) {
	recipe := e.Settings.Recipe.Version()
	if w := opts.workset; w != nil && !w.MessagesOpen {
		return e.Store.PendingMessagesAmong(rooms, space, w.messageSet(), recipe)
	}
	if older == nil {
		return e.Store.PendingMessages(rooms, space, opts.Limit, recipe)
	}
	return readAuto(e.Store, older, func() ([]store.PendingMessage, error) {
		return e.Store.PendingMessagesWhere(rooms, space, func(p store.PendingMessage) bool {
			return older.keep(p.Room, p.EndTime, func(w *work) { w.message(p) })
		}, recipe)
	}, func(p store.PendingMessage) (string, string) { return p.Room, p.EndTime })
}

// IndexReport summarizes a pass. No bodies.
type IndexReport struct {
	Rooms          []store.SyncStats `json:"rooms"`
	Pending        int               `json:"pending"`
	LeafVectors    int               `json:"leaf_vectors"`
	FromCache      int               `json:"from_cache"`
	Adapted        int               `json:"adapted,omitempty"` // leaves truncated to a lower dimensionality
	Summaries      int               `json:"summaries"`
	SummaryVectors int               `json:"summary_vectors"`
	SpentUSD       float64           `json:"spent_usd"`
	Estimate       *Estimate         `json:"estimate,omitempty"`
	StoppedBy      string            `json:"stopped_by,omitempty"`
	// FailedRooms could not be resynced (read or write error); the other rooms were still processed.
	FailedRooms map[string]string `json:"failed_rooms,omitempty"`
	// Warnings are rooms that were indexed with a fallback, such as a stored time zone that is not valid.
	Warnings map[string]string `json:"warnings,omitempty"`
	Reload   map[string]int    `json:"reload,omitempty"`
	Elapsed  string            `json:"elapsed"`
	// MessageVectors are the message vectors embedded this pass (memory.message_vectors).
	MessageVectors int `json:"message_vectors,omitempty"`
	// Mode is "batch" for a preparation that sent its work as provider batches (batch.go); empty for a
	// live pass. BatchItems are the leaves and messages sent in batches (leaf vectors, summaries and
	// message vectors each count once), BatchFailed those of them that came back failed, expired or
	// missing and were left to the live remainder, and LiveItems those planned live from the start
	// because the role's host cannot batch them. Counts only.
	Mode        string `json:"mode,omitempty"`
	BatchItems  int    `json:"batch_items,omitempty"`
	BatchFailed int    `json:"batch_failed,omitempty"`
	LiveItems   int    `json:"live_items,omitempty"`
	// BatchWaiting are rooms the pass left alone because their batch is still at the provider (their
	// pending leaves are paid for there); they are indexed once the batch is applied.
	BatchWaiting []string `json:"batch_waiting_rooms,omitempty"`
	// Held is the older work an automatic pass left for a person to start, by room (auto.go).
	Held map[string]HeldWork `json:"held,omitempty"`
	// WidthMixed says that stored leaf vectors have two sizes: only the more common one is searched until the others are
	// made again.
	WidthMixed bool `json:"width_mixed,omitempty"`
}

// Estimate previews a pass before it spends anything. Costs use the models' prices (config or the
// provider's list) with token counts approximated from the text; the provider-reported cost of the
// real run is authoritative. Seconds uses the call latencies measured on earlier runs.
type Estimate struct {
	LeafEmbeds   int     `json:"leaf_embeds"`
	CachedLeaves int     `json:"cached_leaves"`
	Summaries    int     `json:"summaries"`
	EmbedTokens  int     `json:"embed_tokens"`
	EmbedUSD     float64 `json:"embed_usd"`
	SummaryUSD   float64 `json:"summary_usd"`
	TotalUSD     float64 `json:"total_usd"`
	PriceBasis   string  `json:"price_basis"` // prices | fallback (a model's price is unknown)
	Seconds      int     `json:"seconds"`
	Note         string  `json:"note"`
	// MessageEmbeds and MessageTokens are the message vectors a pass would embed and their approximate
	// tokens (memory.message_vectors). They are part of EmbedUSD, TotalUSD and Seconds.
	MessageEmbeds int `json:"message_embeds,omitempty"`
	MessageTokens int `json:"message_tokens,omitempty"`
	// SummaryVectors are leaves whose summary text exists but whose summary vector does not (a new embed
	// space, a cleared cache). summarize embeds each one alone, so they are part of EmbedUSD, TotalUSD and
	// Seconds too; before they were counted nowhere and such a pass was estimated at 0 s and $0.
	SummaryVectors int `json:"summary_vectors,omitempty"`
	// BatchUSD is TotalUSD at batch prices (BatchEstimate): the parts a role's host can batch at its
	// discount, the rest (summary vectors, a host without batches) at the live price. Set only for a
	// batch-mode estimate.
	BatchUSD *float64 `json:"batch_usd,omitempty"`
	// the parts of TotalUSD a batch can carry: leaf and message embeddings (embed role) and summary
	// chats (summary role); BatchEstimate prices them
	leafEmbedUSD, messageEmbedUSD, summaryChatUSD float64
}

// Rates are measured call latencies (exponential moving averages) used for time estimates.
type Rates struct {
	EmbedBatchSec float64 `json:"embed_batch_sec"` // one embeddings call of EmbedBatch documents
	SummarySec    float64 `json:"summary_sec"`     // one summary chat call plus its vector
	Samples       int     `json:"samples"`
}

// DefaultRates are used until a run has been measured.
func DefaultRates() Rates { return Rates{EmbedBatchSec: 1.5, SummarySec: 3.0} }

func (e *Engine) rates() Rates {
	e.rateMu.Lock()
	defer e.rateMu.Unlock()
	r := e.rate
	d := DefaultRates()
	if r.EmbedBatchSec <= 0 {
		r.EmbedBatchSec = d.EmbedBatchSec
	}
	if r.SummarySec <= 0 {
		r.SummarySec = d.SummarySec
	}
	return r
}

// SetRates seeds the measured latencies (the application persists them between starts).
func (e *Engine) SetRates(r Rates) {
	e.rateMu.Lock()
	e.rate = r
	e.rateMu.Unlock()
}

// Rates returns the current measured latencies.
func (e *Engine) Rates() Rates { return e.rates() }

func (e *Engine) observe(embedBatch, summary time.Duration) {
	e.rateMu.Lock()
	defer e.rateMu.Unlock()
	const w = 0.2
	if embedBatch > 0 {
		v := embedBatch.Seconds()
		if e.rate.EmbedBatchSec <= 0 {
			e.rate.EmbedBatchSec = v
		} else {
			e.rate.EmbedBatchSec = (1-w)*e.rate.EmbedBatchSec + w*v
		}
	}
	if summary > 0 {
		v := summary.Seconds()
		if e.rate.SummarySec <= 0 {
			e.rate.SummarySec = v
		} else {
			e.rate.SummarySec = (1-w)*e.rate.SummarySec + w*v
		}
	}
	e.rate.Samples++
}

// approxTokens estimates a tokenizer's count: Hangul runs near 1.4 tokens per syllable (measured
// 2026-10-11 against OpenRouter's billed qwen3 embedding of Korean chat leaves; the earlier 1/1.3 came
// out at about half the bill), kana and Han near one per 1.3 characters, other scripts one per 3.5.
func approxTokens(text string) int {
	hangul, cjk, other := 0, 0, 0
	for _, r := range text {
		switch {
		case r >= 0xAC00 && r <= 0xD7A3:
			hangul++
		case r >= 0x3040 && r <= 0x30FF, r >= 0x4E00 && r <= 0x9FFF:
			cjk++
		default:
			other++
		}
	}
	return int(float64(hangul)*1.4 + float64(cjk)/1.3 + float64(other)/3.5 + 0.5)
}

// Progress is reported during a pass.
type Progress func(phase string, done, total int)

func (e *Engine) rooms(opts IndexOptions) ([]string, error) {
	if len(opts.Rooms) > 0 {
		return opts.Rooms, nil
	}
	rs, err := e.Store.Rooms()
	if err != nil {
		return nil, err
	}
	var out []string
	for _, r := range rs {
		out = append(out, r.Room.Room)
	}
	return out, nil
}

type budget struct {
	mu    sync.Mutex
	limit float64
	spent float64
}

func (b *budget) ok() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.limit <= 0 || b.spent < b.limit
}

func (b *budget) add(v *float64, fallback float64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if v != nil {
		b.spent += *v
	} else {
		b.spent += fallback
	}
}

// warnedRoomZones keeps a bad stored room zone to one log line per room and zone.
var warnedRoomZones sync.Map

// IndexRooms runs one pass: resync leaves of each room, fill vectors from the cache, embed the rest,
// then (if enabled) summarize and embed summaries, and finally reload the in-memory index.
func (e *Engine) IndexRooms(ctx context.Context, opts IndexOptions, progress Progress) (IndexReport, error) {
	e.indexMu.Lock()
	defer e.indexMu.Unlock()
	if e.retired.Load() {
		return IndexReport{}, errRetired
	}
	start := time.Now()
	if progress == nil {
		progress = func(string, int, int) {}
	}
	rep, built := IndexReport{}, false
	defer func() {
		// what a pass stored and did not build an index from, because it only counted or ended early, is found by a later
		// pass with nothing to do as well
		if !built && indexChanged(rep) {
			e.noteStored()
		}
	}()
	rooms, err := e.rooms(opts)
	if err != nil {
		return rep, err
	}
	// checked under indexMu: a batch submitted while this pass waited for the lock holds its room by now
	if rooms, rep.BatchWaiting, err = e.withoutWaitingRooms(rooms); err != nil {
		return rep, err
	}
	if len(rooms) == 0 && len(rep.BatchWaiting) > 0 {
		// every room asked for is held; an empty list must not reach the message query, where it means all
		rep.Elapsed = time.Since(start).Round(time.Millisecond).String()
		return rep, nil
	}
	if rooms, err = e.syncRooms(rooms, &rep, progress); err != nil {
		return rep, err
	}
	if len(rooms) == 0 && len(rep.FailedRooms) > 0 {
		// no room synced: an empty list must not reach the pending queries, where it means every room
		rep.Elapsed = time.Since(start).Round(time.Millisecond).String()
		return rep, nil
	}
	space := e.EmbedSpace()
	if rep.Adapted, err = e.adaptSpace(); err != nil {
		return rep, err
	}
	leafDims, err := e.pendingLeafDims()
	if err != nil {
		return rep, err
	}
	var olderLeaves, olderMessages *olderWork
	paid := opts.spent
	if a := opts.Auto; a != nil {
		olderLeaves = newOlderWork(a.Since, maxOlderLeaves, olderLeavesPerChange)
		olderMessages = newOlderWork(a.Since, maxOlderMessages, 1)
		paid += a.SpentUSD
	}
	pending, err := e.pendingFor(opts, rooms, space, e.Settings.Summaries, leafDims, olderLeaves)
	if err != nil {
		return rep, err
	}
	rep.Pending = len(pending)
	needEmbed, err := e.reuseLeaves(pending, space, leafDims, &rep)
	if err != nil {
		return rep, err
	}
	// message vectors (memory.message_vectors, on unless set to false): the messages of closed leaves that have no vector in the message
	// space yet, or whose vector was made with another speaker label
	var msgNeed []store.PendingMessage
	var msgSpace string // only worked out when the setting is on: a pass without it does no extra work
	if e.Settings.MessageVectors {
		dims, _, err := e.messageVectorState()
		if err != nil {
			return rep, err
		}
		msgSpace = e.messageSpaceAt(dims)
		if msgNeed, err = e.pendingMessagesFor(opts, rooms, msgSpace, olderMessages); err != nil {
			return rep, err
		}
	}
	est := e.estimate(needEmbed, pending, msgNeed)
	rep.Estimate = &est
	rep.Held = e.heldWork(olderLeaves, olderMessages)
	if opts.DryRun {
		rep.Elapsed = time.Since(start).Round(time.Millisecond).String()
		return rep, nil
	}
	if e.LLM == nil || !e.LLM.Configured() {
		if len(needEmbed) > 0 || len(msgNeed) > 0 {
			rep.StoppedBy = "provider_not_configured"
		}
	} else {
		b := &budget{limit: opts.BudgetUSD, spent: paid}
		n, stop := e.embedLeaves(ctx, needEmbed, space, b, progress)
		rep.LeafVectors = n
		if stop != "" {
			rep.StoppedBy = stop
		}
		if (e.Settings.Summaries || opts.Auto != nil) && rep.StoppedBy == "" {
			// Counted again: the provider may have answered with another vector width, and the summaries follow the leaves.
			leafDims, err = e.pendingLeafDims()
			if err != nil {
				return rep, err
			}
			olderLeaves = olderLeaves.afresh()
			pending, err = e.pendingFor(opts, rooms, space, e.Settings.Summaries, leafDims, olderLeaves)
			if err != nil {
				return rep, err
			}
		}
		if e.Settings.Summaries && rep.StoppedBy == "" {
			s, sv, stop := e.summarize(ctx, pending, b, progress)
			rep.Summaries, rep.SummaryVectors = s, sv
			if stop != "" {
				rep.StoppedBy = stop
			}
		}
		if e.Settings.MessageVectors && rep.StoppedBy == "" {
			// Leaf embedding may have established or changed a non-MRL width since the estimate.
			// Refresh both the space and its pending rows before writing any message vectors.
			dims, _, err := e.messageVectorState()
			if err != nil {
				return rep, err
			}
			// Only an indexing pass releases a short-message wait after the stored leaf width changes.
			// Dimension and diagnostic reads leave the wait intact.
			e.messageWidthMu.Lock()
			if dims > 0 && e.messageShortExpected != dims {
				e.messageShortExpected, e.messageShortReturned = 0, 0
			}
			e.messageWidthMu.Unlock()
			if current := e.messageSpaceAt(dims); current != msgSpace {
				msgSpace = current
				olderMessages = olderMessages.afresh()
				if msgSpace != "" {
					msgNeed, err = e.pendingMessagesFor(opts, rooms, msgSpace, olderMessages)
					if err != nil {
						return rep, err
					}
				} else {
					msgNeed = nil
				}
			}
			n, stop := e.embedMessages(ctx, msgNeed, msgSpace, b, progress)
			rep.MessageVectors = n
			if stop != "" {
				rep.StoppedBy = stop
			}
		}
		rep.SpentUSD = b.spent - paid
		rep.Held = e.heldWork(olderLeaves, olderMessages)
	}
	if !e.Models.EmbedTruncatable {
		lo, hi, err := e.Store.LeafVectorWidths(space, e.Settings.Recipe.Version())
		if err != nil {
			return rep, err
		}
		if rep.WidthMixed = lo != hi; rep.WidthMixed && rep.StoppedBy == "" {
			rep.StoppedBy = "leaf_width_mixed"
		}
	}
	// A full rebuild costs time and memory in proportion to the whole history. A pass that embedded nothing and touched
	// no searchable leaf (often the case in a live channel, whose last leaf stays open and grows) skips it: the loaded
	// index is still true. Only the messages after a room's last closed leaf reach it later, with the next rebuild.
	stale, err := e.indexStale(rooms, rep)
	if err != nil {
		return rep, err
	}
	if stale {
		reload, err := e.Reload()
		if err != nil && !errors.Is(err, errRetired) { // the owner is closing
			return rep, err
		}
		rep.Reload, built = reload, true
	}
	rep.Elapsed = time.Since(start).Round(time.Millisecond).String()
	return rep, nil
}

// withoutWaitingRooms leaves out the rooms whose batch is still at the provider (BatchWaitingRooms): a
// live pass over them would pay again for leaves the batch is already paid to embed.
func (e *Engine) withoutWaitingRooms(rooms []string) ([]string, []string, error) {
	held, err := e.BatchWaitingRooms()
	if err != nil || len(held) == 0 {
		return rooms, nil, err
	}
	kept := make([]string, 0, len(rooms))
	var waiting []string
	for _, r := range rooms {
		if held[r] {
			waiting = append(waiting, r)
		} else {
			kept = append(kept, r)
		}
	}
	return kept, waiting, nil
}

// syncRooms resyncs the leaves of each room and returns the rooms that synced; a room that could not be
// read or written is recorded in rep.FailedRooms and left out, so it does not hold the others back.
func (e *Engine) syncRooms(rooms []string, rep *IndexReport, progress Progress) ([]string, error) {
	roomTZ := map[string]*time.Location{}
	roomTZErr := map[string]error{}
	if rs, err := e.Store.Rooms(); err == nil {
		for _, r := range rs {
			if r.NaiveTimezone != "" {
				if loc, err := time.LoadLocation(r.NaiveTimezone); err == nil {
					roomTZ[r.Room.Room] = loc
				} else {
					roomTZErr[r.Room.Room] = err
				}
			}
		}
	}
	var readyRooms []string
	for i, room := range rooms {
		if e.retired.Load() {
			return readyRooms, errRetired
		}
		tz := roomTZ[room]
		if err := roomTZErr[room]; err != nil {
			// the room keeps being indexed: its messages are read in the instance's zone until the stored
			// zone is corrected, and the report says so
			msg := "unknown room timezone, using the instance timezone: " + err.Error()
			if rep.Warnings == nil {
				rep.Warnings = map[string]string{}
			}
			rep.Warnings[room] = msg
			if _, warned := warnedRoomZones.LoadOrStore(room+"|"+err.Error(), true); !warned {
				slog.Warn("memory: "+msg, "room", room)
			}
		}
		if tz == nil {
			tz = e.Settings.NaiveTZ
		}
		st, err := e.syncLeaves(room, tz)
		if err != nil {
			// one room's failure (a dropped connection, a damaged row) must not hold every other room back
			if rep.FailedRooms == nil {
				rep.FailedRooms = map[string]string{}
			}
			rep.FailedRooms[room] = err.Error()
			continue
		}
		rep.Rooms = append(rep.Rooms, st)
		readyRooms = append(readyRooms, room)
		progress("sync", i+1, len(rooms))
	}
	return readyRooms, nil
}

// syncRetries are the waits before a room is cut again whose messages changed meanwhile.
var syncRetries = []time.Duration{50 * time.Millisecond, 150 * time.Millisecond, 400 * time.Millisecond}

// syncLeaves cuts one room, again when somebody spoke there at that moment.
func (e *Engine) syncLeaves(room string, tz *time.Location) (store.SyncStats, error) {
	st, err := e.Store.SyncLeaves(room, e.Settings.Recipe, e.nowT(), tz)
	for _, wait := range syncRetries {
		if !errors.Is(err, store.ErrSourceChanged) {
			break
		}
		time.Sleep(wait)
		st, err = e.Store.SyncLeaves(room, e.Settings.Recipe, e.nowT(), tz)
	}
	return st, err
}

// reuseLeaves is the free reuse pass: a pending leaf whose text is already embedded in this space on
// another leaf (with its summary), or kept in the embedding cache, takes that vector. It returns the
// leaves that still need a paid embedding.
func (e *Engine) reuseLeaves(pending []store.PendingLeaf, space string, leafDims int, rep *IndexReport) ([]store.PendingLeaf, error) {
	var needEmbed []store.PendingLeaf
	take := func(p store.PendingLeaf, vec []byte) error {
		err := e.Store.SaveLeafVector(e.wanted(space), p.LeafID, space, vec, p.Body)
		if err == nil {
			rep.FromCache++ // counted at once: what follows may fail, and the piece has changed
		}
		return tooLateRetired(err)
	}
	for _, p := range pending {
		if !p.NeedLeaf {
			continue
		}
		if l, ok := e.Store.LeafWithBody(p.Body, space, p.LeafID); ok && !p.RefreshLeaf && reusableLeafWidth(l.LeafVec, leafDims) {
			if err := take(p, l.LeafVec); err != nil {
				return needEmbed, err
			}
			if l.Summary != "" && len(l.SummaryVec) == len(l.LeafVec) {
				if err := e.Store.SaveSummary(e.wanted(space), p.LeafID, l.Summary, l.SummaryVec, p.Body); err != nil {
					return needEmbed, tooLateRetired(err)
				}
			}
		} else if v, ok := e.cachedDocument(p.Body); ok && !p.RefreshLeaf && reusableLeafWidth(v, leafDims) {
			if err := take(p, v); err != nil {
				return needEmbed, err
			}
		} else {
			needEmbed = append(needEmbed, p)
		}
	}
	return needEmbed, nil
}

// tooLateRetired says of a refused write why it was refused: the engine was replaced.
func tooLateRetired(err error) error {
	if errors.Is(err, store.ErrTooLate) {
		return errRetired
	}
	return err
}

// pendingLeafDims repairs non-MRL widths against a leaf result, or the most common stored width
// before the first result. Matching leaves remain reusable across restarts.
func (e *Engine) pendingLeafDims() (int, error) {
	if e.Models.EmbedTruncatable {
		return 0, nil
	}
	lo, hi, err := e.Store.LeafVectorWidths(e.EmbedSpace(), e.Settings.Recipe.Version())
	if err != nil {
		return 0, err
	}
	if dims := int(e.leafReturnDims.Load()); dims > 0 {
		return dims, nil
	}
	if lo != hi {
		return e.Store.LeafVectorMode(e.EmbedSpace(), e.Settings.Recipe.Version())
	}
	return 0, nil
}

func reusableLeafWidth(vec []byte, dims int) bool {
	return dims == 0 || len(vec) == 2*dims
}

// LeafWidthRepairRooms finds quiet rooms whose active leaves still need width repair.
func (e *Engine) LeafWidthRepairRooms() ([]string, error) {
	dims, err := e.pendingLeafDims()
	if err != nil || dims == 0 {
		return nil, err
	}
	return e.Store.LeafWidthRepairRooms(e.EmbedSpace(), e.Settings.Recipe.Version(), dims)
}

// EndedTails are the rooms where a conversation ended and nobody has spoken since (store.EndedTails).
func (e *Engine) EndedTails() ([]string, error) {
	return e.Store.EndedTails(e.Settings.Recipe, e.EmbedSpace(), e.Settings.Summaries, e.nowT(), e.Settings.NaiveTZ)
}

// indexStale reports whether the index has to be built again after a pass over the rooms.
func (e *Engine) indexStale(rooms []string, rep IndexReport) (bool, error) {
	ix := e.Index()
	if ix == nil || indexChanged(rep) || e.Settings.MessageVectors && ix.MessageSpace != e.MessageSpace() || !e.current() {
		return true, nil
	}
	// Search leaves out a room where something was edited or deleted after the index was built. The resync after the
	// edit ends that; when it failed, this pass has to.
	revisions, err := e.Store.RoomEvidenceRevisions(rooms, ix.Recipe)
	if err != nil {
		return false, err
	}
	for room, revision := range revisions {
		if revision > ix.RoomRevisions[room] {
			return true, nil
		}
	}
	return false, nil
}

// indexChanged reports whether a pass changed anything the loaded index holds: new vectors or
// summaries, or searchable leaves re-cut or removed (their old vectors are still in the index).
func indexChanged(rep IndexReport) bool {
	if rep.LeafVectors+rep.FromCache+rep.Summaries+rep.SummaryVectors+rep.Adapted+rep.MessageVectors > 0 {
		return true
	}
	for _, st := range rep.Rooms {
		if st.Searchable > 0 || st.RecipeChanged {
			return true
		}
	}
	return false
}

// Fallback prices when a model's price is unknown: qwen3-embedding-8b is $0.01 per million tokens and
// one flash-model summary costs about $0.00012.
const (
	fallbackEmbedPerTok = 0.01 / 1e6
	fallbackSummaryCall = 0.00012
	summaryPromptExtra  = 60 // tokens of the summary instruction around the body
	summaryOutputTokens = 80 // a one-sentence summary
	// summaryMaxTokens is the most a summary may take. The sentences asked for are far shorter; at 120 one in three of a
	// Korean history ended in the middle of a word.
	summaryMaxTokens     = 400
	summaryBodyRuneLimit = 2800
)

func (e *Engine) price(model string) (float64, float64, bool) {
	a := e.LLM
	if model != "" && model == e.Models.Summary {
		a = e.summaryLLM()
	}
	if a == nil || a.Price == nil || model == "" {
		return 0, 0, false
	}
	return a.Price(model)
}

// work counts unfinished leaves and messages for an estimate; it keeps no text.
type work struct {
	leaves, tokens          int // leaves to embed
	sums, sumPrompt, sumVec int // summaries to write, their prompts' tokens, and summaries that only miss their vector
	msgs, msgTokens         int // messages to embed
}

func (w *work) embed(p store.PendingLeaf) {
	w.leaves++
	w.tokens += approxTokens(p.Body)
}

func (w *work) summary(p store.PendingLeaf) {
	if p.NeedSumm {
		w.sums++
		body := []rune(p.Body)
		w.sumPrompt += approxTokens(string(body[:min(summaryBodyRuneLimit, len(body))])) + summaryPromptExtra
	} else if p.NeedSumVec {
		w.sumVec++
	}
}

func (w *work) message(p store.PendingMessage) {
	w.msgs++
	w.msgTokens += approxTokens(p.Text)
}

func (e *Engine) estimate(needEmbed, pending []store.PendingLeaf, msgs []store.PendingMessage) Estimate {
	var w work
	for _, p := range needEmbed {
		w.embed(p)
	}
	if e.Settings.Summaries {
		for _, p := range pending {
			w.summary(p)
		}
	}
	for _, p := range msgs {
		w.message(p)
	}
	est := e.estimateWork(w)
	est.CachedLeaves = len(pending) - len(needEmbed)
	return est
}

func (e *Engine) estimateWork(w work) Estimate {
	est := Estimate{LeafEmbeds: w.leaves, Summaries: w.sums, EmbedTokens: w.tokens,
		MessageEmbeds: w.msgs, MessageTokens: w.msgTokens, SummaryVectors: w.sumVec, PriceBasis: "prices", Note: "estimate; the run records the provider-reported cost"}
	embIn, _, embOK := e.price(e.Models.Embed)
	if !embOK {
		embIn, est.PriceBasis = fallbackEmbedPerTok, "fallback"
	}
	// a summary vector embeds the stored summary, about summaryOutputTokens long
	est.EmbedUSD = float64(w.tokens+w.msgTokens+w.sumVec*summaryOutputTokens) * embIn
	est.leafEmbedUSD, est.messageEmbedUSD = float64(w.tokens)*embIn, float64(w.msgTokens)*embIn
	if w.sums > 0 {
		if in, out, ok := e.price(e.Models.Summary); ok {
			est.SummaryUSD = float64(w.sumPrompt)*in + float64(w.sums*summaryOutputTokens)*out
		} else {
			est.SummaryUSD, est.PriceBasis = float64(w.sums)*fallbackSummaryCall, "fallback"
		}
		est.summaryChatUSD = est.SummaryUSD
		est.SummaryUSD += float64(w.sums*summaryOutputTokens) * embIn // the summary's own vector
	}
	est.TotalUSD = est.EmbedUSD + est.SummaryUSD
	r := e.rates()
	workers := float64(max(1, e.Settings.Workers))
	batches := (w.leaves + e.Settings.EmbedBatch - 1) / e.Settings.EmbedBatch
	msgBatches := (w.msgs + e.Settings.EmbedBatch - 1) / e.Settings.EmbedBatch
	// summary vectors are one embeddings call each (summarize does not batch them)
	secs := math.Ceil(float64(batches)/workers)*r.EmbedBatchSec + math.Ceil(float64(w.sums)/workers)*r.SummarySec +
		math.Ceil(float64(msgBatches)/workers)*r.EmbedBatchSec + math.Ceil(float64(w.sumVec)/workers)*r.EmbedBatchSec
	est.Seconds = int(math.Ceil(secs))
	return est
}

func (e *Engine) embedLeaves(ctx context.Context, items []store.PendingLeaf, space string, b *budget, progress Progress) (int, string) {
	batch := e.Settings.EmbedBatch
	var batches [][]store.PendingLeaf
	for i := 0; i < len(items); i += batch {
		batches = append(batches, items[i:min(len(items), i+batch)])
	}
	var mu sync.Mutex
	var failed, storeFailed, late atomic.Bool
	done, stop := 0, ""
	sem := make(chan struct{}, e.Settings.Workers)
	var wg sync.WaitGroup
	for _, bt := range batches {
		sem <- struct{}{} // first the slot: while the loop waits for it, an earlier batch may fail or use up the amount
		if failed.Load() {
			break
		}
		if !b.ok() {
			stop = "budget"
			break
		}
		if ctx.Err() != nil || e.superseded(space) {
			stop = "cancelled"
			break
		}
		wg.Add(1)
		go func(bt []store.PendingLeaf) {
			defer wg.Done()
			defer func() { <-sem }()
			defer func() {
				if r := recover(); r != nil {
					_ = crash.Error(nil, "memory embedding", r)
					failed.Store(true)
				}
			}()
			texts := leafInputs(bt)
			t0 := time.Now()
			res, err := e.embedDocs(ctx, texts, 0.00002*float64(len(texts)))
			if err != nil {
				failed.Store(true)
				return
			}
			if len(texts) == batch {
				e.observe(time.Since(t0), 0)
			}
			b.add(res.CostUSD, 0.00002*float64(len(texts)))
			e.spend("embed", res.CostUSD, 0.00002*float64(len(texts)))
			// stored on the leaf only: the cache keeps a vector once its leaf moves to another space
			saved := 0
			for i, p := range bt {
				v := e.fitDims(res.Vectors[i])
				e.observeLeafWidth(len(v))
				search.Normalize(v)
				err := e.Store.SaveLeafVector(e.wanted(space), p.LeafID, space, search.EncodeFloat16(v), p.Body)
				if errors.Is(err, store.ErrTooLate) {
					late.Store(true)
					break
				}
				if err != nil {
					storeFailed.Store(true) // the leaf stays pending and is embedded again on a later pass
					continue
				}
				saved++
			}
			mu.Lock()
			done += saved
			progress("embed", done, len(items))
			mu.Unlock()
		}(bt)
	}
	wg.Wait()
	if failed.Load() && stop == "" {
		stop = "provider_error"
	}
	if storeFailed.Load() && stop == "" {
		stop = "store_error"
	}
	if late.Load() && stop == "" {
		stop = "cancelled"
	}
	return done, stop
}

// leafInputs are the embedding inputs of a group of leaves, live (embedLeaves) and in a batch alike:
// each leaf's body as it is.
func leafInputs(bt []store.PendingLeaf) []string {
	texts := make([]string, len(bt))
	for i, p := range bt {
		texts[i] = p.Body
	}
	return texts
}

func (e *Engine) embedDocs(ctx context.Context, texts []string, fallback float64) (openai.EmbedResult, error) {
	if e.LLM == nil {
		return openai.EmbedResult{}, errors.New("memory: embedding provider not configured")
	}
	var last error
	for attempt := 0; attempt < 3; attempt++ {
		began := time.Now()
		res, err := e.LLM.Embed(ctx, e.Models.Embed, texts)
		latency := res.Elapsed
		if latency <= 0 {
			latency = time.Since(began)
		}
		if e.LLM.Configured() && e.Models.Embed != "" && len(texts) > 0 {
			e.recordCall(ctx, CallInfo{Role: "embed", Model: e.Models.Embed, Provider: e.CallProviders.Embed, Latency: latency, PromptTokens: res.PromptTokens},
				res.CostUSD, fallback, err)
		}
		if err == nil {
			return res, nil
		}
		last = err
		select {
		case <-ctx.Done():
			return openai.EmbedResult{}, ctx.Err()
		case <-time.After(time.Duration(attempt+1) * time.Second):
		}
	}
	return openai.EmbedResult{}, last
}

// summaryRunes is the length a stored summary is cut at.
const summaryRunes = 400

func normalizeSummary(text, body string) string {
	s := strings.TrimSpace(strings.ReplaceAll(text, "\n", " "))
	if r := []rune(s); len(r) > summaryRunes {
		s = strings.TrimRight(string(r[:summaryRunes]), " ") + "…"
	}
	if s == "" {
		r := []rune(body)
		s = string(r[:min(180, len(r))])
	}
	return s
}

// summaryRequest is the chat request that summarizes one leaf. The live pass (summarize) and a batch
// (batch.go) send exactly this request, so the prompt bytes and parameters are the same either way.
func (e *Engine) summaryRequest(body string) openai.ChatRequest {
	r := []rune(body)
	temp := 0.1
	return openai.ChatRequest{Model: e.Models.Summary, MaxTokens: summaryMaxTokens, Temperature: &temp,
		Effort: "none", Quick: true, // the adapter's RoleEffort decides whether it thinks (config.Document.ShortNotesLevel)
		Messages: []openai.Message{{Role: "user", Content: lang.Fill(e.Settings.SummaryPrompt, "body", string(r[:min(summaryBodyRuneLimit, len(r))]))}}}
}

// cachedSummaryText is a summary already written for this text by the summary model (kept when its
// leaf was re-cut), so it is not paid for again; a stored fallback (the body's opening) does not count.
func (e *Engine) cachedSummaryText(body string) (string, bool) {
	if v, ok := e.Store.CachedVector(store.CacheKey(e.Models.Summary, "summary-text", body)); ok && string(v) != normalizeSummary("", body) {
		return string(v), true
	}
	return "", false
}

// askSummary has the summary model write one leaf's summary, on b.
func (e *Engine) askSummary(ctx context.Context, body string, b *budget) (openai.ChatResult, error) {
	a := e.summaryLLM()
	if a == nil {
		return openai.ChatResult{}, errors.New("memory: summary provider not configured")
	}
	began := time.Now()
	res, err := a.Chat(ctx, e.summaryRequest(body))
	latency := res.Elapsed
	if latency <= 0 {
		latency = time.Since(began)
	}
	if a.Configured() && e.Models.Summary != "" {
		logged := err
		if err == nil && strings.TrimSpace(res.Content) == "" {
			logged = emptyReply{res.FinishReason}
		}
		e.recordCall(ctx, summaryCall(e.Models.Summary, e.CallProviders.Summary, res, latency), res.CostUSD, fallbackSummaryCall, logged)
	}
	if err != nil && res.CostUSD == nil {
		return res, err
	}
	b.add(res.CostUSD, fallbackSummaryCall) // a failed call that was billed as well
	e.spend("summary", res.CostUSD, fallbackSummaryCall)
	return res, err
}

// summaryVector is the vector of a summary as it is stored: a kept one, or a new one on b.
func (e *Engine) summaryVector(ctx context.Context, summary string, b *budget) ([]byte, error) {
	if v, ok := e.cachedDocument(summary); ok {
		return v, nil
	}
	res, err := e.embedDocs(ctx, []string{summary}, 0.000003)
	if err != nil {
		return nil, err
	}
	b.add(res.CostUSD, 0.000003)
	e.spend("embed", res.CostUSD, 0.000003)
	v := e.fitDims(res.Vectors[0])
	search.Normalize(v)
	return search.EncodeFloat16(v), nil
}

func (e *Engine) summarize(ctx context.Context, items []store.PendingLeaf, b *budget, progress Progress) (int, int, string) {
	space := e.EmbedSpace()
	var todo []store.PendingLeaf
	for _, p := range items {
		if p.NeedSumm || p.NeedSumVec {
			todo = append(todo, p)
		}
	}
	var mu sync.Mutex
	sums, vecs, stop := 0, 0, ""
	// short chit-chat often gets the same summary: embed each distinct text once per pass
	var vecMu sync.Mutex
	var failed, storeFailed, late atomic.Bool
	// a reply without text leaves its leaf unsummarized for the next pass (nothing stands in for it)
	var empties, written atomic.Int64
	summaryVecs := map[string][]byte{}
	sem := make(chan struct{}, e.Settings.Workers)
	var wg sync.WaitGroup
	for i, p := range todo {
		sem <- struct{}{} // first the slot, as in embedLeaves
		if !b.ok() {
			stop = "budget"
			break
		}
		if ctx.Err() != nil || e.superseded(space) {
			stop = "cancelled"
			break
		}
		wg.Add(1)
		go func(i int, p store.PendingLeaf) {
			defer wg.Done()
			defer func() { <-sem }()
			defer crash.Recover(nil, "memory summary")
			t0 := time.Now()
			fresh := false
			defer func() {
				if fresh {
					e.observe(0, time.Since(t0))
				}
			}()
			summary := p.Summary
			if summary == "" {
				if cached, ok := e.cachedSummaryText(p.Body); ok {
					summary = cached
				} else {
					res, err := e.askSummary(ctx, p.Body, b)
					if err != nil {
						failed.Store(true)
						return
					}
					fresh = true
					if strings.TrimSpace(res.Content) == "" {
						empties.Add(1)
						return
					}
					written.Add(1)
					summary = normalizeSummary(res.Content, p.Body)
					_ = e.Store.PutSummaryText(store.CacheKey(e.Models.Summary, "summary-text", p.Body), p.LeafID, p.Body, summary)
				}
				mu.Lock()
				sums++
				mu.Unlock()
			}
			vecMu.Lock()
			vec := summaryVecs[summary]
			vecMu.Unlock()
			if vec == nil {
				var err error
				if vec, err = e.summaryVector(ctx, summary, b); err != nil {
					failed.Store(true)
					if err := e.Store.SaveSummary(e.wanted(space), p.LeafID, summary, nil, p.Body); err != nil && !errors.Is(err, store.ErrTooLate) {
						storeFailed.Store(true)
					}
					return
				}
				vecMu.Lock()
				summaryVecs[summary] = vec
				vecMu.Unlock()
			}
			switch err := e.Store.SaveSummary(e.wanted(space), p.LeafID, summary, vec, p.Body); {
			case errors.Is(err, store.ErrTooLate):
				late.Store(true) // the sentence itself is in the cache for the engine in use
				return
			case err != nil:
				storeFailed.Store(true)
				return
			}
			mu.Lock()
			vecs++
			progress("summaries", vecs, len(todo))
			mu.Unlock()
		}(i, p)
	}
	wg.Wait()
	if (failed.Load() || empties.Load() > 0 && written.Load() == 0) && stop == "" {
		stop = "provider_error" // a model that answers nothing at all is as stuck as one that errors
	}
	if storeFailed.Load() && stop == "" {
		stop = "store_error"
	}
	if late.Load() && stop == "" {
		stop = "cancelled"
	}
	return sums, vecs, stop
}
