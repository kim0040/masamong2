package config

import (
	"strings"
	"testing"
)

// memory.short_notes_effort: a level of the list or nothing (the summary model's own level), and the default document
// writes nothing for it.
func TestShortNotesEffort(t *testing.T) {
	d := Default("a", "/tmp/x")
	b, err := Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "short_notes_effort") {
		t.Fatalf("an unset field is written:\n%s", b)
	}
	read := func(level string) (Document, error) {
		d.Memory.ShortNotesEffort = level
		b, err := Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		return Parse(b)
	}
	for _, level := range append([]string{""}, ModelEfforts...) {
		if got, err := read(level); err != nil || got.Memory.ShortNotesEffort != level {
			t.Errorf("%q read back as %q: %v", level, got.Memory.ShortNotesEffort, err)
		}
	}
	for _, bad := range []string{"off", "Low", "1024", "low "} {
		if _, err := read(bad); err == nil || !strings.Contains(err.Error(), "memory.short_notes_effort") {
			t.Errorf("%q was not refused: %v", bad, err)
		}
	}
}
