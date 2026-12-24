package discord

import (
	"testing"

	"masamong/internal/action"
)

// The card of a place search says what the result itself says about it (that words of the search were left
// out, which area is missing); without such a message an empty list has its plain sentence.
func TestPlacesCardSaysHowThePlacesWereFound(t *testing.T) {
	cat := shippedCatalog()
	cmd, _ := ByName(cat, "places")
	place := []any{map[string]any{"name": "골목 카페", "address": "서울 마포구 1"}}
	for name, c := range map[string]struct {
		out    map[string]any
		want   string
		fields int
	}{
		"found":          {out: map[string]any{"status": "ok", "query": "홍대 카페", "places": place}, fields: 1},
		"words left out": {out: map[string]any{"status": "ok", "query": "홍대 조용한 카페", "places": place, "message": "searched as something else"}, want: "searched as something else", fields: 1},
		"no area":        {out: map[string]any{"status": "no_area", "query": "근처 카페", "places": []any{}, "message": "which area?"}, want: "which area?"},
		"nothing":        {out: map[string]any{"status": "no_results", "query": "홍대 카페", "places": []any{}}, want: cat.T("ko", "discord.render.places.none")},
	} {
		e := Render(cat, action.Result{OK: true, Action: "places.search", Output: c.out}, cmd, "ko").Embed
		if e.Description != c.want || len(e.Fields) != c.fields {
			t.Errorf("%s: %q with %d places", name, e.Description, len(e.Fields))
		}
	}
}
