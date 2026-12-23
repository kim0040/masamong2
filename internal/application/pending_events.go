package application

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"masamong/internal/memory/engine"
	"masamong/internal/storage"
)

// The idle poll of the pending-event worker backs off from min to max; an enqueue wakes it at once, so
// the poll is only the safety net for an event file a crash left or a failed replay. A test shrinks the
// intervals of its own service (serviceHooks).
const (
	pendingEventPollMin = time.Second
	pendingEventPollMax = 10 * time.Second
)

// oldEditsDelay keeps the pass over old edits (settleOldEdits) out of the busy minute after a start; a
// test skips it (serviceHooks.oldEditsAtOnce).
const oldEditsDelay = 30 * time.Second

// nextPendingEventPoll is the wait after a pass: lo with work pending, else twice the last wait, up to hi.
func nextPendingEventPoll(current time.Duration, pending bool, lo, hi time.Duration) time.Duration {
	if pending || current <= 0 {
		return lo
	}
	return min(current*2, hi)
}

func (s *Service) startEventWorker() {
	if !s.eventWorker.CompareAndSwap(false, true) {
		return
	}
	s.ownedGo("pending memory events", func(ctx context.Context) {
		defer s.eventWorker.Store(false)
		lo := durationOr(s.hooks.pendingPollMin, pendingEventPollMin)
		hi := durationOr(s.hooks.pendingPollMax, pendingEventPollMax)
		wait := lo
		wake := s.Store.EventWake()
		var lastWarn string
		started, oldEditsDone := time.Now(), false
		for {
			if s.hooks.pendingStep != nil {
				s.hooks.pendingStep()
			}
			// retryEvents replays everything in both directories that is not set aside; when it returns without an
			// error nothing is left to wait for (an event enqueued meanwhile has already signalled wake), so the
			// directories are not listed a second time just to find that out
			resumeErr := s.resumeDueEvents(time.Now())
			more, err := s.retryEvents(ctx)
			err = errors.Join(resumeErr, err)
			pending := more || err != nil
			if err != nil && ctx.Err() == nil {
				s.Log.Warn("memory: pending events retained for retry", "err", err)
			}
			var one int
			switch err := s.Store.Reader().QueryRowContext(ctx, `SELECT 1 FROM redaction_jobs LIMIT 1`).Scan(&one); {
			case err == nil:
				pending = true
				s.kickRedaction()
			case errors.Is(err, sql.ErrNoRows):
				if closed, err := agreedButClosed(ctx, s.Store); err == nil && len(closed) > 0 && !s.upgradeCopyPending() {
					s.kickRedaction() // a pass that failed left these people as they were (reopenAgreed)
				}
				if oldEditsDone || (!s.hooks.oldEditsAtOnce && time.Since(started) < oldEditsDelay) {
					break
				}
				// the queue is empty: edits finished by an earlier release, a batch at a time
				done, err := s.settleOldEdits(ctx)
				oldEditsDone = done && err == nil
				pending = pending || !done
				if err != nil && ctx.Err() == nil {
					if msg := err.Error(); msg != lastWarn {
						lastWarn = msg
						s.Log.Warn("memory: settling old edits failed; it is retried", "err", err)
					}
				}
			case strings.Contains(err.Error(), "no such table"): // TiDB has no redaction queue
			case ctx.Err() == nil:
				if msg := err.Error(); msg != lastWarn {
					lastWarn = msg // once per distinct failure, not once a second
					s.Log.Warn("memory: redaction queue check failed", "err", err)
				}
				pending = true
			}
			next := nextPendingEventPoll(wait, pending, lo, hi)
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-wake:
				timer.Stop()
				wait = lo
			case <-timer.C:
				wait = next
			}
		}
	})
}

// pendingEventBatch is how many files Store.PendingEvents returns per call; a full list means more may wait.
const pendingEventBatch = 200

// eventKinds are the kinds of events the worker replays (Store.EnqueueEvent).
var eventKinds = []string{"capture", "source-change"}

// eventRetryPauses are the pauses before an event that was set aside is tried again; the last one repeats. What refused
// it may have gone (a full disk, a damaged index that was repaired), and nothing else brings it back before the next
// start. A test shrinks them (serviceHooks).
var eventRetryPauses = []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, time.Hour}

// eventRetries knows when each event that was set aside is tried again. It is kept in memory: a start tries them all
// at once (Store.ResumeEvents).
type eventRetries struct {
	mu   sync.Mutex
	next map[string]eventRetry // by kind and ID
}

type eventRetry struct {
	tries int // since it was set aside first
	at    time.Time
}

// resumeDueEvents puts the events whose pause is over back among those to apply, for the pass that follows.
func (s *Service) resumeDueEvents(now time.Time) error {
	pauses := s.hooks.eventRetryPauses
	if len(pauses) == 0 {
		pauses = eventRetryPauses
	}
	r := &s.eventRetries
	r.mu.Lock()
	defer r.mu.Unlock()
	var errs error
	next := map[string]eventRetry{} // what is not set aside any more is forgotten
	for _, kind := range eventKinds {
		_, ids, err := s.Store.EventIDs(kind)
		errs = errors.Join(errs, err)
		for _, id := range ids {
			key := kind + "/" + id
			e, known := r.next[key]
			switch {
			case !known:
				e.at = now.Add(pauses[0])
			case !now.Before(e.at):
				if err := s.Store.ResumeEvent(kind, id); err != nil {
					errs = errors.Join(errs, err)
				}
				e.tries++
				e.at = now.Add(pauses[min(e.tries, len(pauses)-1)])
			}
			next[key] = e
		}
	}
	r.next = next
	return errs
}

// errUnreadableEvent says why an event was set aside without being tried. The file's own words stay out of the log.
var errUnreadableEvent = errors.New("the event file cannot be read")

// triedLater reports whether an event failed for a reason that passes by itself: the database is locked, or the
// service is closing. It then stays among those to apply, and the worker comes back to it at once.
func triedLater(err error) bool {
	return storage.IsBusy(err) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// eventsSetAside is what one pass kept out of the way of the other events until their next try (resumeDueEvents).
// None is ever dropped, and a change of a message goes on holding back what it touches.
type eventsSetAside struct {
	kind  string
	n     int
	cause error // why the first one failed
}

func (a *eventsSetAside) add(s *Service, id string, cause error) error {
	if err := s.Store.SuspendEvent(a.kind, id); err != nil {
		return err
	}
	if a.n++; a.n == 1 {
		a.cause = cause
	}
	return nil
}

// log says so once for the pass: a database that refuses everything would otherwise fill the log with one line each.
func (a *eventsSetAside) log(s *Service) {
	if a.n > 0 {
		s.Log.Warn("memory: events could not be applied; they are kept and tried again later", "kind", a.kind, "n", a.n, "err", a.cause)
	}
}

// retryEvents replays the pending capture and source-change events. more reports that a directory held a full batch, so
// the worker should come back soon instead of backing off. An event that cannot be read or that the database refuses is
// set aside, and the ones after it go on; a locked database ends the pass. What stops the captures never stops
// the changes: those hold back what people are shown.
func (s *Service) retryEvents(ctx context.Context) (more bool, err error) {
	more, captureErr := s.retryCaptures(ctx)
	events, err := s.Store.PendingEvents("source-change")
	if err != nil {
		return more, errors.Join(captureErr, err)
	}
	more = more || len(events) >= pendingEventBatch
	aside := eventsSetAside{kind: "source-change"}
	defer aside.log(s)
	var asideErr error
	for _, event := range events {
		switch err := s.replayChange(ctx, event); {
		case err == nil, errors.Is(err, storage.ErrEventSetAside):
		case ctx.Err() != nil, triedLater(err):
			return more, errors.Join(captureErr, asideErr, err)
		default:
			asideErr = errors.Join(asideErr, aside.add(s, event.ID, err))
		}
	}
	return more, errors.Join(captureErr, asideErr)
}

// replayChange applies one waiting edit or deletion. An edit that a newer one or a deletion overtook meanwhile
// changes nothing (commitSourceChange).
func (s *Service) replayChange(ctx context.Context, event storage.PendingEvent) error {
	var j redactionJob
	if json.Unmarshal(event.Payload, &j) != nil {
		return errUnreadableEvent
	}
	at, err := time.Parse(time.RFC3339Nano, j.At)
	if err != nil {
		return errUnreadableEvent
	}
	return s.Store.ApplyEvent(ctx, "source-change", event.ID, func() error {
		return s.commitSourceChange(ctx, j.Guild, j.Channel, j.Messages, j.Operation, j.Content, at)
	})
}

// retryCaptures replays the messages that could not be stored. The engine stops at the first one that fails: when it
// failed for good that is the oldest one still waiting, because only the worker replays them. It is set aside, and the
// ones after it go on.
func (s *Service) retryCaptures(ctx context.Context) (more bool, err error) {
	events, err := s.Store.PendingEvents("capture")
	if err != nil || len(events) == 0 {
		return false, err
	}
	more = len(events) >= pendingEventBatch
	eng, err := s.MemoryEngine()
	if err != nil {
		return more, err
	}
	aside := eventsSetAside{kind: "capture"}
	defer aside.log(s)
	for range events {
		cause := eng.RetryCaptures(ctx)
		if cause == nil || ctx.Err() != nil || triedLater(cause) {
			return more, cause
		}
		waiting, err := s.Store.PendingEvents("capture")
		if err != nil || len(waiting) == 0 {
			return more, err
		}
		if json.Unmarshal(waiting[0].Payload, new(engine.LiveMessage)) != nil {
			cause = errUnreadableEvent
		}
		if err := aside.add(s, waiting[0].ID, cause); err != nil {
			return more, err
		}
	}
	return more, nil
}

// changeEvent is the durable event of this change: the one that already waits for it, or a new one. The connector
// delivers a change that failed again until it is applied, and each delivery would leave one more file.
func (s *Service) changeEvent(j redactionJob) (string, error) {
	events, _ := s.Store.WaitingEvents("source-change") // a directory that cannot be read: the new one's write says so
	for _, event := range events {
		var w redactionJob
		if json.Unmarshal(event.Payload, &w) != nil || !sameChange(w, j) {
			continue
		}
		return event.ID, s.Store.ResumeEvent("source-change", event.ID)
	}
	return s.Store.EnqueueEvent("source-change", j)
}

// sameChange reports whether two events ask for the same. A deletion is the same whenever it was noticed.
func sameChange(a, b redactionJob) bool {
	return a.Operation == b.Operation && a.Guild == b.Guild && a.Channel == b.Channel && slices.Equal(a.Messages, b.Messages) &&
		(a.Operation == "delete" || a.At == b.At && a.Content == b.Content)
}
