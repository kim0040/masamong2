// Package engine is the product memory runtime: it owns the durable store, the loaded search index
// (rebuilt from the store and swapped atomically), query embedding with a cache and hedged requests,
// background indexing (leaf sync → embeddings → summaries) under a budget, imports and live capture.
//
// Model calls go through an OpenAI-compatible adapter (OpenRouter by default). Costs are recorded per
// call in memory_spend. Message bodies are never logged.
package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"masamong/internal/lang"
	"masamong/internal/memory/corpus"
	"masamong/internal/memory/leaves"
	"masamong/internal/memory/retrieval"
	"masamong/internal/memory/search"
	"masamong/internal/memory/store"
	"masamong/internal/providers/openai"
)

// Models are the model IDs per role.
type Models struct {
	Embed            string
	EmbedDims        int  // 0 = model default; smaller keeps the first dims (MRL)
	EmbedTruncatable bool // the model is listed as Matryoshka/MRL and may be cut safely
	// EmbedKeepsMessageWidth: an MRL model listed late (openai.EmbedKeepsMessageWidth), whose message
	// vectors an install may already hold at its leaf width; that width stays (keptMessageWidth)
	EmbedKeepsMessageWidth bool
	Rerank                 string
	Summary                string
	Response               string
	Planner                string
}

// Settings are the runtime knobs (config.yaml `memory`).
type Settings struct {
	Search           search.Config
	Recipe           leaves.Recipe
	Summaries        bool
	Languages        []string       // corpus languages (lang packs); first is primary. Empty = lang.Default
	BotNames         []string       // the bot's own names: never person targets
	QueryInstruction string         // "" = the primary language pack's instruction
	SummaryPrompt    string         // "" = the primary language pack's prompt ({body})
	RefTZ            *time.Location // request clock zone (day boundaries)
	NaiveTZ          *time.Location // declared zone of naive (Kakao) times; nil = undeclared
	HedgeAfter       time.Duration
	EmbedBatch       int
	Workers          int
	// MessageVectors turns on the message-level index (memory.message_vectors): each message of a closed
	// leaf is embedded on its own, and search may use those vectors as one more candidate source
	// (search.Config Retrieval.MessageDense). The product turns it on unless memory.message_vectors is false;
	// off changes nothing.
	MessageVectors bool
	// MessageDims overrides the message-vector width for measurements only (tools/evaluation/memory_dims
	// -msgdims): it is no config setting and the product never sets it. 0 keeps the rule in messageDims.
	MessageDims int
	// ResidentRoomsForMeasurement is an independent runner knob only. nil keeps
	// the product's full residency; non-nil empty selects no rooms. Identity stays global.
	ResidentRoomsForMeasurement []string
}

// Engine is safe for concurrent use.
type Engine struct {
	Store *store.Store
	// LLM embeds (the embed role's provider). RerankLLM and SummaryLLM are the rerank and summary
	// roles' providers when those differ from it; nil means LLM serves that role too.
	LLM        *openai.Adapter
	RerankLLM  *openai.Adapter
	SummaryLLM *openai.Adapter
	Models     Models
	Settings   Settings
	// CallProviders names the configured provider for each memory model role. OnCall is optional and
	// receives one body-free record for each provider request; cache hits never reach it.
	CallProviders CallProviders
	OnCall        func(ctx context.Context, c CallInfo)
	// EmbedBatcher and SummaryBatcher replace the embed and summary roles' batch API (batch.go) when set
	// (tests); nil uses the role's adapter.
	EmbedBatcher, SummaryBatcher BatchClient
	// ResolveBatcher returns the batch client of the provider a submitted batch went to (by its config id,
	// address and family), for its polls, results, cancel and cleanup; nil uses the role's current client
	// when it is still that provider
	ResolveBatcher BatchResolver
	// Now is the engine's clock for stored times and time references (nil = wall clock). Durations and
	// real waits still measure the wall clock.
	Now func() time.Time

	idx      atomic.Pointer[search.Index]
	loadedAt atomic.Int64
	// loaded is closed once the engine has its first index (indexThere): a search right after a start waits on it
	loaded     chan struct{}
	loadedOnce sync.Once
	reloadMu   sync.Mutex
	indexMu    sync.Mutex
	// Observed fitted width repairs non-MRL leaves without changing their space names.
	leafReturnDims                             atomic.Int64
	messageWidthMu                             sync.Mutex
	messageShortExpected, messageShortReturned int
	// keptMessageDims is the message width an installation already stored for an MRL model under another
	// rule (keptMessageWidth), once read: 0 none; keptMessageRead marks it read (under messageWidthMu)
	keptMessageDims int
	keptMessageRead bool
	queries         queryCache // query embeddings in memory and under way
	storing         sync.Map   // the messages being stored right now, by their IDs (EditWaiting)
	dirtyRoom       sync.Map
	// OnDirty, when set, is called once when a captured message queues a room that was not waiting
	// yet, so the queue can outlive the process (set it before the engine is shared).
	OnDirty func(room string)
	rateMu  sync.Mutex
	rate    Rates
	// lastReload is how long the latest full index build took (it grows with stored history).
	lastReload atomic.Int64
	// lastReused is how many leaves that build copied from the previous index instead of reading them
	lastReused atomic.Int64
	// lastRead is the part of lastReload spent reading the database and filling the vector matrices
	// (the rest builds the full-text indexes and lookups)
	lastRead atomic.Int64
	// retired is set when a newer engine replaced this one (a config change): a rebuild still running
	// here must not install an index nobody will ever close.
	retired atomic.Bool
	// handover guards the change to the next engine (replace.go): next, builtWith (what the loaded index was built from),
	// changes and indexed, and against it the publishing of an index and the queueing of rooms
	handover  sync.Mutex
	next      *Engine
	builtWith *inputs
	// changes counts what was stored for an index to hold, and indexed is that count when the build of the loaded index
	// began. While they differ, a build that should have followed failed or was not started (Refresh).
	changes, indexed int64
	// stopping is set when the owner shuts down (StopReload): a rebuild stops at its next stage
	stopping atomic.Bool
	// adapted is set once stored vectors of a larger dimensionality were moved to this space
	adaptMu sync.Mutex
	adapted bool
	// revised holds the latest changed revision per room. It survives reloads:
	// an in-flight search can still hold an older index after the swap.
	revised sync.Map
	// OnRevised, when set, is called with the rooms whose stored messages an edit or deletion changed,
	// so the caller can resync them soon (Resync); set it before the engine is shared.
	OnRevised func(rooms []string)
	closers   *indexClosers
	// lastMeasure is what the latest rebuild sampled at its stage boundaries (see ReloadMeasurement).
	lastMeasure atomic.Pointer[ReloadMeasurement]
	// OnReloadMeasurement, when set, receives a copy of every rebuild's stage-boundary samples as it
	// ends. nil (the product default) only keeps the latest one for ResidencyMeasurement; set it before
	// the engine is shared. It runs on the rebuilding goroutine: keep it short.
	OnReloadMeasurement func(ReloadMeasurement)
}

// New builds an engine. llm may be nil (offline): search then needs vectors provided by the caller.
func New(st *store.Store, llm *openai.Adapter, m Models, s Settings) *Engine {
	if len(s.Languages) == 0 {
		s.Languages = []string{lang.Default}
	}
	primary := lang.For(s.Languages...)
	if s.QueryInstruction == "" {
		s.QueryInstruction = primary.Memory.QueryInstruction
	}
	if s.SummaryPrompt == "" {
		s.SummaryPrompt = primary.Memory.SummaryPrompt
	}
	if s.Search.Language == nil {
		merged := lang.MergeSearch(s.Languages, s.BotNames)
		s.Search.Language = &merged
	}
	if s.Recipe.Size == 0 {
		s.Recipe = leaves.DefaultRecipe()
	}
	if s.EmbedBatch <= 0 {
		s.EmbedBatch = 32
	}
	if s.Workers <= 0 {
		s.Workers = 8
	}
	if s.HedgeAfter == 0 {
		s.HedgeAfter = 800 * time.Millisecond
	}
	return &Engine{Store: st, LLM: llm, Models: m, Settings: s, closers: &indexClosers{timers: map[*time.Timer]func(){}},
		loaded: make(chan struct{})}
}

// nowT is the engine's current time for stored and behavioural timestamps; durations use time.Since.
func (e *Engine) nowT() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

// EmbedSpace identifies vectors that are comparable (model + dims + normalization).
func (e *Engine) EmbedSpace() string {
	return fmt.Sprintf("%s:%d:l2", e.Models.Embed, e.Models.EmbedDims)
}

// SpaceModel is the embedding model of a space ("model:dims:l2"; model names may hold colons).
func SpaceModel(space string) string {
	m, _, _ := splitSpace(space)
	return m
}

func splitSpace(space string) (model string, dims int, ok bool) {
	rest, found := strings.CutSuffix(space, ":l2")
	if !found {
		return space, 0, false
	}
	i := strings.LastIndexByte(rest, ':')
	if i < 0 {
		return rest, 0, false
	}
	d, err := strconv.Atoi(rest[i+1:])
	if err != nil {
		return rest, 0, false
	}
	return rest[:i], d, true
}

// adaptSpace runs once per engine, before its first load or index pass: when models.embed.dimensions
// went down, leaves stored for a larger dimensionality of the same model (or its native size) are
// truncated to this one instead of being embedded again.
func (e *Engine) adaptSpace() (int, error) {
	e.adaptMu.Lock()
	defer e.adaptMu.Unlock()
	dims := e.Models.EmbedDims
	if e.adapted || dims <= 0 || e.retired.Load() {
		return 0, nil
	}
	spaces, err := e.Store.Spaces()
	if err != nil {
		return 0, err
	}
	target := e.EmbedSpace()
	moved := 0
	for _, sp := range spaces {
		m, d, ok := splitSpace(sp)
		if !ok || m != e.Models.Embed || sp == target || (d != 0 && d < dims) {
			continue
		}
		n, err := e.Store.ShrinkSpace(sp, target, func(raw []byte) []byte { return shrinkVector(raw, dims) })
		moved += n
		if err != nil {
			return moved, err
		}
	}
	e.adapted = true
	return moved, nil
}

// shrinkVector keeps the first dims components of a float16 vector and re-normalizes it.
func shrinkVector(raw []byte, dims int) []byte {
	if len(raw)/2 <= dims {
		return raw
	}
	v := search.DecodeFloat16(raw[:2*dims], nil)
	search.Normalize(v)
	return search.EncodeFloat16(v)
}

// cachedDocument returns a stored embedding of text for this space: one kept when its leaf moved to
// another space, or (from earlier versions, keyed by model only) one fitted to this dimensionality.
func (e *Engine) cachedDocument(text string) ([]byte, bool) {
	if v, ok := e.Store.CachedVector(store.CacheKey(e.EmbedSpace(), "document", text)); ok {
		return v, true
	}
	v, ok := e.Store.CachedVector(store.CacheKey(e.Models.Embed, "document", text))
	if !ok {
		return nil, false
	}
	dims := e.Models.EmbedDims
	switch {
	case dims <= 0 || len(v) == 2*dims:
		return v, true
	case len(v) > 2*dims:
		return shrinkVector(v, dims), true
	}
	return nil, false
}

// Index returns the currently loaded index (nil before the first successful Reload).
func (e *Engine) Index() *search.Index { return e.idx.Load() }

// LastReloadRead is how long the latest build spent reading the database and filling the vector
// matrices; the rest of LastReload builds the full-text indexes and lookups in memory.
func (e *Engine) LastReloadRead() time.Duration { return time.Duration(e.lastRead.Load()) }

// LastReused is how many leaves the latest build reused from the index it replaced.
func (e *Engine) LastReused() int { return int(e.lastReused.Load()) }

// LoadedAt is when the current index was built.
func (e *Engine) LoadedAt() time.Time { return time.Unix(0, e.loadedAt.Load()) }

// closeDelay is how long a replaced index stays open for searches that already hold it.
var closeDelay = time.Minute

// closeLater closes a replaced index's lexical databases after searches that already hold it have
// finished. It keeps only the closer, not the index: the vectors are freed as soon as those searches
// end, so two full indexes are not held for the whole delay.
type indexClosers struct {
	mu     sync.Mutex
	timers map[*time.Timer]func()
	closed bool
}

func (e *Engine) closeLater(ix *search.Index) {
	c, closeFn := e.closers, ix.Closer()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		closeFn()
		return
	}
	var timer *time.Timer
	timer = time.AfterFunc(closeDelay, func() { c.mu.Lock(); defer c.mu.Unlock(); closeFn(); delete(c.timers, timer) })
	c.timers[timer] = closeFn
}

// Close releases the current and retired lexical databases after the owner has stopped its work.
func (e *Engine) Close() {
	e.retired.Store(true)
	e.indexMu.Lock()
	defer e.indexMu.Unlock()
	e.reloadMu.Lock()
	defer e.reloadMu.Unlock()
	c := e.closers
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	for timer, closeFn := range c.timers {
		timer.Stop()
		closeFn()
		delete(c.timers, timer)
	}
	if ix := e.idx.Swap(nil); ix != nil {
		ix.Close()
	}
}

// loadMessages returns every message of the rooms in room order (as Store.Messages does). Messages are
// reused only while the durable room revision and message count match the loaded snapshot.
func (e *Engine) loadMessages(rooms []store.RoomStats) ([]corpus.Message, map[string]string, error) {
	sigs := make(map[string]string, len(rooms))
	var have map[string][]corpus.Message
	prev := e.idx.Load()
	if prev != nil && prev.RoomSigs != nil {
		have = prev.RoomMessages()
	}
	var names, changed []string
	isChanged := map[string]bool{}
	total, changedTotal := 0, 0
	for _, r := range rooms {
		sig := fmt.Sprintf("%d|%d", r.Messages, r.Revision)
		sigs[r.Room.Room] = sig
		names = append(names, r.Room.Room)
		total += r.Messages
		if prev == nil || prev.RoomSigs[r.Room.Room] != sig || len(have[r.Room.Room]) != r.Messages {
			changed = append(changed, r.Room.Room)
			changedTotal += r.Messages
			isChanged[r.Room.Room] = true
		}
	}
	fresh := map[string][]corpus.Message{}
	if len(changed) > 0 {
		msgs, err := e.Store.LoadMessages(changed, changedTotal)
		if err != nil {
			return nil, nil, err
		}
		if prev != nil {
			// most messages of a changed room are as they were: their texts are held once
			for i, was := range samePlaces(prev.Messages, msgs) {
				if was >= 0 && prev.Messages[was] == msgs[i] {
					msgs[i] = prev.Messages[was]
				}
			}
		}
		// A cold load already has the complete ordered history. Return it directly
		// instead of making one more full-size copy merely to join changed rooms.
		if len(changed) == len(rooms) {
			return msgs, sigs, nil
		}
		for lo := 0; lo < len(msgs); {
			hi := lo + 1
			for hi < len(msgs) && msgs[hi].Room == msgs[lo].Room {
				hi++
			}
			fresh[msgs[lo].Room] = msgs[lo:hi]
			lo = hi
		}
	}
	sort.Strings(names) // Store.Messages orders rooms by name
	out := make([]corpus.Message, 0, total)
	for _, room := range names {
		if m, ok := fresh[room]; ok {
			out = append(out, m...)
		} else if !isChanged[room] {
			out = append(out, have[room]...)
		}
	}
	return out, sigs, nil
}

// EnsureLoaded builds the index if none is loaded. Callers that arrive while a build is running wait
// for it and reuse the result instead of each rebuilding the whole index.
func (e *Engine) EnsureLoaded() error {
	if e.idx.Load() != nil {
		return nil
	}
	err := e.firstLoad()
	if next := e.successor(); next != nil && errors.Is(err, errRetired) {
		return next.EnsureLoaded()
	}
	return err
}

func (e *Engine) firstLoad() error {
	e.reloadMu.Lock()
	defer e.reloadMu.Unlock()
	if e.idx.Load() != nil {
		return nil
	}
	_, err := e.reload()
	return err
}

// indexThere wakes the searches that wait for the engine's first index (AwaitIndex).
func (e *Engine) indexThere() {
	e.loadedOnce.Do(func() {
		if e.loaded != nil {
			close(e.loaded)
		}
	})
}

// AwaitIndex is the loaded index. While the first one is still being built it waits for it as long as ctx
// lasts, at most limit (0 = not at all), and gives nil when there is none by then. It starts no build.
func (e *Engine) AwaitIndex(ctx context.Context, limit time.Duration) *search.Index {
	if ix := e.Index(); ix != nil || limit <= 0 {
		return ix
	}
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-e.loaded:
	case <-timer.C:
	case <-ctx.Done():
	}
	return e.Index()
}

// Reload rebuilds the in-memory index from every room's embedded leaves and swaps it in. An engine that was replaced
// meanwhile has the one in use now rebuilt: what the caller stored must be found there. A build that fails is made up for
// by the next Refresh.
func (e *Engine) Reload() (map[string]int, error) {
	e.noteStored()
	return e.Refresh()
}

// Refresh builds the index again unless the loaded one is what a build would give now: made with e's settings, and from
// all that was stored. Callers that arrive while a build is running wait for it.
func (e *Engine) Refresh() (info map[string]int, err error) {
	if next := e.successor(); next != nil {
		return next.Refresh()
	}
	e.reloadMu.Lock()
	if !e.current() {
		info, err = e.reload()
	}
	e.reloadMu.Unlock()
	if next := e.successor(); next != nil && errors.Is(err, errRetired) {
		return next.Refresh()
	}
	return info, err
}

// LastReload is how long the latest index build took (0 before the first).
func (e *Engine) LastReload() time.Duration { return time.Duration(e.lastReload.Load()) }

func (e *Engine) reload() (map[string]int, error) {
	if e.reloadStopped("start") {
		return nil, errRetired // this build would be thrown away
	}
	rec := &reloadRecorder{started: time.Now()}
	info, err := e.reloadSampled(rec)
	switch {
	case errors.Is(err, errRetired):
		e.finishMeasurement(rec, ReloadDiscarded)
	case err != nil:
		e.finishMeasurement(rec, ReloadFailed)
	default:
		e.finishMeasurement(rec, ReloadPublished)
	}
	return info, err
}

// reloadSampled is the rebuild; rec takes a memory sample at each stage boundary.
func (e *Engine) reloadSampled(rec *reloadRecorder) (map[string]int, error) {
	started := time.Now()
	defer func() { e.lastReload.Store(int64(time.Since(started))) }()
	seen := e.stored()
	if _, err := e.adaptSpace(); err != nil {
		return nil, err
	}
	rooms, err := e.Store.Rooms()
	if err != nil {
		return nil, err
	}
	var names []string
	for _, r := range rooms {
		names = append(names, r.Room.Room)
		if r.Messages > 0 && r.ActiveRecipe != e.Settings.Recipe.Version() {
			// Upgraded mixed indexes and changed recipes need a recut even
			// when no new message arrives in an otherwise idle room.
			e.queueRoom(r.Room.Room)
		}
	}
	loadRooms := rooms
	if e.Settings.ResidentRoomsForMeasurement != nil {
		selected := map[string]bool{}
		for _, room := range e.Settings.ResidentRoomsForMeasurement {
			selected[room] = true
		}
		loadRooms = nil
		for _, room := range rooms {
			if selected[room.Room.Room] {
				loadRooms = append(loadRooms, room)
			}
		}
	}
	msgs, roomSigs, err := e.loadMessages(loadRooms)
	if err != nil {
		return nil, err
	}
	if e.reloadStopped("messages") {
		return nil, errRetired
	}
	space := e.EmbedSpace()
	var identityStarted time.Time
	if e.Settings.ResidentRoomsForMeasurement != nil {
		identityStarted = time.Now()
	}
	place := newLeafPlacer(msgs, e.idx.Load())
	var stored []store.LeafMeta // kept only for the measurement, which places the leaves twice
	take := place.add
	if e.Settings.ResidentRoomsForMeasurement != nil {
		take = func(l store.LeafMeta) { stored = append(stored, l) }
	}
	if err := e.Store.ScanLeafMeta(names, space, e.Settings.Recipe.Version(), take); err != nil {
		return nil, err
	}
	out, dims := place.leaves()
	var identity *search.IdentityInputs
	identityPrepare, identityRows := 0, 0
	if e.Settings.ResidentRoomsForMeasurement != nil {
		globalMsgs, err := e.Store.LoadIdentityInputs(names)
		if err != nil {
			return nil, err
		}
		global := newLeafPlacer(globalMsgs, nil)
		for _, sl := range stored {
			global.add(sl)
		}
		var globalPlaced []placedLeaf
		globalPlaced, dims = global.leaves()
		var eligible []leaves.Leaf
		for _, p := range globalPlaced {
			if p.vecLen == 2*dims {
				eligible = append(eligible, p.l)
			}
		}
		identity = search.NewIdentityInputs(globalMsgs, eligible)
		identityRows = len(globalMsgs)
		identityPrepare = int(time.Since(identityStarted).Microseconds())
		want := map[string]bool{}
		for _, room := range e.Settings.ResidentRoomsForMeasurement {
			want[room] = true
		}
		var resident []store.RoomStats
		names = nil
		for _, room := range rooms {
			if want[room.Room.Room] {
				resident = append(resident, room)
				names = append(names, room.Room.Room)
			}
		}
		rooms = resident
		for _, sl := range stored {
			if want[sl.Room] {
				place.add(sl)
			}
		}
		out, _ = place.leaves()
	}
	stale := place.stale
	if dims > 0 && !e.Models.EmbedTruncatable {
		// Share the uniform-width resolver with messages. While mixed, leaf search retains
		// its historical first-Start width and messages wait for leaf repair.
		uniform, err := e.Store.LeafVectorDims(space, e.Settings.Recipe.Version())
		if err != nil {
			return nil, err
		}
		if uniform > 0 {
			dims = uniform
		}
	}
	wantSum := func(p placedLeaf) bool { return e.Settings.Summaries && p.sum != "" && p.svLen == 2*dims }

	// Rows of leaves the loaded index already holds, unchanged, are shared with it; only new or changed
	// leaves' vectors are read from the database.
	prev := e.idx.Load()
	if prev != nil && (prev.Space != space || prev.Stamps == nil || prev.LeafVecs.Dims != dims) {
		prev = nil
	}
	reusable := func(p placedLeaf) (leafOK, sumOK bool) {
		if prev == nil || prev.Stamps[p.l.DocID] != p.stamp {
			return false, false
		}
		_, _, leafOK = prev.QuantizedLeaf(p.l.DocID)
		_, _, sumOK = prev.QuantizedSummary(p.l.DocID)
		return leafOK, sumOK
	}

	var lv []leaves.Leaf
	var leafM, sumM search.Matrix
	var sums []search.Summary
	// The matrices are the bulk of the index. They hold int8 rows (4096 dims: 4 KB per leaf and per
	// summary instead of 16 KB as float32), sized up front so append never reserves twice that.
	if len(out) > 0 {
		lv = make([]leaves.Leaf, 0, len(out))
		leafM = search.NewSharedQuantized(dims, len(out))
		withSum := 0
		for _, p := range out {
			if wantSum(p) {
				withSum++
			}
		}
		if withSum > 0 {
			sums = make([]search.Summary, 0, withSum)
			sumM = search.NewSharedQuantized(dims, withSum)
		}
	}
	var scratch []float32 // decoded once, quantized into the matrix: no per-leaf garbage during a rebuild
	decode := func(raw []byte) []float32 {
		if n := len(raw) / 2; cap(scratch) < n {
			scratch = make([]float32, n)
		}
		return search.DecodeFloat16(raw, scratch[:len(raw)/2])
	}
	stamps := make(map[string]uint64, len(out))
	reused, fetchPeak := 0, 0
	// A cold build needs every row, so stream the table once instead of seeking
	// each leaf's BLOB by its random hash ID. Only quantized final rows survive a
	// batch; sorting/placement below still defines precisely the old search order.
	var coldRows map[string][2]search.QuantizedRow
	if prev == nil && len(out) > 0 {
		wanted := make(map[string]bool, len(out))
		for _, p := range out {
			if p.vecLen == 2*dims {
				wanted[p.l.DocID] = wantSum(p)
			}
		}
		coldRows = make(map[string][2]search.QuantizedRow, len(wanted))
		err := e.Store.ScanLeafVectorBatches(names, space, e.Settings.Recipe.Version(), func(batch []store.StoredLeaf) error {
			if e.reloadStopped("vectors") {
				return errRetired
			}
			fetchPeak = max(fetchPeak, len(batch))
			var raw [][]byte
			var ids []string
			var channels []int
			for _, v := range batch {
				summary, ok := wanted[v.LeafID]
				if !ok {
					continue
				}
				for ch, blob := range [2][]byte{v.LeafVec, v.SummaryVec} {
					if len(blob) == 2*dims && (ch == 0 || summary) {
						raw = append(raw, blob)
						ids = append(ids, v.LeafID)
						channels = append(channels, ch)
					}
				}
			}
			for i, row := range search.QuantizeFloat16Rows(raw) {
				pair := coldRows[ids[i]]
				pair[channels[i]] = row
				coldRows[ids[i]] = pair
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	// Keep float16 blobs for at most one batch, including the first load. Reading all blobs into
	// one map before quantizing doubled the vector footprint even when there was no old index.
	for lo := 0; lo < len(out); lo += 500 {
		if e.reloadStopped("vectors") {
			return nil, errRetired
		}
		batch := out[lo:min(len(out), lo+500)]
		var fetch []string
		for _, p := range batch {
			leafOK, sumOK := reusable(p)
			if coldRows == nil && p.vecLen == 2*dims && (!leafOK || (wantSum(p) && !sumOK)) {
				fetch = append(fetch, p.l.DocID)
			}
		}
		fetchPeak = max(fetchPeak, len(fetch))
		fetched, err := e.Store.LeafVectors(fetch)
		if err != nil {
			return nil, err
		}
		for _, p := range batch {
			id := p.l.DocID
			leafOK, sumOK := reusable(p)
			vecs := fetched[id]
			switch {
			case p.vecLen != 2*dims:
				stale++
				continue
			case leafOK:
				q, sc, _ := prev.QuantizedLeaf(id)
				leafM.ShareRowQ(q, sc)
				reused++
			case coldRows != nil && len(coldRows[id][0].Q) == dims:
				row := coldRows[id][0]
				leafM.ShareRowQ(row.Q, row.Scale)
			case len(vecs[0]) == 2*dims:
				leafM.AppendQuantized(decode(vecs[0]))
			default:
				stale++ // changed since the metadata was read; the next rebuild picks it up
				continue
			}
			lv = append(lv, p.l)
			stamps[id] = p.stamp
			// a summary vector from another space (another dimensionality) is left out, never mixed in
			if sumM.Dims > 0 && wantSum(p) {
				if sumOK {
					q, sc, _ := prev.QuantizedSummary(id)
					sumM.ShareRowQ(q, sc)
					sums = append(sums, search.Summary{DocID: id, Text: p.sum})
				} else if coldRows != nil && len(coldRows[id][1].Q) == dims {
					row := coldRows[id][1]
					sumM.ShareRowQ(row.Q, row.Scale)
					sums = append(sums, search.Summary{DocID: id, Text: p.sum})
				} else if len(vecs[1]) == 2*dims {
					sumM.AppendQuantized(decode(vecs[1]))
					sums = append(sums, search.Summary{DocID: id, Text: p.sum})
				}
			}
		}
	}
	// WHY release before Build: matrices now own/share the immutable rows; the
	// cold lookup map must not stay live across FTS and message-vector allocation.
	streamedLeafVectors := len(coldRows)
	coldRows = nil
	e.lastReused.Store(int64(reused))
	e.lastRead.Store(int64(time.Since(started)))
	rec.sample(StageRead)
	if e.reloadStopped("read") {
		return nil, errRetired
	}
	cfg := e.Settings.Search
	cfg.SummaryEnabled = e.Settings.Summaries && len(sums) > 0
	if !cfg.SummaryEnabled {
		sums, sumM = nil, search.Matrix{}
	}
	var ix *search.Index
	if identity == nil {
		ix, err = search.Build(cfg, msgs, lv, leafM, sums, sumM)
	} else {
		ix, err = search.BuildWithIdentity(cfg, msgs, lv, leafM, sums, sumM, identity)
	}
	if err != nil {
		return nil, err
	}
	ix.Warm()
	rec.sample(StageBuild)
	if e.reloadStopped("build") {
		ix.Close() // in-memory databases: closed, not dropped
		return nil, errRetired
	}
	info := map[string]int{"rooms": len(names), "messages": len(msgs), "leaves": len(lv), "summaries": len(sums), "stale": stale, "vector_fetch_peak": fetchPeak, "leaf_vectors_streamed": streamedLeafVectors}
	if identity != nil {
		info["identity_prepare_us"], info["identity_input_rows"] = identityPrepare, identityRows
	}
	if e.Settings.MessageVectors {
		loaded, err := e.loadMessageVectors(names, lv, msgs, place.at, e.idx.Load())
		if err == nil && loaded.matrix.Rows() > 0 {
			err = ix.SetMessageVectors(loaded.matrix, loaded.rowOf, loaded.leafOf)
		}
		if err != nil {
			ix.Close()
			return nil, err
		}
		ix.MessageSpace, ix.MessageRows = e.MessageSpace(), loaded.rows
		info["message_vectors"], info["message_stale"] = loaded.matrix.Rows(), loaded.stale
		info["message_vectors_reused"], info["message_vectors_read"] = loaded.reused, loaded.read
		info["message_vectors_streamed"] = loaded.streamed
		rec.sample(StageMessageVectors)
	}
	ix.Space, ix.Stamps, ix.RoomSigs = space, stamps, roomSigs
	ix.Recipe = e.Settings.Recipe.Version()
	ix.RoomRevisions = make(map[string]int64, len(rooms))
	for _, r := range rooms {
		ix.RoomRevisions[r.Room.Room] = r.Revision
	}
	if !e.publish(ix, seen) {
		// each index holds in-memory SQLite databases (a goroutine and memory each), so an unused one is closed
		ix.Close()
		return nil, errRetired
	}
	rec.sample(StagePublish)
	return info, nil
}

// ---------------------------------------------------------------------------
// Query embedding: memory LRU → DB cache → provider (hedged)
// ---------------------------------------------------------------------------

func (e *Engine) queryInput(text string) string {
	if strings.Contains(strings.ToLower(e.Models.Embed), "qwen3-embedding") {
		return "Instruct: " + e.Settings.QueryInstruction + "\nQuery: " + strings.TrimSpace(text)
	}
	return text
}

func (e *Engine) spend(kind string, cost *float64, fallback float64) {
	v := fallback
	if cost != nil {
		v = *cost
	}
	_ = e.Store.AddSpend(kind, v, 1)
}

// hedgedEmbed sends one request and, if it has not answered within HedgeAfter, a duplicate; the first
// success wins (provider latency varies 0.5–20s for the same input; a duplicate costs ~nothing).
func (e *Engine) hedgedEmbed(ctx context.Context, input string) ([]float32, error) {
	ctx, cancel := context.WithCancel(ctx)
	called := e.LLM != nil && e.LLM.Configured() && e.Models.Embed != ""
	var calls sync.WaitGroup
	defer func() { cancel(); calls.Wait() }()
	type res struct {
		v   []float32
		err error
	}
	ch := make(chan res, 2)
	call := func() {
		defer calls.Done()
		began := time.Now()
		r, err := e.LLM.Embed(ctx, e.Models.Embed, []string{input})
		latency := r.Elapsed
		if latency <= 0 {
			latency = time.Since(began)
		}
		if called {
			e.recordCall(ctx, CallInfo{Role: "embed", Model: e.Models.Embed, Provider: e.CallProviders.Embed, Latency: latency, PromptTokens: r.PromptTokens},
				r.CostUSD, 0.00001, err)
		}
		if err == nil {
			e.spend("embed", r.CostUSD, 0.00001)
			ch <- res{v: r.Vectors[0]}
			return
		}
		ch <- res{err: err}
	}
	calls.Add(1)
	go call()
	pending := 1
	timer := time.NewTimer(e.Settings.HedgeAfter)
	defer timer.Stop()
	var lastErr error
	for pending > 0 {
		select {
		case <-timer.C:
			calls.Add(1)
			go call()
			pending++
		case r := <-ch:
			pending--
			if r.err == nil {
				return e.fitDims(r.v), nil
			}
			lastErr = r.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return nil, lastErr
}

func (e *Engine) fitDims(v []float32) []float32 {
	if d := e.Models.EmbedDims; d > 0 && len(v) > d {
		v = v[:d]
	}
	return v
}

// ---------------------------------------------------------------------------
// Search
// ---------------------------------------------------------------------------

// rerankLLM and summaryLLM are the adapters of those roles.
func (e *Engine) rerankLLM() *openai.Adapter {
	if e.RerankLLM != nil {
		return e.RerankLLM
	}
	return e.LLM
}

func (e *Engine) summaryLLM() *openai.Adapter {
	if e.SummaryLLM != nil {
		return e.SummaryLLM
	}
	return e.LLM
}

// queryEmbedder embeds the queries of one search. They share the time until until (zero = no limit): the
// limit is this caller's own, so an embedding it shares with others (queryFlight) goes on for them.
type queryEmbedder struct {
	e     *Engine
	until time.Time
}

func (q queryEmbedder) EmbedQuery(ctx context.Context, text string) ([]float32, error) {
	if !q.until.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, q.until)
		defer cancel()
	}
	return q.e.EmbedQuery(ctx, text)
}

type reranker struct {
	e      *Engine
	within time.Duration // of all the looks of a search together, from the first one on; 0 = no limit
	until  time.Time
	booked bool // a look of this search is in the month's spending
}

// book adds what a look cost to the month's spending. The calls there are searches that asked the rerank model, since
// that is what the Lab's price of a search divides by: a second look adds its cost to the same one.
func (r *reranker) book(cost *float64, fallback float64) {
	usd, calls := fallback, 1
	if cost != nil {
		usd = *cost
	}
	if r.booked {
		calls = 0
	}
	r.booked = true
	_ = r.e.Store.AddSpend("rerank", usd, calls)
}

// Available is false where the rerank role's provider has no rerank endpoint (OpenAI, Gemini): search
// then ranks by fusion instead of failing a call per question.
func (r *reranker) Available(remaining float64) bool {
	return RerankUsable(r.e.rerankLLM(), r.e.Models.Rerank)
}

// RerankUsable is shared by runtime availability and configuration recommendations.
func RerankUsable(a *openai.Adapter, model string) bool {
	return a != nil && a.Configured() && a.CanRerank() && model != ""
}

func (r *reranker) Rerank(ctx context.Context, q string, docs []string, topN int) (search.RerankResult, error) {
	a := r.e.rerankLLM()
	called := a != nil && a.Configured() && a.CanRerank() && r.e.Models.Rerank != "" && strings.TrimSpace(q) != "" && len(docs) > 0 && topN >= 1 && topN <= len(docs)
	if a == nil {
		return search.RerankResult{}, errors.New("memory: rerank provider not configured")
	}
	began := time.Now()
	if r.within > 0 {
		if r.until.IsZero() {
			r.until = began.Add(r.within)
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, r.until)
		defer cancel()
	}
	res, err := a.Rerank(ctx, r.e.Models.Rerank, q, docs, topN)
	if called {
		latency := res.Elapsed
		if latency <= 0 {
			latency = time.Since(began)
		}
		r.e.recordCall(ctx, CallInfo{Role: "rerank", Model: r.e.Models.Rerank, Provider: r.e.CallProviders.Rerank, Latency: latency, PromptTokens: res.TotalTokens},
			res.CostUSD, 0.0005, err)
	}
	cost := 0.0
	if res.CostUSD != nil {
		cost = *res.CostUSD
	}
	if err != nil {
		if res.CostUSD != nil {
			// a rerank in parts whose later part failed: the parts that answered were billed
			r.book(res.CostUSD, 0)
		}
		return search.RerankResult{CostUSD: cost, Latency: time.Since(began)}, err
	}
	r.book(res.CostUSD, 0.0005)
	model := res.Model
	if model == "" {
		model = r.e.Models.Rerank
	}
	return search.RerankResult{Indices: res.Indices, Scores: res.Scores, Model: model, CostUSD: cost, Latency: res.Elapsed}, nil
}

// SearchRequest is one memory search from a channel.
type SearchRequest struct {
	Query        string
	Intent       search.Intent
	Rooms        []string // scope: the channel's room plus attached blocks
	Ranking      retrieval.RankingMode
	TopK         int
	RemainingUSD float64
	Now          time.Time
	Exclude      []string // leaf ids an operator excluded (memory.review)
	Limits       Limits
}

// Limits bound what one search waits for, so that a service that hangs or an index still being built does
// not hold up a reply. Embed and Rerank at zero set no limit of their own: the search waits as long as its
// ctx lasts (the provider client gives up after minutes).
type Limits struct {
	Index  time.Duration // the first index after a start; zero = not at all, the search fails with ErrNotReady
	Embed  time.Duration // the embeddings of the search's queries, together
	Rerank time.Duration // the reranker; past it the hits keep the fusion order
}

// ErrNotReady means no index is loaded yet, or an edit or a deletion in the scope is not applied yet.
var ErrNotReady = errors.New("memory: index not loaded")

// StateUnavailable is the state of a search whose hits were all left out because their rooms changed after
// the index was built: the memory is there, but it cannot be shown until the index holds the change.
const StateUnavailable retrieval.State = "memory_unavailable"

// Search embeds q0 and runs the retriever inside the scope.
func (e *Engine) Search(ctx context.Context, req SearchRequest) (search.Result, error) {
	if !store.AwaitChanges(ctx, e.Store.DB, store.ChangeWait, func(a store.Affected) bool { return a.Rooms(req.Rooms...) }) {
		return search.Result{}, ErrNotReady
	}

	ix := e.AwaitIndex(ctx, req.Limits.Index)
	if ix == nil || ix.Recipe != e.Settings.Recipe.Version() {
		if err := ctx.Err(); err != nil {
			return search.Result{}, err // given up while it waited for the index
		}
		return search.Result{}, ErrNotReady
	}
	emb := queryEmbedder{e: e}
	if req.Limits.Embed > 0 {
		emb.until = time.Now().Add(req.Limits.Embed)
	}
	vec, err := emb.EmbedQuery(ctx, req.Query)
	if err != nil {
		return search.Result{}, err
	}
	nowT := req.Now
	if nowT.IsZero() {
		nowT = e.nowT()
	}
	tz := e.Settings.RefTZ
	if tz == nil {
		tz = time.UTC
	}
	ref := &search.TimeReference{Mode: "live", Now: search.Moment{T: nowT.In(tz), Aware: true}, TZ: tz, NaiveTZ: e.Settings.NaiveTZ, Source: "request"}
	res, err := ix.Retrieve(ctx, search.Request{
		Query: req.Query, QueryVector: vec, Intent: req.Intent, Ranking: req.Ranking, Scope: search.Scope{Rooms: req.Rooms, Exclude: setOf(req.Exclude)},
		TopK: req.TopK, RemainingUSD: req.RemainingUSD, TimeReference: ref,
	}, emb, &reranker{e: e, within: req.Limits.Rerank})
	if err == nil {
		// Recheck the durable revisions after model calls. This also covers
		// direct store mutations and the interval before OnRevised is delivered.
		rooms := map[string]bool{}
		for _, h := range res.Hits {
			rooms[h.Room] = true
		}
		var names []string
		for room := range rooms {
			names = append(names, room)
		}
		revisions, checkErr := e.Store.RoomEvidenceRevisions(names, ix.Recipe)
		if checkErr != nil {
			return search.Result{}, checkErr
		}
		found := len(res.Hits)
		out := res.Hits[:0]
		for _, h := range res.Hits {
			if revision, ok := revisions[h.Room]; ok && revision <= ix.RoomRevisions[h.Room] {
				out = append(out, h)
			}
		}
		res.Hits = e.dropRevised(out, ix)
		noteRevised(&res, found-len(res.Hits))
	}
	return res, err
}

// noteRevised records in the trace how many hits a search left out because their rooms changed, and when
// nothing is left says so in the state: it was computed while the hits were there, and "candidates" without
// a hit gives the answer an empty memory block and no word about it.
func noteRevised(res *search.Result, dropped int) {
	if dropped <= 0 {
		return
	}
	if res.Trace == nil {
		res.Trace = map[string]any{}
	}
	res.Trace["dropped_revised"] = dropped
	if len(res.Hits) == 0 {
		res.State = StateUnavailable
		// not the reason of an empty scope: that one makes the caller search again, for the same nothing
		res.Trace["abstain_reason"] = "revised"
	}
}

// dropRevised suppresses rooms changed after the search's snapshot and renumbers
// the rest. Guards remain so searches holding a retired snapshot stay protected.
func (e *Engine) dropRevised(hits []search.Hit, snapshot ...*search.Index) []search.Hit {
	ix := e.Index()
	if len(snapshot) > 0 {
		ix = snapshot[0]
	}
	out := hits[:0]
	for _, h := range hits {
		revision, changed := e.revised.Load(h.Room)
		if !changed || (ix != nil && ix.RoomRevisions[h.Room] >= revision.(int64)) {
			h.Rank = len(out) + 1
			out = append(out, h)
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// Imports and live capture
// ---------------------------------------------------------------------------

// ImportRaw loads a masamong-raw-observation/v1 file (rooms nil = all rooms in the file).
func (e *Engine) ImportRaw(path string, rooms map[string]bool, merge map[string]string) (store.InsertResult, error) {
	return e.ImportRawContext(context.Background(), path, rooms, merge)
}

func (e *Engine) ImportRawContext(ctx context.Context, path string, rooms map[string]bool, merge map[string]string) (store.InsertResult, error) {
	if err := corpus.ValidateMerge(merge); err != nil {
		return store.InsertResult{}, err
	}
	var total store.InsertResult
	var batch []corpus.Observation
	batchBytes := 0
	flush := func() error {
		r, err := e.Store.InsertObservationsContext(ctx, batch, merge)
		total.Seen += r.Seen
		total.Inserted += r.Inserted
		total.Duplicate += r.Duplicate
		total.Skipped += r.Skipped
		batch = batch[:0]
		batchBytes = 0
		return err
	}
	err := corpus.ReadRawCorpusContext(ctx, path, rooms, func(o corpus.Observation) error {
		batch = append(batch, o)
		batchBytes += observationBytes(o)
		if len(batch) >= 256 || batchBytes >= 2<<20 {
			return flush()
		}
		return nil
	})
	if err != nil {
		return total, err
	}
	return total, flush()
}

// ImportKakaoCSV loads one KakaoTalk CSV export as one room. tz declares the room's naive zone.
// exportLocale is the KakaoTalk client language of the export ("" = corpus.DefaultMarkerLocale).
func (e *Engine) ImportKakaoCSV(path, collection, room, label, tz, exportLocale string) (store.InsertResult, error) {
	return e.ImportKakaoCSVContext(context.Background(), path, collection, room, label, tz, exportLocale)
}

// Completed batches remain committed on failure/cancellation. Reimporting the same bytes skips
// their stable observation IDs and resumes; the active batch is atomic and never counted on rollback.
func (e *Engine) ImportKakaoCSVContext(ctx context.Context, path, collection, room, label, tz, exportLocale string) (store.InsertResult, error) {
	if exportLocale == "" {
		exportLocale = corpus.DefaultMarkerLocale
	}
	if !strings.HasPrefix(room, "kakao:") {
		room = "kakao:" + room
	}
	var total store.InsertResult
	batch := make([]corpus.Observation, 0, 256)
	batchBytes := 0
	flush := func() error {
		if len(batch) == 0 {
			return ctx.Err()
		}
		r, err := e.Store.InsertObservationsContext(ctx, batch, nil)
		total.Seen += r.Seen
		total.Inserted += r.Inserted
		total.Duplicate += r.Duplicate
		total.Skipped += r.Skipped
		batch = batch[:0]
		batchBytes = 0
		if err != nil {
			return err
		}
		return e.Store.DB.WithWriterContext(ctx, func(tx *sql.Tx) error {
			return e.Store.UpsertRoom(tx, store.Room{Room: room, Collection: collection, Platform: "kakao", Label: label, NaiveTimezone: tz})
		})
	}
	_, _, err := corpus.ReadKakaoCSVContext(ctx, path, collection, room, exportLocale, func(o corpus.Observation) error {
		batch = append(batch, o)
		batchBytes += observationBytes(o)
		if len(batch) >= 256 || batchBytes >= 2<<20 {
			return flush()
		}
		return nil
	})
	if err != nil {
		return total, err
	}
	return total, flush()
}

func observationBytes(o corpus.Observation) int {
	return len(o.ObservationID) + len(o.Platform) + len(o.Collection) + len(o.SourceRoom) + len(o.NativeMessageID) +
		len(o.ActorLabel) + len(o.ActorAccount) + len(o.Content) + len(o.ParsedTime)
}

// LiveMessage is one message captured from the gateway.
type LiveMessage struct {
	GuildID, ChannelID, MessageID string
	AuthorID, AuthorName          string
	Content                       string
	At                            time.Time
	Bot                           bool
	// EditedAt is the author's last edit this copy has the words of, by Discord's clock; zero when there is none, or when
	// that is not known.
	EditedAt time.Time
}

// RoomKey is the Discord room key (discord:{guild}:{channel}; DMs use guild "0").
func RoomKey(guildID, channelID string) string {
	if guildID == "" {
		guildID = "0"
	}
	return "discord:" + guildID + ":" + channelID
}

// Capture stores one live message (idempotent by message ID) and marks the room for a leaf resync.
func (e *Engine) Capture(m LiveMessage) (bool, error) {
	return e.CaptureContext(context.Background(), m)
}

func (e *Engine) CaptureContext(ctx context.Context, m LiveMessage) (bool, error) {
	e.storing.Store(m.MessageID, m)
	defer e.storing.Delete(m.MessageID) // by then it is stored, refused or in the queue
	stored, err := e.capture(ctx, m)
	if err != nil {
		// The durable fallback must not depend on the failed/cancelled database transaction.
		if _, queueErr := e.Store.DB.EnqueueEvent("capture", m); queueErr != nil {
			return false, errors.Join(err, queueErr)
		}
	}
	return stored, err
}

func (e *Engine) capture(ctx context.Context, m LiveMessage) (bool, error) {
	room := RoomKey(m.GuildID, m.ChannelID)
	o := corpus.Observation{
		ObservationID: corpus.DiscordLiveObservationID(room, m.MessageID), Platform: "discord", Collection: "discord",
		SourceRoom: room, NativeMessageID: m.MessageID, ActorLabel: m.AuthorName, ActorAccount: m.AuthorID,
		Content: m.Content, ParsedTime: isoAware(m.At),
		RecordKind: corpus.Classify(m.Content, m.Bot, ""),
	}
	if !m.EditedAt.IsZero() {
		o.EditedAt = m.EditedAt.UTC().Format(time.RFC3339Nano)
	}
	res, err := e.Store.InsertObservationsContext(ctx, []corpus.Observation{o}, nil)
	if err != nil {
		return false, err
	}
	if res.Inserted > 0 {
		e.queueRoom(room)
	}
	return res.Inserted > 0, nil
}

// RetryCaptures replays immutable events after a lock or crash. Insertion is idempotent by message ID
// and checks consent and deletion tombstones in the same writer transaction.
func (e *Engine) RetryCaptures(ctx context.Context) error {
	events, err := e.Store.DB.PendingEvents("capture")
	if err != nil {
		return err
	}
	for _, event := range events {
		var message LiveMessage
		if err := json.Unmarshal(event.Payload, &message); err != nil {
			return err
		}
		if err := e.Store.DB.ApplyEvent(ctx, "capture", event.ID, func() error {
			_, err := e.capture(ctx, message)
			return err
		}); err != nil {
			return err
		}
	}
	return nil
}

// EditWaiting gives the words of an edit to a message that is not stored yet but on its way: it is being stored right now,
// or waits in the queue for its next try (RetryCaptures). The edit's tombstone refuses that copy for its old words, so the
// message is queued once more with the new ones. Call it before the tombstone is written: then none is refused without the
// other one waiting. Whichever of the two is stored, the edit itself comes after it and is applied to it.
func (e *Engine) EditWaiting(messageID, content string, at time.Time) error {
	if strings.TrimSpace(content) == "" {
		return nil // as good as deleted
	}
	var m LiveMessage
	if v, ok := e.storing.Load(messageID); ok {
		m = v.(LiveMessage)
	} else if e.Store.DB.HasPendingEvents("capture") {
		events, err := e.Store.DB.WaitingEvents("capture")
		if err != nil {
			return err
		}
		for _, event := range events {
			var w LiveMessage
			if json.Unmarshal(event.Payload, &w) == nil && w.MessageID == messageID {
				m = w
			}
		}
	}
	if m.MessageID == "" || !m.EditedAt.Before(at) {
		return nil
	}
	m.Content, m.EditedAt = content, at
	_, err := e.Store.DB.EnqueueEvent("capture", m)
	return err
}

// Edit applies an author's edit of a captured Discord message: the stored text and the chat turn that
// quoted it change, the old text leaves search at once and the room is resynced (OnRevised). It
// reports whether anything stored changed.
func (e *Engine) Edit(messageID, content string, at time.Time) (bool, error) {
	return e.EditContext(context.Background(), messageID, content, at)
}

func (e *Engine) EditContext(ctx context.Context, messageID, content string, at time.Time) (bool, error) {
	rev, ok, err := e.Store.EditMessageContext(ctx, "discord", messageID, content, at.UTC().Format(time.RFC3339Nano))
	if err != nil || !ok {
		return false, err
	}
	e.revisedChanged([]store.Revision{rev})
	return true, nil
}

// Delete applies the deletion of captured Discord messages: their text is removed (a tombstone keeps
// an archive import from restoring it), they leave search at once and their rooms are resynced.
func (e *Engine) Delete(messageIDs []string, at time.Time) (int, error) {
	return e.DeleteContext(context.Background(), messageIDs, at)
}

func (e *Engine) DeleteContext(ctx context.Context, messageIDs []string, at time.Time) (int, error) {
	revs, err := e.Store.DeleteMessagesContext(ctx, "discord", messageIDs, at.UTC().Format(time.RFC3339Nano))
	if len(revs) > 0 {
		e.revisedChanged(revs)
	}
	return len(revs), err
}

// DeleteAccount removes every stored message of a Discord account from memory (consent withdrawn).
func (e *Engine) DeleteAccount(accountID string, at time.Time) (int, error) {
	revs, err := e.Store.DeleteAccountMessages("discord", accountID, at.UTC().Format(time.RFC3339Nano))
	if len(revs) > 0 {
		e.revisedChanged(revs)
	}
	return len(revs), err
}

func (e *Engine) DeleteObservations(ctx context.Context, ids []string, at time.Time) (int, error) {
	revs, err := e.Store.DeleteObservationsContext(ctx, ids, at.UTC().Format(time.RFC3339Nano))
	if len(revs) > 0 {
		e.revisedChanged(revs)
	}
	return len(revs), err
}

func (e *Engine) revisedChanged(revs []store.Revision) {
	rooms := map[string]bool{}
	e.noteRevised(revs)
	for _, r := range revs {
		rooms[r.Room] = true
	}
	names := make([]string, 0, len(rooms))
	for r := range rooms {
		names = append(names, r)
		// the next index pass re-embeds the leaf that held the message
		e.queueRoom(r)
	}
	sort.Strings(names)
	if e.OnRevised != nil {
		e.OnRevised(names)
	}
}

// noteRevised remembers the changed rooms for the searches of this engine and of the one that replaced it.
func (e *Engine) noteRevised(revs []store.Revision) {
	e.handover.Lock()
	next := e.next
	for _, r := range revs {
		// callbacks can arrive out of order after their writer commits
		if was, ok := e.revised.Load(r.Room); !ok || was.(int64) < r.RoomRevision {
			e.revised.Store(r.Room, r.RoomRevision)
		}
	}
	e.handover.Unlock()
	if next != nil {
		next.noteRevised(revs)
	}
}

// ResyncError names the rooms a Resync could not bring up to date. The others are.
type ResyncError struct {
	Rooms []string
	Err   error
}

func (e *ResyncError) Error() string {
	return fmt.Sprintf("%d room(s) could not be resynced: %v", len(e.Rooms), e.Err)
}
func (e *ResyncError) Unwrap() error { return e.Err }

// Resync re-cuts the rooms' leaves from their stored messages and brings the loaded index up to date, without
// any model call: a leaf whose text changed loses its vectors (the next index pass embeds it again) and
// leaves the index until then. It is how an edit or deletion reaches search. A room that cannot be re-cut holds back
// no other, and search shows it again as well: the edit itself took the text and the vector of the leaf it touched, so
// only that leaf is missing until the room is cut.
func (e *Engine) Resync(rooms []string) error {
	err := e.resync(rooms)
	if !errors.Is(err, errRetired) {
		return err
	}
	if next := e.successor(); next != nil {
		return next.Resync(rooms)
	}
	return nil // the owner is closing
}

func (e *Engine) resync(rooms []string) error {
	var rep IndexReport
	e.indexMu.Lock()
	if e.retired.Load() {
		e.indexMu.Unlock()
		return errRetired
	}
	_, err := e.syncRooms(rooms, &rep, func(string, int, int) {})
	e.indexMu.Unlock()
	if errors.Is(err, errRetired) {
		return err
	}
	if e.Index() != nil {
		stale, err := e.indexStale(rooms, rep)
		if err == nil && stale {
			_, err = e.Reload()
		}
		if errors.Is(err, errRetired) {
			return err
		}
		if err != nil {
			e.MarkDirty(rooms...)
			return &ResyncError{Rooms: rooms, Err: err}
		}
	}
	if len(rep.FailedRooms) > 0 {
		failed := slices.Sorted(maps.Keys(rep.FailedRooms))
		e.MarkDirty(failed...)
		return &ResyncError{Rooms: failed, Err: errors.New(rep.FailedRooms[failed[0]])}
	}
	return nil
}

// MarkDirty queues rooms for the next resync again (a pass that failed or stopped early, or rooms a
// previous process left waiting). It does not call OnDirty: the caller owns that bookkeeping.
func (e *Engine) MarkDirty(rooms ...string) {
	for _, r := range rooms {
		e.queue(r)
	}
}

func (e *Engine) queueRoom(room string) {
	if e.queue(room) && e.OnDirty != nil {
		e.OnDirty(room)
	}
}

// queue puts a room on the list of the engine in use, and says whether it was not there yet.
func (e *Engine) queue(room string) bool {
	e.handover.Lock()
	next, queued := e.next, true
	if next == nil {
		_, queued = e.dirtyRoom.LoadOrStore(room, true)
	}
	e.handover.Unlock()
	if next != nil {
		return next.queue(room)
	}
	return !queued
}

// QueuedRooms lists rooms waiting for a resync without taking them.
func (e *Engine) QueuedRooms() []string {
	if next := e.successor(); next != nil {
		return next.QueuedRooms()
	}
	var out []string
	e.dirtyRoom.Range(func(k, _ any) bool {
		out = append(out, k.(string))
		return true
	})
	sort.Strings(out)
	return out
}

// DirtyRooms returns and clears rooms with new captured messages.
func (e *Engine) DirtyRooms() []string {
	if rooms, err := e.Store.PendingSyncRooms(); err == nil {
		e.MarkDirty(rooms...)
	}
	var out []string
	e.dirtyRoom.Range(func(k, _ any) bool {
		out = append(out, k.(string))
		e.dirtyRoom.Delete(k)
		return true
	})
	sort.Strings(out)
	return out
}

// isoAware renders like Python datetime.isoformat() for a UTC time (the raw corpus format).
func isoAware(t time.Time) string {
	t = t.UTC()
	if t.Nanosecond()/1000 != 0 {
		return t.Format("2006-01-02T15:04:05.000000+00:00")
	}
	return t.Format("2006-01-02T15:04:05+00:00")
}

func setOf(ids []string) search.Set {
	if len(ids) == 0 {
		return nil
	}
	out := search.Set{}
	for _, id := range ids {
		out[id] = struct{}{}
	}
	return out
}
