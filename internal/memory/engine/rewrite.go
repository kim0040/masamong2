package engine

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"masamong/internal/crash"
	"masamong/internal/errclass"
	"masamong/internal/memory/store"
	"masamong/internal/providers/openai"
)

// Until v1.13 a summary could take 120 tokens at most, and many of a Korean history end in the middle of a word. New ones
// are whole (summaryMaxTokens). RewriteSummaries writes the stored ones again, and nothing else. No pass, start or
// upgrade calls it, only a person: it costs money (no_reprocess_test.go).

// RewriteOptions bound one run of RewriteSummaries.
type RewriteOptions struct {
	Rooms     []string // empty = every room
	BudgetUSD float64  // no new paid call starts once this is spent (0 = no limit)
	Limit     int      // at most so many summaries (0 = all)
	DryRun    bool     // only count and estimate
}

// RewriteReport says what a run found and did. It has no text of a summary or a message. Found is the sum of the counts
// from Rewritten to Left, except in a dry run, which has only Found, Rooms and Estimate.
type RewriteReport struct {
	Found     int           `json:"found"`
	Rooms     []RewriteRoom `json:"rooms"`
	Estimate  *Estimate     `json:"estimate,omitempty"` // of the summaries this run may write (Limit)
	Rewritten int           `json:"rewritten"`
	// the old summary stayed, because the new one was cut off too, had no text, or was not to be had
	KeptUnfinished int `json:"kept_unfinished"`
	KeptEmpty      int `json:"kept_empty"`
	Failed         int `json:"failed"`
	// Changed are leaves whose text was edited, erased or cut anew meanwhile: an index pass sees to them.
	Changed  int     `json:"changed"`
	Left     int     `json:"left"` // not reached
	SpentUSD float64 `json:"spent_usd"`
	// StoppedBy is why a run ended early: budget, cancelled, settings_changed, provider_error, store_error or
	// provider_not_configured.
	StoppedBy string `json:"stopped_by,omitempty"`
	// BatchWaiting are rooms left out because their batch is still at the provider.
	BatchWaiting []string `json:"batch_waiting_rooms,omitempty"`
}

// RewriteRoom is how many cut summaries a room has.
type RewriteRoom struct {
	Room  string `json:"source_room"`
	Found int    `json:"found"`
}

// ErrSummariesOff refuses a rewrite while summaries are switched off: nothing would read the new ones.
var ErrSummariesOff = errors.New("memory: summaries are switched off")

const (
	rewritePage = 500
	// rewriteChunk is how many summaries are written before new messages, edits and deletions get their turn (indexMu).
	rewriteChunk = 40
	// cutSummaryTokens is the length from which a summary without an end counts as cut off. The old limit of 120 tokens
	// cut at 110 to 129 by this count, and nothing was found between 50 and 80. The many shorter ones without a full stop
	// are whole sentences.
	cutSummaryTokens = 80
	summaryEnds      = `.!?。！？…"'”’)]」』~`
)

// summaryCutOff says that a stored summary was cut off by the output limit it was written with.
func summaryCutOff(summary string) bool {
	last, _ := utf8.DecodeLastRuneInString(strings.TrimSpace(summary))
	return !strings.ContainsRune(summaryEnds, last) && approxTokens(summary) >= cutSummaryTokens
}

// wholeSummary is the summary in an answer; false when the answer was cut off as well. One that the model did finish,
// but without a full stop, gets it: the next run would take it for a cut one and pay for it again.
func wholeSummary(res openai.ChatResult, body string) (string, bool) {
	text := normalizeSummary(res.Content, body)
	switch {
	case res.FinishReason == "length", res.FinishReason == "content_filter",
		utf8.RuneCountInString(strings.TrimSpace(res.Content)) > summaryRunes: // cut by normalizeSummary
		return "", false
	case !summaryCutOff(text):
		return text, true
	case res.FinishReason != "stop":
		return "", false
	}
	if last, _ := utf8.DecodeLastRuneInString(text); unicode.In(last, unicode.Han, unicode.Hiragana, unicode.Katakana) {
		return text + "。", true
	}
	return text + ".", true
}

// keptWholeSummary is a whole summary already written for this text. The cache has the cut ones too.
func (e *Engine) keptWholeSummary(body string) (string, bool) {
	text, ok := e.cachedSummaryText(body)
	return text, ok && !summaryCutOff(text)
}

// rewrite is one run of RewriteSummaries.
type rewrite struct {
	e        *Engine
	space    string
	b        *budget
	progress Progress
	total    int // the summaries of this run

	mu  sync.Mutex // guards rep
	rep RewriteReport
}

// done are the summaries the run is through with.
func (r *rewrite) done() int {
	return r.rep.Rewritten + r.rep.KeptUnfinished + r.rep.KeptEmpty + r.rep.Failed + r.rep.Changed
}

// RewriteSummaries finds the summaries that were cut off and writes them again, with their vectors. A summary and its
// vector stay as they are until both new ones are there. No leaf is cut or embedded and no other pending work is done. A
// run can be stopped at any time; the next one finds what is left.
func (e *Engine) RewriteSummaries(ctx context.Context, opts RewriteOptions, progress Progress) (RewriteReport, error) {
	if e.retired.Load() {
		return RewriteReport{}, errRetired
	}
	if progress == nil {
		progress = func(string, int, int) {}
	}
	r := &rewrite{e: e, space: e.EmbedSpace(), b: &budget{limit: opts.BudgetUSD}, progress: progress}
	ids, err := r.find(ctx, opts)
	if err != nil || opts.DryRun {
		return r.rep, err
	}
	if !e.Settings.Summaries {
		return r.rep, ErrSummariesOff
	}
	r.total, r.rep.Left = len(ids), r.rep.Found
	if a := e.summaryLLM(); e.LLM == nil || !e.LLM.Configured() || !a.Configured() {
		if len(ids) > 0 {
			r.rep.StoppedBy = "provider_not_configured"
		}
		return r.rep, nil
	}
	for chunk := range slices.Chunk(ids, rewriteChunk) {
		if err = r.write(ctx, chunk); err != nil || r.rep.StoppedBy != "" {
			break
		}
	}
	r.rep.Left, r.rep.SpentUSD = r.rep.Found-r.done(), r.b.spent
	if r.rep.Rewritten > 0 {
		// once for the whole run, however it ended; the rows that did not change are shared with the loaded index
		if _, rerr := e.Reload(); rerr != nil && !errors.Is(rerr, errRetired) && err == nil {
			err = rerr
		}
	}
	return r.rep, err
}

// find lists the cut summaries of this run and counts all there are. It keeps ids only: the texts of a history do not
// belong in the memory of a small server at once.
func (r *rewrite) find(ctx context.Context, opts RewriteOptions) ([]string, error) {
	held, err := r.e.BatchWaitingRooms()
	if err != nil {
		return nil, err
	}
	recipe := r.e.Settings.Recipe.Version()
	byRoom, waiting := map[string]int{}, map[string]bool{}
	var ids []string
	var w work
	for after := ""; ; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		page, err := r.e.Store.SummariesAfter(after, rewritePage, r.space, recipe)
		if err != nil {
			return nil, err
		}
		var cut []string
		for _, l := range page {
			after = l.LeafID
			switch {
			case len(opts.Rooms) > 0 && !slices.Contains(opts.Rooms, l.Room), !summaryCutOff(l.Summary):
			case held[l.Room]:
				waiting[l.Room] = true
			default:
				byRoom[l.Room]++
				r.rep.Found++
				if opts.Limit <= 0 || len(ids)+len(cut) < opts.Limit {
					cut = append(cut, l.LeafID)
				}
			}
		}
		ids = append(ids, cut...)
		found, err := r.e.Store.SummarizedLeaves(cut, r.space, recipe)
		if err != nil {
			return nil, err
		}
		for _, l := range found {
			_, kept := r.e.keptWholeSummary(l.Body)
			w.summary(store.PendingLeaf{Body: l.Body, NeedSumm: !kept, NeedSumVec: true})
		}
		if len(page) < rewritePage {
			break
		}
	}
	for room, n := range byRoom {
		r.rep.Rooms = append(r.rep.Rooms, RewriteRoom{room, n})
	}
	slices.SortFunc(r.rep.Rooms, func(a, b RewriteRoom) int { return strings.Compare(a.Room, b.Room) })
	for room := range waiting {
		r.rep.BatchWaiting = append(r.rep.BatchWaiting, room)
	}
	slices.Sort(r.rep.BatchWaiting)
	est := r.e.estimateWork(w)
	r.rep.Estimate = &est
	return ids, nil
}

// stop is why no further summary may be started, "" when one may.
func (r *rewrite) stop(ctx context.Context) string {
	switch {
	case ctx.Err() != nil:
		return "cancelled"
	case r.e.retired.Load() || r.e.superseded(r.space):
		return "settings_changed"
	case !r.b.ok():
		return "budget"
	}
	return ""
}

// write writes one chunk again. It holds the index lock, so no index pass changes a leaf under it.
func (r *rewrite) write(ctx context.Context, ids []string) error {
	e := r.e
	e.indexMu.Lock()
	defer e.indexMu.Unlock()
	if r.rep.StoppedBy = r.stop(ctx); r.rep.StoppedBy != "" {
		return nil // a cancel or a new configuration while this waited for the lock
	}
	// read again under the lock: since the search a batch may have been sent, or a leaf cut anew
	held, err := e.BatchWaitingRooms()
	if err != nil {
		return err
	}
	leaves, err := e.Store.SummarizedLeaves(ids, r.space, e.Settings.Recipe.Version())
	if err != nil {
		return err
	}
	leaves = slices.DeleteFunc(leaves, func(l store.SummarizedLeaf) bool { return !summaryCutOff(l.Summary) })
	r.rep.Changed += len(ids) - len(leaves)
	leaves = slices.DeleteFunc(leaves, func(l store.SummarizedLeaf) bool { return held[l.Room] })
	before := r.rep
	stop, storeFailed := "", false
	sem := make(chan struct{}, e.Settings.Workers)
	var wg sync.WaitGroup
	for _, l := range leaves {
		sem <- struct{}{} // first the slot, as in embedLeaves
		if stop = r.stop(ctx); stop != "" {
			break
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			count, err := &r.rep.Failed, error(nil)
			defer func() {
				if p := recover(); p != nil {
					err = crash.Error(nil, "memory summary", p)
				}
				r.mu.Lock()
				defer r.mu.Unlock()
				if err != nil && ctx.Err() != nil || errors.Is(err, store.ErrTooLate) || errors.Is(err, errBudgetSpent) {
					return // stopped, not failed: the next run writes it
				}
				var failure storeFailure
				storeFailed = storeFailed || errors.As(err, &failure)
				*count++
				r.progress("summaries", r.done(), r.total)
			}()
			count, err = r.one(ctx, l)
		}()
	}
	wg.Wait()
	if stop == "" && r.done() < r.total {
		stop = r.stop(ctx)
	}
	wrote := r.rep.Rewritten > before.Rewritten
	useless := r.rep.KeptEmpty+r.rep.KeptUnfinished > before.KeptEmpty+before.KeptUnfinished && r.done() < r.total
	switch {
	case stop != "":
	case storeFailed:
		stop = "store_error"
	case !wrote && (r.rep.Failed > before.Failed || useless):
		stop = "provider_error" // a whole chunk for nothing: the rest would go the same way, and is paid for
	}
	r.rep.StoppedBy = stop
	return nil
}

// storeFailure is an error of the database, not of a provider.
type storeFailure struct{ error }

// errBudgetSpent ends a summary between its two paid calls. It is not counted as failed: the next run writes it, and
// finds the text already paid for.
var errBudgetSpent = errors.New("memory: the budget is spent")

// one writes one summary again and says which count of the report it belongs to. An error comes with Failed.
func (r *rewrite) one(ctx context.Context, l store.SummarizedLeaf) (*int, error) {
	e, rep := r.e, &r.rep
	began := time.Now()
	text, kept := e.keptWholeSummary(l.Body)
	if !kept {
		res, err := e.askSummary(ctx, l.Body, r.b)
		if err == nil && strings.TrimSpace(res.Content) == "" || errclass.Of(err) == errclass.Empty {
			return &rep.KeptEmpty, nil
		}
		if err != nil {
			return &rep.Failed, err
		}
		var whole bool
		if text, whole = wholeSummary(res, l.Body); !whole {
			return &rep.KeptUnfinished, nil
		}
		// in place of the cut one; a run that ends before the vector is there does not pay for the text again
		_ = e.Store.PutSummaryText(store.CacheKey(e.Models.Summary, "summary-text", l.Body), l.LeafID, l.Body, text)
		if !r.b.ok() {
			return &rep.Failed, errBudgetSpent
		}
	}
	vec, err := e.summaryVector(ctx, text, r.b)
	if err != nil {
		return &rep.Failed, err
	}
	if len(vec) != l.VecLen {
		// the host answers in another width now: stored with it, the leaf would wait for a new vector in every pass
		return &rep.Failed, errors.New("memory: the summary's vector has another width than its leaf's")
	}
	written, err := e.Store.ReplaceSummary(e.wanted(r.space), l.LeafID, text, vec, l.Body)
	switch {
	case errors.Is(err, store.ErrTooLate):
		return &rep.Failed, err
	case err != nil:
		return &rep.Failed, storeFailure{err}
	case !written:
		return &rep.Changed, nil
	}
	if !kept {
		e.observe(0, time.Since(began))
	}
	return &rep.Rewritten, nil
}
