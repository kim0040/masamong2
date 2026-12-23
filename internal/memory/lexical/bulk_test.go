package lexical

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"masamong/internal/hostprofile"
)

// bulkCorpus is conversation-like text: a few words said all the time, many said rarely.
func bulkCorpus(n int) []Doc {
	r := rand.New(rand.NewPCG(7, 11))
	word := func() string {
		k := int(6000 * r.Float64() * r.Float64() * r.Float64())
		return string([]rune{rune(0xAC00 + k%2350*4), rune(0xAC00 + k*7%11172), rune(0xAC00 + k*13%11172)}[:2+k%2])
	}
	docs := make([]Doc, n)
	for i := range docs {
		var b strings.Builder
		for range 30 + r.IntN(40) {
			b.WriteString(word())
			b.WriteByte(' ')
		}
		fmt.Fprintf(&b, "room%d gpt%d 🎉", r.IntN(9), r.IntN(400))
		docs[i] = Doc{ID: fmt.Sprintf("d%05d", i), Text: b.String()}
	}
	return docs
}

// A host with memory fills the index in large pieces. Every hit, score and tie must be what the small pieces give,
// and an index that goes on growing afterwards must stay the same as well.
func TestFillingInLargePiecesChangesNoHit(t *testing.T) {
	prev := hostprofile.Current()
	t.Cleanup(func() { hostprofile.Apply(prev) })
	docs := bulkCorpus(4000)
	first, later := docs[:3950], docs[3950:]
	fill := func(kib int) (*Index, int) {
		t.Helper()
		p := prev
		p.BulkIndexKiB = kib
		hostprofile.Apply(p)
		ix, err := NewIndex(2)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ix.Close() })
		if err := ix.AddMany(first); err != nil {
			t.Fatal(err)
		}
		var pieces int
		if err := ix.db.QueryRow(`SELECT COUNT(DISTINCT segid) FROM docs_idx`).Scan(&pieces); err != nil {
			t.Fatal(err)
		}
		for _, d := range later {
			if err := ix.Add(d.ID, d.Text); err != nil {
				t.Fatal(err)
			}
		}
		return ix, pieces
	}
	small, manyPieces := fill(0)
	large, fewPieces := fill(32 << 10)
	if fewPieces >= manyPieces {
		t.Fatalf("the index was written in %d pieces, and in %d without gathering more: the setting does nothing", fewPieces, manyPieces)
	}
	compared := 0
	for i := 0; i < len(docs); i += 131 {
		words := strings.Fields(docs[i].Text)
		for _, q := range []string{words[0], words[0] + " " + words[len(words)/2], strings.Join(words[:6], " "), words[len(words)-2]} {
			for _, limit := range []int{0, 50} {
				a, b := small.Search(q, limit), large.Search(q, limit)
				if !slices.Equal(a, b) {
					t.Fatalf("query %q, limit %d: %d and %d hits, or another score or order", q, limit, len(a), len(b))
				}
				compared += len(a)
			}
		}
	}
	if compared < 10000 {
		t.Fatalf("only %d hits compared: the test proves little", compared)
	}
	t.Logf("%d hits equal; %d pieces, %d without gathering more", compared, fewPieces, manyPieces)
}
