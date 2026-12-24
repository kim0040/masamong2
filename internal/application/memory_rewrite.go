package application

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"masamong/internal/action"
	"masamong/internal/errcode"
	"masamong/internal/jobs"
	"masamong/internal/memory/engine"
	"masamong/internal/memory/store"
	"masamong/internal/observability"
)

// memory.summaries.rewrite writes the summaries again that an old output limit cut off (engine.RewriteSummaries), and
// nothing else. It costs money, so only an operator can start it, it counts and estimates unless dry_run is no, and it
// never starts by itself: a run that a stop of the service ends stays ended until a person starts it again.

// jobRewrite is the job type of a rewrite in the background.
const jobRewrite = "memory.summaries.rewrite"

type rewritePayload struct {
	Rooms     []string `json:"rooms,omitempty"`
	BudgetUSD float64  `json:"budget_usd"`
	Limit     int      `json:"limit,omitempty"`
}

// rewriteDryRun: everything but a clear no is a dry run.
func rewriteDryRun(in map[string]any) bool {
	switch v := in["dry_run"].(type) {
	case bool:
		return v
	case string:
		return v != "false" && v != "off" && v != "0"
	}
	return true
}

func (s *Service) summariesRewrite(ctx context.Context, req action.Request) action.Result {
	if req.Invoker != nil {
		// operator only: the console and the CLI; there is no Discord command and no chat tool
		return action.Fail(req, errcode.PermissionDenied, "error.permission", s.msg(req, "error.permission"), nil)
	}
	if s.practice {
		return s.refuse(req, errcode.FeatureDisabled, "summaries_rewrite.practice")
	}
	eng, err := s.MemoryEngine()
	if err != nil {
		return s.failErr(req, errcode.NotSetup, "memory.not_ready", err, nil)
	}
	in := inputMap(req)
	p := rewritePayload{Rooms: strSlice(in, "rooms"), BudgetUSD: parseUSD(strVal(in, "budget_usd", s.Doc().Memory.IndexBudgetUSD), 1.0),
		Limit: intVal(in, "limit", 0)}
	if p.BudgetUSD > 1000 {
		return action.Fail(req, errcode.InvalidInput, "generic.error", "budget_usd must be at most 1000", nil)
	}
	if p.Limit < 0 {
		return action.Fail(req, errcode.InvalidInput, "generic.error", "limit must be 0 (all) or more", nil)
	}
	if len(p.Rooms) > 0 {
		stored, err := eng.Store.Rooms()
		if err != nil {
			return s.failErr(req, errcode.IO, "error.storage", err, nil)
		}
		for _, room := range p.Rooms {
			if !slices.ContainsFunc(stored, func(r store.RoomStats) bool { return r.Room.Room == room }) {
				return action.Fail(req, errcode.InvalidInput, "generic.error", "rooms must be known source rooms", map[string]any{"source_room": room})
			}
		}
	}
	if rewriteDryRun(in) {
		rep, err := eng.RewriteSummaries(ctx, engine.RewriteOptions{Rooms: p.Rooms, Limit: p.Limit, DryRun: true}, nil)
		if err != nil {
			return s.failErr(req, errcode.InvalidInput, "memory.failed", err, nil)
		}
		return action.OK(req, map[string]any{"dry_run": true, "found": rep.Found, "rooms": rep.Rooms, "estimate": rep.Estimate,
			"budget_usd": p.BudgetUSD, "batch_waiting_rooms": rep.BatchWaiting})
	}
	if !eng.Settings.Summaries {
		return s.refuse(req, errcode.FeatureDisabled, "summaries_rewrite.off")
	}
	missing := ""
	switch {
	case eng.LLM == nil || !eng.LLM.Configured():
		missing = eng.CallProviders.Embed
	case eng.SummaryLLM != nil && !eng.SummaryLLM.Configured():
		missing = eng.CallProviders.Summary
	default:
		return s.startRewrite(ctx, req, p, boolVal(in, "background"))
	}
	return action.Fail(req, errcode.ProviderUnconfigured, "provider.unconfigured", s.msg(req, "provider.unconfigured", "provider", missing),
		map[string]any{"provider": missing})
}

// startRewrite runs a rewrite in the request or as a job. There is one at a time: while a job is waiting or running,
// a second call gets that job, and while one runs in a request, a second call is refused.
func (s *Service) startRewrite(ctx context.Context, req action.Request, p rewritePayload, background bool) action.Result {
	if !background && !s.afterUpgradeCopy(ctx) {
		return s.failErr(req, errcode.InvalidInput, "memory.failed", ctx.Err(), nil)
	}
	joined := func(j jobs.Job, already bool) action.Result {
		res := action.OK(req, map[string]any{"dry_run": false, "job": jobJSON(j), "already_running": already, "background": true})
		res.JobID = j.ID
		return res
	}
	s.blocksMu.Lock()
	list, err := listNonFinishedJobs(s.Store)
	if err != nil {
		s.blocksMu.Unlock()
		return s.failErr(req, errcode.IO, "error.storage", err, nil)
	}
	if i := slices.IndexFunc(list, func(j jobs.Job) bool { return j.Type == jobRewrite && activeJob(j) }); i >= 0 {
		s.blocksMu.Unlock()
		return joined(list[i], true)
	}
	if !s.runs.rewrite.TryLock() {
		s.blocksMu.Unlock()
		return s.refuse(req, errcode.ConfigConflict, "summaries_rewrite.busy")
	}
	if background {
		raw, _ := json.Marshal(p)
		j, err := s.Enqueue(jobRewrite, "", string(raw))
		s.runs.rewrite.Unlock() // the job is in the list now, and takes it for itself
		s.blocksMu.Unlock()
		if err != nil {
			return s.failErr(req, errcode.IO, "error.storage", err, nil)
		}
		_, _ = s.SetJobProgress(j.ID, "", jobs.Progress{Phase: "queued", Label: "queued"})
		s.goJob(j.ID)
		return joined(j, false)
	}
	s.blocksMu.Unlock()
	defer s.runs.rewrite.Unlock()
	ctx = memoryJobContext(ctx, "memory_rewrite_")
	defer s.flushMemoryLLMCalls(ctx)
	rep, err := s.rewriteSummaries(ctx, p, nil)
	out := rewriteResult(rep)
	if err != nil {
		return s.failErr(req, errcode.InvalidInput, "memory.failed", err, out)
	}
	out["dry_run"] = false
	return action.OK(req, out)
}

// rewriteSummaries is one run. What ends it early is in the report, not an error.
func (s *Service) rewriteSummaries(ctx context.Context, p rewritePayload, progress engine.Progress) (engine.RewriteReport, error) {
	eng, err := s.MemoryEngine()
	if err != nil {
		return engine.RewriteReport{}, err
	}
	rep, err := eng.RewriteSummaries(ctx, engine.RewriteOptions{Rooms: p.Rooms, BudgetUSD: p.BudgetUSD, Limit: p.Limit}, progress)
	s.saveIndexRates(eng)
	switch {
	case errors.Is(err, context.Canceled):
		rep.StoppedBy, err = "cancelled", nil
	case errors.Is(err, engine.ErrRetired):
		rep.StoppedBy, err = "settings_changed", nil
	}
	return rep, err
}

// rewriteResult is what a run tells: counts and its cost.
func rewriteResult(rep engine.RewriteReport) map[string]any {
	return map[string]any{"found": rep.Found, "rewritten": rep.Rewritten, "kept_unfinished": rep.KeptUnfinished, "kept_empty": rep.KeptEmpty,
		"failed": rep.Failed, "changed": rep.Changed, "left": rep.Left, "spent_usd": rep.SpentUSD, "stopped_by": rep.StoppedBy}
}

func (s *Service) runRewriteJob(ctx context.Context, j jobs.Job, token string) {
	ctx = observability.WithJob(ctx, j.ID)
	defer s.flushMemoryLLMCalls(ctx)
	var p rewritePayload
	if err := json.Unmarshal([]byte(j.Payload), &p); err != nil {
		s.finishJob(j.ID, token, j.Attempt, nil, err, errcode.InvalidInput)
		return
	}
	s.runs.rewrite.Lock() // a retry may come while the cancelled run before it still ends
	defer s.runs.rewrite.Unlock()
	started, last := time.Now(), time.Time{}
	progress := func(phase string, done, total int) {
		now := time.Now()
		if total == 0 || now.Sub(last) < jobProgressPeriod && done < total {
			return
		}
		last = now
		pct := math.Round(float64(done)/float64(total)*1000) / 10
		pr := jobs.Progress{Phase: phase, Done: done, Total: total, Remaining: total - done, PhasePct: pct, OverallPct: pct,
			ElapsedS: int(now.Sub(started).Seconds()), Label: fmt.Sprintf("%s %d/%d", phase, done, total)}
		if done > 0 && done < total {
			eta := now.Sub(started).Seconds() * float64(total-done) / float64(done)
			left := int(eta)
			pr.ETAS, pr.ETALabel = &left, jobs.FormatETA(eta)
		}
		_, _ = s.setRunProgress(j.ID, token, j.Attempt, pr)
	}
	rep, err := s.rewriteSummaries(ctx, p, progress)
	if errors.Is(context.Cause(ctx), errJobTaken) {
		return // the job is a newer run's now
	}
	if err == nil && rep.StoppedBy != "" {
		err = errors.New(rep.StoppedBy)
	}
	result, code := rewriteResult(rep), errcode.IO
	switch {
	case s.jobCtx != nil && s.jobCtx.Err() != nil && err != nil:
		code, result["stopped_by"] = "INTERRUPTED", "interrupted"
	case rep.StoppedBy == "budget":
		code = "BUDGET_REACHED"
	case rep.StoppedBy == "cancelled":
		code = "CANCELLED"
	case rep.StoppedBy == "settings_changed":
		code = "INTERRUPTED"
	case rep.StoppedBy == "provider_not_configured":
		code = errcode.ProviderUnconfigured
	case rep.StoppedBy == "provider_error":
		code = errcode.ProviderUnavailable
	}
	s.finishJob(j.ID, token, j.Attempt, result, err, code)
}

// endInterruptedRewrite marks a rewrite that was waiting or running when the service stopped as failed. It is not taken
// up by itself, as a preparation would be: it pays, and nobody asked this process for it.
func (s *Service) endInterruptedRewrite(j jobs.Job) {
	prev := j.LeaseToken
	j.Status, j.ErrorCode, j.LeaseToken = jobs.Failed, "INTERRUPTED", ""
	j.Result = `{"stopped_by":"interrupted","error":"the service stopped before the rewrite was done; start it again to write what is left"}`
	if s.saveJob(j, prev) == nil {
		s.jobChanged(j)
	}
}
