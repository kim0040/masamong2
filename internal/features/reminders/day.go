package reminders

import (
	"cmp"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// dayRead is a day as it was said; its time is that day's midnight, zero when no day was said.
type dayRead struct {
	span
	time.Time
	next func() time.Time // the day meant when the time on it has passed ("월요일" on a Monday evening); nil when that is an error
	word string           // the word of a relative day
	also span             // words elsewhere that belong to it ("다음 달 … 5일")
	err  error
}

// day reads the day. A text may name several ("월요일 회의 자료 내일 3시에 보내기"): the one beside the clock time is
// meant, and without a clock time the most exact one.
func (r *reading) day(ahead time.Time, clock clockRead, hasClock bool) (dayRead, error) {
	if !ahead.IsZero() {
		return dayRead{Time: midnight(ahead)}, nil
	}
	said := r.days(clock, hasClock)
	if r.rep != nil {
		said = r.lastDay(said)
	}
	if len(said) == 0 {
		if r.rep != nil {
			for at := range r.words(r.w.NextWeek) { // "다음주부터 매일": from its Monday on
				r.take(at)
				return dayRead{Time: weekdayIn(r.now, time.Monday, 1)}, nil
			}
		}
		return dayRead{}, nil
	}
	best := said[0]
	if hasClock {
		for _, d := range said[1:] {
			if d.gap(clock.span) < best.gap(clock.span) {
				best = d
			}
		}
	}
	if best.err != nil {
		return dayRead{}, best.err
	}
	low := r.low
	r.take(best.span)
	if best.also.to > 0 {
		r.take(best.also)
	}
	for _, d := range said { // the same day said twice: "내일 화요일", "금요일(10/2)"
		if d.err != nil || !d.Equal(best.Time) || strings.Contains(r.low[d.from:d.to], blank) {
			continue
		}
		between := low[min(d.to, best.to):max(d.from, best.from)]
		if strings.Trim(between, " ,.()") == "" {
			r.take(d.span)
		}
	}
	if r.half == "" && best.word != "" {
		r.half, r.part = r.w.DayHalves[best.word], best.word
	}
	return best, nil
}

// days are all the days the text names, the most exact form first.
func (r *reading) days(clock clockRead, hasClock bool) []dayRead {
	var out []dayRead
	add := func(d dayRead) {
		if !slices.ContainsFunc(out, func(o dayRead) bool { return o.gap(d.span) == 0 && o.from < d.to && d.from < o.to }) {
			out = append(out, d)
		}
	}
	number := func(s string) int { n, _ := strconv.Atoi(s); return n }
	today := midnight(r.now)
	date := func(m match, y, mo, d int, also ...span) {
		v := time.Date(y, time.Month(mo), d, 0, 0, 0, 0, r.loc)
		read := dayRead{span: m.span, Time: v}
		if len(also) > 0 {
			read.also = also[0]
		}
		if mo < 1 || mo > 12 || v.Day() != d {
			read.err = ErrInvalidDate
		}
		add(read)
	}
	// a date without a year: the next one there is
	yearly := func(m match, mo, d int) {
		y := r.now.Year()
		if year, ok := r.ahead(r.w.YearsAhead); ok {
			date(m, y+year.n, mo, d, year.span)
			return
		}
		if v := time.Date(y, time.Month(mo), d, 0, 0, 0, 0, r.loc); v.Before(today) {
			y++
		}
		date(m, y, mo, d)
	}
	for m := range r.find(isoDate) {
		date(m, number(m.g["y"]), number(m.g["mo"]), number(m.g["d"]))
	}
	for m := range r.find(r.w.Dates...) {
		mo := number(m.g["mo"])
		if name := m.g["mon"]; name != "" {
			mo = monthOf(name, r.w.Months)
		}
		switch {
		case mo == 0: // "room 5" is no date
		case m.g["y"] != "":
			date(m, number(m.g["y"]), mo, number(m.g["d"]))
		default:
			yearly(m, mo, number(m.g["d"]))
		}
	}
	for m := range r.find(slashDate) {
		yearly(m, number(m.g["mo"]), number(m.g["d"]))
	}

	weekday := func(at span, wd time.Weekday) {
		if from, n, ok := r.weekBefore(at.from); ok { // "next wednesday", "이번주 금요일"
			add(dayRead{span: span{from, at.to}, Time: weekdayIn(r.now, wd, n)})
			return
		}
		for after, w := range r.words(slices.Collect(maps.Keys(r.w.WeekAfter))) { // "friday next week"
			if after.from >= at.to && strings.TrimSpace(r.low[at.to:after.from]) == "" {
				add(dayRead{span: span{at.from, after.to}, Time: weekdayIn(r.now, wd, r.w.WeekAfter[w])})
				return
			}
		}
		v := today.AddDate(0, 0, (int(wd)-int(r.now.Weekday())+7)%7)
		add(dayRead{span: at, Time: v, next: func() time.Time { return v.AddDate(0, 0, 7) }})
	}
	var weekdays []dayRead
	for wd := range 7 {
		for at := range r.words(r.w.Weekdays[wd]) {
			weekdays = append(weekdays, dayRead{span: at, word: strconv.Itoa(wd)})
		}
		if !hasClock {
			continue
		}
		for at, w := range r.words(r.w.WeekdayShort[wd]) { // "fri 9am": only right beside the time
			if first, _ := utf8.DecodeRuneInString(w); latin(first) && at.gap(clock.span) <= 2 {
				weekdays = append(weekdays, dayRead{span: at, word: strconv.Itoa(wd)})
			}
		}
	}
	slices.SortStableFunc(weekdays, func(a, b dayRead) int { return cmp.Or(a.from-b.from, b.to-a.to) })
	for _, d := range weekdays {
		weekday(d.span, time.Weekday(number(d.word)))
	}
	for at := range r.words(r.w.Weekend) {
		if r.now.Weekday() == time.Sunday {
			if _, n, ok := r.weekBefore(at.from); !ok || n == 0 { // it is the weekend already
				add(dayRead{span: at, Time: today, next: func() time.Time { return today.AddDate(0, 0, 6) }})
				continue
			}
		}
		weekday(at, time.Saturday)
	}

	for at, w := range r.words(slices.Collect(maps.Keys(r.w.RelativeDays))) {
		if !r.inPhrase(at) {
			add(dayRead{span: at, Time: today.AddDate(0, 0, r.w.RelativeDays[w]), word: w})
		}
	}

	monthly := func(m match, d int) {
		first := time.Date(r.now.Year(), r.now.Month(), 1, 0, 0, 0, 0, r.loc)
		if month, ok := r.ahead(r.w.MonthsAhead); ok {
			add(dayRead{span: m.span, Time: dayInMonth(first.AddDate(0, month.n, 0), d), also: month.span})
			return
		}
		v, next := dayInMonth(first, d), dayInMonth(first.AddDate(0, 1, 0), d)
		if v.Before(today) {
			v = next
		}
		add(dayRead{span: m.span, Time: v, next: func() time.Time { return next }})
	}
	for m := range r.find(r.w.DayOfMonth...) {
		if d := number(m.g["d"]); d < 1 || d > 31 {
			add(dayRead{span: m.span, err: ErrInvalidDate})
		} else {
			monthly(m, d)
		}
	}
	for m := range r.find(r.w.MonthEnd...) {
		monthly(m, 31)
	}
	return out
}

// lastDay takes out the day a repetition goes on until ("12월 31일까지", "until friday").
func (r *reading) lastDay(said []dayRead) []dayRead {
	for i, d := range said {
		if d.err != nil {
			continue
		}
		at := d.span
		if from, _, ok := r.wordBefore(d.from, slices.Values(r.w.UntilBefore)); ok {
			at.from = from
		}
		after := strings.TrimLeft(r.low[d.to:], " ")
		for _, w := range r.w.UntilAfter {
			if strings.HasPrefix(after, w) {
				at.to = len(r.low) - len(after) + len(w)
			}
		}
		if at == d.span {
			continue
		}
		r.rep.Until = d.Time
		r.take(at)
		return slices.DeleteFunc(slices.Delete(slices.Clone(said), i, i+1), func(o dayRead) bool { return o.from < at.to && at.from < o.to })
	}
	return said
}

type counted struct {
	span
	n int
}

// ahead finds a word that says how many months or years ahead ("다음 달", "next year").
func (r *reading) ahead(words map[string]int) (counted, bool) {
	for at, w := range r.words(slices.Collect(maps.Keys(words))) {
		return counted{at, words[w]}, true
	}
	return counted{}, false
}

// weekBefore finds the week a weekday at the position is in ("다음주 수요일", "来週の水曜日"): where its words start
// and how many weeks ahead it is.
func (r *reading) weekBefore(at int) (int, int, bool) {
	weeks := maps.Clone(r.w.WeeksAhead)
	if weeks == nil {
		weeks = map[string]int{}
	}
	for _, w := range r.w.ThisWeek {
		weeks[w] = 0
	}
	for _, w := range r.w.NextWeek {
		weeks[w] = 1
	}
	from, w, ok := r.wordBefore(at, maps.Keys(weeks))
	return from, weeks[w], ok
}

// wordBefore finds one of words right before the position and returns where it starts. A space, or one filler such as
// the Japanese particle in "来週の水曜日", may sit between.
func (r *reading) wordBefore(at int, words func(func(string) bool)) (int, string, bool) {
	before := strings.TrimRight(r.low[:at], " ")
	ends := []string{before}
	whole := func(end, w string) bool {
		return w != "" && strings.HasSuffix(end, w) && boundary(r.low, len(end)-len(w), len(end), w)
	}
	for _, f := range r.w.Fillers {
		if f = strings.ToLower(f); whole(before, f) {
			ends = append(ends, strings.TrimRight(before[:len(before)-len(f)], " "))
		}
	}
	sorted := slices.SortedFunc(words, func(a, b string) int { return cmp.Or(len(b)-len(a), strings.Compare(a, b)) })
	for _, end := range ends {
		for _, w := range sorted {
			if whole(end, strings.ToLower(w)) {
				return len(end) - len(w), w, true
			}
		}
	}
	return 0, "", false
}

// inPhrase reports whether a word is only part of a phrase for the half of the day ("mañana" in "de la mañana").
func (r *reading) inPhrase(at span) bool {
	for _, p := range r.halves() {
		if !strings.Contains(p, " ") {
			continue
		}
		for o := range r.words([]string{p}) {
			if o.from <= at.from && at.to <= o.to {
				return true
			}
		}
	}
	return false
}

func monthOf(name string, months [12][]string) int {
	for i, ws := range months {
		if slices.ContainsFunc(ws, func(w string) bool { return strings.EqualFold(w, name) }) {
			return i + 1
		}
	}
	return 0
}

// weekdayIn is the date of wd in the week n weeks from now's (weeks start on Monday).
func weekdayIn(now time.Time, wd time.Weekday, n int) time.Time {
	return midnight(now).AddDate(0, 0, (int(wd)+6)%7-(int(now.Weekday())+6)%7+7*n)
}

// dayInMonth clamps a day-of-month request to the last day of a shorter month.
func dayInMonth(first time.Time, day int) time.Time {
	return time.Date(first.Year(), first.Month(), min(day, daysInMonth(first)), 0, 0, 0, 0, first.Location())
}
