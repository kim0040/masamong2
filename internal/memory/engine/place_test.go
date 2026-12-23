package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unsafe"

	"masamong/internal/memory/corpus"
	"masamong/internal/memory/search"
	"masamong/internal/memory/store"
)

func placeMessages(ids ...string) []corpus.Message {
	var msgs []corpus.Message
	for i, id := range ids {
		msgs = append(msgs, corpus.Message{ObservationID: id, Room: "r", ParsedTime: fmt.Sprintf("2026-01-01T00:%02d:00Z", i), Content: "말 " + id})
	}
	return msgs
}

func storedLeaf(ids ...string) store.LeafMeta {
	list, _ := json.Marshal(ids)
	return store.LeafMeta{LeafID: "leaf-" + strings.Join(ids, ""), Room: "r", First: ids[0], N: len(ids), ObservationIDs: string(list), Speakers: `["철수","영희"]`}
}

// A leaf of the index names its messages by their place. Its own list is kept only when it differs, and a leaf that
// messages came into since it was cut is not searched.
func TestALeafIsPlacedAmongItsMessages(t *testing.T) {
	msgs := placeMessages("a", "b", "c", "d", `e"\`, "f", "g")
	p := newLeafPlacer(msgs, nil)
	for _, l := range []store.LeafMeta{
		storedLeaf(`e"\`, "f"),    // an id that JSON escapes
		storedLeaf("a", "b"),      // as it is
		storedLeaf("b", "x", "d"), // the message in the middle was replaced; first and last are where they should be
		storedLeaf("c", "e"),      // a message came in between: too long
		storedLeaf("gone", "g"),
		storedLeaf("f", "g", "h"), // reaches past the end
	} {
		p.add(l)
	}
	placed, _ := p.leaves()
	ix := &search.Index{Messages: msgs}
	var got []string
	for _, l := range placed {
		got = append(got, fmt.Sprintf("%d-%d %v own=%t %d %v", l.l.Start, l.l.End, slices.Collect(ix.LeafObservations(l.l)), l.l.ObservationIDs != nil, l.l.N, l.l.Speakers))
	}
	want := []string{
		"0-2 [a b] own=false 2 [철수 영희]",
		"1-4 [b x d] own=true 3 [철수 영희]",
		`4-6 [e"\ f] own=true 2 [철수 영희]`,
	}
	if !slices.Equal(got, want) || p.stale != 3 {
		t.Fatalf("%d stale, placed:\n%s", p.stale, strings.Join(got, "\n"))
	}
}

func TestAStoredListIsReadAsItIs(t *testing.T) {
	msgs := placeMessages("a1", "b")
	for list, want := range map[string]bool{`["a1","b"]`: true, `["a1"]`: false, `["a1","b","c"]`: false, `["a1","bb"]`: false, `["a","b"]`: false,
		`["a1", "b"]`: false, `[]`: false, ``: false, `["a1","b"`: false, `["a\u0031","b"]`: false} {
		if got := listsMessages(list, msgs); got != want {
			t.Errorf("%s: %t", list, got)
		}
	}
	if !listsMessages(`[]`, nil) {
		t.Error("no messages, no ids")
	}
}

func TestSamePlacesFindsEveryMessageThatStayed(t *testing.T) {
	was := placeMessages("a", "b", "c", "d", "e")
	at := func(i int) corpus.Message { return was[i] }
	early, late := corpus.Message{ObservationID: "0", Room: "r", ParsedTime: "2025"}, corpus.Message{ObservationID: "z", Room: "r", ParsedTime: "2027"}
	middle := corpus.Message{ObservationID: "m", Room: "r", ParsedTime: "2026-01-01T00:02:30Z"}
	other := corpus.Message{ObservationID: "o", Room: "a", ParsedTime: "2026"} // another room, before this one
	for _, c := range []struct {
		now  []corpus.Message
		want []int32
	}{
		{was, []int32{0, 1, 2, 3, 4}},
		{nil, []int32{}},
		{[]corpus.Message{other, early, at(0), at(2), middle, at(4), late}, []int32{-1, -1, 0, 2, -1, 4, -1}},
		{[]corpus.Message{late}, []int32{-1}},
	} {
		if got := samePlaces(was, c.now); !slices.Equal(got, c.want) {
			t.Errorf("%v, want %v", got, c.want)
		}
	}
	if got := samePlaces(nil, was); !slices.Equal(got, []int32{-1, -1, -1, -1, -1}) {
		t.Error(got)
	}
}

// The stamps decide whether a loaded vector is used again. Every part of what they stand for counts, and a text cannot
// run into the next one.
func TestStampsNoticeEveryChange(t *testing.T) {
	v := store.MessageVector{TextHash: "ab", Label: "c", UpdatedAt: "1", Format: 1, Bytes: 516}
	seen := map[uint64]string{messageStamp(v): "as it is"}
	for name, change := range map[string]func(*store.MessageVector){
		"text":    func(v *store.MessageVector) { v.TextHash = "ac" },
		"label":   func(v *store.MessageVector) { v.Label = "d" },
		"border":  func(v *store.MessageVector) { v.TextHash, v.Label = "a", "bc" },
		"renewed": func(v *store.MessageVector) { v.UpdatedAt = "2" },
		"format":  func(v *store.MessageVector) { v.Format = 2 },
		"size":    func(v *store.MessageVector) { v.Bytes = 260 },
	} {
		c := v
		change(&c)
		if was, dup := seen[messageStamp(c)]; dup {
			t.Errorf("%s has the stamp of %q", name, was)
		}
		seen[messageStamp(c)] = name
	}
	l := store.LeafMeta{BodyHash: "ab", Summary: "c", LeafLen: 2048, SummaryLen: 0}
	leaf := map[uint64]string{leafStamp(l): "as it is"}
	for name, change := range map[string]func(*store.LeafMeta){
		"body":           func(l *store.LeafMeta) { l.BodyHash = "ac" },
		"summary":        func(l *store.LeafMeta) { l.Summary = "d" },
		"border":         func(l *store.LeafMeta) { l.BodyHash, l.Summary = "a", "bc" },
		"vector":         func(l *store.LeafMeta) { l.LeafLen = 1024 },
		"summary vector": func(l *store.LeafMeta) { l.SummaryLen = 2048 },
	} {
		c := l
		change(&c)
		if was, dup := leaf[leafStamp(c)]; dup {
			t.Errorf("%s has the stamp of %q", name, was)
		}
		leaf[leafStamp(c)] = name
	}
}

// Dropping the id lists changes nothing a search returns: the same index with every list written out gives the same
// hits, evidence and dates.
func TestSearchIsTheSameWithTheIDsWrittenOut(t *testing.T) {
	e, room, _ := longRoom(t)
	ix := e.Index()
	for _, l := range ix.Leaves {
		if l.ObservationIDs != nil {
			t.Fatalf("leaf %s carries a list its messages already are", l.DocID)
		}
	}
	written := slices.Clone(ix.Leaves)
	for i, l := range written {
		written[i].ObservationIDs = slices.Collect(ix.LeafObservations(l))
	}
	other, err := search.Build(ix.Cfg, ix.Messages, written, ix.LeafVecs, nil, search.Matrix{})
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	q := make([]float32, ix.LeafVecs.Dims)
	q[0], q[1] = 1, 0.5
	for _, scope := range []search.Scope{{Rooms: []string{room}}, {All: true}} {
		for _, text := range []string{"캠핑", "가평 3", "없는 말"} {
			req := search.Request{Query: text, QueryVector: q, Scope: scope, Intent: search.Intent{Kind: "other", Source: "none"}}
			a, err := ix.Retrieve(context.Background(), req, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			b, err := other.Retrieve(context.Background(), req, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(a.Hits) == 0 || !reflect.DeepEqual(a.Hits, b.Hits) {
				t.Fatalf("%q, scope %+v: %d and %d hits differ", text, scope, len(a.Hits), len(b.Hits))
			}
			if len(a.Hits[0].LeafObservationIDs) == 0 {
				t.Fatal("a hit does not say which messages its leaf holds")
			}
		}
	}
}

// The first search after a rebuild does not wait for tables that the rebuild can make, and a rebuild holds the texts
// that did not change once, not twice.
func TestAPublishedIndexIsWarmAndSharesItsTexts(t *testing.T) {
	e, room, now := longRoom(t)
	was := e.Index()
	if was.EstimatedBytes().Parts.Identity == 0 {
		t.Fatal("the tables of names are left to the first search")
	}
	if ok, err := e.Edit("n3", "전혀 다른 말", now); !ok || err != nil {
		t.Fatal(ok, err)
	}
	pass(t, e, room)
	ix := e.Index()
	if ix == was || len(ix.Leaves) != len(was.Leaves) {
		t.Fatalf("%d leaves after the edit, %d before", len(ix.Leaves), len(was.Leaves))
	}
	bodies, messages := 0, 0
	for _, l := range ix.Leaves {
		if old, ok := was.Leaf(l.DocID); ok && old.Body == l.Body && unsafe.StringData(old.Body) != unsafe.StringData(l.Body) {
			bodies++
		}
	}
	for i, at := range samePlaces(was.Messages, ix.Messages) {
		if at >= 0 && was.Messages[at].Content == ix.Messages[i].Content && unsafe.StringData(was.Messages[at].Content) != unsafe.StringData(ix.Messages[i].Content) {
			messages++
		}
	}
	if bodies+messages != 0 {
		t.Fatalf("%d bodies and %d messages are held twice", bodies, messages)
	}
}
