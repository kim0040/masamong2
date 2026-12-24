package application

import (
	"database/sql"
	"testing"
	"time"

	"masamong/internal/clock"
	"masamong/internal/memory/corpus"
)

// The line of a room event shows its year when it is not this year's: a room can be linked to years of
// imported history, and in January "12-20" alone reads as a day of the new year.
func TestRoomEventLineShowsTheYearOfAnotherYear(t *testing.T) {
	t.Parallel()
	seoul, err := time.LoadLocation("Asia/Seoul")
	if err != nil {
		t.Skip("no zone data")
	}
	s := privacyService(t)
	eng, err := s.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	at := map[string]time.Time{
		"old":   time.Date(2024, 12, 20, 12, 0, 0, 0, seoul),
		"last":  time.Date(2026, 12, 31, 23, 59, 0, 0, seoul),
		"first": time.Date(2027, 1, 1, 0, 0, 0, 0, seoul), // still 2026 in UTC
	}
	var batch []corpus.Observation
	for id, when := range at {
		batch = append(batch, corpus.Observation{ObservationID: "discord:1:10:" + id, NativeMessageID: id, SourceRoom: "discord:1:10", Platform: "discord",
			ActorLabel: "Mina", ActorAccount: "a1", Content: "line " + id, ParsedTime: when.UTC().Format(time.RFC3339Nano), RecordKind: corpus.HumanText})
	}
	if _, err := eng.Store.InsertObservations(batch, nil); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		now  time.Time
		want map[string]string
	}{
		{time.Date(2027, 1, 2, 9, 0, 0, 0, seoul), map[string]string{"old": "2024-12-20", "last": "2026-12-31", "first": "01-01"}},
		{time.Date(2027, 1, 1, 0, 30, 0, 0, seoul), map[string]string{"last": "2026-12-31", "first": "01-01"}},
		{time.Date(2026, 12, 31, 23, 59, 30, 0, seoul), map[string]string{"old": "2024-12-20", "last": "12-31"}},
	} {
		s.SetClockForTest(clock.Fixed{T: c.now})
		for id, want := range c.want {
			if err := eng.Store.DB.WithWriter(func(tx *sql.Tx) error {
				l, ok := s.liveLine(tx, "discord:1:10:"+id, seoul, seoul)
				if !ok || l.Date != want {
					t.Errorf("on %s the line of %s shows %q (%v), want %q", c.now.Format(time.DateOnly), id, l.Date, ok, want)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
}
