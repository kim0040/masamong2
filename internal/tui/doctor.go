package tui

import (
	"encoding/json"
	"fmt"
	"io"

	"charm.land/lipgloss/v2"
	"github.com/mattn/go-runewidth"

	"masamong/internal/action"
	"masamong/internal/application"
)

// problemsOf are the doctor's problems, whether the service answered in this program or over the wire.
func problemsOf(res action.Result) []application.Problem {
	raw, err := json.Marshal(res.Output["problems"])
	var out []application.Problem
	if err != nil || json.Unmarshal(raw, &out) != nil {
		return nil
	}
	return out
}

// readyOf counts the doctor's checks, and those that are ready.
func readyOf(res action.Result) (ready, all int) {
	features, _ := res.Output["features"].(map[string]any)
	for _, f := range features {
		if m, _ := f.(map[string]any); m["status"] == "ready" {
			ready++
		}
	}
	return ready, len(features)
}

// RenderProblems says what is wrong, the worst first, and how many of the doctor's checks are ready.
func RenderProblems(w io.Writer, res action.Result, color bool, text func(key string, args ...any) string) {
	paint := func(st lipgloss.Style, s string) string {
		if !color {
			return s
		}
		return st.Render(s)
	}
	problems := problemsOf(res)
	tone := map[string]lipgloss.Style{"danger": styleErr, "warn": styleWarn, "info": styleMuted}
	serious, wide, worst := 0, 0, "warn"
	for _, p := range problems {
		wide = max(wide, runewidth.StringWidth(p.Label))
		if p.Severity != "info" {
			serious++
		}
		if p.Severity == "danger" {
			worst = "danger"
		}
	}
	if serious == 0 {
		fmt.Fprintln(w, paint(styleOK, "✓ "+text("doctor.no_problems")))
	} else {
		fmt.Fprintln(w, paint(tone[worst], "✗ "+text("doctor.problems", "n", serious)))
	}
	for _, p := range problems {
		line := "  " + paint(tone[p.Severity], pad(p.Label, wide)) + "  " + p.Text
		if p.Page != "" {
			line += " " + paint(styleMuted, "("+text("doctor.page", "page", p.Page)+")")
		}
		fmt.Fprintln(w, line)
	}
	ready, all := readyOf(res)
	fmt.Fprintln(w, text("doctor.ready", "ready", ready, "all", all))
}
