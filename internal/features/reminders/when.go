// Package reminders reads when people mean ("내일 오후 3시", "in an hour and a half", "매주 월수금 7시")
// for reminders and plans. The words come from the language packs (lang.Time); forms made only of
// digits (2026-10-03, 10/3, 15:30) are read here for every language. Reading is deterministic and
// never guesses a half of the day: "3시" gives two candidates and the person picks one.
package reminders

import (
	"cmp"
	"errors"
	"fmt"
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
	ErrWhichDay    = fmt.Errorf("%w: a week, a month or a year without its day", ErrNoTime) // "다음 주 9시"
)

var (
	isoDate   = `(?P<pre>^|\D)(?P<y>\d{4})-(?P<mo>\d{1,2})-(?P<d>\d{1,2})(?P<post>\D|$)`
	slashDate = `(?P<pre>^|[^\d/])(?P<mo>\d{1,2})/(?P<d>\d{1,2})(?P<post>[^\d/]|$)`
	// three numbers, one of them a year: 2026/10/5, 2026. 10. 5., 26.10.5, 10/5/2026
	threeDate = `(?P<pre>^|[^a-z\d./\-])(?P<a>\d{1,4})(?P<sep>[/.\-])\s?(?P<b>\d{1,2})(?P<sep2>[/.\-])\s?(?P<c>\d{1,4})\.?(?P<post>[^\d./\-]|$)`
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

func (s span) overlaps(o span) bool { return s.from < o.to && o.from < s.to }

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
	Then        string // where to look for the time of day when the text says none, or only a part of the day: what to remind ("매일" and "오전 10시 스트레칭")

	at *clockRead // the time of day found there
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
	if err == nil && opt.Then != "" && best.Candidates[0].Precision != Minute {
		if at, ok := timeOfDay(opt.Then, now, words); ok {
			opt.Then, opt.at = "", &at
			return Parse(input, now, loc, words, opt)
		}
	}
	return best, err
}

// timeOfDay finds a time of day in a text about something else.
func timeOfDay(input string, now time.Time, words lang.Time) (clockRead, bool) {
	packs := []lang.Time{words}
	for _, tag := range lang.Available() {
		if pack, ok := lang.Get(tag); ok {
			packs = append(packs, pack.Time)
		}
	}
	var part *clockRead
	for _, w := range packs {
		r := newReading(input, now, w)
		clocks, _ := r.clocks()
		if c, ok := r.nearest(clocks, nil); ok {
			r.take(c.span)
			r.halfOfDay(&c)
			r.earlier(&c)
			c.said = strings.Join(r.matched, " ")
			return c, true
		}
		if c, ok := r.partOfDay(dayRead{}, Options{}); ok && part == nil {
			c.said = strings.Join(r.matched, " ")
			part = &c
		}
	}
	if part == nil {
		return clockRead{}, false
	}
	return *part, true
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
	known   []span // what was understood, also where it stays in the text
	keep    span   // what was read and stays in the text all the same
	rep     *Repeat
	rule    span   // the words of the repetition
	half    string // the half of the day said with the day or the repetition ("明晚", "every morning")
	part    string // and its word
}

func newReading(input string, now time.Time, words lang.Time) *reading {
	low := strings.ToLower(input)
	if len(low) != len(input) {
		input = low // a letter whose lower case is longer: keep offsets in one string
	}
	return &reading{text: text{low: low}, input: input, now: now, loc: now.Location(), w: words}
}

func (r *reading) take(s span) {
	r.text.take(s)
	r.matched = append(r.matched, strings.TrimSpace(r.input[s.from:s.to]))
	r.known = append(r.known, s)
}

// clockRead is a time of day as it was said.
type clockRead struct {
	span
	hour, minute int
	less         int    // minutes before that time ("10분 전")
	half         string // am | pm | dawn | noon | night; "" when not said; "24" when there is no question
	digits       bool   // written as 10:00
	end          int    // where the words of a stretch of time end ("9시부터 10시까지"); the reminder is for its beginning
	precision    string
	said         string // its words, when they stand in another text
}

// parseOne reads the text in one language. It also gives the parts it understood, none when it found no time.
func parseOne(input string, now time.Time, loc *time.Location, words lang.Time, opt Options) (When, error, []span) {
	if loc == nil {
		loc = time.UTC
	}
	r := newReading(input, now.In(loc), words)
	out, err := r.read(opt)
	if errors.Is(err, ErrNoTime) && !errors.Is(err, ErrWhichDay) {
		return out, err, nil
	}
	return out, err, r.known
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
		if g := re(`(?:^|\D)(\d{1,3}\s*[~〜～–-]\s*)$`).FindStringSubmatchIndex(r.low[:m.from]); g != nil {
			m.from = g[2] // "10~15분 뒤"
		}
		r.take(m.span)
		ahead = amount.after(r.now)
		if amount.exact != 0 {
			return r.done([]time.Time{ahead.Truncate(time.Minute)}, Minute), nil
		}
		break
	}

	clocks, odd := r.clocks()
	if r.rep != nil && r.severalTimes(clocks) { // there is no rule with two times
		r.rep.Kind = RepeatOther
	}
	// a time that only describes something ("the 7 o'clock shop") counts when there is no other
	if meant := slices.DeleteFunc(slices.Clone(clocks), func(c clockRead) bool { return r.around(c.span, r.w.HourOf) }); len(meant) > 0 {
		clocks = meant
	}
	if asked := r.asked(clocks); len(asked) > 0 {
		clocks = asked
	}
	var said []dayRead
	if ahead.IsZero() {
		said = r.withoutOver(r.days(clocks), clocks)
		if r.rep == nil && !opt.Once && r.again(said, clocks) {
			r.rep = &Repeat{Kind: RepeatOther}
			said = valid(said)
		} else if r.rep != nil {
			var once bool
			if said, once = r.repeatDays(r.lastDay(said), clocks); once {
				opt.Once = true
				plain := newReading(r.input, r.now, r.w)
				out, err := plain.read(opt)
				r.known = plain.known
				return out, err
			}
		}
	}
	clock, hasClock := r.nearest(clocks, said)
	day, err := r.day(ahead, said, clock, hasClock)
	if err != nil {
		return When{}, err
	}
	if hasClock {
		// again: what belongs to the day is read now ("今晚8点")
		clocks, _ = r.clocks()
		i := slices.IndexFunc(clocks, func(c clockRead) bool { return c.overlaps(clock.span) })
		if hasClock = i >= 0; hasClock {
			clock = clocks[i]
		}
	}
	switch {
	case hasClock:
		r.take(clock.span)
		if day.iso && clock.digits && clock.half == "" {
			clock.half = "24" // "2026-10-05 10:00"
		}
		r.halfOfDay(&clock)
		if clock.end > 0 { // "내일 오전 9시~10시 회의": from when until when is worth knowing
			r.keep = span{clock.from, clock.end}
			for _, u := range r.used {
				if u.from < clock.from && strings.Trim(r.low[u.to:clock.from], " ") == "" && r.halfOf(r.input[u.from:u.to]) != "" {
					r.keep.from = u.from
				}
			}
		}
	case !ahead.IsZero():
		return r.done([]time.Time{ahead.Truncate(time.Minute)}, Minute), nil
	case r.rep != nil && r.rep.Kind == RepeatHours && r.rep.Every < 24 && day.IsZero(): // "2시간마다": the first is in 2 hours
		return r.done([]time.Time{r.now.Add(time.Duration(r.rep.Every) * time.Hour).Truncate(time.Minute)}, Minute), nil
	default:
		var ok bool
		if clock, ok = r.partOfDay(day, opt); !ok {
			return When{}, r.whichDay(nil)
		}
		if clock.precision == DayOnly {
			for _, o := range odd { // "내일 25시": not the default time
				if slices.ContainsFunc(r.used, func(u span) bool { return r.beside(o, u) }) {
					return When{}, ErrNoTime
				}
			}
		}
		if opt.at != nil {
			if c, ok := opt.at.within(clock); ok {
				clock = c
				r.matched = append(r.matched, c.said)
			}
		}
	}
	if day.IsZero() && r.rep == nil {
		if err := r.whichDay(&clock.span); err != ErrNoTime {
			return When{}, err
		}
	}
	if clock.precision != DayOnly {
		r.earlier(&clock)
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

// earlier reads how long before the time said to remind: "3시 회의 10분 전에 알려줘".
func (r *reading) earlier(c *clockRead) {
	for m := range r.find(r.w.Before...) {
		if a, ok := r.amount(m); ok && a.months == 0 && a.days == 0 {
			r.take(m.span)
			c.less += int(a.exact / time.Minute)
			return
		}
	}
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
	out.Rest = rest(r.input, slices.DeleteFunc(slices.Clone(r.used), r.keep.overlaps), r.w.Fillers)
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

// clocks finds the clock times in what is not read yet, in the order of the text, and leaves them unread. Where two
// patterns fit the same words the first of them counts. odd is what is written like a clock time and cannot be one
// ("25:00").
func (r *reading) clocks() (clocks []clockRead, odd []span) {
	t := text{low: r.low}
	for more := true; more; { // again without those found: a pattern may need what stands around it, as in "9:00-18:00"
		more = false
		for m := range t.find(append(slices.Clone(r.w.Hours), clockTime)...) {
			if c, ok := r.clock(m); ok {
				t.take(m.span)
				clocks, more = append(clocks, c), true
			} else if !slices.Contains(odd, m.span) && strings.ContainsFunc(r.low[m.from:m.to], func(c rune) bool { return c == ':' || c >= 0x80 }) {
				odd = append(odd, m.span) // "at 30 Main Street" is not even that
			}
		}
	}
	odd = slices.DeleteFunc(odd, func(o span) bool {
		return slices.ContainsFunc(clocks, func(c clockRead) bool { return c.overlaps(o) })
	})
	slices.SortFunc(clocks, func(a, b clockRead) int { return a.from - b.from })
	// a stretch of time counts from its beginning: "9시부터 10시까지 회의", "9~10시", "3-4pm"
	const bare = `(?:^|[^\d:/.\-])(\d{1,2})\b\s*(?:`
	begins, joins := re(bare+strings.Join(quoted(r.rangeWords()), "|")+`)\s*$`), re(bare+strings.Join(quoted(r.w.Join), "|")+`)\s*$`)
	for i := len(clocks) - 1; i >= 0; i-- {
		c := &clocks[i]
		if i > 0 {
			from := &clocks[i-1]
			between := r.low[from.to:max(c.from, from.to)]
			joined := r.joined(between, nil) && r.hasWord(between, r.w.Join)
			if joined {
				from.end = max(c.to, c.end) // "내일 9시와 17시에 약": the reminder is for the first, and says both
			}
			if r.stretch(between) || joined && r.framed(from.from, c.to) {
				from.end = max(c.to, c.end)
				last, _ := utf8.DecodeLastRuneInString(r.low[:c.to])
				switch {
				case from.half != "":
				case c.hour > 12:
					from.half = "24" // "9시~18시"
				case from.hour <= c.hour && latin(last): // "entre las 9 y las 10 de la mañana"
					from.half = c.half
				}
				clocks = slices.Delete(clocks, i, i+1)
				continue
			}
		}
		g := begins.FindStringSubmatchIndex(r.low[:c.from])
		if g == nil && len(r.w.Join) > 0 { // "between 9 and 10am"
			if g = joins.FindStringSubmatchIndex(r.low[:c.from]); g != nil && !r.framed(g[2], c.to) {
				g = nil
			}
		}
		if g == nil || i > 0 && g[2] < clocks[i-1].to {
			continue
		}
		if h, _ := strconv.Atoi(r.low[g[2]:g[3]]); h <= 24 {
			switch {
			case h > c.hour:
				c.half = "" // "11-1pm"
			case c.hour > 12:
				c.half = "24" // "9~18시"
			}
			c.from, c.hour, c.minute, c.less, c.end = g[2], h, 0, 0, c.to
		}
	}
	return clocks, odd
}

// stretch reports whether the words between two clock times make them a beginning and an end: "~", "부터 오후".
func (r *reading) stretch(between string) bool {
	between = strings.Trim(between, " "+blank)
	return slices.ContainsFunc(r.rangeWords(), func(w string) bool {
		rest, ok := strings.CutPrefix(between, w)
		return ok && r.small(rest, r.halves()) == ""
	})
}

// framed reports whether the words around two clock times make them a beginning and an end: "between 9 and 10", "9시와
// 10시 사이".
func (r *reading) framed(from, to int) bool {
	before, after := strings.TrimRight(r.low[:from], " "), strings.TrimLeft(r.low[to:], " ")
	return slices.ContainsFunc(r.w.Between, func(w string) bool {
		return strings.HasSuffix(before, w) && boundary(before, len(before)-len(w), len(before), w) || strings.HasPrefix(after, w) && boundary(after, 0, len(w), w)
	})
}

// separators are the signs between the parts of a list.
const separators = ",、，·・/&+;"

// joined reports whether nothing stands between two clock times but what makes them a list ("9시와 17시", "9am, 5pm"), and
// more.
func (r *reading) joined(between string, more []string) bool {
	if r.hasWord(between, r.w.Ask) {
		return false // "call at 9 and remind me at 8:45"
	}
	between = strings.Map(func(c rune) rune {
		if strings.ContainsRune(separators, c) {
			return ' '
		}
		return c
	}, between)
	return r.small(between, slices.Concat(r.halves(), r.w.Join, more)) == ""
}

// hasWord reports whether one of the words is in s.
func (r *reading) hasWord(s string, words []string) bool {
	for range (&text{low: s}).words(words) {
		return true
	}
	return false
}

// severalTimes reports whether a repetition has more than one time of day: "매일 7시, 19시", "매일 9, 17시", "매주 월요일 9시,
// 수요일 5시".
func (r *reading) severalTimes(clocks []clockRead) bool {
	var days []string
	for d := range 7 {
		days = slices.Concat(days, r.w.Weekdays[d], r.w.WeekdayShort[d])
	}
	alone := re(`(?:^|[^\d:/.\-])(\d{1,2})\s*(?:[` + separators + `]|` + strings.Join(append(quoted(r.w.Join), `\x00`), "|") + `)([^\d]*)$`)
	for i, c := range clocks {
		before := 0
		if i > 0 {
			before = min(max(clocks[i-1].to, clocks[i-1].end), c.from)
			between := r.low[before:c.from]
			listed := strings.ContainsAny(between, separators) || r.hasWord(between, r.w.Join)
			if r.joined(between, nil) || listed && r.joined(between, days) {
				return true
			}
		}
		g := alone.FindStringSubmatchIndex(r.low[:c.from]) // "매일 9, 17시"
		if g == nil || g[2] < before || r.small(r.low[g[4]:g[5]], r.halves()) != "" {
			continue
		}
		if r.rule.to <= g[2] {
			before = max(before, r.rule.to)
		}
		if r.small(r.low[before:g[2]], r.halves()) == "" {
			return true
		}
	}
	return false
}

func quoted(words []string) []string {
	out := make([]string, 0, len(words))
	for _, w := range words {
		out = append(out, regexp.QuoteMeta(w))
	}
	return out
}

// around reports whether one of the patterns fits the words right before a place ("…$") or right after it ("^…"). When
// what follows them is a word of asking they describe nothing: "매일 울리는 알림".
func (r *reading) around(at span, patterns []string) bool {
	return slices.ContainsFunc(patterns, func(p string) bool {
		low, e := r.low[:at.from], re(p)
		if strings.HasPrefix(p, "^") {
			low = r.low[at.to:]
		}
		if e == nil {
			return false
		}
		g := e.FindStringSubmatchIndex(low)
		if g == nil {
			return false
		}
		i := 2 * e.SubexpIndex("post")
		return i < 0 || g[i] < 0 || !slices.ContainsFunc(r.w.Ask, func(w string) bool { return strings.HasPrefix(low[g[i]:], w) })
	})
}

// rangeWords are the words between the beginning and the end of a stretch of days or hours.
func (r *reading) rangeWords() []string {
	return append(slices.Clone(r.w.WeekdayRange), "~", "〜", "～", "-", "–")
}

// clock reads one match of a clock pattern.
func (r *reading) clock(m match) (clockRead, bool) {
	h, ok := r.number(m.g["h"])
	if !ok || m.g["h"] == "" || h != math.Trunc(h) || h > 24 {
		return clockRead{}, false
	}
	c := clockRead{span: m.span, hour: int(h), digits: strings.Contains(r.low[m.from:m.to], ":"), precision: Minute}
	if minutes := cmp.Or(m.g["m"], m.g["m2"]); minutes != "" {
		n, ok := r.number(minutes)
		if !ok || n > 59 {
			return clockRead{}, false
		}
		c.minute = int(n)
	}
	if m.g["half"] != "" {
		c.minute = 30
	}
	if m.g["before"] != "" {
		c.less, c.minute = c.minute, 0
	}
	if c.half = r.halfOf(m.g["ampm"]); c.half == "" && len(m.g["h"]) == 2 && m.g["h"][0] == '0' {
		c.half = "24" // "07:30"
	}
	return c, true
}

// asked are the clock times beside the words of the request, when the text says several: "3시 회의 2시 50분에 알려줘",
// "remind me at 9 to call the 7 o'clock shop". One with a comma between counts less: "call at 9, remind me at 8:45".
func (r *reading) asked(clocks []clockRead) []clockRead {
	if len(clocks) < 2 {
		return nil
	}
	var near, apart []clockRead
	for _, c := range clocks {
		beside, comma := false, true
		for at := range r.words(r.w.Ask) {
			if r.beside(at, c.span) {
				beside, comma = true, comma && strings.ContainsAny(r.low[min(at.to, c.to):max(at.from, c.from)], separators+".")
			}
		}
		switch {
		case beside && !comma:
			near = append(near, c)
		case beside:
			apart = append(apart, c)
		}
	}
	if len(near) > 0 {
		return near
	}
	return apart
}

// nearest is the clock time that is closest to a day or to words already read, else the first one in the text.
func (r *reading) nearest(clocks []clockRead, said []dayRead) (clockRead, bool) {
	if len(clocks) == 0 {
		return clockRead{}, false
	}
	best := slices.MinFunc(clocks, func(a, b clockRead) int {
		gap := func(c clockRead) int {
			near := math.MaxInt
			for _, d := range said {
				near = min(near, d.gap(c.span))
			}
			for _, u := range r.used {
				near = min(near, u.gap(c.span))
			}
			return near
		}
		return cmp.Compare(gap(a), gap(b))
	})
	if i := slices.IndexFunc(clocks, func(c clockRead) bool { return c.from < best.from && c.end >= best.to }); i >= 0 {
		best = clocks[i] // the first of a list
	}
	return best, true
}

// beside reports whether nothing lies between the two places but spaces, words already read and small words.
func (r *reading) beside(a, b span) bool {
	if b.from < a.from {
		a, b = b, a
	}
	return a.to >= b.from || r.small(r.low[a.to:b.from], nil) == ""
}

// small cuts off what is no word of its own at the start of s: spaces, words already read, fillers, particles, and more.
func (r *reading) small(s string, more []string) string {
	words := slices.Concat(r.w.Fillers, r.w.Particles, more)
	for {
		s = strings.TrimLeft(s, " ,、，()"+blank)
		cut := 0
		for _, w := range words {
			if w = strings.ToLower(w); len(w) > cut && strings.HasPrefix(s, w) && boundary(s, 0, len(w), w) {
				cut = len(w)
			}
		}
		if cut == 0 {
			return s
		}
		s = s[cut:]
	}
}

// whichDay is ErrWhichDay when the text says a week, a month or a year for its time of day, and not which day of it
// ("다음 주 9시 회의"). Behind the time it does so only at the end of the text: "9시에 다음 주 식단 짜기" is about the menu.
func (r *reading) whichDay(clock *span) error {
	for _, words := range []map[string]int{r.w.Weeks, r.w.MonthsAhead, r.w.YearsAhead} {
		for at, w := range r.words(slices.Collect(maps.Keys(words))) {
			over := words[w] < 0 // "지난주 9시 회의"
			if over && clock == nil {
				continue
			}
			ask := false // "9시 회의 다음 주에 알려줘"
			for w := range r.words(r.w.Ask) {
				ask = ask || r.beside(at, w)
			}
			if clock == nil || ask || at.from < clock.from && r.beside(at, *clock) ||
				at.from > clock.from && strings.Trim(r.low[clock.to:at.from], " "+blank) == "" && r.small(r.low[at.to:], nil) == "" {
				r.known = append(r.known, at)
				if over {
					return ErrPast
				}
				return ErrWhichDay
			}
		}
	}
	return ErrNoTime
}

// halfOfDay looks for the half of the day of a clock time that did not say it: a word right beside the words read
// ("오후 3시", "3 in the afternoon"), or the one that came with the day.
func (r *reading) halfOfDay(c *clockRead) {
	if c.half == "" {
		r.findHalf(c)
	}
	// said once more it goes with the time: "tomorrow morning at 6:45am", "내일 아침 오전 9시"
	for at, w := range r.words(r.halves()) {
		before := strings.TrimRight(r.low[:at.from], " ")
		if at.to <= c.from && r.small(r.low[at.to:c.from], nil) == "" && (before == "" || strings.HasSuffix(before, blank)) &&
			(clockRead{hour: c.hours()[0] % 24}).in(r.halfOf(w)) {
			r.cut(at)
		}
	}
}

func (r *reading) findHalf(c *clockRead) {
	best, near, spaced := span{}, 99, true
	others, _ := r.clocks()
	for at, w := range r.words(r.halves()) {
		if slices.ContainsFunc(others, func(o clockRead) bool { return o.overlaps(at) }) {
			continue // "今晩9時 朝7時開店のパン屋に電話"
		}
		first, _ := utf8.DecodeRuneInString(w)
		for _, u := range r.used {
			gap := at.gap(u)
			between := r.low[min(at.to, u.to):max(at.from, u.from)]
			switch {
			case gap > 4 || latin(first) && gap > 3:
				continue
			case latin(first) || strings.Trim(between, " "+blank) == "":
			case at.from > u.from || r.small(between, nil) != "": // "夜の9時", "朝、9時", not "7시에 저녁 약속"
				continue
			}
			if !latin(first) && at.from > c.from {
				gap += 10 // "밤 10시 점심 도시락 싸기"
			}
			if gap < near {
				best, near, spaced, c.half = at, gap, latin(first), r.halfOf(w)
			}
		}
	}
	switch {
	case c.half == "":
		c.half = r.half
	case spaced || best.from < c.from || r.small(r.low[best.to:], nil) == "":
		r.cut(best)
	default: // languages without spaces, and Korean, say it before the clock: "7시 저녁 약속" is about a dinner
		if after := r.low[best.to:]; r.particle(after) {
			r.take(best)
		} else {
			r.known = append(r.known, best)
		}
	}
}

// cut takes a word for a part of the day out of the text, unless it is the beginning of another word: "내일 저녁밥 사기" is
// in the evening, and about 저녁밥.
func (r *reading) cut(at span) {
	next, _ := utf8.DecodeRuneInString(r.low[at.to:])
	last, _ := utf8.DecodeLastRuneInString(r.low[:at.to])
	short := utf8.RuneCountInString(r.low[at.from:at.to]) == 1                                    // 晚饭
	begins := !short && unicode.Is(unicode.Katakana, next) && !unicode.Is(unicode.Katakana, last) // 夕方クリーニング
	if (short || len(r.w.Particles) > 0) && unicode.IsLetter(next) && !begins && !r.particle(r.low[at.to:]) {
		r.known = append(r.known, at)
		return
	}
	r.take(at)
}

// particle reports whether a word ends with one of the particles at the start of s.
func (r *reading) particle(s string) bool {
	return slices.ContainsFunc(r.w.Particles, func(p string) bool {
		rest, ok := strings.CutPrefix(s, p)
		last, _ := utf8.DecodeLastRuneInString(p)
		next, _ := utf8.DecodeRuneInString(rest)
		return ok && !sameScript(last, next)
	})
}

// sameScript reports whether two letters are of one script without word boundaries: where they meet no word has to end.
func sameScript(a, b rune) bool {
	return slices.ContainsFunc([]*unicode.RangeTable{unicode.Hangul, unicode.Han, unicode.Hiragana, unicode.Katakana}, func(t *unicode.RangeTable) bool {
		return unicode.Is(t, a) && unicode.Is(t, b)
	})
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
			if c, ok := read(r.w.DayParts[w], DayPart); ok && c.in(r.half) {
				for whole := range r.words(r.halves()) { // "in the morning"
					if whole.from <= at.from && at.to <= whole.to {
						at = whole
						break
					}
				}
				c.span = at
				r.cut(at)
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

// within is the time of day found in what to remind, for a text that says the default time or a part of the day. It
// counts when it lies in that part: "9시 회의" for "내일 아침", not "3시 회의".
func (c clockRead) within(said clockRead) (clockRead, bool) {
	if said.precision == DayOnly {
		return c, true
	}
	var from, to int
	half := "pm"
	switch h := said.hour; {
	case c.precision != Minute || said.precision != DayPart || h == 0 || h == 12: // noon and midnight are clock times
		return c, false
	case h < 8:
		from, to, half = 0, 7, "dawn"
	case h < 12:
		from, to, half = 5, 11, "am"
	case h < 17:
		from, to = 12, 18
	case h < 20:
		from, to = 16, 22
	default:
		from, to, half = 18, 27, "night"
	}
	c.half = cmp.Or(c.half, half)
	if c.hour = c.hours()[0]; c.hour < from || c.hour > to {
		return c, false
	}
	c.half = "24"
	return c, true
}

// in reports whether the time is in that half of the day: "tonight lunch prep" is not about noon.
func (c clockRead) in(half string) bool {
	switch half {
	case "am":
		return c.hour < 12
	case "dawn":
		return c.hour < 7
	case "noon", "pm":
		return c.hour > 10
	case "night":
		return c.hour > 16 || c.hour < 5
	}
	return true
}

// hours are the hours of the day the words may mean: "3시" is 03:00 or 15:00. From 24 on they are the next day's:
// midnight and the small hours belong to the night before them ("밤 1시").
func (c clockRead) hours() []int {
	h := c.hour
	switch {
	case c.half == "night" && h == 0:
		return []int{24}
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
		return wallClock(d.Year(), d.Month(), d.Day(), h, c.minute-c.less, r.loc)
	}
	var out []time.Time
	for _, h := range c.hours() {
		var t time.Time
		if day.IsZero() {
			for d := r.now.AddDate(0, 0, -1); !t.After(r.now); d = d.AddDate(0, 0, 1) { // hours from 24 on are the next day's
				t = at(d, h)
			}
		} else if t = at(day.Time, h); !t.After(r.now) {
			switch today := day.Time.Equal(midnight(r.now)); {
			// "오늘 새벽 4시", "tonight at 2:30am", "오늘 자정": the coming one
			case today && (c.half == "dawn" || r.half == "night" && h < 6 || c.precision == DayPart && h == 0):
				t = at(day.Time, h+24)
			case day.next != nil && (r.rep == nil || r.rep.open()): // a weekday, a day of the month: the next one
				t = at(day.next(), h)
			}
		}
		if r.rep != nil {
			for d := r.now.AddDate(0, 0, -1); !t.After(r.now); d = d.AddDate(0, 0, 1) { // it began on that day; the first to come counts
				t = at(d, h)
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
	const signs = ",.!?~、，。！？"
	norm := func(w string) string { return strings.ToLower(strings.Trim(w, signs)) }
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
	return strings.Join(strings.Fields(strings.Trim(strings.Join(kept, " "), " "+signs)), " ")
}
