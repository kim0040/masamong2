// Package reminders reads when people mean ("내일 오후 3시", "in an hour and a half", "매주 월수금 7시")
// for reminders and plans. The words come from the language packs (lang.Time); forms made only of
// digits (2026-10-03, 10/3, 15:30) are read here for every language. Reading is deterministic and
// never guesses a half of the day: "3시" gives two candidates and the person picks one.
package reminders

import (
	"cmp"
	"errors"
	"iter"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"masamong/internal/lang"
)

// Precision is how exact a candidate is.
const (
	Minute  = "minute"   // a clock time or "in N minutes"
	DayPart = "day_part" // "lunch": a usual time of day stands in for the clock
	DayOnly = "date"     // only a day: the default time of day stands in
)

// Candidate is one moment the words may mean.
type Candidate struct {
	At        time.Time `json:"at"`
	Precision string    `json:"precision"`
}

// When is what was read from a text.
type When struct {
	Candidates []Candidate `json:"candidates"`       // soonest first; more than one means the person has to pick
	Matched    string      `json:"matched"`          // the time words as written
	Rest       string      `json:"rest"`             // the text without the time words and fillers: what to remind
	Repeat     *Repeat     `json:"repeat,omitempty"` // the repetition the words ask for; the candidates are its first occurrences
}

// Ambiguous reports whether the person has to pick.
func (w When) Ambiguous() bool { return len(w.Candidates) > 1 }

// Errors of reading a time.
var (
	ErrNoTime      = errors.New("no time found")
	ErrPast        = errors.New("that time has passed")
	ErrInvalidDate = errors.New("invalid calendar date")
)

var (
	isoDate   = `(?P<pre>^|\D)(?P<y>\d{4})-(?P<mo>\d{1,2})-(?P<d>\d{1,2})(?P<post>\D|$)`
	slashDate = `(?P<pre>^|[^\d/])(?P<mo>\d{1,2})/(?P<d>\d{1,2})(?P<post>[^\d/]|$)`
	clockTime = `(?P<pre>^|[^\d:])(?P<h>\d{1,2}):(?P<m>\d{2})(?P<post>[^\d:]|$)`
)

var compiled sync.Map // pattern -> *regexp.Regexp (nil when invalid)

func re(expr string) *regexp.Regexp {
	if v, ok := compiled.Load(expr); ok {
		r, _ := v.(*regexp.Regexp)
		return r
	}
	r, err := regexp.Compile(expr)
	if err != nil {
		r = nil
	}
	compiled.Store(expr, r)
	return r
}

type span struct{ from, to int }

// gap is how many bytes lie between two spans (0 when they touch or overlap).
func (s span) gap(o span) int { return max(0, o.from-s.to, s.from-o.to) }

// text keeps the lower-cased input and the parts already read. A part that was read is blanked, so nothing is read
// twice and what is left is read as if the part were not there ("今晚8点": after 今晚 it is 8点).
type text struct {
	low  string
	used []span
}

const blank = "\x00"

func (t *text) take(s span) {
	t.used = append(t.used, s)
	t.low = t.low[:s.from] + strings.Repeat(blank, s.to-s.from) + t.low[s.to:]
}

// match is a match of a pattern: where its words are and its named groups.
type match struct {
	span
	g map[string]string
}

// find is every match of the patterns in what is not read yet, pattern by pattern. The groups pre and post are what has
// to stand around the words; they are no part of the match.
func (t *text) find(patterns ...string) iter.Seq[match] {
	return func(yield func(match) bool) {
		for _, p := range patterns {
			r := re(p)
			if r == nil {
				continue
			}
			low := t.low
			for _, loc := range r.FindAllStringSubmatchIndex(low, -1) {
				m := match{span{loc[0], loc[1]}, map[string]string{}}
				for i, name := range r.SubexpNames() {
					switch from, to := loc[2*i], loc[2*i+1]; {
					case name == "" || from < 0:
					case name == "pre":
						m.from = to
					case name == "post":
						m.to = from
					default:
						m.g[name] = low[from:to]
					}
				}
				if strings.Contains(t.low[m.from:m.to], blank) {
					continue
				}
				if !yield(m) {
					return
				}
			}
		}
	}
}

// words is every place where one of the words stands as a word of its own (Latin words on word boundaries; words in
// scripts without spaces, such as Korean, anywhere), longer words first.
func (t *text) words(words []string) iter.Seq2[span, string] {
	sorted := slices.Clone(words)
	slices.SortFunc(sorted, func(a, b string) int { return cmp.Or(len(b)-len(a), strings.Compare(a, b)) })
	return func(yield func(span, string) bool) {
		for _, w := range sorted {
			w = strings.ToLower(strings.TrimSpace(w))
			if w == "" {
				continue
			}
			for from := 0; from < len(t.low); {
				i := strings.Index(t.low[from:], w)
				if i < 0 {
					break
				}
				at := span{from + i, from + i + len(w)}
				from = at.from + 1
				if boundary(t.low, at.from, at.to, w) && !yield(at, w) {
					return
				}
			}
		}
	}
}

func latin(r rune) bool {
	return r < 0x80 && (unicode.IsLetter(r) || unicode.IsDigit(r)) || r >= 0xC0 && r < 0x250
}

func boundary(s string, i, j int, w string) bool {
	first, _ := utf8.DecodeRuneInString(w)
	if !latin(first) {
		return true
	}
	before, _ := utf8.DecodeLastRuneInString(s[:i])
	after, _ := utf8.DecodeRuneInString(s[j:])
	return (i == 0 || !latin(before)) && (j == len(s) || !latin(after))
}

// Options tune reading.
type Options struct {
	DefaultTime string // a day without a time of day: this clock time ("09:00")
	Once        bool   // leave the words of a repetition alone
}

// Parse reads when a text means, relative to now in loc. The words are read in the language given and in every other
// bundled one: a server's default language must not make a reminder of a member who writes another one impossible, or
// half read ("tomorrow at 15:30"). Another language counts only when it understands all that the first one did and
// more: 三点 is three o'clock in Chinese and a set of three in "5時に三点セット".
func Parse(input string, now time.Time, loc *time.Location, words lang.Time, opt Options) (When, error) {
	best, err, read := parseOne(input, now, loc, words, opt)
	for _, tag := range lang.Available() {
		pack, ok := lang.Get(tag)
		if !ok {
			continue
		}
		if w, werr, also := parseOne(input, now, loc, pack.Time, opt); size(also) > size(read) && covers(also, read) {
			best, err, read = w, werr, also
		}
	}
	return best, err
}

func size(spans []span) int {
	n := 0
	for _, s := range spans {
		n += s.to - s.from
	}
	return n
}

// covers reports whether every byte of the spans of b is in one of a.
func covers(a, b []span) bool {
	for _, s := range b {
		for i := s.from; i < s.to; i++ {
			if !slices.ContainsFunc(a, func(o span) bool { return o.from <= i && i < o.to }) {
				return false
			}
		}
	}
	return true
}

// reading is one language's reading of a text.
type reading struct {
	text
	input   string
	now     time.Time
	loc     *time.Location
	w       lang.Time
	matched []string
	rep     *Repeat
	half    string // the half of the day said with the day or the repetition ("明晚", "every morning")
	part    string // and its word
}

func (r *reading) take(s span) {
	r.text.take(s)
	r.matched = append(r.matched, strings.TrimSpace(r.input[s.from:s.to]))
}

// clockRead is a time of day as it was said.
type clockRead struct {
	span
	hour, minute int
	less         int    // minutes before that time ("10분 전")
	half         string // am | pm | dawn | noon | night; "" when not said; "24" when there is no question
	precision    string
}

// parseOne reads the text in one language. It also gives the parts it understood, none when it found no time.
func parseOne(input string, now time.Time, loc *time.Location, words lang.Time, opt Options) (When, error, []span) {
	if loc == nil {
		loc = time.UTC
	}
	low := strings.ToLower(input)
	if len(low) != len(input) {
		input = low // a letter whose lower case is longer: keep offsets in one string
	}
	r := &reading{text: text{low: low}, input: input, now: now.In(loc), loc: loc, w: words}
	out, err := r.read(opt)
	if errors.Is(err, ErrNoTime) {
		return out, err, nil
	}
	return out, err, r.used
}

func (r *reading) read(opt Options) (When, error) {
	if !opt.Once {
		r.repetition()
	}

	// "in 30 minutes" is exact and needs nothing else; "in two days" is a day, and a time of day may follow
	var ahead time.Time
	for m := range r.find(r.w.After...) {
		amount, ok := r.amount(m)
		if !ok {
			continue
		}
		r.take(m.span)
		ahead = amount.after(r.now)
		if amount.exact != 0 {
			return r.done([]time.Time{ahead.Truncate(time.Minute)}, Minute), nil
		}
		break
	}

	clock, hasClock := r.clock()
	day, err := r.day(ahead, clock, hasClock)
	if err != nil {
		return When{}, err
	}
	if hasClock {
		clock, hasClock = r.clock() // again: what belongs to the day is read now ("今晚8点")
	}
	switch {
	case hasClock:
		r.take(clock.span)
		r.halfOfDay(&clock)
	case !ahead.IsZero():
		return r.done([]time.Time{ahead.Truncate(time.Minute)}, Minute), nil
	case r.rep != nil && r.rep.Kind == RepeatHours && r.rep.Every < 24 && day.IsZero(): // "2시간마다": the first is in 2 hours
		return r.done([]time.Time{r.now.Add(time.Duration(r.rep.Every) * time.Hour).Truncate(time.Minute)}, Minute), nil
	default:
		var ok bool
		if clock, ok = r.partOfDay(day, opt); !ok {
			return When{}, ErrNoTime
		}
	}
	if clock.precision != DayOnly { // "3시 회의 10분 전에 알려줘"
		for m := range r.find(r.w.Before...) {
			if a, ok := r.amount(m); ok && a.months == 0 && a.days == 0 {
				r.take(m.span)
				clock.less += int(a.exact / time.Minute)
				break
			}
		}
	}
	times := r.times(day, clock)
	if len(times) == 0 {
		if day.IsZero() {
			return When{}, ErrNoTime
		}
		return When{}, ErrPast
	}
	return r.done(times, clock.precision), nil
}

func (r *reading) done(times []time.Time, precision string) When {
	var out When
	slices.SortFunc(times, time.Time.Compare)
	for _, at := range slices.CompactFunc(times, time.Time.Equal) {
		out.Candidates = append(out.Candidates, Candidate{At: at, Precision: precision})
	}
	if r.rep != nil {
		r.rep.end(times[0])
		out.Repeat = r.rep
	}
	out.Matched = strings.Join(r.matched, " ")
	out.Rest = rest(r.input, r.used, r.w.Fillers)
	return out
}

// amount is how long from now.
type amount struct {
	months, days int
	exact        time.Duration
}

func (a amount) after(t time.Time) time.Time {
	if a.months != 0 {
		first := time.Date(t.Year(), t.Month()+time.Month(a.months), 1, 0, 0, 0, 0, t.Location())
		t = time.Date(first.Year(), first.Month(), min(t.Day(), daysInMonth(first)), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), t.Location())
	}
	return t.AddDate(0, 0, a.days).Add(a.exact)
}

// amount reads the amounts of an in/after pattern: the group sum holds several ("1시간 30분"), else n and unit are one.
func (r *reading) amount(m match) (amount, bool) {
	var a amount
	add := func(g map[string]string) bool {
		n, ok := r.number(g["n"])
		unit := r.w.Units[strings.TrimSpace(g["unit"])]
		if times, one, found := strings.Cut(unit, " "); found { // a word that holds its number: 이틀 is "2 day"
			k, err := strconv.ParseFloat(times, 64)
			n, unit, ok = n*k, one, ok && err == nil
		}
		if g["half"] != "" || g["half2"] != "" {
			n += 0.5
		}
		if !ok || n <= 0 || n > 1e6 {
			return false
		}
		whole, part := math.Modf(n)
		switch unit {
		case "minute":
			a.exact += time.Duration(n * float64(time.Minute))
		case "hour":
			a.exact += time.Duration(n * float64(time.Hour))
		case "day":
			a.days, a.exact = a.days+int(whole), a.exact+time.Duration(part*float64(24*time.Hour))
		case "week":
			a.days += int(math.Round(n * 7))
		case "month":
			a.months, a.days = a.months+int(whole), a.days+int(part*30)
		case "year":
			a.months += int(math.Round(n * 12))
		default:
			return false
		}
		return true
	}
	sum, several := m.g["sum"]
	if !several {
		return a, add(m.g)
	}
	t, any := &text{low: sum}, false
	for one := range t.find(r.w.Amounts...) {
		if t.take(one.span); !add(one.g) {
			return a, false
		}
		any = true
	}
	return a, any
}

var spaces = regexp.MustCompile(`\s+`)

// number reads digits or a number word; nothing said is one ("매 시간", "하루").
func (r *reading) number(s string) (float64, bool) {
	s = spaces.ReplaceAllString(strings.TrimSpace(s), " ")
	if s == "" {
		return 1, true
	}
	if n, err := strconv.ParseFloat(strings.Replace(s, ",", ".", 1), 64); err == nil {
		return n, true
	}
	n, ok := r.w.Numbers[s]
	return n, ok
}

// clock finds a clock time and leaves it unread.
func (r *reading) clock() (clockRead, bool) {
	for m := range r.find(append(slices.Clone(r.w.Hours), clockTime)...) {
		h, ok := r.number(m.g["h"])
		if !ok || m.g["h"] == "" || h > 24 || h != math.Trunc(h) {
			continue
		}
		c := clockRead{span: m.span, hour: int(h), precision: Minute}
		if minutes := cmp.Or(m.g["m"], m.g["m2"]); minutes != "" {
			n, ok := r.number(minutes)
			if !ok || n > 59 {
				continue
			}
			c.minute = int(n)
		}
		if m.g["half"] != "" {
			c.minute = 30
		}
		if m.g["before"] != "" {
			c.less, c.minute = c.minute, 0
		}
		c.half = r.halfOf(m.g["ampm"])
		return c, true
	}
	return clockRead{}, false
}

// halfOfDay looks for the half of the day of a clock time that did not say it: a word right beside the words read
// ("오후 3시", "3 in the afternoon"), or the one that came with the day.
func (r *reading) halfOfDay(c *clockRead) {
	if c.half != "" {
		return
	}
	best, near := span{}, 4
	for at, w := range r.words(r.halves()) {
		for _, u := range r.used {
			if gap := at.gap(u); gap < near {
				best, near, c.half = at, gap, r.halfOf(w)
			}
		}
	}
	if c.half != "" {
		r.take(best)
	} else {
		c.half = r.half
	}
}

// halves are all the words for a half of the day.
func (r *reading) halves() []string {
	return slices.Concat(r.w.AM, r.w.PM, r.w.Dawn, r.w.Noon, r.w.Night)
}

func (r *reading) halfOf(w string) string {
	norm := func(s string) string { return strings.ReplaceAll(strings.ToLower(strings.TrimSpace(s)), ".", "") }
	if w = norm(w); w == "" {
		return ""
	}
	for _, h := range []struct {
		half  string
		words []string
	}{{"dawn", r.w.Dawn}, {"noon", r.w.Noon}, {"night", r.w.Night}, {"am", r.w.AM}, {"pm", r.w.PM}} {
		if slices.ContainsFunc(h.words, func(x string) bool { return norm(x) == w }) {
			return h.half
		}
	}
	return ""
}

// partOfDay is the time of day when no clock was read: the time it is now ("이맘때"), a part of the day ("lunch"), or
// the default time of a day or a repetition that said none. ok is false when the text says no time at all.
func (r *reading) partOfDay(day dayRead, opt Options) (clockRead, bool) {
	some := !day.IsZero() || r.rep != nil
	if some {
		for at := range r.words(r.w.SameTime) {
			r.take(at)
			return clockRead{hour: r.now.Hour(), minute: r.now.Minute(), half: "24", precision: Minute}, true
		}
	}
	read := func(v, precision string) (clockRead, bool) {
		h, m, ok := ParseClock(v)
		return clockRead{hour: h, minute: m, half: "24", precision: precision}, ok
	}
	parts := slices.Collect(maps.Keys(r.w.DayParts))
	for _, words := range [][]string{r.w.Noon, parts} { // "lunch at noon": noon is the time
		for at, w := range r.words(words) {
			if c, ok := read(r.w.DayParts[w], DayPart); ok {
				r.take(at)
				return c, true
			}
		}
	}
	if r.half != "" {
		usual := map[string]string{"am": "08:00", "noon": "12:00", "pm": "15:00", "night": "21:00"}[r.half]
		return read(cmp.Or(r.w.DayParts[r.part], usual), DayPart)
	}
	if !some {
		return clockRead{}, false
	}
	c, ok := read(opt.DefaultTime, DayOnly)
	if !ok {
		c, _ = read("09:00", DayOnly)
	}
	return c, true
}

// hours are the hours of the day the words may mean: "3시" is 03:00 or 15:00. From 24 on they are the next day's:
// midnight and the small hours belong to the night before them ("밤 1시").
func (c clockRead) hours() []int {
	h := c.hour
	switch {
	case c.half == "24" || h == 0 || h >= 13:
		return []int{h}
	case c.half == "am" || c.half == "dawn":
		return []int{h % 12}
	case c.half == "pm":
		return []int{h%12 + 12}
	case c.half == "noon" && h <= 6:
		return []int{h + 12}
	case c.half == "noon" || h == 12 && c.half == "":
		return []int{h}
	case c.half == "night" && h <= 4:
		return []int{h + 24}
	case c.half == "night":
		return []int{h + 12}
	}
	return []int{h, h + 12}
}

// times are the moments a time of day on a day (or on none) may mean, those still to come.
func (r *reading) times(day dayRead, c clockRead) []time.Time {
	at := func(d time.Time, h int) time.Time {
		return time.Date(d.Year(), d.Month(), d.Day(), h, c.minute-c.less, 0, 0, r.loc)
	}
	var out []time.Time
	for _, h := range c.hours() {
		var t time.Time
		if day.IsZero() {
			for t = at(r.now, h); !t.After(r.now); {
				t = t.AddDate(0, 0, 1)
			}
			for back := t.AddDate(0, 0, -1); back.After(r.now); back = t.AddDate(0, 0, -1) {
				t = back
			}
		} else if t = at(day.Time, h); !t.After(r.now) {
			switch today := day.Time.Equal(midnight(r.now)); {
			case today && (c.half == "dawn" || c.precision == DayPart && h == 0): // "오늘 새벽 4시", "오늘 자정": the coming one
				t = at(day.Time, h+24)
			case day.next != nil: // a weekday, a day of the month: the next one
				t = at(day.next(), h)
			}
		}
		if r.rep != nil {
			for ; !t.After(r.now); t = t.AddDate(0, 0, 1) { // it began on that day; the first to come counts
			}
			t = r.rep.first(t, r.loc)
		}
		if t.After(r.now) {
			out = append(out, t)
		}
	}
	return out
}

func daysInMonth(first time.Time) int {
	return first.AddDate(0, 1, -1).Day()
}

func midnight(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

var emptyBrackets = regexp.MustCompile(`[(\[（［][\s\x00]*[)\]）］]`)

// rest is the input without the time words, with filler words and stray punctuation dropped. A
// filler goes only where it belongs to the time or the request: next to a time word, at the start or
// at the end, or next to another filler that went ("remind me to …", "… 알려줘"). The same word in
// the middle of the reminder stays ("pagar el alquiler").
func rest(input string, used []span, fillers []string) string {
	const cut = blank
	used = slices.SortedFunc(slices.Values(used), func(a, b span) int { return b.from - a.from })
	b := input
	for _, u := range used {
		b = b[:u.from] + cut + b[u.to:]
	}
	type filler struct {
		words []string
		raw   string
	}
	var fs []filler
	var glued []string // fillers of scripts without spaces, which stick to the time word ("3時に会議")
	for _, f := range fillers {
		lf := strings.ToLower(strings.TrimSpace(f))
		if lf == "" {
			continue
		}
		fs = append(fs, filler{strings.Fields(lf), lf})
		if r, _ := utf8.DecodeRuneInString(lf); r >= 0x80 && !strings.Contains(lf, " ") {
			glued = append(glued, lf)
		}
	}
	slices.SortStableFunc(fs, func(a, b filler) int { return cmp.Or(len(b.words)-len(a.words), len(b.raw)-len(a.raw)) })
	slices.SortStableFunc(glued, func(a, b string) int { return len(b) - len(a) })
	// one glued filler right after and right before each time word comes off
	parts := strings.Split(b, cut)
	for i := range parts {
		if i > 0 {
			for _, g := range glued {
				if strings.HasPrefix(strings.ToLower(parts[i]), g) {
					parts[i] = parts[i][len(g):]
					break
				}
			}
		}
		if i < len(parts)-1 {
			for _, g := range glued {
				if strings.HasSuffix(strings.ToLower(parts[i]), g) {
					parts[i] = parts[i][:len(parts[i])-len(g)]
					break
				}
			}
		}
	}
	tokens := strings.Fields(emptyBrackets.ReplaceAllString(strings.Join(parts, " "+cut+" "), " "+cut+" "))
	norm := func(w string) string { return strings.ToLower(strings.Trim(w, ",.!?~")) }
	// the filler spans, longest first at each place
	var spans []span
	for i := 0; i < len(tokens); {
		if tokens[i] == cut {
			i++
			continue
		}
		n := 0
		for _, f := range fs {
			if i+len(f.words) > len(tokens) {
				continue
			}
			ok := true
			for k, w := range f.words {
				if norm(tokens[i+k]) != w {
					ok = false
					break
				}
			}
			if ok {
				n = len(f.words)
				break
			}
		}
		if n == 0 {
			if norm(tokens[i]) == "" { // stray punctuation goes with its neighbours
				n = 1
			} else {
				i++
				continue
			}
		}
		spans = append(spans, span{i, i + n})
		i += n
	}
	drop := make([]bool, len(tokens))
	for i, tk := range tokens {
		drop[i] = tk == cut
	}
	// a span goes when the token before or after it is the edge of the text or already gone
	gone := func(i int) bool { return i < 0 || i >= len(tokens) || drop[i] }
	for changed := true; changed; {
		changed = false
		for _, sp := range spans {
			if drop[sp.from] {
				continue
			}
			if gone(sp.from-1) || gone(sp.to) {
				for k := sp.from; k < sp.to; k++ {
					drop[k] = true
				}
				changed = true
			}
		}
	}
	var kept []string
	for i, tk := range tokens {
		if !drop[i] {
			kept = append(kept, tk)
		}
	}
	return strings.Join(strings.Fields(strings.Trim(strings.Join(kept, " "), " ,.!?~")), " ")
}
