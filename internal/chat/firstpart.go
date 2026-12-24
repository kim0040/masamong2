package chat

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The first part of an answer. A person waits for the whole answer although its first paragraph is there long before
// the end, so that paragraph can go out while the model still writes. Here it is found; whether it may go out, and how
// it looks, is the caller's business (Request.First).
const (
	firstPartMax   = 1900 // one Discord message (the connector's splitMessage)
	firstPartGrown = 600  // two paragraphs together, when the first one alone only introduces the second
)

// FirstPart lets the caller have the first part of an answer while the model still writes the rest.
type FirstPart struct {
	// Clean reports whether a text may be shown; nil: every text may.
	Clean func(text string) bool
	// Send takes the first part (Answer) and the tools' results it rests on, at most once per turn. The goroutine that
	// reads the answer calls it, so it must not wait for the post.
	Send func(Result)
}

// TextSink hears the text of an answer while the model writes it. Void is called when the text heard so far belongs to an
// answer that will not come and another one is asked for; it reports false when a part has been handed over already.
type TextSink interface {
	Text(piece string)
	Void() bool
}

// opening is the sink that finds the first part and hands it over.
type opening struct {
	first *FirstPart
	tools []ToolResult
	text  string // what the model has written so far, until settled
	// settled: the first part has been handed over (part), or this answer has none.
	settled bool
	part    string
}

func (o *opening) Text(piece string) {
	if o.settled {
		return
	}
	o.text = strings.TrimLeftFunc(o.text+piece, unicode.IsSpace)
	if o.part, o.settled = firstPart(o.text, o.first.Clean); o.part != "" {
		o.first.Send(Result{Answer: o.part, Tools: o.tools})
	}
}

func (o *opening) Void() bool {
	if o.sent() {
		return false
	}
	o.text, o.settled = "", false
	return true
}

// sink is o as a listener, nil for none.
func (o *opening) sink() TextSink {
	if o == nil {
		return nil
	}
	return o
}

// sent reports that the first part has been handed over.
func (o *opening) sent() bool { return o != nil && o.part != "" }

// firstPart finds the first part of an answer that is still being written: its first paragraph or, when that cannot
// stand alone, its first two. settled is false as long as what follows may still decide; a settled answer without a
// part goes out whole.
func firstPart(text string, clean func(string) bool) (part string, settled bool) {
	for i, limit := range []int{firstPartMax, firstPartGrown} {
		end := paragraphEnd(text, i+1)
		if end < 0 {
			return "", utf8.RuneCountInString(text) > limit
		}
		if standsAlone(text[:end], limit, clean) {
			return text[:end], true
		}
	}
	return "", true
}

// paragraphEnd is where the nth paragraph of text ends, -1 as long as nothing of the next one is there: until then the
// paragraph may go on, or be the last.
func paragraphEnd(text string, n int) int {
	end, at, apart := -1, 0, true
	for line := range strings.Lines(text) {
		if body := strings.TrimRightFunc(line, unicode.IsSpace); body == "" {
			apart = true
		} else {
			if apart {
				if n == 0 {
					return end
				}
				n--
			}
			end, apart = at+len(body), false
		}
		at += len(line)
	}
	return -1
}

// boldLine is a line that is bold or underlined from end to end, with or without an emoji beside it.
var boldLine = regexp.MustCompile(`^[^\pL\pN*_]*(\*\*+[^*]+\*\*+|__[^_]+__)[^\pL\pN*_]*$`)

// standsAlone reports whether a part can be read without what follows it, in one message of at most limit characters.
func standsAlone(part string, limit int, clean func(string) bool) bool {
	if utf8.RuneCountInString(part) > limit || strings.Contains(part, "```") {
		return false
	}
	last := ""
	for line := range strings.Lines(part) {
		last = strings.TrimSpace(line)
		if Listy(last) {
			return false
		}
	}
	end := strings.TrimRight(last, "*_ ") // also inside bold or italics
	if strings.HasSuffix(end, ":") || strings.HasSuffix(end, "：") || boldLine.MatchString(last) && !endsSentence([]rune(end)) {
		return false // it introduces what follows, as a title does
	}
	if _, looped := cutLoop(part); looped {
		return false
	}
	return clean == nil || clean(part)
}

// Listy reports a line, without the space around it, that is part of a list, quote, table or heading (its neighbours read
// as one block). ">>> " quotes the rest of its message, however many paragraphs that is.
func Listy(line string) bool {
	for _, p := range []string{"- ", "* ", "• ", "> ", ">>> ", "|", "#"} {
		if strings.HasPrefix(line+" ", p) { // the mark may stand alone, with its text in the next line
			return true
		}
	}
	i := 0
	for i < len(line) && line[i] >= '0' && line[i] <= '9' {
		i++
	}
	return i > 0 && i < len(line) && (line[i] == '.' || line[i] == ')')
}

// AfterFirstPart is what is left of a finished answer once its first part has gone out; "" when the answer was cut
// (loopguard.go) at that part's end or before it.
func AfterFirstPart(answer, part string) string {
	rest, begins := strings.CutPrefix(answer, part)
	if !begins && strings.HasPrefix(part, answer) {
		return ""
	}
	return strings.TrimSpace(rest)
}
