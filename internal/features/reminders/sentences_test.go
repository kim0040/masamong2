package reminders

import (
	"flag"
	"os"
	"strings"
	"testing"
	"time"

	"masamong/internal/lang"
)

var updateSentences = flag.Bool("update", false, "write how the sentences are read now into testdata/sentences.tsv")

// sentences.tsv holds everyday sentences and how they are read on Monday 2026-09-28 at 10:00 in Seoul, one a line: the
// language, the sentence, when (soonest first; ~ for a part of the day, - for a day without a time), what is left to
// remind, and the repetition or the error.
func TestEverydaySentences(t *testing.T) {
	t.Parallel()
	const file = "testdata/sentences.tsv"
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 9, 28, 10, 0, 0, 0, kst)
	var out strings.Builder
	for line := range strings.Lines(string(raw)) {
		line = strings.TrimSuffix(line, "\n")
		tag, more, _ := strings.Cut(line, "\t")
		text, _, _ := strings.Cut(more, "\t")
		words, ok := lang.Get(tag)
		if !ok || text == "" {
			t.Fatalf("no language or no sentence: %q", line)
		}
		w, err := Parse(text, now, kst, words.Time, Options{DefaultTime: "09:00"})
		var when []string
		for _, at := range w.Candidates {
			when = append(when, strings.TrimPrefix(at.At.Format("2006-01-02 15:04"), "2026-")+map[string]string{DayPart: "~", DayOnly: "-"}[at.Precision])
		}
		rule := w.Repeat.String()
		if err != nil {
			rule = "! " + err.Error()
		}
		got := strings.Join([]string{tag, text, strings.Join(when, " | "), w.Rest, rule}, "\t")
		if got != line && !*updateSentences {
			t.Errorf("\n got %q\nwant %q", got, line)
		}
		out.WriteString(got + "\n")
	}
	if *updateSentences {
		if err := os.WriteFile(file, []byte(out.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
