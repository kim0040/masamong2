package storage

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"masamong/internal/fsutil"
)

// PendingEvent is an intent the database does not hold yet: a message to store, or a change of one.
type PendingEvent struct {
	ID string
	// Payload is nil when the file could not be read (or was not, see WaitingEvents): what the event says
	// is then unknown, and a privacy check has to assume the worst.
	Payload json.RawMessage
	// Failed says the event was set aside after an attempt failed for good (SuspendEvent).
	Failed bool
}

// QueuedAt is when the event came in, read from its ID; zero for an ID that does not say.
func (e PendingEvent) QueuedAt() time.Time {
	stamp, _, _ := strings.Cut(e.ID, "-")
	nanos, err := strconv.ParseInt(stamp, 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.Unix(0, nanos)
}

// ErrEventSetAside reports that another caller tried the event first, failed and set it aside: it is still
// on disk and was not applied.
var ErrEventSetAside = errors.New("storage: the event could not be applied and is set aside")

// failedSuffix marks the file of an event that was set aside.
const failedSuffix = ".failed"

// eventFile reads a file name of an event directory: the event's ID and whether it is set aside. Other files
// (WriteDurable's temporary one) are not events.
func eventFile(name string) (id string, failed, ok bool) {
	id, failed = strings.CutSuffix(name, failedSuffix)
	return id, failed, strings.HasSuffix(id, ".json")
}

// EventWake is a coalesced notification for the application worker. The directory remains the source
// of truth; a single buffered signal is enough to interrupt its idle backoff after an enqueue.
func (s *Store) EventWake() <-chan struct{} {
	s.eventWakeOnce.Do(func() { s.eventWake = make(chan struct{}, 1) })
	return s.eventWake
}

func (s *Store) notifyEventWorker() {
	_ = s.EventWake()
	select {
	case s.eventWake <- struct{}{}:
	default:
	}
}

// EventsSettled is closed when an event leaves the queue: applied, or set aside. Whoever waits for one takes
// the channel before looking at what waits, so an event settled in between is not missed.
func (s *Store) EventsSettled() <-chan struct{} {
	s.eventFileMu.Lock()
	defer s.eventFileMu.Unlock()
	if s.eventSettled == nil {
		s.eventSettled = make(chan struct{})
	}
	return s.eventSettled
}

// settledLocked wakes everyone waiting on EventsSettled; the caller holds eventFileMu.
func (s *Store) settledLocked() {
	if s.eventSettled != nil {
		close(s.eventSettled)
		s.eventSettled = nil
	}
}

// HasPendingEvents fails closed on filesystem errors: a pending privacy intent must not be ignored. It holds
// the file lock, because a directory read beside a rename (an event set aside or tried again) may see neither name.
func (s *Store) HasPendingEvents(kind string) bool {
	s.eventFileMu.Lock()
	defer s.eventFileMu.Unlock()
	file, err := os.Open(s.eventDir(kind))
	if os.IsNotExist(err) {
		return false
	}
	if err != nil {
		return true
	}
	defer file.Close()
	for {
		entries, err := file.ReadDir(1)
		for _, entry := range entries {
			if _, _, ok := eventFile(entry.Name()); ok {
				return true
			}
		}
		if err != nil {
			return err != io.EOF
		}
	}
}

func (s *Store) eventDir(kind string) string {
	return filepath.Join(filepath.Dir(s.path), "pending-events", kind)
}

// EnqueueEvent uses a flushed, private file rather than the locked database. Each event is immutable;
// replay acknowledges it only after the SQLite transaction commits, so a crash causes safe replay.
func (s *Store) EnqueueEvent(kind string, payload any) (string, error) {
	if kind != "capture" && kind != "source-change" {
		return "", fmt.Errorf("unknown event kind %q", kind)
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	s.eventFileMu.Lock()
	defer s.eventFileMu.Unlock()
	dir := s.eventDir(kind)
	if err := fsutil.PrivateDir(dir); err != nil {
		return "", err
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	id := fmt.Sprintf("%020d-%s.json", time.Now().UnixNano(), hex.EncodeToString(nonce[:]))
	if err := fsutil.WriteDurable(filepath.Join(dir, id), body, 0o600); err != nil {
		return "", err
	}
	s.notifyEventWorker()
	return id, nil
}

// PendingEvents lists the events to apply, oldest first, up to 200 at a time; those set aside are not among
// them. A file that cannot be read is listed without its payload, so it does not hide the ones after it.
func (s *Store) PendingEvents(kind string) ([]PendingEvent, error) {
	return s.listEvents(kind, 200, func(failed bool) bool { return !failed })
}

// waitingEventsRead bounds the files WaitingEvents opens. More than this waiting is a store that takes no writes
// at all: the rest then come without a payload, which a privacy check reads as "any room".
const waitingEventsRead = 1000

// WaitingEvents lists every event the database does not hold yet, oldest first: those to apply and those set
// aside (Failed; the ID is the event's own either way).
func (s *Store) WaitingEvents(kind string) ([]PendingEvent, error) {
	return s.listEvents(kind, 0, func(bool) bool { return true })
}

// EventIDs lists the same events without reading them: those to apply, and those set aside, which wait for another
// attempt (ResumeEvent).
func (s *Store) EventIDs(kind string) (toApply, setAside []string, err error) {
	s.eventFileMu.Lock()
	defer s.eventFileMu.Unlock()
	entries, err := s.readEventDir(kind)
	for _, entry := range entries {
		switch id, failed, ok := eventFile(entry.Name()); {
		case ok && failed:
			setAside = append(setAside, id)
		case ok:
			toApply = append(toApply, id)
		}
	}
	return toApply, setAside, err
}

// readEventDir reads a kind's directory; one that was never made holds nothing. The caller holds eventFileMu.
func (s *Store) readEventDir(kind string) ([]os.DirEntry, error) {
	dir := s.eventDir(kind)
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		if _, there := os.Lstat(dir); there == nil {
			return nil, &os.PathError{Op: "read", Path: dir, Err: errors.New("not a directory")} // Windows says "not found" of a file here
		}
		return nil, nil
	}
	return entries, err
}

// listEvents reads the events keep picks, at most limit of them (0 = all).
func (s *Store) listEvents(kind string, limit int, keep func(failed bool) bool) ([]PendingEvent, error) {
	s.eventFileMu.Lock()
	defer s.eventFileMu.Unlock()
	entries, err := s.readEventDir(kind)
	if err != nil {
		return nil, err
	}
	var events []PendingEvent
	for _, entry := range entries {
		id, failed, ok := eventFile(entry.Name())
		if !ok || !keep(failed) {
			continue
		}
		event := PendingEvent{ID: id, Failed: failed}
		if len(events) < waitingEventsRead {
			if body, err := os.ReadFile(filepath.Join(s.eventDir(kind), entry.Name())); err == nil {
				event.Payload = body
			}
		}
		if events = append(events, event); len(events) == limit {
			break
		}
	}
	return events, nil
}

func (s *Store) AcknowledgeEvent(kind, id string) error {
	if filepath.Base(id) != id || !strings.HasSuffix(id, ".json") {
		return fmt.Errorf("invalid event id")
	}
	s.eventFileMu.Lock()
	defer s.eventFileMu.Unlock()
	defer s.settledLocked()
	err := fsutil.RemoveDurable(filepath.Join(s.eventDir(kind), id))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// ApplyEvent serializes foreground commits and replay. A worker may have committed this immutable
// event while its caller waited for the writer; the missing file then means there is nothing to do. If the
// worker's attempt failed instead, the event is set aside and the caller is told so (ErrEventSetAside).
func (s *Store) ApplyEvent(ctx context.Context, kind, id string, apply func() error) error {
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for !s.eventMu.TryLock() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
	defer s.eventMu.Unlock()
	if waiting, err := s.eventWaits(kind, id); err != nil || !waiting {
		return err
	}
	if err := apply(); err != nil {
		return err
	}
	return s.AcknowledgeEvent(kind, id)
}

// eventWaits reports whether the event is still to be applied; ErrEventSetAside when it was set aside. Both names
// are looked at under the file lock: a rename between two looks would read as an event that is done.
func (s *Store) eventWaits(kind, id string) (bool, error) {
	s.eventFileMu.Lock()
	defer s.eventFileMu.Unlock()
	path := filepath.Join(s.eventDir(kind), id)
	_, err := os.Stat(path)
	if !os.IsNotExist(err) {
		return err == nil, err
	}
	if _, err := os.Stat(path + failedSuffix); !os.IsNotExist(err) {
		return false, errors.Join(ErrEventSetAside, err)
	}
	return false, nil
}

// SuspendEvent preserves a rejected intent without repeatedly running a deterministic SQL error.
// It remains a privacy barrier until an attempt succeeds (ResumeEvent; ResumeEvents at the next start).
func (s *Store) SuspendEvent(kind, id string) error {
	s.eventMu.Lock()
	defer s.eventMu.Unlock()
	s.eventFileMu.Lock()
	defer s.eventFileMu.Unlock()
	defer s.settledLocked()
	return s.renameEvent(kind, id, id+failedSuffix)
}

// ResumeEvent puts an event that was set aside back among those to apply, and wakes the worker. One that is not set
// aside (any more) is left as it is.
func (s *Store) ResumeEvent(kind, id string) error {
	s.eventFileMu.Lock()
	defer s.eventFileMu.Unlock()
	if err := s.renameEvent(kind, id+failedSuffix, id); err != nil {
		return err
	}
	s.notifyEventWorker()
	return nil
}

// renameEvent moves an event between waiting and set aside; the caller holds eventFileMu.
func (s *Store) renameEvent(kind, from, to string) error {
	err := fsutil.RenameDurable(filepath.Join(s.eventDir(kind), from), filepath.Join(s.eventDir(kind), to))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// ResumeEvents puts every event that was set aside back among those to apply. The service calls it when it starts.
func (s *Store) ResumeEvents() error {
	for _, kind := range []string{"capture", "source-change"} {
		_, ids, err := s.EventIDs(kind)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if err := s.ResumeEvent(kind, id); err != nil {
				return err
			}
		}
	}
	return nil
}
