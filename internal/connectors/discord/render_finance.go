package discord

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"

	"github.com/bwmarrin/discordgo"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
	"golang.org/x/text/number"

	"masamong/internal/currency"
)

// Cards for stock quotes and exchange rates.

// renderQuote renders finance.quote.
func renderQuote(in renderInput, e *discordgo.MessageEmbed) Rendered {
	out, status, t := in.out, in.status, in.t
	symbol := fmt.Sprint(out["symbol"])
	e.Title = symbol
	if status == "unconfigured" {
		return in.notReady(e)
	}
	price, err := strconv.ParseFloat(fmt.Sprint(out["price"]), 64)
	if err != nil { // the quote service does not have it, and a web search answered (application.quoteBySearch)
		r := renderSearch(in, e)
		if e.Title = symbol; len(e.Fields) > 0 {
			e.Description = t("quote.from_search")
		}
		return r
	}
	lex := currency.New(in.cat)
	e.Description = "**" + lex.Amount(in.locale, fmt.Sprint(out["currency"]), price, 2) + "**"
	if line := quoteChange(in); line != "" {
		e.Description += "\n" + line
	}
	if krw, err := strconv.ParseFloat(fmt.Sprint(out["price_krw"]), 64); err == nil {
		e.Description += "\n≈ " + lex.Amount(in.locale, "KRW", krw, 0)
	}
	if status == "partial" {
		e.Color = colorWarn
		e.Description += "\n" + t("quote.fx_missing")
	}
	if at, _ := out["at"].(string); at != "" {
		e.Fields = []*discordgo.MessageEmbedField{{Name: t("quote.as_of"), Value: discordTime(at), Inline: true}}
		e.Footer = &discordgo.MessageEmbedFooter{Text: "Finnhub"}
	}
	return in.embedOnly(e)
}

// quoteChange says how the price moved since the previous close, in a word as well as with a sign and an arrow.
func quoteChange(in renderInput) string {
	change, err := strconv.ParseFloat(fmt.Sprint(in.out["change"]), 64)
	pct, errPct := strconv.ParseFloat(fmt.Sprint(in.out["change_pct"]), 64)
	if err != nil || errPct != nil {
		return ""
	}
	p := message.NewPrinter(language.Make(in.locale))
	signed := func(v float64) string {
		sign := ""
		if v > 0 {
			sign = "+"
		}
		return sign + p.Sprint(number.Decimal(v, number.Scale(2)))
	}
	key := "quote.same"
	switch way := cmp.Or(change, pct); { // a cheap share can move by less than a cent
	case way > 0:
		key = "quote.up"
	case way < 0:
		key = "quote.down"
	}
	return in.t(key, "change", signed(change), "pct", signed(pct)+"%")
}

// renderFX renders finance.fx.
func renderFX(in renderInput, e *discordgo.MessageEmbed) Rendered {
	out, status, t := in.out, in.status, in.t
	base, _ := out["base"].(string)
	e.Title = t("fx.title", "base", base)
	if status == "unconfigured" {
		return in.notReady(e)
	}
	// the action states each rate in words ("100엔 ≈ 930.2원"); the card only lists them
	var lines []string
	switch quotes := out["quotes"].(type) {
	case []map[string]any:
		for _, q := range quotes {
			lines = append(lines, fmt.Sprint(q["text"]))
		}
	case []any:
		for _, q := range quotes {
			if m, ok := q.(map[string]any); ok {
				lines = append(lines, fmt.Sprint(m["text"]))
			}
		}
	}
	e.Description = strings.Join(lines, "\n")
	if e.Description == "" {
		e.Description = t("fx.no_rates")
	}
	if at, _ := out["updated_at"].(string); at != "" {
		e.Fields = []*discordgo.MessageEmbedField{{Name: t("fx.updated"), Value: discordTime(at), Inline: true}}
		e.Footer = &discordgo.MessageEmbedFooter{Text: fmt.Sprint(out["source"])}
	}
	return in.embedOnly(e)
}
