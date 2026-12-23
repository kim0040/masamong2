package engine

import (
	"context"
	"errors"
	"testing"
	"time"

	"masamong/internal/memory/retrieval"
)

// A deletion the database refused closes the search of its room, and of no other. An ordinary one is waited for.
func TestSearchHoldsBackTheRoomOfAWaitingChange(t *testing.T) {
	e, _ := newEngine(t, false)
	seed(t, e)
	ctx := context.Background()
	if _, err := e.IndexRooms(ctx, IndexOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	search := func(rooms ...string) error {
		_, err := e.Search(ctx, SearchRequest{Query: "캠핑 어디로 가", Rooms: rooms, Ranking: retrieval.Hybrid})
		return err
	}
	id, err := e.Store.DB.EnqueueEvent("source-change", map[string]any{"guild": "1", "channel": "99", "messages": []string{"m"}, "operation": "delete", "at": "2026-01-02T03:04:05Z"})
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(200*time.Millisecond, func() { _ = e.Store.DB.SuspendEvent("source-change", id) })
	if err := search("discord:1:99"); !errors.Is(err, ErrNotReady) {
		t.Errorf("a search of the room whose change was refused: %v", err)
	}
	if err := search("discord:1:10", "discord:1:99"); !errors.Is(err, ErrNotReady) {
		t.Errorf("a search of it among others: %v", err)
	}
	if err := search("discord:1:10"); err != nil {
		t.Errorf("a search of another room: %v", err)
	}
	if err := e.Store.DB.ResumeEvent("source-change", id); err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(200*time.Millisecond, func() { _ = e.Store.DB.AcknowledgeEvent("source-change", id) })
	if err := search("discord:1:99"); err != nil {
		t.Errorf("a search while the change is applied: %v", err)
	}
}
