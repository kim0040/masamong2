package tui

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"masamong/internal/action"
	"masamong/internal/application"
	"masamong/internal/i18n"
)

func testService() *application.Service {
	return &application.Service{I18n: i18n.New()}
}

func doctorResult(featureCount int) action.Result {
	features := make(map[string]any, featureCount)
	for i := 0; i < featureCount; i++ {
		features[fmt.Sprintf("feature-%02d", i)] = map[string]any{
			"status": "ready",
		}
	}
	return action.OK(action.Request{Action: "runtime.doctor"}, map[string]any{
		"instance": "test",
		"profile":  "local",
		"revision": 1,
		"features": features,
	})
}

func keyPress(text string, code rune) tea.KeyPressMsg {
	return tea.KeyPressMsg{Text: text, Code: code}
}

func TestDoctorViewUsesViewportAndKeepsFooterAtTerminalHeight(t *testing.T) {
	res := doctorResult(32)
	m := model{
		svc:    testService(),
		mode:   ModeDoctor,
		locale: "en",
		res:    res,
		width:  80,
		height: 24,
		doctor: newDoctorViewport(80, 21),
	}
	m.doctor.SetContent(doctorView(res, m.svc, m.locale))

	top := m.View().Content
	if got := lipgloss.Height(top); got != 24 {
		t.Fatalf("top view height = %d, want 24", got)
	}
	if !strings.Contains(top, "Press q to quit") {
		t.Fatalf("footer is missing from top view: %q", top)
	}
	if !strings.Contains(top, "feature-00") {
		t.Fatalf("top of doctor content is missing: %q", top)
	}

	next, _ := m.Update(keyPress("end", tea.KeyEnd))
	updated := next.(model)
	if updated.doctor.YOffset() == 0 {
		t.Fatal("end key did not scroll the doctor viewport")
	}
	bottom := updated.View().Content
	if got := lipgloss.Height(bottom); got != 24 {
		t.Fatalf("scrolled view height = %d, want 24", got)
	}
	if !strings.Contains(bottom, "Press q to quit") {
		t.Fatalf("footer disappeared after scrolling: %q", bottom)
	}
	if strings.Contains(bottom, "feature-00") {
		t.Fatal("scrolled view still starts at the first feature")
	}
}

func TestDoctorViewFitsNarrowHeightWithNotice(t *testing.T) {
	res := doctorResult(12)
	m := model{
		svc:    testService(),
		mode:   ModeDoctor,
		locale: "en",
		res:    res,
		width:  40,
		height: 10,
		notice: "a very long notice that must remain a single line in the footer area",
		doctor: newDoctorViewport(40, 6),
	}
	m.doctor.SetContent(doctorView(res, m.svc, m.locale))

	content := m.View().Content
	if got := lipgloss.Height(content); got != 10 {
		t.Fatalf("narrow view height = %d, want 10", got)
	}
	if got := lipgloss.Width(strings.Split(content, "\n")[0]); got > 40 {
		t.Fatalf("header width = %d, want <= 40", got)
	}
	if !strings.Contains(content, "Press q to quit") {
		t.Fatalf("narrow footer is missing: %q", content)
	}
}

// Each check has its name, its state and the reason in words.
func TestDoctorViewNamesChecksAndStatesInWords(t *testing.T) {
	res := action.OK(action.Request{Action: "runtime.doctor"}, map[string]any{"features": map[string]any{
		"llm": map[string]any{"status": "unconfigured", "reason": "provider_key_missing", "reason_text": "모델 키가 없어요"},
	}})
	view := doctorView(res, testService(), "ko")
	for _, want := range []string{"설정 필요", "대화 모델", "모델 키가 없어요"} {
		if !strings.Contains(view, want) {
			t.Errorf("%q is missing: %q", want, view)
		}
	}
	if strings.Contains(view, "provider_key_missing") {
		t.Errorf("a code is shown although its text is there: %q", view)
	}
}

// The problems stand above the checks, from a service in this program and from one that answered over the wire.
func TestDoctorViewNamesTheProblemsFirst(t *testing.T) {
	res := doctorResult(3)
	res.Output["problems"] = []application.Problem{{Severity: "danger", Label: "Urgent", Key: "llm_unconfigured", Text: "No model key."}}
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	var wired action.Result
	if err := json.Unmarshal(raw, &wired); err != nil {
		t.Fatal(err)
	}
	for from, res := range map[string]action.Result{"in this program": res, "over the wire": wired} {
		view := doctorView(res, testService(), "en")
		if at := strings.Index(view, "Urgent  No model key."); at < 0 || at > strings.Index(view, "feature-00") {
			t.Errorf("%s: the problem is not above the checks:\n%s", from, view)
		}
	}
}

func TestDoctorKeysKeepQuitAndRefreshAvailable(t *testing.T) {
	m := model{svc: testService(), mode: ModeDoctor, locale: "en", width: 80, height: 24, doctor: newDoctorViewport(80, 21)}

	next, cmd := m.Update(keyPress("q", 'q'))
	if !next.(model).quit || cmd == nil {
		t.Fatal("q should quit the program")
	}

	m.quit = false
	next, cmd = m.Update(keyPress("r", 'r'))
	if next.(model).notice != "" || cmd == nil {
		t.Fatal("r should clear notices and trigger a refresh")
	}
}
