package config

import (
	"slices"
	"testing"
)

// The first fallback left takes the place of a model whose service is gone; the ones behind it keep the role's effort.
func TestWithoutAService(t *testing.T) {
	t.Parallel()
	m := Model{Provider: "a", Model: "one", Effort: "low", Fallbacks: []ModelFallback{
		{Provider: "b", Model: "two"}, {Provider: "c", Model: "three", Effort: "high"}, {Provider: "d", Model: "four"}, {Provider: "e", Model: "five", Effort: "none"}}}
	gone := func(ids ...string) func(string) bool { return func(id string) bool { return slices.Contains(ids, id) } }

	left, ok := m.Without(gone("b"))
	if !ok || left.Model != "one" || left.Effort != "low" || len(left.Fallbacks) != 3 || left.Fallbacks[1].Effort != "" {
		t.Errorf("a fallback gone: %+v", left)
	}
	left, ok = m.Without(gone("a", "b"))
	if !ok || left.Model != "three" || left.Effort != "high" || len(left.Fallbacks) != 2 || left.Fallbacks[0].Effort != "low" || left.Fallbacks[1].Effort != "none" {
		t.Errorf("a fallback in the place of the model: %+v", left)
	}
	if left, ok = m.Without(gone("a", "b", "c", "d", "e")); ok || left.Model != "one" {
		t.Errorf("nobody left: %+v %v", left, ok)
	}
	if m.Fallbacks[2].Effort != "" || len(m.Fallbacks) != 4 {
		t.Errorf("the model itself was changed: %+v", m)
	}
}
