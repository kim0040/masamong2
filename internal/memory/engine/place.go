package engine

import (
	"encoding/json"
	"slices"
	"strings"

	"masamong/internal/memory/corpus"
	"masamong/internal/memory/leaves"
	"masamong/internal/memory/search"
	"masamong/internal/memory/store"
)

// placedLeaf is a stored leaf at its place among the messages of an index.
type placedLeaf struct {
	l             leaves.Leaf
	sum           string
	vecLen, svLen int
	stamp         uint64
}

// leafPlacer finds the places of the stored leaves among the messages of an index. It is the one path that decides
// which leaves are searchable and in which order.
type leafPlacer struct {
	msgs     []corpus.Message
	at       map[string]int // the place of a message, by its id
	placed   []placedLeaf
	stale    int
	speakers map[string][]string // by the stored list: the same few people talk to each other all the time
	loaded   *search.Index       // the index in use, whose texts are shared while they are the same; nil when none
}

func newLeafPlacer(msgs []corpus.Message, loaded *search.Index) *leafPlacer {
	p := &leafPlacer{msgs: msgs, at: make(map[string]int, len(msgs)), speakers: map[string][]string{}, loaded: loaded}
	for i, m := range msgs {
		p.at[m.ObservationID] = i
	}
	return p
}

// add places one leaf. When its first and last message are not where its length says, messages came in between since it
// was cut: it is not searched until a resync fixed it.
func (p *leafPlacer) add(l store.LeafMeta) {
	start, ok := p.at[l.First]
	n := l.N
	var own []string // only a leaf whose messages are not simply those at its place carries a list
	if !ok || start+n > len(p.msgs) || !listsMessages(l.ObservationIDs, p.msgs[start:start+n]) {
		_ = json.Unmarshal([]byte(l.ObservationIDs), &own)
		if n = len(own); n == 0 {
			p.stale++
			return
		}
		start, ok = p.at[own[0]]
		if !ok || start+n > len(p.msgs) || p.msgs[start+n-1].ObservationID != own[n-1] {
			p.stale++
			return
		}
	}
	who, ok := p.speakers[l.Speakers]
	if !ok {
		_ = json.Unmarshal([]byte(l.Speakers), &who)
		p.speakers[l.Speakers] = who
	}
	shareString(&l.Room, p.msgs[start].Room)
	if p.loaded != nil {
		if was, ok := p.loaded.Leaf(l.LeafID); ok {
			l.LeafID = was.DocID
			shareString(&l.Body, was.Body)
			shareString(&l.Summary, p.loaded.SummaryOf(l.LeafID))
		}
	}
	p.placed = append(p.placed, placedLeaf{l: leaves.Leaf{DocID: l.LeafID, Kind: "leaf", Start: start, End: start + n, Body: l.Body, Room: l.Room,
		ObservationIDs: own, Speakers: who, N: n}, sum: l.Summary, vecLen: l.LeafLen, svLen: l.SummaryLen, stamp: leafStamp(l)})
}

// shareString makes s use the memory of an equal string that is held anyway, so two indexes do not hold a text twice
// while one replaces the other.
func shareString(s *string, held string) {
	if *s == held {
		*s = held
	}
}

// leaves returns the placed leaves in the order of their messages, and the dimensions of the first one's vector. The
// dimensions must be read before any filter by resident room.
func (p *leafPlacer) leaves() (placed []placedLeaf, dims int) {
	slices.SortFunc(p.placed, func(a, b placedLeaf) int { return a.l.Start - b.l.Start })
	if len(p.placed) > 0 {
		dims = p.placed[0].vecLen / 2
	}
	return p.placed, dims
}

// listsMessages reports whether a stored list (JSON) names exactly these messages. It reads the text as it is: decoding
// the lists of a whole history makes a copy of every id only to throw it away.
func listsMessages(list string, msgs []corpus.Message) bool {
	if strings.IndexByte(list, '\\') >= 0 { // an escape: only decoding tells
		return false
	}
	rest, ok := strings.CutPrefix(list, "[")
	for i, m := range msgs {
		if i > 0 && ok {
			rest, ok = strings.CutPrefix(rest, ",")
		}
		for _, part := range [3]string{`"`, m.ObservationID, `"`} {
			if ok {
				rest, ok = strings.CutPrefix(rest, part)
			}
		}
		if !ok {
			return false
		}
	}
	return ok && rest == "]"
}

// samePlaces gives, for each message of now, its place in was (-1: it is not there). Both are in the order of
// store.CompareMessages, so one walk over both is enough.
func samePlaces(was, now []corpus.Message) []int32 {
	out := make([]int32, len(now))
	i := 0
	for j := range now {
		for i < len(was) && was[i].ObservationID != now[j].ObservationID && store.CompareMessages(was[i], now[j]) < 0 {
			i++
		}
		out[j] = -1
		if i < len(was) && was[i].ObservationID == now[j].ObservationID {
			out[j] = int32(i)
			i++
		}
	}
	return out
}

const fnvStart, fnvPrime uint64 = 14695981039346656037, 1099511628211

// stampText adds a text and a mark behind it to a stamp (FNV-1a).
func stampText(h uint64, s string) uint64 {
	for i := range len(s) {
		h = (h ^ uint64(s[i])) * fnvPrime
	}
	return (h ^ 0x1f) * fnvPrime
}

// stampInt adds a number to a stamp.
func stampInt(h uint64, n int) uint64 {
	for range 8 {
		h = (h ^ uint64(n&0xff)) * fnvPrime
		n >>= 8
	}
	return h
}

// leafStamp changes whenever a stored leaf's vectors can: new text, new summary, or a vector added,
// dropped or re-embedded at another size. Equal stamps let a rebuild reuse the loaded rows.
func leafStamp(l store.LeafMeta) uint64 {
	return stampInt(stampInt(stampText(stampText(fnvStart, l.BodyHash), l.Summary), l.LeafLen), l.SummaryLen)
}

// messageStamp changes whenever a stored message vector can: another text or speaker label, or the same text embedded
// again (UpdatedAt: equal text alone does not promise identical provider output).
func messageStamp(v store.MessageVector) uint64 {
	return stampInt(stampInt(stampText(stampText(stampText(fnvStart, v.TextHash), v.Label), v.UpdatedAt), v.Format), v.Bytes)
}
