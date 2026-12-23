package application

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"masamong/internal/action"
	"masamong/internal/errclass"
	"masamong/internal/errcode"
	"masamong/internal/features/privacy"
	"masamong/internal/memory/episodes"
	"masamong/internal/memory/peoplebackfill"
	"masamong/internal/memory/store"
	"masamong/internal/providers"
	"masamong/internal/providers/openai"
	"masamong/internal/storage"
)

// The workers of a people backfill run: the pilot (standard API, both models, answers stored) and the
// run (Message Batches, the chosen model, answers applied). Only an operator's pilot or run action
// starts a worker that sends anything; after a restart resumePeopleBackfill polls the batches of runs an
// operator started and sends nothing new.

// Batch states in a run's batches list.
const (
	pbBatchSubmitting = "submitting" // written before the create call: the host may have it
	pbBatchSubmitted  = "submitted"
	pbBatchUnknown    = "unknown" // the create call ended without an answer; the host keeps no key to find it by
	pbBatchApplied    = "applied"
	pbBatchFailed     = "failed" // never ran (refused at create, failed at the host, or not found by reconciliation)
	// released: an unknown batch the operator released (requeue_unknown) after checking the host's batch
	// list. Its windows went back to the queue and its reserved maximum was charged to the run: it may have
	// run and been billed all the same, and a later send of the same windows is a second charge.
	pbBatchReleased = "released"
)

// pbStopFails is how many failed steps in a row stop a run (stopped_by error).
const pbStopFails = 10

// pbCreateTimeout bounds one batch create call, which a shutdown waits for.
const pbCreateTimeout = 2 * time.Minute

// pbPollEvery is how often a run polls its batches, in nanoseconds (0 = one minute; tests shorten it).
var pbPollEvery atomic.Int64

func pbPollInterval() time.Duration {
	if v := pbPollEvery.Load(); v > 0 {
		return time.Duration(v)
	}
	return time.Minute
}

// pbBatch is one Message Batches job of a run (the run's batches column).
type pbBatch struct {
	Key     string           `json:"key"`
	State   string           `json:"state"`
	Model   string           `json:"model"`
	Windows int              `json:"windows"`
	MaxUSD  float64          `json:"max_usd"` // the reserved maximum while it is in flight
	Ref     *openai.BatchRef `json:"ref,omitempty"`
	At      string           `json:"at"`
	// Cleaned: the host's copy of an applied batch was deleted. The applied state is saved first; a
	// failed delete is tried again on a later step.
	Cleaned bool `json:"cleaned,omitempty"`
}

// pbHasInFlight reports whether a run has batches the host may still run.
func pbHasInFlight(r store.BackfillRun) bool {
	for _, b := range pbDecodeBatches(r.Batches) {
		if b.inFlight() {
			return true
		}
	}
	return false
}

func pbDecodeBatches(raw []byte) []pbBatch {
	var out []pbBatch
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	return out
}

func (b pbBatch) inFlight() bool {
	return b.State == pbBatchSubmitting || b.State == pbBatchSubmitted || b.State == pbBatchUnknown
}

// pbAnswer is one model's pilot answer to one window (the window's result column, by model).
type pbAnswer struct {
	Hash     string                `json:"hash,omitempty"`
	ReadAt   string                `json:"read_at,omitempty"`
	Facts    []episodes.PersonFact `json:"facts,omitempty"`
	Rejected int                   `json:"rejected,omitempty"`
	Refused  bool                  `json:"refused,omitempty"`
	Failed   string                `json:"failed,omitempty"` // the error class; the window is sent again by the run
	Skipped  bool                  `json:"skipped,omitempty"`
	USD      float64               `json:"usd,omitempty"`
	// Intent is the reserved maximum of a send in progress, written before the call: an answer still
	// carrying it after a restart was sent and never settled, and is charged at that maximum.
	Intent float64 `json:"intent,omitempty"`
	// Unknown: the call may have been run and billed with no answer read; it was charged at its maximum.
	Unknown bool `json:"unknown,omitempty"`
}

// pbUnknownClass is the Failed class of a send whose outcome is not known.
const pbUnknownClass = "unknown"

// pbIncompleteClass is the Failed class of an answer that is not a whole people list: cut at the output
// limit, or text that holds no {"people": [...]} object. It is billed, and it never counts as a window
// with nothing to say.
const pbIncompleteClass = "incomplete"

// pbChangedClass fails a pilot send whose prompt kept changing between its build and its send (a line
// deleted, edited or withdrawn each time): nothing was sent.
const pbChangedClass = "changed"

// pbBuildTries is how many times a send builds its prompt again when it changed before the send.
const pbBuildTries = 3

// pbBuilt, when set (tests only), runs after a window's prompt is built and before it is checked and sent.
var pbBuilt func(windowID string)

// pbComplete reports an answer the model finished (not cut at its output limit) that holds a JSON object
// whose "people" value is a list (an empty list is a complete answer; null, a missing value or anything
// else is not).
func pbComplete(res openai.ChatResult) bool {
	if res.FinishReason == "length" {
		return false
	}
	obj, ok := episodes.JSONObject(res.Content)
	if !ok {
		return false
	}
	var doc map[string]json.RawMessage
	if json.Unmarshal([]byte(obj), &doc) != nil {
		return false
	}
	var list []json.RawMessage
	return doc["people"] != nil && json.Unmarshal(doc["people"], &list) == nil && list != nil // "null" leaves list nil
}

func pbAnswers(raw []byte) map[string]pbAnswer {
	out := map[string]pbAnswer{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	return out
}

// ---------------------------------------------------------------------------
// live workers
// ---------------------------------------------------------------------------

// pbLoop is a run's live worker. submit says whether it may send (an operator started or continued
// the run); a worker resumed after a restart only polls. stop is why a worker that may no longer send
// stops once nothing is in flight.
type pbLoop struct {
	submit  atomic.Bool
	requeue atomic.Bool // the operator released unknown submissions (requeue_unknown)
	wake    chan struct{}
	stop    string // written by the worker only
}

// pbLoops are the live workers, by service and run. The lock also orders an operator's action against a
// worker deciding to stop.
var pbLoops = struct {
	sync.Mutex
	m map[*Service]map[string]*pbLoop
}{m: map[*Service]map[string]*pbLoop{}}

// pbActive reports whether a run has a live worker.
func (s *Service) pbActive(runID string) bool {
	pbLoops.Lock()
	defer pbLoops.Unlock()
	return pbLoops.m[s][runID] != nil
}

// pbStartLocked starts a run's worker (pbLoops held). It returns false while the service closes.
func (s *Service) pbStartLocked(runID, name string, submit bool, fn func(context.Context, *pbLoop)) bool {
	l := &pbLoop{wake: make(chan struct{}, 1)}
	l.submit.Store(submit)
	if pbLoops.m[s] == nil {
		pbLoops.m[s] = map[string]*pbLoop{}
	}
	pbLoops.m[s][runID] = l
	ok := s.ownedGoContext(name, context.Background(), func(ctx context.Context) {
		defer s.pbRelease(runID, l)
		if s.afterUpgradeCopy(ctx) {
			fn(ctx, l)
		}
	})
	if !ok {
		delete(pbLoops.m[s], runID)
	}
	return ok
}

func (s *Service) pbRelease(runID string, l *pbLoop) {
	pbLoops.Lock()
	defer pbLoops.Unlock()
	if pbLoops.m[s][runID] == l {
		delete(pbLoops.m[s], runID)
	}
	if len(pbLoops.m[s]) == 0 {
		delete(pbLoops.m, s)
	}
}

// ---------------------------------------------------------------------------
// budget
// ---------------------------------------------------------------------------

// pbMaxIn bounds a prompt's input tokens: a token covers at least one byte of text, so the prompt's UTF-8
// length plus the format's framing is never exceeded, whatever the language or the tokenizer.
func pbMaxIn(bp pbPrompt) int { return len(bp.system) + len(bp.user) + pbFraming }

// pbMaxCost is the most one window's request can be billed: every input token at the cache-write price
// (1.25 of the input price, the highest any input token is billed at) and every output token the request
// allows on the wire (pbWireOut, thinking room included). The budget check reserves it; the settlement
// uses the reported usage, which can never be higher.
func pbMaxCost(bp pbPrompt, model peoplebackfill.Model, mode peoplebackfill.Mode) float64 {
	raw := pbMaxIn(bp)
	in := raw + (raw+3)/4 // the cache-write surcharge, rounded up as pbSettle rounds it
	v, err := peoplebackfill.Settle(peoplebackfill.Usage{InputTokens: in, OutputTokens: pbWireOut, PromptTokens: raw}, model, mode)
	if err != nil {
		return 0
	}
	return v
}

// pbSendTracker marks, through the request's context, that a Messages call reached the transport: a
// failure after that may have been billed (pbSendUnknown).
type pbSendTracker struct{ base http.RoundTripper }

type pbSentKey struct{}

func (t pbSendTracker) RoundTrip(r *http.Request) (*http.Response, error) {
	if f, ok := r.Context().Value(pbSentKey{}).(*atomic.Bool); ok && r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/messages") {
		f.Store(true)
	}
	return t.base.RoundTrip(r)
}

// pbSendUnknown reports a failed standard call that may have been run and billed: the request reached the
// transport, and no answer came back (a timeout, a lost connection, a call cut by a shutdown, an answer
// that could not be read). A host that answered with an error status, or a connection never made, ran
// nothing.
func pbSendUnknown(err error, sent bool) bool {
	if err == nil || !sent || errors.Is(err, providers.ErrOffline) {
		return false
	}
	var ae *openai.APIError
	if errors.As(err, &ae) && ae.Status >= 400 {
		return false
	}
	var pe *providers.Error
	if errors.As(err, &pe) && (pe.NotSent || (pe.Kind == "status" && pe.Status >= 400)) {
		return false
	}
	return true
}

// pbBudget is the pilot's running budget: spend settled plus the maxima of the requests in flight.
type pbBudget struct {
	mu       sync.Mutex
	spent    float64
	inflight float64
	cap      float64
	over     bool
	unknown  bool // a send's outcome is not known: nothing more is sent until the operator goes on
}

func (b *pbBudget) reserve(v float64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.over || !peoplebackfill.CanSubmit(b.spent, b.inflight, v, b.cap) {
		b.over = true
		return false
	}
	b.inflight += v
	return true
}

func (b *pbBudget) settle(reserved, spent float64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.inflight -= reserved
	b.spent += spent
}

func (b *pbBudget) stopped() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.over || b.unknown
}

func (b *pbBudget) halt() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.unknown = true
}

func (b *pbBudget) halted() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.unknown
}

// ---------------------------------------------------------------------------
// pilot
// ---------------------------------------------------------------------------

// pbStartPilot is mode=pilot.
func (s *Service) pbStartPilot(ctx context.Context, req action.Request, db *storage.Store, in map[string]any) action.Result {
	plan, fail := s.pbConfirmedPlan(ctx, req, db, in)
	if fail != nil {
		return *fail
	}
	provider, a, err := s.pbAdapter(s.Doc(), strVal(in, "provider", ""))
	if err != nil {
		return s.pbProviderFail(req, err)
	}
	guild := plan.Params.Guild
	picks := pbPilotPick(plan.Windows)
	var pilot []pbWindow
	for _, w := range plan.Windows {
		if picks[w.ID] && !w.Skipped {
			pilot = append(pilot, w)
		}
	}
	if len(pilot) == 0 {
		return action.Fail(req, errcode.InvalidInput, "people_backfill.no_rooms", s.msg(req, "people_backfill.no_rooms"),
			map[string]any{"windows": len(plan.Windows), "covered_windows": plan.Covered})
	}
	low, high := 0.0, 0.0
	for _, m := range pbPilotModels {
		l, h := pbEstimate(pilot, m, peoplebackfill.ModeStandard)
		low, high = low+l, high+h
	}
	spent, err := pbGuildSpent(db.Reader(), guild)
	if err != nil {
		return s.failErr(req, errcode.IO, "error.storage", err, nil)
	}
	if spent+high > plan.Params.BudgetUSD {
		return action.Fail(req, errcode.BudgetExceeded, "people_backfill.over_budget", s.msg(req, "people_backfill.over_budget"),
			map[string]any{"budget_usd": plan.Params.BudgetUSD, "spent_usd": usd(spent), "pilot_high_usd": usd(high)})
	}
	pbLoops.Lock()
	defer pbLoops.Unlock()
	runs, err := store.BackfillRuns(db.Reader(), guild)
	if err != nil {
		return s.failErr(req, errcode.IO, "error.storage", err, nil)
	}
	var resume *store.BackfillRun
	now := s.Clock.Now().UTC().Format(time.RFC3339)
	// a finished pilot of this plan whose answers no longer fit its windows (an edit keeps the token) is
	// superseded below like an older plan's, so the new pilot the run's refusal asks for can be made
	stale, err := s.pbPilotStale(db, plan)
	if err != nil {
		return s.failErr(req, errcode.IO, "error.storage", err, nil)
	}
	// a busy run refuses the pilot before anything is superseded
	for _, r := range runs {
		if ((r.State == store.BackfillPiloting || r.State == store.BackfillSubmitted) && pbLoops.m[s][r.ID] != nil) ||
			r.State == store.BackfillSubmitted || pbHasInFlight(r) {
			// a worker on it, or sent batches no worker polls: the operator continues that run, never a second one beside it
			return action.Fail(req, errcode.ConfigConflict, "people_backfill.busy", s.msg(req, "people_backfill.busy"), map[string]any{"run": pbRunJSON(db, r)})
		}
	}
	for i := range runs {
		r := runs[i]
		switch {
		case r.Token == plan.Token && r.PilotDone && !stale[r.ID] && (r.State == store.BackfillPiloted || r.State == store.BackfillStopped):
			// this plan's pilot is done: report it again, nothing is sent
			return action.OK(req, map[string]any{"mode": "pilot", "run": pbRunJSON(db, r), "model_calls": 0})
		case r.Token == plan.Token && !r.PilotDone && resume == nil && (r.State == store.BackfillPiloting || r.State == store.BackfillStopped):
			resume = &runs[i] // a pilot of this plan that a restart or the budget stopped
		case r.State == store.BackfillPiloting || r.State == store.BackfillPiloted || r.State == store.BackfillStopped:
			// an older plan's run: superseded, its stored answers dropped. A send a crash cut is charged at
			// its maximum first (pbGuildSpent counted it until now): it may have been billed
			from := r.State
			r.State, r.UpdatedAt = store.BackfillSuperseded, now
			err := db.WithWriterContext(ctx, func(tx *sql.Tx) error {
				if err := store.SaveBackfillRun(tx, r, from); err != nil {
					return err
				}
				if err := pbSettleIntentsTx(tx, r.ID, s.Clock.Now().UTC()); err != nil {
					return err
				}
				return store.ClearBackfillResults(tx, r.ID, now)
			})
			if err != nil && !errors.Is(err, store.ErrBackfillRunState) {
				return s.failErr(req, errcode.IO, "error.storage", err, nil)
			}
		}
	}
	var run store.BackfillRun
	if resume != nil {
		run = *resume
		from := run.State
		run.State, run.StoppedBy, run.UpdatedAt = store.BackfillPiloting, "", now
		if err := db.WithWriterContext(ctx, func(tx *sql.Tx) error { return store.SaveBackfillRun(tx, run, from) }); err != nil {
			return s.failErr(req, errcode.IO, "error.storage", err, nil)
		}
	} else {
		params, _ := json.Marshal(plan.Params)
		run = store.BackfillRun{ID: newID("pb_"), GuildID: guild, State: store.BackfillPiloting, Token: plan.Token, Params: params,
			Provider: provider, BudgetUSD: plan.Params.BudgetUSD, Windows: len(plan.Windows), CreatedAt: now, UpdatedAt: now}
		ws := make([]store.BackfillWindow, 0, len(plan.Windows))
		for _, w := range plan.Windows {
			state := store.WindowQueued
			if w.Skipped {
				state = store.WindowSkipped
			}
			ws = append(ws, store.BackfillWindow{RunID: run.ID, ID: w.ID, Room: w.Room, Seq: w.Seq, Lines: w.Lines, Obs: w.Obs,
				FirstAt: w.First.UTC().Format(time.RFC3339Nano), LastAt: w.Last.UTC().Format(time.RFC3339Nano), State: state, Pilot: picks[w.ID], UpdatedAt: now})
		}
		err := db.WithWriterContext(ctx, func(tx *sql.Tx) error {
			if err := store.InsertBackfillRun(tx, run); err != nil {
				return err
			}
			return store.InsertBackfillWindows(tx, ws)
		})
		if err != nil {
			return s.failErr(req, errcode.IO, "error.storage", err, nil)
		}
	}
	runID := run.ID
	if !s.pbStartLocked(runID, "people-backfill-pilot", true, func(ctx context.Context, l *pbLoop) { s.pbPilot(ctx, runID, a) }) {
		return action.Fail(req, errcode.FeatureDisabled, "people_backfill.unavailable", s.msg(req, "people_backfill.unavailable"), nil)
	}
	s.Log.Info("people backfill: pilot started", "run", runID, "windows", len(pilot), "provider", provider)
	return action.OK(req, map[string]any{"mode": "pilot", "run": pbRunJSON(db, run), "pilot_windows": len(pilot),
		"estimate_usd": map[string]float64{"low": usd(low), "high": usd(high)}})
}

// pbPilot sends each pilot window to both models on the standard API and stores the answers.
func (s *Service) pbPilot(ctx context.Context, runID string, a *openai.Adapter) {
	db, err := s.adminDB()
	if err != nil {
		return
	}
	run, ok, err := store.LoadBackfillRun(db.Reader(), runID)
	if err != nil || !ok || run.State != store.BackfillPiloting {
		return
	}
	if err := s.pbSettleLeftIntents(db, runID); err != nil {
		s.Log.Warn("people backfill: unsettled pilot sends not charged", "run", runID, "err", err)
		return
	}
	ws, err := store.BackfillWindows(db.Reader(), runID, true, store.WindowQueued)
	if err != nil {
		s.Log.Warn("people backfill: pilot windows not read", "run", runID, "err", err)
		return
	}
	type job struct {
		w     store.BackfillWindow
		model peoplebackfill.Model
	}
	var jobs []job
	for _, w := range ws {
		have := pbAnswers(w.Result)
		for _, m := range pbPilotModels {
			if ans, ok := have[string(m)]; !ok || ans.Failed != "" {
				jobs = append(jobs, job{w, m})
			}
		}
	}
	spent, err := pbGuildSpent(db.Reader(), run.GuildID)
	if err != nil {
		s.Log.Warn("people backfill: spend not read", "run", runID, "err", err)
		return
	}
	budget := &pbBudget{spent: spent, cap: run.BudgetUSD} // the cap is the server's total across its runs
	queue := make(chan job)
	var wg sync.WaitGroup
	for range pbPilotWorkers {
		wg.Go(func() {
			for j := range queue {
				if ctx.Err() != nil || budget.stopped() {
					continue
				}
				s.pbPilotOne(ctx, db, run, a, j.w, j.model, budget)
			}
		})
	}
	for _, j := range jobs {
		queue <- j
	}
	close(queue)
	wg.Wait()
	if ctx.Err() != nil {
		return // still piloting: the next start marks it stopped (restart) and the operator resumes it
	}
	now := s.Clock.Now().UTC().Format(time.RFC3339)
	err = db.WithWriterContext(context.Background(), func(tx *sql.Tx) error {
		cur, ok, err := store.LoadBackfillRun(tx, runID)
		if err != nil || !ok {
			return err
		}
		failed, err := pbPilotFailed(tx, runID)
		if err != nil {
			return err
		}
		switch {
		case budget.stopped():
			cur.State, cur.StoppedBy = store.BackfillStopped, "budget"
			if budget.halted() {
				cur.StoppedBy = "submit_unknown"
			}
		case failed > 0:
			// a pilot with a failed or missing answer does not pass: the operator resumes it (pilot), which
			// asks only those again
			cur.State, cur.StoppedBy = store.BackfillStopped, "failed"
		default:
			cur.State, cur.PilotDone, cur.StoppedBy = store.BackfillPiloted, true, ""
		}
		rep, err := pbPilotReport(tx, runID)
		if err != nil {
			return err
		}
		cur.Pilot, _ = json.Marshal(rep) // counts only, also for a pilot that stopped
		cur.UpdatedAt = now
		return store.SaveBackfillRun(tx, cur, store.BackfillPiloting)
	})
	if err != nil {
		s.Log.Warn("people backfill: pilot not finished", "run", runID, "err", err)
		return
	}
	s.Log.Info("people backfill: pilot ended", "run", runID, "budget_stop", budget.stopped())
}

// pbPilotFailed counts the pilot windows to send whose answer from either model is missing, failed or
// unsettled: such a pilot is not finished.
func pbPilotFailed(q *sql.Tx, runID string) (int, error) {
	ws, err := store.BackfillWindows(q, runID, true, store.WindowQueued)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, w := range ws {
		have := pbAnswers(w.Result)
		for _, m := range pbPilotModels {
			if a, ok := have[string(m)]; !ok || a.Failed != "" || a.Intent > 0 {
				n++
				break
			}
		}
	}
	return n, nil
}

// pbPilotOne sends one window to one model and stores the answer (validated facts, counts and cost).
// The send's intent (its reserved maximum) is stored before the call, in the transaction that checks the
// prompt is still current (pbPromptCurrent: a line deleted or withdrawn after the build is never sent; the
// prompt is built again), so a send cut by a crash is charged at that maximum when the pilot is resumed,
// and the call is made once: a send whose outcome is not known (it may have been run and billed with no
// answer read) is charged at its maximum and stops the pilot.
func (s *Service) pbPilotOne(ctx context.Context, db *storage.Store, run store.BackfillRun, a *openai.Adapter, w store.BackfillWindow,
	model peoplebackfill.Model, budget *pbBudget) {
	ans := pbAnswer{}
	spent, held, calls := 0.0, 0.0, 0
	var bp pbPrompt
	reserved, ready := 0.0, false
build:
	for try := 1; ; try++ {
		var err error
		bp, err = s.pbBuildPrompt(db, run.GuildID, w)
		switch {
		case err != nil:
			ans.Failed = string(errclass.Of(err))
		case !bp.ok:
			ans.Skipped = true
		default:
			if pbBuilt != nil {
				pbBuilt(w.ID)
			}
			reserved = pbMaxCost(bp, model, peoplebackfill.ModeStandard)
			if !budget.reserve(reserved) {
				return
			}
			current, err := s.pbPilotIntent(db, run, w.ID, model, bp, reserved)
			if err != nil {
				budget.settle(reserved, 0)
				s.Log.Warn("people backfill: pilot send not recorded, not sent", "run", run.ID, "err", err)
				return
			}
			if !current {
				budget.settle(reserved, 0)
				if try < pbBuildTries {
					continue build
				}
				ans.Failed = pbChangedClass // the operator resumes the pilot, which builds it again
				break build
			}
			ready = true
		}
		break
	}
	if ready {
		sent := &atomic.Bool{}
		res, err := a.Chat(context.WithValue(ctx, pbSentKey{}, sent), pbRequest(model, bp))
		ans.Hash, ans.ReadAt = bp.hash, bp.readAt
		switch {
		case err == nil || errors.Is(err, openai.ErrRefused):
			spent, calls = pbSettle(&res, model, peoplebackfill.ModeStandard), 1
		case pbSendUnknown(err, sent.Load()):
			held, calls = reserved, 1 // charged at its maximum: the host may have run it
			ans.Unknown = true
			budget.halt()
		case res.PromptTokens+res.CompletionTokens > 0:
			spent, calls = pbSettle(&res, model, peoplebackfill.ModeStandard), 1 // a failure inside an answer is still billed
		}
		budget.settle(reserved, spent+held)
		ans.USD = spent + held
		switch {
		case errors.Is(err, openai.ErrRefused):
			ans.Refused = true
		case ans.Unknown:
			ans.Failed = pbUnknownClass
		case err != nil:
			ans.Failed = string(errclass.Of(err))
		case !pbComplete(res):
			ans.Failed = pbIncompleteClass // cut at the output limit, or not the people list: charged, never coverage
		default:
			ans.Facts, ans.Rejected = pbFacts(bp, res.Content)
		}
	}
	if err := s.pbPilotStore(db, run, w.ID, model, ans, bp.text, spent, held, calls); err != nil {
		s.Log.Warn("people backfill: pilot answer not stored", "run", run.ID, "err", err)
	}
}

// pbPilotIntent stores a send's intent when the prompt is still current, in one transaction. False: the
// prompt changed since it was built and nothing was stored.
func (s *Service) pbPilotIntent(db *storage.Store, run store.BackfillRun, windowID string, model peoplebackfill.Model, bp pbPrompt, reserved float64) (bool, error) {
	now := s.Clock.Now().UTC()
	current := false
	err := db.WithWriterContext(context.Background(), func(tx *sql.Tx) error {
		ok, err := s.pbPromptCurrent(tx, run.GuildID, bp)
		if err != nil || !ok {
			return err
		}
		current = true
		return s.pbPilotStoreTx(tx, run, windowID, model, pbAnswer{Hash: bp.hash, ReadAt: bp.readAt, Intent: reserved}, nil, 0, 0, 0, now)
	})
	return current && err == nil, err
}

// pbPilotStore writes one model's answer to a pilot window with its spend, in one transaction. held is a
// send charged at its maximum: it counts against the cap (the run's spend) but is not reported usage
// (memory_spend). Only facts that pass the gate are stored (pbFactPasses, in the same transaction): an
// answer arriving after a forget, a deletion or a withdrawal keeps nothing it covers; lines are the texts
// the model read.
func (s *Service) pbPilotStore(db *storage.Store, run store.BackfillRun, windowID string, model peoplebackfill.Model, ans pbAnswer, lines map[string]string,
	spent, held float64, calls int) error {
	now := s.Clock.Now().UTC()
	return db.WithWriterContext(context.Background(), func(tx *sql.Tx) error {
		return s.pbPilotStoreTx(tx, run, windowID, model, ans, lines, spent, held, calls, now)
	})
}

func (s *Service) pbPilotStoreTx(tx *sql.Tx, run store.BackfillRun, windowID string, model peoplebackfill.Model, ans pbAnswer, lines map[string]string,
	spent, held float64, calls int, now time.Time) error {
	runID := run.ID
	cur, ok, err := store.LoadBackfillWindow(tx, runID, windowID)
	if err != nil || !ok {
		return err
	}
	if len(ans.Facts) > 0 {
		one := map[string]pbAnswer{string(model): ans}
		if _, err := s.pbGateAnswers(tx, run.GuildID, runID, one, lines, nil); err != nil {
			return err
		}
		ans = one[string(model)]
	}
	have := pbAnswers(cur.Result)
	have[string(model)] = ans
	cur.Result, _ = json.Marshal(have)
	cur.CostUSD += spent + held
	cur.UpdatedAt = now.Format(time.RFC3339)
	if err := pbSettleTx(tx, runID, cur, spent, calls, now); err != nil {
		return err
	}
	if held > 0 {
		return store.AddBackfillRunSpend(tx, runID, held, now.Format(time.RFC3339))
	}
	return nil
}

// pbFactPasses applies the write gate, read-only, to a stored pilot fact: what a claim of it would face
// when written (evidence current and the speaker's own, read before any edit, consent, tombstones of
// every person the text names, the suppress markers), plus the statement-level forget and hide check.
// A person who withdrew profile consent leaves the pilot as they leave every prompt (pbSendable): no fact
// said by them or naming them stays, not only the facts about them. The pilot keeps, and its review shows,
// only facts that pass. lines (may be nil) are the texts the model read.
func (s *Service) pbFactPasses(tx *sql.Tx, guild, runID string, f episodes.PersonFact, readAt string, lines map[string]string,
	memoryOut, profileOut map[string]bool, names *knownNames) (bool, error) {
	if len(f.By) != 1 {
		return false, nil
	}
	for _, ref := range append([]string{f.About, f.By[0]}, episodes.TextRefs(f.Text)...) {
		if profileOut[ref] {
			return false, nil
		}
	}
	c := store.PersonClaim{GuildID: guild, SubjectRef: f.About, SpeakerRef: f.By[0], Kind: f.Kind, Topic: f.Topic, Text: f.Text,
		Evidence: f.Ev, Source: "backfill:" + runID, Link: f.Link, ReadAt: readAt}
	if lines != nil {
		c.Lines = map[string]string{}
		for _, id := range f.Ev {
			c.Lines[id] = lines[id]
		}
	}
	ok, err := s.personClaimPasses(tx, &c, memoryOut, profileOut, s.naiveZone(), names)
	if err != nil || !ok {
		return false, err
	}
	suppressed, err := s.personStatementSuppressedTx(tx, c)
	return err == nil && !suppressed, err
}

// pbGateAnswers keeps, in place, the facts of a window's answers that pass pbFactPasses; changed reports
// that one was dropped. With only set, a fact it does not select is kept without a check. names may be
// shared by the calls of one transaction (nil: a new cache).
func (s *Service) pbGateAnswers(tx *sql.Tx, guild, runID string, have map[string]pbAnswer, lines map[string]string, names *knownNames,
	only ...func(episodes.PersonFact) bool) (changed bool, err error) {
	if names == nil {
		names = s.knownNames()
	}
	memoryOut, err := withdrawnRefsTx(tx, privacy.Memory)
	if err != nil {
		return false, err
	}
	profileOut, err := withdrawnRefsTx(tx, privacy.Profile)
	if err != nil {
		return false, err
	}
	for m, ans := range have {
		var kept []episodes.PersonFact
		for _, f := range ans.Facts {
			if len(only) > 0 && !only[0](f) {
				kept = append(kept, f)
				continue
			}
			ok, err := s.pbFactPasses(tx, guild, runID, f, ans.ReadAt, lines, memoryOut, profileOut, names)
			if err != nil {
				return false, err
			}
			if ok {
				kept = append(kept, f)
			}
		}
		if len(kept) != len(ans.Facts) {
			ans.Facts, changed = kept, true
			have[m] = ans
		}
	}
	return changed, nil
}

// pbRecheckPilotTx takes out of the stored pilot answers every fact that no longer passes the gate, so
// the pilot's copy of what people said goes with a forget, a hide, a deletion or an edit of a line, and a
// withdrawal of consent, as the claims do. It runs in the caller's transaction, after the caller wrote its
// marker, tombstone, redaction or withdrawal (guild "" checks every server's runs). This is the full pass,
// for the rare member and operator controls (hide, forget); a deleted or edited line and a withdrawal,
// which come often and wait for the writer, use pbRecheckLinesTx and pbRecheckPersonTx.
func (s *Service) pbRecheckPilotTx(tx *sql.Tx, guild string) error {
	return s.pbRecheckScopedTx(tx, guild, nil, "")
}

// pbRecheckLinesTx re-checks only the stored pilot windows that hold one of obs (lines just deleted or
// edited): a fact rests on lines of its own window only, so no other window can change.
func (s *Service) pbRecheckLinesTx(tx *sql.Tx, guild string, obs []string) error {
	if len(obs) == 0 {
		return nil // no stored line changed
	}
	return s.pbRecheckScopedTx(tx, guild, obs, "")
}

// pbRecheckPersonTx re-checks, in every server, only the stored pilot facts that name ref: about them, said
// by them or naming them in the text. A withdrawal changes nothing for a fact that names someone else only
// (its evidence lines are its speaker's own).
func (s *Service) pbRecheckPersonTx(tx *sql.Tx, ref string) error {
	if ref == "" {
		return nil
	}
	return s.pbRecheckScopedTx(tx, "", nil, ref)
}

// pbRecheckSoftTx runs the re-check that follows a member's own change (a deleted or edited line, a
// withdrawal of consent, a correction or item forget) inside a savepoint. If it fails, its own writes are
// rolled back, the failure is logged with counts only (never text: an error may quote a stored answer)
// and the member's change still commits: it is never held back by the pilot copy. The purge is not lost:
// a flag written in the member's transaction (pbPurgePendingKey; guild "" is every server) makes the pilot
// review, a run start, an apply and a grant of consent run the full re-check first (pbPurgePendingTx), so
// a re-grant cannot bring the copy back. A failure to roll back or to write the flag is returned.
func (s *Service) pbRecheckSoftTx(tx *sql.Tx, guild, after string, count int, recheck func() error) error {
	if _, err := tx.Exec(`SAVEPOINT pb_recheck`); err != nil {
		s.Log.Warn("people backfill: pilot copy not re-checked", "after", after, "count", count, "class", string(errclass.Of(err)))
		return s.pbMarkPurgePending(tx, guild)
	}
	if err := recheck(); err != nil {
		s.Log.Warn("people backfill: pilot copy not re-checked", "after", after, "count", count, "class", string(errclass.Of(err)))
		if _, err := tx.Exec(`ROLLBACK TO pb_recheck`); err != nil {
			return err
		}
		if _, err := tx.Exec(`RELEASE pb_recheck`); err != nil {
			return err
		}
		return s.pbMarkPurgePending(tx, guild)
	}
	_, err := tx.Exec(`RELEASE pb_recheck`)
	return err
}

// pbPurgePendingPrefix + guild ("*" for every server) flags a pilot re-check a member's change could not
// run (pbRecheckSoftTx).
const pbPurgePendingPrefix = "people:pilot_purge_pending:"

func pbPurgePendingKey(guild string) string {
	if guild == "" {
		guild = "*"
	}
	return pbPurgePendingPrefix + guild
}

// pbMarkPurgePending writes the flag in the member's transaction.
func (s *Service) pbMarkPurgePending(tx *sql.Tx, guild string) error {
	now := s.Clock.Now().UTC()
	_, err := kvWriteTx(tx, storage.BackendSQLite, pbPurgePendingKey(guild), now.Format(time.RFC3339), now)
	return err
}

// pbPurgePendingTx runs, when a flag is set, the pilot re-check a member's change could not run: the full
// pass over guild's stored pilot answers (every server's when the flag is for every server, or guild is
// ""), then the flag goes. The pilot review, a run start, an apply and a grant of consent call it first; a
// failure is returned and they refuse.
func (s *Service) pbPurgePendingTx(tx *sql.Tx, guild string) error {
	if !tableExists(tx, "people_backfill_window") {
		return nil
	}
	var all, mine, some bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM admin_state WHERE k=?), EXISTS(SELECT 1 FROM admin_state WHERE k=?),
		EXISTS(SELECT 1 FROM admin_state WHERE substr(k,1,?)=?)`, pbPurgePendingKey(""), pbPurgePendingKey(guild),
		len(pbPurgePendingPrefix), pbPurgePendingPrefix).Scan(&all, &mine, &some); err != nil {
		return err
	}
	switch {
	case all || (guild == "" && some):
		if err := s.pbRecheckPilotTx(tx, ""); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM admin_state WHERE substr(k,1,?)=?`, len(pbPurgePendingPrefix), pbPurgePendingPrefix)
		return err
	case mine:
		if err := s.pbRecheckPilotTx(tx, guild); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM admin_state WHERE k=?`, pbPurgePendingKey(guild))
		return err
	}
	return nil
}

// pbPurgePending is pbPurgePendingTx in a writer transaction of its own.
func (s *Service) pbPurgePending(ctx context.Context, db *storage.Store, guild string) error {
	return db.WithWriterContext(ctx, func(tx *sql.Tx) error { return s.pbPurgePendingTx(tx, guild) })
}

// pbRecheckScopedTx is the re-check over the windows of guild that hold one of obs (all when empty), and
// over the facts that name person (all when "").
func (s *Service) pbRecheckScopedTx(tx *sql.Tx, guild string, obs []string, person string) error {
	if !tableExists(tx, "people_backfill_window") {
		return nil
	}
	ws, err := store.BackfillAnsweredFor(tx, guild, obs, person)
	if err != nil {
		return err
	}
	var only []func(episodes.PersonFact) bool
	if person != "" {
		only = append(only, func(f episodes.PersonFact) bool {
			return f.About == person || slices.Contains(f.By, person) || slices.Contains(episodes.TextRefs(f.Text), person)
		})
	}
	guilds := map[string]string{}
	now := s.Clock.Now().UTC().Format(time.RFC3339)
	names := s.knownNames()
	for _, w := range ws {
		g, ok := guilds[w.RunID]
		if !ok {
			run, found, err := store.LoadBackfillRun(tx, w.RunID)
			if err != nil {
				return err
			}
			if found {
				g = run.GuildID
			}
			guilds[w.RunID] = g
		}
		have := pbAnswers(w.Result)
		changed, err := s.pbGateAnswers(tx, g, w.RunID, have, nil, names, only...)
		if err != nil {
			return err
		}
		if !changed {
			continue
		}
		w.Result, _ = json.Marshal(have)
		w.UpdatedAt = now
		if err := store.SaveBackfillWindow(tx, w); err != nil {
			return err
		}
	}
	return nil
}

// pbSettleLeftIntents charges the pilot sends a crash or a restart cut between their intent and their
// answer at their reserved maximum (the host may have run them) and marks them unknown, so the pilot asks
// them again only under a new reservation.
func (s *Service) pbSettleLeftIntents(db *storage.Store, runID string) error {
	now := s.Clock.Now().UTC()
	return db.WithWriterContext(context.Background(), func(tx *sql.Tx) error { return pbSettleIntentsTx(tx, runID, now) })
}

// pbSettleIntentsTx is pbSettleLeftIntents in the caller's transaction: a resumed pilot runs it before it
// sends, and a run superseded by another plan before its stored answers (and the intents with them) are
// dropped, so a possibly billed send stays in the server's total either way.
func pbSettleIntentsTx(tx *sql.Tx, runID string, now time.Time) error {
	ws, err := store.BackfillWindows(tx, runID, true)
	if err != nil {
		return err
	}
	for _, w := range ws {
		have := pbAnswers(w.Result)
		held := 0.0
		for m, ans := range have {
			if ans.Intent <= 0 {
				continue
			}
			held += ans.Intent
			have[m] = pbAnswer{Hash: ans.Hash, ReadAt: ans.ReadAt, Failed: pbUnknownClass, Unknown: true, USD: ans.Intent}
		}
		if held == 0 {
			continue
		}
		w.Result, _ = json.Marshal(have)
		w.CostUSD += held
		w.UpdatedAt = now.Format(time.RFC3339)
		if err := store.SaveBackfillWindow(tx, w); err != nil {
			return err
		}
		if err := store.AddBackfillRunSpend(tx, runID, held, now.Format(time.RFC3339)); err != nil {
			return err
		}
	}
	return nil
}

// pbReviewItem is one claim of the pilot review set (ids only; the text is read when shown).
type pbReviewItem struct {
	Part   string // name | disagreement | hearsay
	Window string
	Model  string
	Index  int
}

// pbReviewSet is the pilot's review set: every link=name fact, every fact the other model gave about
// another person, and a sample of at most pbHearsaySample hearsay facts spread by a hash (the same set
// every time). The other model's corresponding fact is the one on the same evidence with the same kind and
// topic; it disagrees when none of those is about the same person, so two facts of one line given to
// opposite people are caught. A fact with no such counterpart disagrees when no fact of the other model
// sharing an evidence line is about the same person.
func pbReviewSet(ws []store.BackfillWindow) (items []pbReviewItem, names, disagreements, hearsay int) {
	type cand struct {
		item pbReviewItem
		key  string
	}
	var sample []cand
	for _, w := range ws {
		ans := pbAnswers(w.Result)
		models := make([]string, 0, len(ans))
		for m := range ans {
			models = append(models, m)
		}
		sort.Strings(models)
		for _, m := range models {
			for i, f := range ans[m].Facts {
				it := pbReviewItem{Window: w.ID, Model: m, Index: i}
				disagree := false
				for _, o := range models {
					if o == m {
						continue
					}
					overlap, same, matched, matchedSame := false, false, false, false
					for _, g := range ans[o].Facts {
						if !pbOverlap(f.Ev, g.Ev) {
							continue
						}
						overlap = true
						same = same || g.About == f.About
						if store.PersonTopicKey(g.Kind, g.Topic) == store.PersonTopicKey(f.Kind, f.Topic) {
							matched = true
							matchedSame = matchedSame || g.About == f.About
						}
					}
					disagree = disagree || (matched && !matchedSame) || (!matched && overlap && !same)
				}
				self := false
				for _, by := range f.By {
					self = self || by == f.About
				}
				switch {
				case f.Link == episodes.LinkName:
					names++
					it.Part = "name"
					items = append(items, it)
				case disagree:
					disagreements++
					it.Part = "disagreement"
					items = append(items, it)
				case !self:
					hearsay++
					it.Part = "hearsay"
					sum := sha256.Sum256([]byte(w.ID + "\x00" + m + "\x00" + strconv.Itoa(i)))
					sample = append(sample, cand{it, hex.EncodeToString(sum[:8])})
				}
			}
		}
	}
	sort.Slice(sample, func(i, j int) bool { return sample[i].key < sample[j].key })
	for i := 0; i < len(sample) && i < pbHearsaySample; i++ {
		items = append(items, sample[i].item)
	}
	return items, names, disagreements, hearsay
}

func pbOverlap(a, b []string) bool {
	for _, x := range a {
		for _, y := range b {
			if x == y {
				return true
			}
		}
	}
	return false
}

// pbPilotReport is the pilot's report: counts and money only.
func pbPilotReport(q *sql.Tx, runID string) (map[string]any, error) {
	ws, err := store.BackfillWindows(q, runID, true)
	if err != nil {
		return nil, err
	}
	type stat struct {
		answered, facts, rejected, refused, failed, skipped int
		usd                                                 float64
	}
	per := map[string]*stat{}
	for _, m := range pbPilotModels {
		per[string(m)] = &stat{}
	}
	sent := 0
	for _, w := range ws {
		if w.State == store.WindowSkipped && len(w.Result) == 0 {
			continue
		}
		sent++
		for m, a := range pbAnswers(w.Result) {
			st := per[m]
			if st == nil {
				continue
			}
			st.usd += a.USD
			switch {
			case a.Skipped:
				st.skipped++
			case a.Refused:
				st.refused++
			case a.Failed != "":
				st.failed++
			default:
				st.answered++
				st.facts += len(a.Facts)
				st.rejected += a.Rejected
			}
		}
	}
	models := map[string]any{}
	total := 0.0
	for _, m := range pbPilotModels {
		st := per[string(m)]
		rate := 0.0
		if st.facts+st.rejected > 0 {
			rate = float64(st.rejected) / float64(st.facts+st.rejected)
		}
		total += st.usd
		name := "haiku"
		if m == peoplebackfill.ModelSonnet {
			name = "sonnet"
		}
		models[name] = map[string]any{"model": string(m), "answered": st.answered, "facts": st.facts, "rejected": st.rejected,
			"reject_rate": float64(int(rate*1000+0.5)) / 1000, "refused": st.refused, "failed": st.failed, "skipped": st.skipped, "cost_usd": usd(st.usd)}
	}
	items, names, disagreements, hearsay := pbReviewSet(ws)
	return map[string]any{"windows": sent, "models": models, "name_links": names, "disagreements": disagreements, "hearsay": hearsay,
		"review_items": len(items), "cost_usd": usd(total)}, nil
}

// ---------------------------------------------------------------------------
// run
// ---------------------------------------------------------------------------

// pbStartRun is mode=run: after this plan's finished pilot, the chosen model through Message Batches.
func (s *Service) pbStartRun(ctx context.Context, req action.Request, db *storage.Store, in map[string]any) action.Result {
	plan, started, err := s.pbStartedPlan(db, in)
	if err != nil {
		return s.failErr(req, errcode.IO, "error.storage", err, nil)
	}
	if !started {
		rebuilt, changed, fail := s.pbCheckPlan(ctx, req, db, in)
		if changed {
			// a finished pilot goes on when only windows outside it changed (a message deleted or captured
			// while the operator read the pilot): the paid answers are kept
			var ok bool
			if rebuilt, ok, err = s.pbRebasePilot(ctx, db, strVal(in, "confirm", ""), rebuilt); err != nil {
				return s.failErr(req, errcode.IO, "error.storage", err, nil)
			}
			if ok {
				fail = nil
			}
		}
		if fail != nil {
			return *fail
		}
		plan = rebuilt
	}
	// an edit or a withdrawal inside a pilot window keeps the plan's token (its ids and counts), so the
	// stored answers are compared with the prompts as they are now on every start and continue, not only
	// when the token changed: a window that is not the one the operator reviewed needs a new pilot and
	// never goes to a batch (answers already applied are cleared and compare nothing)
	if stale, err := s.pbPilotStale(db, plan); err != nil {
		return s.failErr(req, errcode.IO, "error.storage", err, nil)
	} else if len(stale) > 0 {
		return s.pbPlanChangedFail(req, db, plan)
	}
	// a purge a member's change could not run comes first; while it cannot run, the run does not start
	if err := s.pbPurgePending(ctx, db, plan.Params.Guild); err != nil {
		return s.failErr(req, errcode.IO, "error.storage", err, nil)
	}
	model, ok := pbModels[strVal(in, "model", "")]
	if !ok {
		return action.Fail(req, errcode.InvalidInput, "error.invalid_input", s.msg(req, "error.invalid_input"), map[string]any{"field": "model", "allowed": "haiku|sonnet"})
	}
	pbLoops.Lock()
	defer pbLoops.Unlock()
	runs, err := store.BackfillRuns(db.Reader(), plan.Params.Guild)
	if err != nil {
		return s.failErr(req, errcode.IO, "error.storage", err, nil)
	}
	var run *store.BackfillRun
	for i, r := range runs {
		if r.Token != plan.Token && (r.State == store.BackfillPiloting || r.State == store.BackfillSubmitted) {
			return action.Fail(req, errcode.ConfigConflict, "people_backfill.busy", s.msg(req, "people_backfill.busy"), map[string]any{"run": pbRunJSON(db, r)})
		}
		if r.Token == plan.Token && r.PilotDone && run == nil &&
			(r.State == store.BackfillPiloted || r.State == store.BackfillStopped || r.State == store.BackfillSubmitted) {
			run = &runs[i]
		}
	}
	if run == nil {
		return action.Fail(req, errcode.InvalidInput, "people_backfill.no_pilot", s.msg(req, "people_backfill.no_pilot"), nil)
	}
	if run.Model != "" && run.Model != string(model) {
		return action.Fail(req, errcode.InvalidInput, "error.invalid_input", s.msg(req, "error.invalid_input"), map[string]any{"field": "model", "run_model": run.Model})
	}
	if want := strVal(in, "provider", ""); want != "" && want != run.Provider {
		return action.Fail(req, errcode.InvalidInput, "error.invalid_input", s.msg(req, "error.invalid_input"), map[string]any{"field": "provider", "run_provider": run.Provider})
	}
	_, a, err := s.pbAdapter(s.Doc(), run.Provider)
	if err != nil {
		return s.pbProviderFail(req, err)
	}
	requeue := boolVal(in, "requeue_unknown")
	if l := pbLoops.m[s][run.ID]; l != nil {
		// a worker is on it (a resumed one only polls): let it send again
		l.submit.Store(true)
		if requeue {
			l.requeue.Store(true)
		}
		select {
		case l.wake <- struct{}{}:
		default:
		}
		return action.OK(req, map[string]any{"mode": "run", "run": pbRunJSON(db, *run)})
	}
	if run.State != store.BackfillSubmitted {
		from := run.State
		run.State, run.Model, run.StoppedBy, run.UpdatedAt = store.BackfillSubmitted, string(model), "", s.Clock.Now().UTC().Format(time.RFC3339)
		if err := db.WithWriterContext(ctx, func(tx *sql.Tx) error { return store.SaveBackfillRun(tx, *run, from) }); err != nil {
			return s.failErr(req, errcode.IO, "error.storage", err, nil)
		}
	}
	runID := run.ID
	if !s.pbStartLocked(runID, "people-backfill-run", true, func(ctx context.Context, l *pbLoop) {
		if requeue {
			l.requeue.Store(true)
		}
		s.pbRunLoop(ctx, runID, a, l)
	}) {
		return action.Fail(req, errcode.FeatureDisabled, "people_backfill.unavailable", s.msg(req, "people_backfill.unavailable"), nil)
	}
	s.Log.Info("people backfill: run started", "run", runID, "model", string(model))
	return action.OK(req, map[string]any{"mode": "run", "run": pbRunJSON(db, *run)})
}

// pbRebasePilot moves the finished, not yet started pilot run of token confirm onto plan, the plan as it
// is now, when plan still holds every pilot window: windows outside the pilot are replaced by the plan's,
// the pilot windows keep their stored answers (an answer whose prompt changed is not applied, and the
// window goes out in a batch). The run takes the plan's token. False: no such run, or a pilot window is
// gone (a new pilot is needed).
func (s *Service) pbRebasePilot(ctx context.Context, db *storage.Store, confirm string, plan pbPlan) (pbPlan, bool, error) {
	pbLoops.Lock()
	defer pbLoops.Unlock()
	runs, err := store.BackfillRuns(db.Reader(), plan.Params.Guild, store.BackfillPiloted, store.BackfillStopped)
	if err != nil || confirm == "" {
		return plan, false, err
	}
	var run *store.BackfillRun
	for i, r := range runs {
		var was pbParams
		// the same plan (server, rooms, range and cap), changed only in its lines
		same := json.Unmarshal(r.Params, &was) == nil && was.Guild == plan.Params.Guild && slices.Equal(was.Rooms, plan.Params.Rooms) &&
			was.Since == plan.Params.Since && was.Until == plan.Params.Until && was.BudgetUSD == plan.Params.BudgetUSD
		if same && r.Token == confirm && r.PilotDone && r.Model == "" && pbLoops.m[s][r.ID] == nil && !pbHasInFlight(r) {
			run = &runs[i]
			break
		}
	}
	if run == nil {
		return plan, false, nil
	}
	byID := map[string]pbWindow{}
	for _, w := range plan.Windows {
		byID[w.ID] = w
	}
	// a pilot window that kept its id while its lines changed (one inside it gone or captured late, the
	// id being its room, first and last line) or while its prompt changed (an edit, a withdrawal) is no
	// longer the window the pilot reviewed: a new pilot is needed, it is never sent straight to a batch
	pilots, err := store.BackfillWindows(db.Reader(), run.ID, true)
	if err != nil {
		return plan, false, err
	}
	for _, w := range pilots {
		if changed, err := s.pbPilotWindowChanged(db, run.GuildID, w, byID); err != nil || changed {
			return plan, false, err
		}
	}
	now := s.Clock.Now().UTC().Format(time.RFC3339)
	ok := true
	err = db.WithWriterContext(ctx, func(tx *sql.Tx) error {
		have, err := store.BackfillWindows(tx, run.ID, false)
		if err != nil {
			return err
		}
		kept := map[string]bool{}
		for _, w := range have {
			if w.Pilot {
				if pw, in := byID[w.ID]; !in || !slices.Equal(pw.Obs, w.Obs) {
					ok = false
					return nil
				}
			}
		}
		for _, w := range have {
			pw, in := byID[w.ID]
			if !in {
				if err := store.DeleteBackfillWindow(tx, run.ID, w.ID); err != nil {
					return err
				}
				continue
			}
			kept[w.ID] = true
			w.Seq, w.Lines, w.Obs, w.UpdatedAt = pw.Seq, pw.Lines, pw.Obs, now
			w.FirstAt, w.LastAt = pw.First.UTC().Format(time.RFC3339Nano), pw.Last.UTC().Format(time.RFC3339Nano)
			if w.State == store.WindowQueued || w.State == store.WindowSkipped {
				w.State = store.WindowQueued
				if pw.Skipped {
					w.State = store.WindowSkipped
				}
			}
			if err := store.SaveBackfillWindow(tx, w); err != nil {
				return err
			}
		}
		var add []store.BackfillWindow
		for _, w := range plan.Windows {
			if kept[w.ID] {
				continue
			}
			state := store.WindowQueued
			if w.Skipped {
				state = store.WindowSkipped
			}
			add = append(add, store.BackfillWindow{RunID: run.ID, ID: w.ID, Room: w.Room, Seq: w.Seq, Lines: w.Lines, Obs: w.Obs,
				FirstAt: w.First.UTC().Format(time.RFC3339Nano), LastAt: w.Last.UTC().Format(time.RFC3339Nano), State: state, UpdatedAt: now})
		}
		if err := store.InsertBackfillWindows(tx, add); err != nil {
			return err
		}
		from := run.State
		run.Token, run.Windows, run.UpdatedAt = plan.Token, len(plan.Windows), now
		run.Params, _ = json.Marshal(plan.Params)
		return store.SaveBackfillRun(tx, *run, from)
	})
	if err != nil || !ok {
		return plan, false, err
	}
	s.Log.Info("people backfill: pilot kept for a changed plan", "run", run.ID, "windows", len(plan.Windows))
	return plan, true, nil
}

// pbPilotWindowChanged reports whether a stored pilot window is not in plan any more as the pilot saw it:
// gone, holding other lines under the same id, or giving another prompt than the one its stored answers
// were given (a window the pilot found nothing to send in that now has something, or the reverse).
func (s *Service) pbPilotWindowChanged(db *storage.Store, guild string, w store.BackfillWindow, plan map[string]pbWindow) (bool, error) {
	pw, in := plan[w.ID]
	if !in || !slices.Equal(pw.Obs, w.Obs) {
		return true, nil
	}
	bp, err := s.pbBuildPrompt(db, guild, w)
	if err != nil {
		return false, err
	}
	for _, a := range pbAnswers(w.Result) {
		switch {
		case a.Skipped:
			if bp.ok {
				return true, nil
			}
		case !bp.ok || a.Hash != bp.hash:
			return true, nil
		}
	}
	return false, nil
}

// pbPilotStale are the finished pilot runs of plan's token (by id), piloted or stopped, holding a queued
// pilot window whose stored answers no longer fit the window as it is now (pbPilotWindowChanged). A plan without
// windows (a started run's, not built again) compares each window with its own stored lines.
func (s *Service) pbPilotStale(db *storage.Store, plan pbPlan) (map[string]bool, error) {
	runs, err := store.BackfillRuns(db.Reader(), plan.Params.Guild, store.BackfillPiloted, store.BackfillStopped)
	if err != nil {
		return nil, err
	}
	byID := map[string]pbWindow{}
	for _, w := range plan.Windows {
		byID[w.ID] = w
	}
	stale := map[string]bool{}
	for _, r := range runs {
		if r.Token != plan.Token || !r.PilotDone {
			continue
		}
		pilots, err := store.BackfillWindows(db.Reader(), r.ID, true, store.WindowQueued) // the ones still to apply or send
		if err != nil {
			return nil, err
		}
		for _, w := range pilots {
			in := byID
			if len(plan.Windows) == 0 {
				in = map[string]pbWindow{w.ID: {ID: w.ID, Obs: w.Obs}}
			}
			changed, err := s.pbPilotWindowChanged(db, r.GuildID, w, in)
			if err != nil {
				return nil, err
			}
			if changed {
				stale[r.ID] = true
				break
			}
		}
	}
	return stale, nil
}

// pbPlanChangedFail is the plan_changed refusal with the plan's dry-run output: a new pilot is needed.
func (s *Service) pbPlanChangedFail(req action.Request, db *storage.Store, plan pbPlan) action.Result {
	spent, _ := pbGuildSpent(db.Reader(), plan.Params.Guild)
	return action.Fail(req, errcode.StaleRevision, "people_backfill.plan_changed", s.msg(req, "people_backfill.plan_changed"),
		map[string]any{"dry_run": s.pbDryRunOutput(plan, spent)})
}

// pbStartedPlan is the plan of a run that already started (a model chosen) whose token confirm names:
// continuing it reads its own stored windows, so the plan is not built again (members delete and edit
// messages during a long run, and each window is checked again when it is applied).
func (s *Service) pbStartedPlan(db *storage.Store, in map[string]any) (pbPlan, bool, error) {
	confirm := strVal(in, "confirm", "")
	guild, err := pbGuild(db, in)
	if err != nil || guild == "" || confirm == "" {
		return pbPlan{}, false, err
	}
	runs, err := store.BackfillRuns(db.Reader(), guild, store.BackfillStopped, store.BackfillSubmitted)
	if err != nil {
		return pbPlan{}, false, err
	}
	for _, r := range runs {
		if r.Token == confirm && r.Model != "" && r.PilotDone {
			return pbPlan{Params: pbParams{Guild: guild}, Token: r.Token}, true, nil
		}
	}
	return pbPlan{}, false, nil
}

// pbRunLoop drives a run: it settles the batches in flight and, while it may send, submits the next
// one under the cap. It stops when nothing is left, when the cap is reached, or (a worker that may not
// send) once nothing is in flight.
func (s *Service) pbRunLoop(ctx context.Context, runID string, a *openai.Adapter, l *pbLoop) {
	db, err := s.adminDB()
	if err != nil {
		return
	}
	fails := 0
	pilotDone := false
	for {
		if l.submit.Load() && !pilotDone {
			if err := s.pbApplyPilot(ctx, db, runID); err != nil {
				if ctx.Err() != nil {
					return
				}
				if errors.Is(err, errPilotChanged) {
					s.Log.Warn("people backfill: a pilot window changed since the pilot; the run stops for a new pilot", "run", runID)
					s.pbStop(db, runID, l, "plan_changed")
					return
				}
				s.Log.Warn("people backfill: pilot answers not applied", "run", runID, "err", err)
			} else {
				pilotDone = true
			}
		}
		done, wait, err := s.pbStep(ctx, db, runID, a, l)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			fails++
			s.Log.Warn("people backfill: step failed", "run", runID, "fails", fails, "class", string(errclass.Of(err)), "err", err)
			if fails >= pbStopFails {
				s.pbStop(db, runID, l, "error")
				return
			}
			wait = true
		} else {
			fails = 0
		}
		if done {
			return
		}
		if !wait {
			continue
		}
		t := time.NewTimer(pbPollInterval())
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-l.wake:
			t.Stop()
		case <-t.C:
		}
	}
}

// pbStop ends a run's worker with the run stopped (the rest stays queued).
func (s *Service) pbStop(db *storage.Store, runID string, l *pbLoop, by string) {
	pbLoops.Lock()
	defer pbLoops.Unlock()
	s.pbEndLocked(db, runID, l, store.BackfillStopped, by)
}

// pbEndLocked moves a submitted run to state (pbLoops held) and drops its worker.
func (s *Service) pbEndLocked(db *storage.Store, runID string, l *pbLoop, state, by string) {
	err := db.WithWriterContext(context.Background(), func(tx *sql.Tx) error {
		run, ok, err := store.LoadBackfillRun(tx, runID)
		if err != nil || !ok {
			return err
		}
		run.State, run.StoppedBy, run.UpdatedAt = state, by, s.Clock.Now().UTC().Format(time.RFC3339)
		return store.SaveBackfillRun(tx, run, store.BackfillSubmitted)
	})
	if err != nil && !errors.Is(err, store.ErrBackfillRunState) {
		s.Log.Warn("people backfill: run state not saved", "run", runID, "err", err)
	}
	if pbLoops.m[s][runID] == l {
		delete(pbLoops.m[s], runID)
	}
	s.Log.Info("people backfill: run ended", "run", runID, "state", state, "stopped_by", by)
}

// pbSaveBatches writes a run's batches list (the run must still be submitted).
func (s *Service) pbSaveBatches(ctx context.Context, db *storage.Store, runID string, bs []pbBatch, tx *sql.Tx) error {
	save := func(tx *sql.Tx) error {
		run, ok, err := store.LoadBackfillRun(tx, runID)
		if err != nil || !ok {
			return err
		}
		run.Batches, _ = json.Marshal(bs)
		run.UpdatedAt = s.Clock.Now().UTC().Format(time.RFC3339)
		return store.SaveBackfillRun(tx, run, store.BackfillSubmitted)
	}
	if tx != nil {
		return save(tx)
	}
	return db.WithWriterContext(ctx, save)
}

// pbStep is one turn of a run's worker. done ends the worker; wait sleeps until the next poll.
func (s *Service) pbStep(ctx context.Context, db *storage.Store, runID string, a *openai.Adapter, l *pbLoop) (done, wait bool, err error) {
	run, ok, err := store.LoadBackfillRun(db.Reader(), runID)
	if err != nil {
		return false, true, err
	}
	if !ok || run.State != store.BackfillSubmitted {
		return true, false, nil
	}
	model := peoplebackfill.Model(run.Model)
	batches := pbDecodeBatches(run.Batches)
	inflight, unknown, changed := false, false, false
	for i := range batches {
		b := &batches[i]
		switch b.State {
		case pbBatchSubmitting, pbBatchUnknown:
			if b.State == pbBatchUnknown && l.requeue.Load() {
				// the operator checked the host's batch list and found it did not run; that is not proof, so
				// its reserved maximum stays charged
				if err := s.pbReleaseBatch(ctx, db, runID, batches, i); err != nil {
					return false, true, err
				}
				continue
			}
			ref := openai.BatchRef{API: a.API, BaseURL: a.BaseURL, Kind: openai.BatchChat, Model: b.Model, Count: b.Windows, SubmitKey: b.Key}
			if b.Ref != nil {
				ref = *b.Ref
			}
			if t, err := time.Parse(time.RFC3339Nano, b.At); err == nil && ref.SubmittedAt.IsZero() {
				ref.SubmittedAt = t
			}
			found, err := a.ReconcileBatch(ctx, ref)
			switch {
			case err == nil:
				b.Ref, b.State, changed, inflight = &found, pbBatchSubmitted, true, true
			case errors.Is(err, openai.ErrBatchNotSubmitted):
				if err := s.pbRequeueBatch(ctx, db, runID, b.Key, false); err != nil {
					return false, true, err
				}
				b.State, changed = pbBatchFailed, true
			default:
				if b.State != pbBatchUnknown {
					b.State, changed = pbBatchUnknown, true
				}
				unknown = true
			}
		case pbBatchSubmitted:
			st, err := a.PollBatch(ctx, *b.Ref)
			if err != nil {
				return false, true, err
			}
			if !st.State.Final() {
				inflight = true
				continue
			}
			if st.State == openai.BatchFailed {
				if err := s.pbRequeueBatch(ctx, db, runID, b.Key, false); err != nil {
					return false, true, err
				}
				b.State, changed = pbBatchFailed, true
				continue
			}
			outs, err := a.BatchResults(ctx, *b.Ref)
			if err != nil {
				return false, true, err
			}
			if err := s.pbApplyBatch(ctx, db, run, b.Key, model, outs); err != nil {
				return false, true, err
			}
			// the terminal state is saved before the host's copy is deleted: a crash in between leaves an
			// applied batch whose delete is tried again, never a submitted reference to a deleted batch
			b.State, changed = pbBatchApplied, true
			if err := s.pbSaveBatches(ctx, db, runID, batches, nil); err != nil {
				return false, true, err
			}
			b.Cleaned = a.CleanupBatch(ctx, *b.Ref) == nil
		case pbBatchApplied:
			if !b.Cleaned && b.Ref != nil && a.CleanupBatch(ctx, *b.Ref) == nil {
				b.Cleaned, changed = true, true
			}
		}
	}
	l.requeue.Store(false) // the operator's release covers the submissions unknown when it was given
	if changed {
		if err := s.pbSaveBatches(ctx, db, runID, batches, nil); err != nil {
			return false, true, err
		}
	}
	if unknown {
		l.submit.Store(false)
		l.stop = "submit_unknown"
	}
	if !l.submit.Load() {
		if inflight {
			return false, true, nil
		}
		pbLoops.Lock()
		defer pbLoops.Unlock()
		if l.submit.Load() && !unknown {
			return false, false, nil // the operator asked to go on meanwhile
		}
		by := l.stop
		if by == "" {
			by = "restart"
		}
		state := store.BackfillStopped
		if !unknown && by == "restart" {
			if c, err := store.CountBackfillWindows(db.Reader(), runID); err == nil && c.States[store.WindowQueued]+c.States[store.WindowSubmitted] == 0 {
				state, by = store.BackfillDone, ""
			}
		}
		s.pbEndLocked(db, runID, l, state, by)
		return true, false, nil
	}
	return s.pbSubmit(ctx, db, runID, a, l, inflight)
}

// pbSubmit sends the next batch when the cap allows it.
func (s *Service) pbSubmit(ctx context.Context, db *storage.Store, runID string, a *openai.Adapter, l *pbLoop, inflight bool) (done, wait bool, err error) {
	run, ok, err := store.LoadBackfillRun(db.Reader(), runID)
	if err != nil || !ok {
		return !ok && err == nil, true, err
	}
	model := peoplebackfill.Model(run.Model)
	batches := pbDecodeBatches(run.Batches)
	reserved := 0.0
	for _, b := range batches {
		if b.inFlight() {
			reserved += b.MaxUSD
		}
	}
	queued, err := store.BackfillQueue(db.Reader(), runID, pbMaxBatch)
	if err != nil {
		return false, true, err
	}
	spent, err := pbGuildSpent(db.Reader(), run.GuildID) // the cap is the server's total across its runs
	if err != nil {
		return false, true, err
	}
	if len(queued) == 0 {
		if inflight {
			return false, true, nil
		}
		pbLoops.Lock()
		defer pbLoops.Unlock()
		c, err := store.CountBackfillWindows(db.Reader(), runID)
		if err != nil {
			return false, true, err
		}
		if c.States[store.WindowSubmitted] > 0 {
			return false, true, nil
		}
		// the plan goes before the run reads done, so no one who sees the run done still finds its plan
		var plan pbParams
		if ok, _ := s.kvGet(pbPlanKey+run.GuildID, &plan); ok && plan.Token == run.Token {
			_ = s.kvDelete(pbPlanKey + run.GuildID)
		}
		s.pbEndLocked(db, runID, l, store.BackfillDone, "")
		return true, false, nil
	}
	type sent struct {
		w    store.BackfillWindow
		bp   pbPrompt
		item openai.BatchItem
		max  float64
	}
	var items []openai.BatchItem
	var picked []sent
	var skipped []store.BackfillWindow
	next := 0.0
	full := false
	for _, w := range queued {
		bp, err := s.pbBuildPrompt(db, run.GuildID, w)
		if err != nil {
			return false, true, err
		}
		if !bp.ok {
			skipped = append(skipped, w)
			continue
		}
		if pbBuilt != nil {
			pbBuilt(w.ID)
		}
		v := pbMaxCost(bp, model, peoplebackfill.ModeBatch)
		if !peoplebackfill.CanSubmit(spent, reserved, next+v, run.BudgetUSD) {
			full = true
			break
		}
		next += v
		r := pbRequest(model, bp)
		items = append(items, openai.BatchItem{ID: w.ID, Chat: &r})
		picked = append(picked, sent{w, bp, items[len(items)-1], v})
	}
	for _, w := range skipped {
		if err := s.pbSettleWindow(ctx, db, runID, w, store.WindowSkipped, 0, 0); err != nil {
			return false, true, err
		}
	}
	if len(items) == 0 {
		if !full {
			return false, false, nil // only windows with nothing to read were left on this page
		}
		if inflight {
			return false, true, nil // settling the batches in flight frees their reservation
		}
		pbLoops.Lock()
		defer pbLoops.Unlock()
		s.pbEndLocked(db, runID, l, store.BackfillStopped, "budget")
		return true, false, nil
	}
	var kb [8]byte
	_, _ = rand.Read(kb[:])
	now := s.Clock.Now().UTC()
	b := pbBatch{Key: "pbb_" + hex.EncodeToString(kb[:]), State: pbBatchSubmitting, Model: string(model), At: now.Format(time.RFC3339Nano)}
	// the intent first: after a crash between this and the create call the batch is reconciled, never sent
	// twice. The same transaction checks each prompt is still current (pbPromptCurrent): a window whose
	// line was deleted, edited or withdrawn since its build stays queued and is built again.
	err = db.WithWriterContext(ctx, func(tx *sql.Tx) error {
		var keep []sent
		for _, p := range picked {
			ok, err := s.pbPromptCurrent(tx, run.GuildID, p.bp)
			if err != nil {
				return err
			}
			if ok {
				keep = append(keep, p)
			}
		}
		picked, items = keep, nil
		for _, p := range picked {
			items = append(items, p.item)
			b.MaxUSD += p.max
		}
		if len(items) == 0 {
			return nil
		}
		b.Windows = len(items)
		batches = append(batches, b)
		for _, p := range picked {
			w := p.w
			w.State, w.Batch, w.PromptHash, w.ReadAt, w.UpdatedAt = store.WindowSubmitted, b.Key, p.bp.hash, p.bp.readAt, now.Format(time.RFC3339)
			w.Attempts++
			if err := store.SaveBackfillWindow(tx, w); err != nil {
				return err
			}
		}
		return s.pbSaveBatches(ctx, db, runID, batches, tx)
	})
	if err != nil {
		return false, true, err
	}
	if len(items) == 0 {
		return false, false, nil // every prompt changed since its build: the next step builds them again
	}
	// a shutdown does not cut the create call: a cut call leaves a batch the host may run and bill whose
	// results nobody can read (Anthropic keeps no key to find it by); Close waits for it, bounded
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pbCreateTimeout)
	ref, err := a.SubmitBatch(cctx, openai.BatchChat, string(model), items, b.Key)
	cancel()
	last := &batches[len(batches)-1]
	var unk *openai.SubmitUnknownError
	switch {
	case err == nil:
		last.Ref, last.State = &ref, pbBatchSubmitted
	case errors.As(err, &unk):
		last.Ref, last.State = &unk.Ref, pbBatchUnknown
	default:
		// a definite refusal of the create call: nothing was sent; the windows go back and the run stops
		// once nothing is in flight
		if rerr := s.pbRequeueBatch(context.Background(), db, runID, b.Key, true); rerr != nil {
			return false, true, rerr
		}
		last.State = pbBatchFailed
		l.submit.Store(false)
		l.stop = "error"
		s.Log.Warn("people backfill: batch not accepted", "run", runID, "class", string(errclass.Of(err)), "err", err)
	}
	if serr := s.pbSaveBatches(context.Background(), db, runID, batches, nil); serr != nil {
		return false, true, serr
	}
	s.Log.Info("people backfill: batch sent", "run", runID, "windows", len(items), "state", last.State)
	return false, false, nil
}

// pbReleaseBatch releases the unknown batch batches[i] in one transaction: its windows go back to the
// queue, its reserved maximum is charged to the run (not to memory_spend: no usage was reported), and the
// batch list is saved with it released.
func (s *Service) pbReleaseBatch(ctx context.Context, db *storage.Store, runID string, batches []pbBatch, i int) error {
	b := &batches[i]
	now := s.Clock.Now().UTC()
	b.State = pbBatchReleased
	return db.WithWriterContext(ctx, func(tx *sql.Tx) error {
		ws, err := store.BackfillBatchWindows(tx, runID, b.Key)
		if err != nil {
			return err
		}
		for _, w := range ws {
			w.State, w.Batch, w.UpdatedAt = store.WindowQueued, "", now.Format(time.RFC3339)
			if w.Attempts >= pbMaxAttempts {
				w.State = store.WindowFailed
			}
			if err := store.SaveBackfillWindow(tx, w); err != nil {
				return err
			}
		}
		if err := store.AddBackfillRunSpend(tx, runID, b.MaxUSD, now.Format(time.RFC3339)); err != nil {
			return err
		}
		return s.pbSaveBatches(ctx, db, runID, batches, tx)
	})
}

// pbRequeueBatch sends a batch's unsettled windows back to the queue (unsent: they never left, so the
// send is not counted).
func (s *Service) pbRequeueBatch(ctx context.Context, db *storage.Store, runID, key string, unsent bool) error {
	ws, err := store.BackfillBatchWindows(db.Reader(), runID, key)
	if err != nil {
		return err
	}
	for _, w := range ws {
		if unsent {
			w.Attempts = max(0, w.Attempts-1)
		}
		if err := s.pbRequeue(ctx, db, runID, w, 0, 0); err != nil {
			return err
		}
	}
	return nil
}

// pbApplyBatch applies a finished batch's outcomes, matched by custom_id (the host's order is not the
// items'). A window without an outcome, an expired or failed item, or a window whose prompt changed
// since it was sent goes back to the queue; a refusal is counted and skipped.
func (s *Service) pbApplyBatch(ctx context.Context, db *storage.Store, run store.BackfillRun, key string, model peoplebackfill.Model, outs []openai.BatchOutcome) error {
	if err := s.pbPurgePending(ctx, db, run.GuildID); err != nil {
		return err // a purge a member's change could not run comes first
	}
	byID := make(map[string]openai.BatchOutcome, len(outs))
	for _, o := range outs {
		byID[o.ID] = o
	}
	ws, err := store.BackfillBatchWindows(db.Reader(), run.ID, key)
	if err != nil {
		return err
	}
	for _, w := range ws {
		o, ok := byID[w.ID]
		if !ok {
			if err := s.pbRequeue(ctx, db, run.ID, w, 0, 0); err != nil {
				return err
			}
			continue
		}
		spent, calls := 0.0, 0
		if o.Chat != nil {
			spent, calls = pbSettle(o.Chat, model, peoplebackfill.ModeBatch), 1
		}
		switch {
		case errors.Is(o.Err, openai.ErrRefused):
			err = s.pbSettleWindow(ctx, db, run.ID, w, store.WindowRefused, spent, calls)
		case o.Err != nil || o.Chat == nil || !pbComplete(*o.Chat):
			// an error, or an answer cut at its output limit or not the people list: billed, never coverage;
			// sent again until pbMaxAttempts, then failed
			err = s.pbRequeue(ctx, db, run.ID, w, spent, calls)
		default:
			bp, berr := s.pbBuildPrompt(db, run.GuildID, w)
			switch {
			case berr != nil:
				return berr
			case !bp.ok:
				err = s.pbSettleWindow(ctx, db, run.ID, w, store.WindowSkipped, spent, calls)
			case bp.hash != w.PromptHash:
				err = s.pbRequeue(ctx, db, run.ID, w, spent, calls) // a line changed or went since it was sent
			default:
				facts, rejected := pbFacts(bp, o.Chat.Content)
				err = s.pbApply(ctx, db, run.ID, run.GuildID, w, facts, rejected, bp, w.ReadAt, spent, calls)
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// pbApplyPilot applies the chosen model's stored pilot answers once a run starts, then drops every
// stored answer (the review set is gone with them). A window whose prompt changed, or whose answer
// failed, stays queued and goes out in a batch. The pilot's spend is already counted.
// errPilotChanged: a pilot window's prompt is not the one its stored answers were given for.
var errPilotChanged = errors.New("people backfill: a pilot window changed since the pilot")

func (s *Service) pbApplyPilot(ctx context.Context, db *storage.Store, runID string) error {
	run, ok, err := store.LoadBackfillRun(db.Reader(), runID)
	if err != nil || !ok {
		return err
	}
	// a purge a member's change could not run comes first: nothing of the stored copy is applied before it
	if err := s.pbPurgePending(ctx, db, run.GuildID); err != nil {
		return err
	}
	ws, err := store.BackfillWindows(db.Reader(), runID, true, store.WindowQueued)
	if err != nil {
		return err
	}
	// every answer is compared before any is applied: a window whose prompt changed since the pilot (an
	// edit, a withdrawal) is not the one the operator reviewed, and neither its answer nor a batch is used
	// for it; nothing is applied and the run stops for a new pilot
	built := map[string]pbPrompt{}
	for _, w := range ws {
		have := pbAnswers(w.Result)
		ans, ok := have[run.Model]
		refused := false
		for _, a := range have {
			refused = refused || a.Refused
		}
		if refused || !ok || ans.Failed != "" || ans.Skipped {
			continue
		}
		bp, berr := s.pbBuildPrompt(db, run.GuildID, w)
		if berr != nil {
			return berr
		}
		if !bp.ok || bp.hash != ans.Hash {
			return errPilotChanged
		}
		built[w.ID] = bp
	}
	for _, w := range ws {
		have := pbAnswers(w.Result)
		ans, ok := have[run.Model]
		refused := false
		for _, a := range have {
			refused = refused || a.Refused // a refusal by either model is not applied through the other's answer
		}
		if !refused && (!ok || ans.Failed != "") {
			continue
		}
		switch {
		case refused:
			err = s.pbSettleWindow(ctx, db, runID, w, store.WindowRefused, 0, 0)
		case ans.Skipped:
			err = s.pbSettleWindow(ctx, db, runID, w, store.WindowSkipped, 0, 0)
		default:
			bp := built[w.ID]
			w.Result = nil
			err = s.pbApply(ctx, db, runID, run.GuildID, w, ans.Facts, ans.Rejected, bp, ans.ReadAt, 0, 0)
		}
		if err != nil {
			return err
		}
	}
	return db.WithWriterContext(ctx, func(tx *sql.Tx) error {
		return store.ClearBackfillResults(tx, runID, s.Clock.Now().UTC().Format(time.RFC3339))
	})
}

// ---------------------------------------------------------------------------
// restart
// ---------------------------------------------------------------------------

// resumePeopleBackfill runs at start (ResumeJobs): a pilot a restart cut is marked stopped (the operator
// resumes it), and the batches of a run an operator started are polled and applied. Nothing new is
// created or sent.
func (s *Service) resumePeopleBackfill(ctx context.Context) {
	if s.practice {
		return
	}
	db, err := s.adminDB()
	if err != nil || !db.IsSQLite() {
		return
	}
	runs, err := store.BackfillRuns(db.Reader(), "", store.BackfillPiloting, store.BackfillSubmitted)
	if err != nil {
		return // the tables exist from the first start on; a read error leaves the runs as they are
	}
	pbLoops.Lock()
	defer pbLoops.Unlock()
	now := s.Clock.Now().UTC().Format(time.RFC3339)
	for _, run := range runs {
		if pbLoops.m[s][run.ID] != nil {
			continue
		}
		switch run.State {
		case store.BackfillPiloting:
			run.State, run.StoppedBy, run.UpdatedAt = store.BackfillStopped, "restart", now
			if err := db.WithWriterContext(ctx, func(tx *sql.Tx) error { return store.SaveBackfillRun(tx, run, store.BackfillPiloting) }); err != nil {
				s.Log.Warn("people backfill: cut pilot not marked", "run", run.ID, "err", err)
			}
		case store.BackfillSubmitted:
			_, a, err := s.pbAdapter(s.Doc(), run.Provider)
			if err != nil {
				s.Log.Warn("people backfill: run not resumed, provider unavailable", "run", run.ID)
				continue
			}
			runID := run.ID
			s.pbStartLocked(runID, "people-backfill-poll", false, func(ctx context.Context, l *pbLoop) { s.pbRunLoop(ctx, runID, a, l) })
		}
	}
}

// ---------------------------------------------------------------------------
// review (console only)
// ---------------------------------------------------------------------------

var pbRefPattern = regexp.MustCompile(`\{@([^{}]+)\}`)

// peopleBackfillReview is memory.people.backfill.review: the pilot's review set, rendered for the
// console with the labels the prompt showed. It is never logged. Each item is checked again: a window
// whose lines changed, or a fact the write gate refuses now (a withdrawal, a tombstone, a forget or hide
// marker), is left out (counted in dropped).
func (s *Service) peopleBackfillReview(ctx context.Context, req action.Request, db *storage.Store, in map[string]any) action.Result {
	run, ok, err := s.pbFindRun(db, in)
	if err != nil {
		return s.failErr(req, errcode.IO, "error.storage", err, nil)
	}
	out := map[string]any{"items": []any{}, "dropped": 0, "available": false}
	if !ok {
		return action.OK(req, out)
	}
	out["run_id"] = run.ID
	if !run.PilotDone || run.Model != "" || (run.State != store.BackfillPiloted && run.State != store.BackfillStopped) {
		return action.OK(req, out) // no pilot yet, or the run started and the answers are gone
	}
	// a purge a member's change could not run comes first; while it cannot run, nothing is shown
	if err := s.pbPurgePending(ctx, db, run.GuildID); err != nil {
		return s.failErr(req, errcode.IO, "error.storage", err, nil)
	}
	ws, err := store.BackfillWindows(db.Reader(), run.ID, true)
	if err != nil {
		return s.failErr(req, errcode.IO, "error.storage", err, nil)
	}
	items, _, _, _ := pbReviewSet(ws)
	byID := map[string]store.BackfillWindow{}
	for _, w := range ws {
		byID[w.ID] = w
	}
	type candidate struct {
		it  pbReviewItem
		f   episodes.PersonFact
		ans pbAnswer
		bp  pbPrompt
	}
	prompts := map[string]pbPrompt{}
	var cands []candidate
	dropped := 0
	for _, it := range items {
		w := byID[it.Window]
		ans := pbAnswers(w.Result)[it.Model]
		if it.Index >= len(ans.Facts) {
			dropped++
			continue
		}
		bp, seen := prompts[w.ID]
		if !seen {
			bp, err = s.pbBuildPrompt(db, run.GuildID, w)
			if err != nil {
				return s.failErr(req, errcode.IO, "error.storage", err, nil)
			}
			prompts[w.ID] = bp
		}
		if !bp.ok || bp.hash != ans.Hash {
			dropped++
			continue
		}
		cands = append(cands, candidate{it, ans.Facts[it.Index], ans, bp})
	}
	// every fact through the write gate (consent, tombstones, the suppress markers and the statement's
	// forget or hide), read-only, before it is shown
	tx, err := db.Reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return s.failErr(req, errcode.IO, "error.storage", err, nil)
	}
	defer tx.Rollback()
	memoryOut, err := withdrawnRefsTx(tx, privacy.Memory)
	if err == nil {
		var profileOut, denied map[string]bool
		profileOut, err = withdrawnRefsTx(tx, privacy.Profile)
		if err == nil {
			denied, err = s.deniedPeople(tx, run.GuildID)
		}
		topicHidden := s.pbTopicHidden(tx, run.GuildID, denied)
		names := s.knownNames()
		kept := cands[:0]
		for _, c := range cands {
			if err != nil {
				break
			}
			var ok bool
			ok, err = s.pbFactPasses(tx, run.GuildID, run.ID, c.f, c.ans.ReadAt, c.bp.text, memoryOut, profileOut, names)
			if ok && topicHidden(c.f) {
				ok = false // hearsay on a hidden topic, as a chat turn would leave it out
			}
			if ok {
				kept = append(kept, c)
			} else {
				dropped++
			}
		}
		cands = kept
	}
	if err != nil {
		return s.failErr(req, errcode.IO, "error.storage", err, nil)
	}
	var shown []map[string]any
	for _, c := range cands {
		it, f, bp := c.it, c.f, c.bp
		var speakers []string
		for _, by := range f.By {
			speakers = append(speakers, pbLabel(bp, by))
		}
		text := pbRefPattern.ReplaceAllStringFunc(f.Text, func(m string) string { return pbLabel(bp, m[2:len(m)-1]) })
		shown = append(shown, map[string]any{"part": it.Part, "window_id": it.Window, "model": it.Model, "kind": f.Kind, "topic": f.Topic,
			"text": text, "subject": pbLabel(bp, f.About), "speakers": speakers, "link": f.Link, "evidence_n": len(f.Ev)})
	}
	out["items"], out["dropped"], out["available"] = shown, dropped, true
	if shown == nil {
		out["items"] = []any{}
	}
	return action.OK(req, out)
}

// pbTopicHidden is chat's hidden-topic rule (hiddenTopic) for the pilot review: hearsay on a topic that
// was hidden about its subject stays hidden, even when it was said after the hide, until the subject said
// it themselves after the hide in a statement that may be read (usableClaim), in any room of the server
// (the review is the operator's, of the whole server).
func (s *Service) pbTopicHidden(tx *sql.Tx, guild string, denied map[string]bool) func(episodes.PersonFact) bool {
	type person struct {
		markers  map[string]string
		unlocked func(kind, topic, at string) bool
	}
	people := map[string]person{}
	usable := map[string]bool{}
	return func(f episodes.PersonFact) bool {
		if len(f.By) != 1 || f.By[0] == f.About || store.PersonTopic(f.Topic) == "" {
			return false
		}
		p, ok := people[f.About]
		if !ok {
			p.markers = topicMarkers(tx, guild, f.About)
			rooms := map[string]bool{}
			if len(p.markers) > 0 {
				if rows, err := tx.Query(`SELECT DISTINCT room_id FROM person_claim WHERE guild_id=? AND subject_ref=?`, guild, f.About); err == nil {
					for rows.Next() {
						var room string
						if rows.Scan(&room) == nil {
							rooms[room] = true
						}
					}
					rows.Close()
				}
			}
			p.unlocked = topicUnlocker(tx, guild, f.About, rooms, func(c claimRow) bool {
				v, seen := usable[c.id]
				if !seen {
					v = usableClaim(tx, c, denied)
					usable[c.id] = v
				}
				return v
			})
			people[f.About] = p
		}
		return hiddenTopic(claimRow{subject: f.About, speaker: f.By[0], kind: f.Kind, topic: store.PersonTopic(f.Topic)}, p.markers, p.unlocked)
	}
}

func pbLabel(bp pbPrompt, ref string) string {
	if v := bp.labels[ref]; v != "" {
		return v
	}
	return "?"
}
