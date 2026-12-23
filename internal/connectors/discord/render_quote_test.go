package discord

import (
	"strings"
	"testing"

	"masamong/internal/action"
)

// A stock card says which way the price went in a word, with a sign and separators; a price the quote service does
// not have is shown as the web search it came from, never as empty values.
func TestQuoteCard(t *testing.T) {
	quote := func(change, pct, krw string) map[string]any {
		out := map[string]any{"status": "ok", "live": true, "symbol": "AAPL", "currency": "USD", "price": "1213.40", "change": change, "change_pct": pct}
		if krw != "" {
			out["price_krw"] = krw
		}
		return out
	}
	for _, c := range []struct {
		name, locale string
		out          map[string]any
		want         string
	}{
		{"a rise", "ko", quote("12.59", "1.23", "1672981"), "**1,213.40달러**\n전일 대비 ▲ 상승 +12.59 (+1.23%)\n≈ 1,672,981원"},
		{"a fall", "ko", quote("-2.59", "-0.21", ""), "**1,213.40달러**\n전일 대비 ▼ 하락 -2.59 (-0.21%)"},
		{"no change", "ko", quote("0.00", "0.00", ""), "**1,213.40달러**\n전일 대비 보합 0.00 (0.00%)"},
		{"less than a cent", "en", quote("0.00", "1.20", ""), "**1,213.40 USD**\n▲ Up 0.00 (+1.20%) from the previous close"},
		{"a rise in English", "en", quote("12.59", "1.23", "1672981"), "**1,213.40 USD**\n▲ Up +12.59 (+1.23%) from the previous close\n≈ 1,672,981 KRW"},
		{"no change known", "en", map[string]any{"status": "ok", "symbol": "AAPL", "currency": "USD", "price": "5.00"}, "**5.00 USD**"},
	} {
		r := Render(shippedCatalog(), action.Result{OK: true, Action: "finance.quote", Output: c.out}, Command{Name: "quote", Action: "finance.quote"}, c.locale)
		if r.Embed.Title != "AAPL" || r.Embed.Description != c.want {
			t.Errorf("%s: %q, want %q", c.name, r.Embed.Description, c.want)
		}
	}

	found := map[string]any{"status": "ok", "live": false, "symbol": "005930.KS", "note": "quote_from_search", "query": "005930 주가",
		"results": []any{map[string]any{"title": "삼성전자 주가", "url": "https://example.com/q", "snippet": "71,200원"}}}
	for _, locale := range shippedCatalog().Locales() {
		r := Render(shippedCatalog(), action.Result{OK: true, Action: "finance.quote", Output: found}, Command{Name: "quote", Action: "finance.quote"}, locale)
		text := embedText(r)
		if r.Embed.Title != "005930.KS" || strings.Contains(text, "nil") || !strings.Contains(text, "71,200원") || r.Embed.Description == "" || len(r.Components) != 1 {
			t.Errorf("%s: a price from a web search: %s", locale, text)
		}
	}
	found["results"] = []any{}
	if r := Render(shippedCatalog(), action.Result{OK: true, Action: "finance.quote", Output: found}, Command{Name: "quote", Action: "finance.quote"}, "ko"); strings.Contains(embedText(r), "nil") || strings.Contains(r.Embed.Description, "웹 검색 결과를 보여") {
		t.Errorf("a search that found nothing: %s", embedText(r))
	}
}
