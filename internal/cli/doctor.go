package cli

import (
	"fmt"
	"io"
	"maps"

	"masamong/internal/action"
	"masamong/internal/application"
	"masamong/internal/i18n"
	"masamong/internal/launcher"
	"masamong/internal/tui"
)

// writeDoctor prints the doctor for a person: what is wrong first, in sentences. The table of everything that was
// checked, most of it fine or switched off, comes with --all.
func writeDoctor(w io.Writer, opt Options, res action.Result) {
	text := func(key string, args ...any) string { return i18n.New().T(opt.Locale, key, args...) }
	tui.RenderProblems(w, res, opt.Output == "rich", text)
	if !opt.All {
		fmt.Fprintln(w, text("doctor.see_all", "command", launcher.CommandFor(opt.DataRoot, "doctor --all")))
		return
	}
	fmt.Fprintln(w)
	res.Output = maps.Clone(res.Output)
	delete(res.Output, "problems") // they are above
	tui.Render(w, res, opt.Output == "rich")
}

// doctorOffline adds what only this program knows: it had to open the data folder itself, so no service runs.
func doctorOffline(opt Options, res action.Result) action.Result {
	if problems, ok := res.Output["problems"].([]application.Problem); ok {
		text := i18n.New()
		res.Output["problems"] = append([]application.Problem{{Severity: "danger", Label: text.T(opt.Locale, "doctor.danger"), Key: "service_stopped",
			Text: text.T(opt.Locale, "doctor.stopped", "command", launcher.CommandFor(opt.DataRoot, "start"))}}, problems...)
	}
	return res
}
