package tui

import (
	"strings"
	"testing"

	"masamong/internal/action"
)

// What a person still has to do stands right below the result, not as the last row of the details.
func TestRenderPutsTheNoticeBeforeTheDetails(t *testing.T) {
	var out strings.Builder
	Render(&out, action.Result{OK: true, Action: "runtime.autostart.set", Output: map[string]any{
		"autostart": map[string]any{"enabled": true},
		"message":   "It starts when you log in.",
		"notice":    "Run this once: sudo loginctl enable-linger alice",
	}}, false)
	want := `✓ ok runtime.autostart.set
  It starts when you log in.

  Run this once: sudo loginctl enable-linger alice

  autostart.enabled  true
`
	if out.String() != want {
		t.Errorf("got\n%s\nwant\n%s", out.String(), want)
	}
}
