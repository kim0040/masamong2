package engine

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"masamong/internal/crash"
	"masamong/internal/memory/corpus"
	"masamong/internal/memory/leaves"
	"masamong/internal/memory/search"
	"masamong/internal/memory/store"
)

// Message vectors (settings memory.message_vectors) are a second, optional index over single messages.
// They are cut to at most defaultMaxMessageDims dimensions for MRL models — Matryoshka truncation and a new L2 normalisation,
// the way fitDims shrinks any embedding — and kept as int8 rows with one scale each, in the database and in
// memory alike, so a 512-dimensional message costs about 0.5 KB of vector data. Non-MRL models keep their
// installation's leaf vector width. They live in
// their own embedding space ("model:dims:l2" with the message dimensionality) next to the leaf space, and
// in their own table only: the table is keyed by message and text hash, so it needs no embedding cache.

const (
	defaultMaxMessageDims  = 512
	maxMeasuredMessageDims = 1024
)

var errColdMessageDims = errors.New("memory: cold vector dimensions require canonical scan")

// messageDims is the dimensionality message vectors are kept at: for MRL models, a set leaf width up to
// 512, else 512; for other models, the actual leaf width (0 while no leaf has established it). A measurement override
// (Settings.MessageDims) comes first and may request 1..1024 dimensions.
func (e *Engine) messageDims() int {
	d, _, _ := e.messageVectorState()
	return d
}

// messageVectorState is the checked resolver used by indexing and loading. Public dimension helpers
// keep their existing signatures, but database errors must never turn an indexing pass into success.
func (e *Engine) messageVectorState() (int, string, error) {
	if d := e.Settings.MessageDims; d > 0 && d <= maxMeasuredMessageDims {
		return d, "", nil
	}
	if !e.Models.EmbedTruncatable {
		dims := e.Models.EmbedDims
		// Read metadata before the loaded index: a leaf rebuild can establish a new width while the
		// previous snapshot is still serving searches. Never infer the width from old message rows.
		if e.Store != nil {
			lo, hi, err := e.Store.LeafVectorWidths(e.EmbedSpace(), e.Settings.Recipe.Version())
			if err != nil {
				return 0, "", err
			}
			if lo != hi {
				return 0, "leaf_width_mixed", nil
			}
			if lo > 0 {
				dims = lo // stored width wins even when the provider returned less than explicit dims
			}
		} else if ix := e.Index(); ix != nil && ix.Space == e.EmbedSpace() {
			dims = ix.LeafVecs.Dims
		}
		e.messageWidthMu.Lock()
		expected, returned := e.messageShortExpected, e.messageShortReturned
		e.messageWidthMu.Unlock()
		if expected > 0 && expected == dims {
			return 0, fmt.Sprintf("provider_width_short:%d/%d", returned, expected), nil
		}
		if dims <= 0 {
			return 0, "leaf_width_unknown", nil
		}
		return dims, "", nil
	}
	if d := e.Models.EmbedDims; d > 0 && d <= defaultMaxMessageDims {
		return d, "", nil
	}
	if e.Models.EmbedKeepsMessageWidth {
		kept, err := e.keptMessageWidth()
		if err != nil {
			return 0, "", err
		}
		if kept > 0 {
			return kept, "", nil
		}
	}
	return defaultMaxMessageDims, "", nil
}

// keptMessageWidth is the width message vectors of an MRL model listed late (Models.EmbedKeepsMessageWidth,
// gemini-embedding-2 since 2026-11) already have in an installation that made them under the rule for a
// model not listed, when no vector of the model is in the default space yet: 0 otherwise. Those messages
// were embedded at the leaf width; moving them to 512 would start a new space, leave the old rows
// unsearched and pay to embed every message again. The kept width is the one most rows have, above 512
// (a narrower one comes only from explicit dimensions, which win above) and at most the leaf width set
// now (a narrower leaf width cannot serve wider message vectors). Other MRL models keep the decided move
// to 512 (MSG-512). Read once per engine: the engine is built again when the embedding settings change.
func (e *Engine) keptMessageWidth() (int, error) {
	e.messageWidthMu.Lock()
	defer e.messageWidthMu.Unlock()
	if e.keptMessageRead {
		return e.keptMessageDims, nil
	}
	if e.Store == nil {
		return 0, nil
	}
	spaces, err := e.Store.MessageVectorSpaces()
	if err != nil {
		return 0, err
	}
	best, most := 0, 0
	for space, n := range spaces {
		model, d, ok := splitSpace(space)
		if !ok || model != e.Models.Embed {
			continue
		}
		if d == defaultMaxMessageDims {
			best, most = 0, -1 // the default space is in use: it stays
			break
		}
		if lw := e.Models.EmbedDims; lw > 0 && d > lw {
			continue
		}
		if d > defaultMaxMessageDims && (n > most || n == most && d > best) {
			best, most = d, n
		}
	}
	e.keptMessageDims, e.keptMessageRead = max(best, 0), true
	return e.keptMessageDims, nil
}

// MessageVectorWaitReason explains why messages are not embedded; it contains only widths and codes.
func (e *Engine) MessageVectorWaitReason() (string, error) {
	_, reason, err := e.messageVectorState()
	return reason, err
}

func (e *Engine) observeLeafWidth(dims int) {
	if e.Models.EmbedTruncatable || dims <= 0 {
		return
	}
	e.leafReturnDims.Store(int64(dims))
}

// MessageVectorDims reports the message width. Zero means no leaf has established the width yet.
func (e *Engine) MessageVectorDims() int { return e.messageDims() }

// MessageSpace identifies message vectors that are comparable: a change of model or dimensionality
// starts a new space and the messages are embedded again.
func (e *Engine) MessageSpace() string {
	return e.messageSpaceAt(e.messageDims())
}

func (e *Engine) messageSpaceAt(d int) string {
	if d > 0 {
		return fmt.Sprintf("%s:%d:l2", e.Models.Embed, d)
	}
	return "" // unresolved; no vector may be saved or loaded in this space
}

// fitMessageVec matches the selected message width and normalises it. A non-MRL model follows the
// installation's leaf width, including existing explicit dimensions (see BACKLOG WIDTH).
func (e *Engine) fitMessageVec(v []float32) []float32 {
	return fitMessageVec(v, e.messageDims())
}

func fitMessageVec(v []float32, d int) []float32 {
	if d > 0 && len(v) > d {
		v = v[:d]
	}
	search.Normalize(v)
	return v
}

// messageSaveChunk is how many message vectors are written to the store in one transaction.
const messageSaveChunk = 500

// embedMessages embeds the pending messages in batches and stores them. It follows embedLeaves: batch size EmbedBatch, Workers batches in flight, the budget checked
// before each batch, the provider-reported cost recorded as "embed" spend.
func (e *Engine) embedMessages(ctx context.Context, items []store.PendingMessage, space string, b *budget, progress Progress) (int, string) {
	dims, wait, err := e.messageVectorState()
	if err != nil {
		return 0, "store_error"
	}
	if dims == 0 || space == "" {
		if wait != "" && wait != "leaf_width_unknown" {
			return 0, "message_width_wait"
		}
		return 0, "" // wait for the first leaf embedding; do not call the provider
	}
	batch := e.Settings.EmbedBatch
	var batches [][]store.PendingMessage
	for i := 0; i < len(items); i += batch {
		batches = append(batches, items[i:min(len(items), i+batch)])
	}
	var mu sync.Mutex
	var failed, storeFailed, shortWidth, late atomic.Bool
	done, stop := 0, ""
	sem := make(chan struct{}, e.Settings.Workers)
	var wg sync.WaitGroup
	// stopped re-checks everything that can end the run. It runs before a batch is queued and again once a
	// worker slot is held: waiting for a slot is when an earlier batch finishes, spends the budget or fails,
	// or the run is cancelled, and a batch that has not started must not run after that.
	stopped := func() (bool, string) {
		switch {
		case failed.Load():
			return true, ""
		case shortWidth.Load():
			return true, ""
		case !b.ok():
			return true, "budget"
		case ctx.Err() != nil || e.messagesSuperseded(space):
			return true, "cancelled"
		}
		return false, ""
	}
queue:
	for _, bt := range batches {
		if end, why := stopped(); end {
			stop = why
			break
		}
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			stop = "cancelled"
			break queue
		}
		if end, why := stopped(); end {
			<-sem
			stop = why
			break
		}
		wg.Add(1)
		go func(bt []store.PendingMessage) {
			defer wg.Done()
			defer func() { <-sem }()
			defer func() {
				if r := recover(); r != nil {
					_ = crash.Error(nil, "memory message embedding", r)
					failed.Store(true)
				}
			}()
			texts := messageInputs(bt)
			t0 := time.Now()
			res, err := e.embedDocs(ctx, texts, 0.00002*float64(len(texts)))
			if err != nil || len(res.Vectors) != len(texts) {
				failed.Store(true)
				return
			}
			if len(texts) == batch {
				e.observe(time.Since(t0), 0)
			}
			b.add(res.CostUSD, 0.00002*float64(len(texts)))
			e.spend("embed", res.CostUSD, 0.00002*float64(len(texts)))
			vecs := make([]store.MessageVector, len(bt))
			for i, p := range bt {
				if !e.Models.EmbedTruncatable && len(res.Vectors[i]) < dims {
					// Keep the batch pending without retrying it against an unchanged leaf width.
					returned := len(res.Vectors[i])
					e.messageWidthMu.Lock()
					e.messageShortExpected, e.messageShortReturned = dims, returned
					e.messageWidthMu.Unlock()
					shortWidth.Store(true)
					return
				}
				vecs[i] = store.MessageVector{ObservationID: p.ObservationID, Space: space, TextHash: p.TextHash,
					Vec: search.EncodeQuantizedRow(fitMessageVec(res.Vectors[i], dims))}
			}
			saved, err := e.Store.SaveMessageVectors(func() bool { return !e.messagesSuperseded(space) }, vecs)
			if errors.Is(err, store.ErrTooLate) {
				late.Store(true)
				return
			}
			if err != nil {
				storeFailed.Store(true) // the messages stay pending and are embedded again on a later pass
			}
			mu.Lock()
			done += saved
			progress("messages", done, len(items))
			mu.Unlock()
		}(bt)
	}
	wg.Wait()
	if failed.Load() && stop == "" {
		stop = "provider_error"
	}
	if shortWidth.Load() && stop == "" {
		stop = "message_width_wait"
	}
	if storeFailed.Load() && stop == "" {
		stop = "store_error"
	}
	if late.Load() && stop == "" {
		stop = "cancelled"
	}
	return done, stop
}

// messageInputs are the embedding inputs of a group of messages, live (embedMessages) and in a batch
// alike: each message's stored text (speaker label and content).
func messageInputs(bt []store.PendingMessage) []string {
	texts := make([]string, len(bt))
	for i, p := range bt {
		texts[i] = p.Text
	}
	return texts
}

type loadedMessageVectors struct {
	matrix              search.Matrix
	rowOf, leafOf       []int32
	rows                search.MessageRows
	stale, reused, read int
	streamed            int
}

// What loadMessageVectors writes at the place of a message without a row.
const (
	rowNone    int32 = -1 // no vector, or none that still describes the message
	rowNotUsed int32 = -2 // the message is in no leaf of the index: its leaf is open, re-cut or not embedded
)

// vectorDims are the dimensions of a stored message vector by its size; 0 when it is not one.
func vectorDims(v store.MessageVector) int {
	switch {
	case v.Format == store.MessageFormatInt8:
		return v.Bytes - 4
	case v.Format == store.MessageFormatFloat16 && v.Bytes%2 == 0:
		return v.Bytes / 2
	}
	return 0
}

// loadMessageVectors builds the int8 message matrix for the leaves of an index under construction, whose messages are
// msgs and at gives the place of each by its id. The matrix holds one row per stored message vector of the space whose
// message sits in one of lv's leaves, in no particular order; rowOf and leafOf are the pairs of search.ProjectMessages.
// A vector that no longer describes its message (the scan joins the live message and compares the speaker label it was
// made with) is dropped, so a vector never describes text it was not made from, even behind a running engine's message
// snapshot. stale counts the dropped rows.
func (e *Engine) loadMessageVectors(rooms []string, lv []leaves.Leaf, msgs []corpus.Message, at map[string]int, prev *search.Index) (loadedMessageVectors, error) {
	var out loadedMessageVectors
	expectedDims, _, err := e.messageVectorState()
	if err != nil {
		return out, err
	}
	space := e.messageSpaceAt(expectedDims)
	if space == "" {
		return out, nil
	}
	_, expected, err := e.Store.MessageVectorCounts(space)
	if err != nil || expected == 0 {
		return out, err
	}
	rows := search.MessageRows{Row: make([]int32, len(msgs)), Stamp: make([]uint64, len(msgs))}
	for i := range rows.Row {
		rows.Row[i] = rowNotUsed
	}
	used := 0
	for _, l := range lv {
		for i := range search.LeafPlaces(l, at) {
			if rows.Row[i] == rowNotUsed {
				rows.Row[i] = rowNone
				used++
			}
		}
	}
	if used == 0 {
		return out, nil
	}
	capacity := min(expected, used)
	// place is where a stored vector's message is; -1 when the index does not use it
	place := func(v store.MessageVector) int {
		if i, ok := at[v.ObservationID]; ok && rows.Row[i] != rowNotUsed {
			return i
		}
		return -1
	}
	put := func(i int, v store.MessageVector) { // its row is the next one of the matrix
		rows.Row[i], rows.Stamp[i] = int32(out.matrix.Rows()), messageStamp(v)
	}
	coldLoaded := prev == nil || prev.MessageSpace != space
	if coldLoaded {
		// Cold loads have nothing to share: read bytes and identity in one live
		// join instead of reading every identity twice. Keep only final int8 rows,
		// never a history-sized BLOB map; the projection below preserves ties.
		var scratch []float32
		err = e.Store.ScanColdMessageVectors(rooms, space, func(v store.MessageVector) error {
			i := place(v)
			if i < 0 {
				return nil
			}
			dims := vectorDims(v)
			if !v.Current || dims <= 0 {
				out.stale++
				return nil
			}
			// Uniform configured widths are the normal case. If stored widths
			// differ, fall back to the ordered metadata path: it historically
			// chooses the first eligible observation's width, not the config's.
			if expectedDims > 0 && dims != expectedDims {
				return errColdMessageDims
			}
			if out.matrix.Dims == 0 {
				out.matrix = search.NewSharedQuantized(dims, capacity)
			}
			if dims != out.matrix.Dims {
				return errColdMessageDims
			}
			put(i, v)
			if v.Format == store.MessageFormatInt8 {
				q, scale, _ := search.DecodeQuantizedRow(v.Vec, nil)
				out.matrix.ShareRowQ(q, scale)
			} else {
				if cap(scratch) < dims {
					scratch = make([]float32, dims)
				}
				out.matrix.AppendQuantized(search.DecodeFloat16(v.Vec, scratch[:dims]))
			}
			out.read++
			out.streamed++
			return nil
		})
		if errors.Is(err, errColdMessageDims) {
			out = loadedMessageVectors{}
			for i, row := range rows.Row {
				rows.Row[i], rows.Stamp[i] = min(row, rowNone), 0
			}
			coldLoaded = false
			err = nil
		}
	}
	if !coldLoaded {
		var before []int32 // the places of msgs in the loaded index, when its rows can be shared
		if prev != nil && prev.MessageSpace == space && len(prev.MessageRows.Row) == len(prev.Messages) {
			before = samePlaces(prev.Messages, msgs)
		}
		var changed []string
		err = e.Store.ReadMessageVectors(func(reader *store.MessageVectorReader) error {
			err := reader.ScanMessageVectorMeta(rooms, space, func(v store.MessageVector) error {
				i := place(v)
				if i < 0 {
					return nil
				}
				dims := vectorDims(v)
				if !v.Current || dims <= 0 {
					out.stale++
					return nil
				}
				if out.matrix.Dims == 0 {
					out.matrix = search.NewSharedQuantized(dims, capacity)
				}
				if dims != out.matrix.Dims {
					out.stale++
					return nil
				}
				if before != nil && before[i] >= 0 && prev.MsgVecs.Dims == dims {
					row, stamp := prev.MessageRows.Row[before[i]], prev.MessageRows.Stamp[before[i]]
					if row >= 0 && stamp == messageStamp(v) {
						put(i, v)
						out.matrix.ShareRowQ(prev.MsgVecs.RowQ(int(row)))
						out.reused++
						return nil
					}
				}
				rows.Stamp[i] = messageStamp(v)
				changed = append(changed, v.ObservationID)
				return nil
			})
			if err != nil {
				return err
			}
			var scratch []float32
			var q8 []int8
			for lo := 0; lo < len(changed); lo += 500 {
				ids := changed[lo:min(len(changed), lo+500)]
				fetched, err := reader.MessageVectors(ids, space)
				if err != nil {
					return err
				}
				for _, id := range ids {
					i := at[id]
					v, ok := fetched[id]
					if ok = ok && v.Current && messageStamp(v) == rows.Stamp[i]; ok && v.Format == store.MessageFormatInt8 {
						var scale float32
						if q8, scale, ok = search.DecodeQuantizedRow(v.Vec, q8); ok {
							put(i, v)
							out.matrix.AppendRowQ(q8, scale)
						}
					} else if ok {
						if dims := out.matrix.Dims; cap(scratch) < dims {
							scratch = make([]float32, dims)
						}
						put(i, v)
						out.matrix.AppendQuantized(search.DecodeFloat16(v.Vec, scratch[:out.matrix.Dims]))
					}
					if !ok { // disappeared or changed since the metadata scan
						rows.Stamp[i] = 0
						out.stale++
						continue
					}
					out.read++
				}
			}
			return nil
		})
	}
	if err != nil {
		return out, err
	}
	out.rowOf, out.leafOf = search.ProjectMessages(lv, at, rows.Row)
	if out.matrix.Rows() > 0 {
		out.rows = rows
	}
	return out, nil
}

// MessageEstimate previews turning message vectors on for rooms: how many messages would be embedded and
// what that would cost. It reads, calls no provider and works whether or not Settings.MessageVectors is
// on, so the console can show it before the operator decides.
type MessageEstimate struct {
	Messages   int     `json:"messages"` // to embed (paid)
	Tokens     int     `json:"tokens"`
	USD        float64 `json:"usd"`
	Seconds    int     `json:"seconds"`
	Dimensions int     `json:"dimensions"`  // 0 means full native width is not known until embedding
	DiskBytes  int64   `json:"disk_bytes"`  // quantized vector payload; excludes database row/index overhead
	PriceBasis string  `json:"price_basis"` // prices | fallback (the embedding model's price is unknown)
	// Unprepared is an upper bound of the messages the estimate cannot see yet: eligible messages that are
	// not in a closed leaf of the active recipe (text imported but not split into leaves, a recipe that
	// changed, the open tail). Preparing the blocks puts them into leaves and then embeds them, so they are
	// extra on top of Messages; the console says so instead of showing the figures as exact.
	Unprepared int `json:"unprepared"`
}

// EstimateMessageVectors previews the pending messages of the rooms (empty = every room).
func (e *Engine) EstimateMessageVectors(rooms []string) (MessageEstimate, error) {
	dims, _, err := e.messageVectorState()
	if err != nil {
		return MessageEstimate{}, err
	}
	space := e.messageSpaceAt(dims)
	pending, err := e.Store.PendingMessages(rooms, space, 0, e.Settings.Recipe.Version())
	if err != nil {
		return MessageEstimate{}, err
	}
	est := MessageEstimate{PriceBasis: "prices"}
	if est.Unprepared, err = e.Store.CountUnleafedMessages(rooms, e.Settings.Recipe.Version()); err != nil {
		return MessageEstimate{}, err
	}
	for _, p := range pending {
		est.Messages++
		est.Tokens += approxTokens(p.Text)
	}
	est.Dimensions = dims
	if est.Dimensions > 0 {
		est.DiskBytes = int64(est.Messages) * int64(est.Dimensions+4)
	}
	in, _, ok := e.price(e.Models.Embed)
	if !ok {
		in, est.PriceBasis = fallbackEmbedPerTok, "fallback"
	}
	est.USD = float64(est.Tokens) * in
	batches := (est.Messages + e.Settings.EmbedBatch - 1) / e.Settings.EmbedBatch
	est.Seconds = int(math.Ceil(math.Ceil(float64(batches)/float64(max(1, e.Settings.Workers))) * e.rates().EmbedBatchSec))
	return est, nil
}
