package engine

import (
	"slices"
	"time"

	"masamong/internal/memory/store"
)

// An automatic pass is one nobody started: the background pass of a running bot. It keeps up with the conversation by
// itself, but it never works through a room's history by itself. A history cost real money to embed and summarize, and a
// changed recipe or embedding space, an import or a defect can leave all of it waiting at once. That work is counted
// and priced (IndexReport.Held), and a person starts it.

// AutoLimits is what an automatic pass keeps to (IndexOptions.Auto).
type AutoLimits struct {
	// SpentUSD is what the automatic passes before this one paid in the period IndexOptions.BudgetUSD stands for.
	SpentUSD float64
	// Since parts older work from new: older work belongs to conversation that ended before it.
	Since time.Time
}

const (
	// maxOlderLeaves is how many older leaves of one room an automatic pass finishes. Normal use leaves few of them: a
	// deletion can re-cut the rest of its conversation, which was at most 265 leaves in a real history of 565,000
	// messages (2026-12).
	maxOlderLeaves = 300
	// olderLeavesPerChange is how many more each message explains that people edited or deleted in the room lately: nine
	// in ten messages of that history are in a conversation of at most 51 leaves. So the room of a person who asked to
	// be forgotten is finished without anybody's help.
	olderLeavesPerChange = 50
	// maxOlderMessages is the same limit for message vectors: the messages of maxOlderLeaves leaves. A deletion takes
	// one vector and leaves the others, so a change explains only itself.
	maxOlderMessages = 8 * maxOlderLeaves
)

// HeldWork is a room's older work that an automatic pass left for a person to start. USD is the most it costs: what the
// cache holds is free when the work runs.
type HeldWork struct {
	Leaves   int     `json:"leaves,omitempty"`
	Messages int     `json:"messages,omitempty"`
	USD      float64 `json:"usd"`
}

// olderWork decides, room by room, whether an automatic pass does the room's older work.
type olderWork struct {
	since     time.Time
	limit     int // older pieces a room may have waiting without an explanation
	perChange int // how many more a recent edit or deletion in the room explains
	rooms     map[string]*olderRoom
}

type olderRoom struct {
	pieces        int
	work          work
	decided, held bool
}

func newOlderWork(since time.Time, limit, perChange int) *olderWork {
	return &olderWork{since: since, limit: limit, perChange: perChange, rooms: map[string]*olderRoom{}}
}

// afresh forgets what was counted. A provider that returns another vector width in the middle of a pass makes a whole
// history pending at once, and a room that had little to finish before must not bring it along.
func (o *olderWork) afresh() *olderWork {
	if o == nil {
		return nil
	}
	return newOlderWork(o.since, o.limit, o.perChange)
}

// older compares the times as they are written. Their zones can differ (an export's times are local), but a boundary of
// weeks does not need the hours.
func (o *olderWork) older(end string) bool { return end < isoAware(o.since) }

// keep says whether a listing keeps a piece. Older pieces of an undecided room are counted, and only as many are kept
// as the room may have without an explanation: a whole history is never held in memory to be counted.
func (o *olderWork) keep(room, end string, count func(*work)) bool {
	if !o.older(end) {
		return true
	}
	r := o.rooms[room]
	if r == nil {
		r = &olderRoom{}
		o.rooms[room] = r
	}
	if r.decided {
		return !r.held
	}
	r.pieces++
	count(&r.work)
	return r.pieces <= o.limit
}

// decide settles the rooms counted since the last call. again is true when a room over the limit may go on, because
// what people changed there explains it: its listing was cut short and has to be read again.
func (o *olderWork) decide(st *store.Store) (again bool, err error) {
	for room, r := range o.rooms {
		if r.decided {
			continue
		}
		if r.pieces > o.limit {
			changed, err := st.ChangedSince(room, o.since)
			if err != nil {
				return false, err
			}
			r.held = r.pieces > o.limit+changed*o.perChange
			again = again || !r.held
		}
		r.decided = true
	}
	return again, nil
}

func (o *olderWork) holds(room, end string) bool {
	r := o.rooms[room]
	return r != nil && r.held && o.older(end)
}

// readAuto reads a listing for an automatic pass, without the older work of the rooms that are left to a person.
func readAuto[T any](st *store.Store, o *olderWork, read func() ([]T, error), place func(T) (room, end string)) ([]T, error) {
	list, err := read()
	if err != nil {
		return nil, err
	}
	again, err := o.decide(st)
	if err != nil {
		return nil, err
	}
	if again {
		if list, err = read(); err != nil {
			return nil, err
		}
	}
	return slices.DeleteFunc(list, func(v T) bool { return o.holds(place(v)) }), nil
}

// heldWork is what the pass left to a person, by room; nil when nothing.
func (e *Engine) heldWork(leaves, messages *olderWork) map[string]HeldWork {
	var held map[string]HeldWork
	add := func(o *olderWork, set func(*HeldWork, int)) {
		if o == nil {
			return
		}
		for room, r := range o.rooms {
			if !r.held {
				continue
			}
			if held == nil {
				held = map[string]HeldWork{}
			}
			h := held[room]
			set(&h, r.pieces)
			h.USD += e.estimateWork(r.work).TotalUSD
			held[room] = h
		}
	}
	add(leaves, func(h *HeldWork, n int) { h.Leaves = n })
	add(messages, func(h *HeldWork, n int) { h.Messages = n })
	return held
}
