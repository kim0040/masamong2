package locales

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"strings"
	"testing"
	"unicode/utf8"
)

// The "still looking" lines are read as numbered pools (discord.chat.interim.1, .2, ...) that end at the
// first gap (application.WaitLine). Every bot catalog carries all four pools, without gaps, empty or
// repeated lines, and each line fits what a custom persona line may be (one line, at most 120 characters).
func TestWaitLinePoolsAreComplete(t *testing.T) {
	pools := []string{"interim", "interim_more", "interim_casual", "interim_more_casual"}
	files, err := fs.Glob(FS, "*.json")
	if err != nil || len(files) < 5 {
		t.Fatalf("catalogs: %v %v", files, err)
	}
	for _, f := range files {
		raw, _ := fs.ReadFile(FS, f)
		var cat map[string]string
		if err := json.Unmarshal(raw, &cat); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		for _, pool := range pools {
			prefix := "discord.chat." + pool + "."
			n := 0
			seen := map[string]bool{}
			for {
				line, ok := cat[fmt.Sprintf("%s%d", prefix, n+1)]
				if !ok {
					break
				}
				n++
				switch {
				case strings.TrimSpace(line) == "":
					t.Errorf("%s %s%d is empty", f, prefix, n)
				case utf8.RuneCountInString(line) > 120 || strings.ContainsAny(line, "\n\r  "):
					t.Errorf("%s %s%d is not one short line", f, prefix, n)
				case seen[line]:
					t.Errorf("%s %s%d repeats an earlier line", f, prefix, n)
				}
				seen[line] = true
			}
			if n < 10 {
				t.Errorf("%s: pool %s has %d lines, want at least 10", f, pool, n)
			}
			for k := range cat {
				if rest, ok := strings.CutPrefix(k, prefix); ok {
					var i int
					if _, err := fmt.Sscanf(rest, "%d", &i); err != nil || i > n {
						t.Errorf("%s: %s is past a gap in its pool", f, k)
					}
				}
			}
		}
	}
}
