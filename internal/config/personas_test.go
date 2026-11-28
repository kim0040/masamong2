package config

import (
	"strings"
	"testing"
)

func parsePersona(t *testing.T, p Persona) (Document, error) {
	t.Helper()
	d := Default("x", "/tmp/x")
	d.Personas = map[string]Persona{"tester": p}
	raw, err := Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	return Parse(raw)
}

func TestPersonaRegisterValidation(t *testing.T) {
	for _, register := range []string{"", "polite", "casual"} {
		got, err := parsePersona(t, Persona{Register: register})
		if err != nil || got.Personas["tester"].Register != register {
			t.Fatalf("register %q: %v %q", register, err, got.Personas["tester"].Register)
		}
	}
	_, err := parsePersona(t, Persona{Register: "formal"})
	if err == nil || !strings.Contains(err.Error(), "personas.tester.register") {
		t.Fatalf("an unknown register must name the persona: %v", err)
	}
}

func TestPersonaWaitLinesAreCleaned(t *testing.T) {
	got, err := parsePersona(t, Persona{WaitLines: []string{"  first line  ", "", "   ", "\tsecond line\t"}})
	if err != nil {
		t.Fatal(err)
	}
	lines := got.Personas["tester"].WaitLines
	if len(lines) != 2 || lines[0] != "first line" || lines[1] != "second line" {
		t.Fatalf("wait lines were not trimmed and emptied dropped: %#v", lines)
	}

	many := make([]string, 41)
	for i := range many {
		many[i] = "wait"
	}
	if _, err := parsePersona(t, Persona{WaitLines: many}); err == nil || !strings.Contains(err.Error(), "personas.tester.wait_lines: at most 40 lines") {
		t.Fatalf("41 wait lines must name the persona: %v", err)
	}
	many[40] = " " // empty lines are dropped before the count
	if _, err := parsePersona(t, Persona{WaitLines: many}); err != nil {
		t.Fatalf("40 non-empty wait lines must pass: %v", err)
	}
}

func TestPersonaWaitLineLengthCountsRunes(t *testing.T) {
	if _, err := parsePersona(t, Persona{WaitLines: []string{strings.Repeat("가", 120)}}); err != nil {
		t.Fatalf("120 runes must pass: %v", err)
	}
	_, err := parsePersona(t, Persona{WaitLines: []string{strings.Repeat("가", 121)}})
	if err == nil || !strings.Contains(err.Error(), "personas.tester.wait_lines[0]: at most 120 characters") {
		t.Fatalf("121 runes must name the persona and line: %v", err)
	}
}

func TestPersonaWaitLineSeparatorsAreRefused(t *testing.T) {
	// a NEL or a NUL is not visible either, and Discord strips or rewrites it, so the line would not come
	// back with the text it was posted with
	for _, sep := range []string{"\n", "\r", "\u2028", "\u2029", "\u0085", "\u0000", "\t", "\ufeff"} {
		_, err := parsePersona(t, Persona{WaitLines: []string{"first" + sep + "second"}})
		if err == nil || !strings.Contains(err.Error(), "personas.tester.wait_lines[0]") {
			t.Fatalf("separator %q must name the persona and line: %v", sep, err)
		}
	}
}

func TestPersonaWaitLineMustShowSomething(t *testing.T) {
	for _, invisible := range []string{"\u200b", "\u034f"} {
		_, err := parsePersona(t, Persona{WaitLines: []string{invisible}})
		if err == nil || !strings.Contains(err.Error(), "personas.tester.wait_lines[0]: the line has nothing visible") {
			t.Fatalf("an invisible line %q must be refused: %v", invisible, err)
		}
	}
	if _, err := parsePersona(t, Persona{WaitLines: []string{"찾는 중 👩\u200d💻"}}); err != nil {
		t.Fatalf("an emoji with a joiner is a visible line: %v", err)
	}
}
