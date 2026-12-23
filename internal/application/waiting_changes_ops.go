package application

import (
	"context"
	"strconv"
	"time"

	"masamong/internal/action"
	"masamong/internal/errcode"
	"masamong/internal/memory/store"
)

// What the operator sees of the changes that are not in the database (waiting_changes.go): an item on the console's
// home page, which also goes out as a direct message (alerts.go), a line in doctor, and an Action that tries them again
// at once. All of it is read from the event files each time, so it goes away with the last of them.

// stuckAfter is how long a change may wait before the operator is told of it. An ordinary one is applied in a moment.
const stuckAfter = time.Minute

// stuckChanges sums up the changes the database refused, and those that wait for it longer than an ordinary one does.
type stuckChanges struct {
	n     int
	since time.Time // the oldest of them
	rooms int       // the channels their messages were posted in
	// anywhere says that one of them does not tell which message it is about, and so holds back every room
	anywhere bool
}

func (s *Service) stuckChanges() stuckChanges {
	var st stuckChanges
	if s.Store == nil {
		return st
	}
	rooms := map[string]bool{}
	for _, c := range store.WaitingChanges(s.Store) {
		if !c.Failed && !c.At.IsZero() && time.Since(c.At) < stuckAfter {
			continue
		}
		if st.n++; st.since.IsZero() || !c.At.IsZero() && c.At.Before(st.since) {
			st.since = c.At
		}
		if c.Known() {
			rooms[c.Channel] = true
		} else {
			st.anywhere = true
		}
	}
	st.rooms = len(rooms)
	return st
}

// code names the state in the attention texts and doctor's reasons.
func (st stuckChanges) code() string {
	if st.anywhere {
		return "changes_waiting_everywhere"
	}
	return "changes_waiting"
}

// changesAttention is the item for the home page and the operators' message. It carries counts and a time only.
func (s *Service) changesAttention() []attention {
	st := s.stuckChanges()
	if st.n == 0 {
		return nil
	}
	if st.since.IsZero() {
		st.since = s.Clock.Now() // a file that does not say, or a folder that cannot be read
	}
	return []attention{{"danger", st.code(), map[string]any{
		"n": st.n, "rooms": st.rooms, "since": st.since.In(s.instanceZone()).Format("2006-01-02 15:04"),
	}, "/logs?tab=doctor"}}
}

// checkWaitingChanges reports the same in doctor, where the console offers to try them again.
func checkWaitingChanges(r *doctorRun) {
	if st := r.s.stuckChanges(); st.n > 0 {
		arg := strconv.Itoa(st.n)
		r.put("waiting_changes", "error", st.code()+":"+arg)
		r.flagText("waiting_changes", st.code()+":"+arg, st.code(), arg)
	}
}

// changesRetryWait is how long memory.changes.retry waits for the worker before it reports what is still open.
const changesRetryWait = 20 * time.Second

// changesRetry is the memory.changes.retry Action: every event that was set aside is tried again now instead of after
// its pause (eventRetryPauses), and the answer says what came of it. The worker does the work, as for every other try.
func (s *Service) changesRetry(ctx context.Context, req action.Request) action.Result {
	if req.Invoker != nil {
		return action.Fail(req, errcode.PermissionDenied, "error.permission", s.msg(req, "error.permission"), nil) // operator only
	}
	if _, err := s.adminDB(); err != nil {
		return s.adminDBFail(req, err)
	}
	tried := map[string]bool{} // by kind and ID
	for _, kind := range eventKinds {
		toApply, setAside, err := s.Store.EventIDs(kind)
		for _, id := range setAside {
			if err == nil {
				err = s.Store.ResumeEvent(kind, id)
			}
		}
		if err != nil {
			return s.failErr(req, errcode.IO, "error.storage", err, nil)
		}
		for _, id := range append(toApply, setAside...) {
			tried[kind+"/"+id] = true
		}
	}
	if len(tried) == 0 {
		return action.OK(req, map[string]any{"applied": 0, "waiting": 0, "message": s.msg(req, "changes.retry.none")})
	}
	s.startEventWorker()
	left := s.awaitTried(ctx, tried)
	key := "changes.retry.done"
	if left > 0 {
		key = "changes.retry.some"
	}
	applied := len(tried) - left
	return action.OK(req, map[string]any{"applied": applied, "waiting": left,
		"message": s.msg(req, key, "n", len(tried), "applied", applied, "left", left)})
}

// awaitTried waits until the worker has tried each of these events, and counts the ones that are still not applied.
func (s *Service) awaitTried(ctx context.Context, tried map[string]bool) (left int) {
	timer := time.NewTimer(changesRetryWait)
	defer timer.Stop()
	for {
		settled := s.Store.EventsSettled()
		untried := 0
		left = 0
		for _, kind := range eventKinds {
			toApply, setAside, err := s.Store.EventIDs(kind)
			if err != nil {
				return len(tried) // not known: nothing is reported as applied that may not be
			}
			for _, id := range toApply {
				if tried[kind+"/"+id] {
					untried++
				}
			}
			for _, id := range setAside {
				if tried[kind+"/"+id] {
					left++
				}
			}
		}
		left += untried
		if untried == 0 {
			return left
		}
		select {
		case <-settled:
		case <-timer.C:
			return left
		case <-ctx.Done():
			return left
		}
	}
}
