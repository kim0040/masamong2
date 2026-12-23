package chat

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"masamong/internal/lang"
	"masamong/internal/memory/retrieval"
	"masamong/internal/memory/search"
)

// What holds for every answer prompt, in every language, beside the texts the golden files pin.

func eachPack(t *testing.T, check func(t *testing.T, v Voice)) {
	for _, tag := range []string{"ko", "en", "ja", "es", "zh-Hans"} {
		pack, ok := lang.Get(tag)
		if !ok {
			t.Fatal(tag)
		}
		t.Run(tag, func(t *testing.T) { check(t, Voice{Pack: pack}) })
	}
}

// An answer without a single memory is always told why: an empty block reads as "nothing was looked up" or as nothing
// at all, and the model fills it in.
func TestAnswerIsToldWhyItHasNoMemory(t *testing.T) {
	states := []string{string(retrieval.StateNotAttempted), string(retrieval.StateCandidates), string(retrieval.StateEmptyInScope), string(retrieval.StateInsufficientScored),
		"memory_search_disabled", "memory_unavailable", RagCoveredByRoomMemory, "a state nobody wrote a note for", ""}
	eachPack(t, func(t *testing.T, v Voice) {
		// what stands in the block shows between the same two texts for every state
		at := strings.Index(v.Pack.Chat.AnswerTemplate, "{memory}")
		if at < 0 {
			t.Fatal("the answer template has no memory block")
		}
		before := v.Pack.Chat.AnswerTemplate[:at]
		before = before[strings.LastIndex(before, "}")+1:]
		for _, state := range states {
			msgs := BuildAnswerMessages(v, AnswerInput{System: "S", RagState: state, Speaker: "A", Message: "어디였지?"})
			user := msgs[len(msgs)-1].Content
			_, block, ok := strings.Cut(user, before)
			if !ok {
				t.Fatalf("%s: no memory block in %q", state, user)
			}
			note := strings.TrimSpace(strings.SplitN(block, "\n", 2)[0])
			want, ok := v.Pack.Chat.RagNotes[state]
			switch {
			case state == string(retrieval.StateCandidates): // memories were found, and none is here
				want = v.Pack.Chat.RagNotes["memory_unavailable"]
			case !ok:
				want = v.Pack.Chat.RagNotes["empty_in_allowed_scope"]
			}
			if note == "" || note != strings.TrimSpace(want) {
				t.Errorf("state %q: the memory block says %q, want %q", state, note, want)
			}
		}
	})
}

// A date of another year always shows its year, in the conversation as in the memories: on New Year's Day a line of the
// evening before must not read as one of the year that has just begun.
func TestDatesOfAnotherYearShowTheYear(t *testing.T) {
	kst := time.FixedZone("KST", 9*3600)
	now := time.Date(2027, 1, 1, 0, 10, 0, 0, kst)
	history := []Turn{
		{Role: "user", Speaker: "A", Content: "one", At: time.Date(2025, 3, 2, 9, 0, 0, 0, kst)},
		{Role: "assistant", Content: "two", At: time.Date(2026, 12, 31, 23, 50, 0, 0, kst)},
		{Role: "user", Speaker: "A", Content: "three", At: time.Date(2026, 12, 31, 15, 0, 0, 0, time.UTC)}, // midnight in the room's zone: the new year
		{Role: "user", Speaker: "A", Content: "four", At: now.Add(-time.Minute)},
	}
	want := []string{"A (2025-03-02 09:00): one", "(2026-12-31 23:50) two", "A (01-01 00:00): three", "A (01-01 00:09): four"}
	yearless := regexp.MustCompile(`(^|[^0-9-])(\d\d-\d\d)\b`)
	eachPack(t, func(t *testing.T, v Voice) {
		msgs := BuildAnswerMessages(v, AnswerInput{System: "S", History: history, Message: "next", Now: now,
			Hits: []search.Hit{{Date: "2026-12-30", Speakers: []string{"B"}, Excerpt: "B: five"}}})
		for i, w := range want {
			if got := msgs[i+1].Content; got != w {
				t.Errorf("line %d reads %q, want %q", i, got, w)
			}
		}
		for _, m := range msgs {
			for _, found := range yearless.FindAllStringSubmatch(m.Content, -1) {
				if found[2] != "01-01" {
					t.Errorf("a date of another year without its year: %q in %q", found[2], m.Content)
				}
			}
		}
	})
}
