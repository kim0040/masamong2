package application

import (
	"strings"
	"testing"
)

// Nearly every turn is indexed, and the few that are not have an index of their own. A query that leaves its condition
// out reads the whole log instead, with every turn's record.
func TestTurnsNotIndexedYetAreFoundByTheirIndex(t *testing.T) {
	t.Parallel()
	db, err := privacyService(t).adminDB()
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{anyUnclassifiedTurn, someUnclassifiedTurns} {
		var id, parent, unused int
		var plan string
		if err := db.Reader().QueryRow(`EXPLAIN QUERY PLAN `+q).Scan(&id, &parent, &unused, &plan); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(plan, "SEARCH") || !strings.Contains(plan, "idx_turn_log_evidence") {
			t.Errorf("%s: %s", q, plan)
		}
	}
}
