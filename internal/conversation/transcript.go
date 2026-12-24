package conversation

import (
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Select keeps the lines that fit maxChars of text: the newest ones, but never fewer than minLines (when there are
// that many), since the context of a short call usually sits in the two to seven lines before it, and the lines the
// call was found to need (picked, at most minLines of them). Of the rest the oldest are left out first, and the spare
// ones, which only stand next to a picked line, before any other. It returns the kept lines and how many were left
// out. lines must be in time order.
func Select(lines []Line, maxChars, minLines int, picked []string, spare func(Line) bool) ([]Line, int) {
	if maxChars <= 0 || len(lines) == 0 {
		return lines, 0
	}
	var sure, more, last []int // newest first
	wanted, newest := 0, 0
	for i := len(lines) - 1; i >= 0; i-- {
		switch l := lines[i]; {
		case spare != nil && spare(l):
			last = append(last, i)
		case slices.Contains(picked, l.ID) && wanted < minLines:
			wanted++
			sure = append(sure, i)
		case newest < minLines:
			newest++
			sure = append(sure, i)
		default:
			more = append(more, i)
		}
	}
	used := 0
	keep := make([]bool, len(lines))
	kept := 0
	for n, i := range slices.Concat(sure, more, last) {
		size := utf8.RuneCountInString(lines[i].Text) + utf8.RuneCountInString(lines[i].Author) + 4
		if used+size > maxChars && n >= len(sure) {
			break
		}
		used += size
		keep[i], kept = true, kept+1
	}
	out := make([]Line, 0, kept)
	for i, l := range lines {
		if keep[i] {
			out = append(out, l)
		}
	}
	return out, len(lines) - kept
}

// Numbered lays lines out for a classifier or an extraction prompt: one line per message as
// "[m3] Name ↩m1: text", where ↩ names the line it replies to when that line is shown too. The arrows
// and labels are the same in every language. It returns the text and the label → message ID map, so the
// model answers with labels and the code maps them back (a model never sees or invents platform IDs).
func Numbered(lines []Line, botName string, maxRunes int) (string, map[string]string) {
	labels := make(map[string]string, len(lines))
	ids := make(map[string]string, len(lines))
	for i, l := range lines {
		label := "m" + strconv.Itoa(i+1)
		labels[l.ID] = label
		ids[label] = l.ID
	}
	var b strings.Builder
	var prev time.Time
	for _, l := range lines {
		name := l.Author
		if l.Bot {
			name = botName
		}
		b.WriteString("[" + labels[l.ID] + "] ")
		if !prev.IsZero() && l.At.Sub(prev) >= 5*time.Minute {
			b.WriteString("(+" + strconv.Itoa(int(l.At.Sub(prev).Minutes())) + "m) ")
		}
		b.WriteString(name)
		if t, ok := labels[l.ReplyTo]; ok {
			b.WriteString(" ↩" + t)
		}
		b.WriteString(": ")
		b.WriteString(clipRunes(strings.ReplaceAll(strings.TrimSpace(l.Text), "\n", " "), maxRunes))
		b.WriteString("\n")
		prev = l.At
	}
	return strings.TrimRight(b.String(), "\n"), ids
}

func clipRunes(s string, n int) string {
	if n <= 0 || utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n]) + "…"
}
