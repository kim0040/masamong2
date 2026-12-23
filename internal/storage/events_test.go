package storage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func eventStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func enqueue(t *testing.T, s *Store, kind string) string {
	t.Helper()
	id, err := s.EnqueueEvent(kind, map[string]string{"n": "synthetic"})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func closed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// One damaged file used to end the listing, so nothing behind it was ever applied.
func TestAnUnreadableEventDoesNotHideTheOthers(t *testing.T) {
	s := eventStore(t)
	good := enqueue(t, s, "source-change")
	bad := "00000000000000000001-damaged.json" // sorts first
	if err := os.Mkdir(filepath.Join(s.eventDir("source-change"), bad), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, list := range map[string]func(string) ([]PendingEvent, error){"pending": s.PendingEvents, "waiting": s.WaitingEvents} {
		events, err := list("source-change")
		if err != nil || len(events) != 2 {
			t.Fatalf("%s: %d events, %v", name, len(events), err)
		}
		if events[0].ID != bad || events[0].Payload != nil {
			t.Errorf("%s: a file that cannot be read must be listed without a payload, got %q %s", name, events[0].ID, events[0].Payload)
		}
		if events[1].ID != good || len(events[1].Payload) == 0 {
			t.Errorf("%s: the event behind it is %q with %d bytes", name, events[1].ID, len(events[1].Payload))
		}
	}
}

// What was set aside is still known after a restart, and the service then has every kind of it tried again.
func TestResumeEventsBringsBackWhatWasSetAsideBeforeARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, kind := range []string{"capture", "source-change"} {
		id := enqueue(t, s, kind)
		if err := s.SuspendEvent(kind, id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if s, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.ResumeEvents(); err != nil {
		t.Fatal(err)
	}
	for i, kind := range []string{"capture", "source-change"} {
		if toApply, aside, err := s.EventIDs(kind); err != nil || len(aside) != 0 || len(toApply) != 1 || toApply[0] != ids[i] {
			t.Errorf("%s: to apply %v, set aside %v, %v", kind, toApply, aside, err)
		}
	}
}

func TestASetAsideEventWaitsUntilItIsResumed(t *testing.T) {
	s := eventStore(t)
	id := enqueue(t, s, "source-change")
	if err := s.SuspendEvent("source-change", id); err != nil {
		t.Fatal(err)
	}
	if events, err := s.PendingEvents("source-change"); err != nil || len(events) != 0 {
		t.Fatalf("an event set aside is still to be applied: %d, %v", len(events), err)
	}
	waiting, err := s.WaitingEvents("source-change")
	if err != nil || len(waiting) != 1 || waiting[0].ID != id || !waiting[0].Failed || len(waiting[0].Payload) == 0 {
		t.Fatalf("waiting events: %+v, %v", waiting, err)
	}
	if toApply, aside, err := s.EventIDs("source-change"); err != nil || len(toApply) != 0 || len(aside) != 1 || aside[0] != id {
		t.Fatalf("to apply: %v, set aside: %v, %v", toApply, aside, err)
	}
	if !s.HasPendingEvents("source-change") {
		t.Fatal("an event set aside no longer counts as pending")
	}

	applied := false
	apply := func() error { applied = true; return nil }
	if err := s.ApplyEvent(context.Background(), "source-change", id, apply); !errors.Is(err, ErrEventSetAside) || applied {
		t.Fatalf("a set-aside event was taken for one that is done: applied=%v err=%v", applied, err)
	}
	wake := s.EventWake()
	<-wake // the new event's own signal
	if err := s.ResumeEvent("source-change", id); err != nil {
		t.Fatal(err)
	}
	select {
	case <-wake:
	default:
		t.Error("the worker was not told of the resumed event")
	}
	if err := s.ApplyEvent(context.Background(), "source-change", id, apply); err != nil || !applied {
		t.Fatalf("a resumed event was not applied: applied=%v err=%v", applied, err)
	}
	if s.HasPendingEvents("source-change") {
		t.Fatal("an applied event is still pending")
	}
	// nothing is left to resume, and an event applied by another caller has nothing to do
	if err := s.ResumeEvent("source-change", id); err != nil {
		t.Fatal(err)
	}
	applied = false
	if err := s.ApplyEvent(context.Background(), "source-change", id, apply); err != nil || applied {
		t.Fatalf("an event that is done ran again: applied=%v err=%v", applied, err)
	}
}

// Whoever waits for a change is woken when it leaves the queue, whichever way, and by nothing else.
func TestEventsSettledWakesWhoeverWaits(t *testing.T) {
	s := eventStore(t)
	first, second := enqueue(t, s, "source-change"), enqueue(t, s, "source-change")
	settled := s.EventsSettled()
	if s.EventsSettled() != settled {
		t.Fatal("two waiters got different signals")
	}
	enqueue(t, s, "source-change")
	if closed(settled) {
		t.Fatal("a new event woke the waiters")
	}
	if err := s.AcknowledgeEvent("source-change", first); err != nil {
		t.Fatal(err)
	}
	if !closed(settled) {
		t.Fatal("an applied event did not wake the waiters")
	}
	settled = s.EventsSettled()
	if closed(settled) {
		t.Fatal("the next wait starts woken")
	}
	if err := s.SuspendEvent("source-change", second); err != nil {
		t.Fatal(err)
	}
	if !closed(settled) {
		t.Fatal("an event set aside did not wake the waiters")
	}
}

func TestAnEventKnowsWhenItCameIn(t *testing.T) {
	s := eventStore(t)
	before := time.Now()
	id := enqueue(t, s, "source-change")
	at := PendingEvent{ID: id}.QueuedAt()
	if at.Before(before) || at.After(time.Now()) {
		t.Errorf("came in at %v, want between %v and now", at, before)
	}
	if at := (PendingEvent{ID: "damaged.json"}).QueuedAt(); !at.IsZero() {
		t.Errorf("an ID without a time reads as %v", at)
	}
}

// A directory that cannot be read may hold anything.
func TestAnUnreadableEventDirectoryCountsAsPending(t *testing.T) {
	s := eventStore(t)
	dir := s.eventDir("source-change")
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !s.HasPendingEvents("source-change") {
		t.Error("nothing pending")
	}
	if _, err := s.WaitingEvents("source-change"); err == nil {
		t.Error("the listing reports no error")
	}
}
