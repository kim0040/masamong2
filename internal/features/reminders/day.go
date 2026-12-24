package reminders

import (
	"cmp"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// dayRead is a day as it was said; its time is that day's midnight, zero when no day was said.
type dayRead struct {
	span
	time.Time
	next func() time.Time // the day meant when the time on it has passed ("월요일" on a Monday evening); nil when that is an error
	kind dayKind
	word string // the word of a relative day
	also []span // words elsewhere that belong to it ("다음 달 … 5일")
	iso  bool   // written as 2026-10-05
	nth  bool   // a weekday with a word for which one of the month ("마지막 금요일")
	dom  int    // the day of the month as it was said: the 31st also where the month has 30 days
	err  error
}

type dayKind int

const (
	relativeDay dayKind = iota
	weekDay
	calendarDay // a date or a day of the month
)

// day takes the day. A text may name several ("월요일 회의 자료 내일 3시에 보내기"): the one beside the clock time is meant.
func (r *reading) day(ahead time.Time, said []dayRead, clock clockRead, hasClock bool) (dayRead, error) {
	if !ahead.IsZero() {
		return dayRead{Time: midnight(ahead)}, nil
	}
	if len(said) == 0 {
		return dayRead{}, nil
	}
	best := r.meant(said)
	if hasClock {
		best = said[0]
		for _, d := range said[1:] {
			if d.gap(clock.span) < best.gap(clock.span) {
				best = d
			}
		}
	}
	if best.err != nil {
		r.known = append(r.known, best.span, clock.span)
		return dayRead{}, best.err
	}
	low := r.low
	r.takeDay(best)
	for _, d := range said { // the same day said twice: "내일 화요일", "금요일(10/2)"
		if d.err != nil || !d.Equal(best.Time) || strings.Contains(r.low[d.from:d.to], blank) {
			continue
		}
		between := low[min(d.to, best.to):max(d.from, best.from)]
		if strings.Trim(between, " ,.()、，（）") == "" {
			r.takeDay(d)
		}
	}
	if r.half == "" && best.word != "" {
		r.half, r.part = r.w.DayHalves[best.word], best.word
	}
	return best, nil
}

// meant is the day a text without a clock time is about: the one with a part of the day ("내일 아침 금요일 회의 자료 준비"),
// else a day counted from now ("send the monday report tomorrow"), else the most exact one. One that only describes
// something ("내일의 회의"), ends a stretch ("금요일부터 일요일까지 저녁") or is over comes last, and "today" alone says
// little: "오늘 말한 금요일 약속".
func (r *reading) meant(said []dayRead) dayRead {
	today := midnight(r.now)
	rank := func(d dayRead) int {
		ends := func(o dayRead) bool { return o.to <= d.from && r.stretch(r.low[o.to:d.from]) }
		switch {
		case d.err != nil || d.Before(today):
			return 4
		case slices.ContainsFunc(said, ends) || r.around(d.span, r.w.HourOf) && !r.partAfter(d.to):
			return 3
		case r.partAfter(d.to) || r.w.DayHalves[d.word] != "":
			return 0
		case d.kind == relativeDay && d.After(today):
			return 1
		}
		return 2
	}
	return slices.MinFunc(said, func(a, b dayRead) int { return cmp.Compare(rank(a), rank(b)) })
}

// partAfter reports whether a word for a part of the day follows: "금요일 저녁", "fri night", "金曜の朝".
func (r *reading) partAfter(at int) bool {
	after := r.small(r.low[at:], nil)
	return slices.ContainsFunc(append(r.halves(), slices.Collect(maps.Keys(r.w.DayParts))...), func(w string) bool {
		_, day := r.w.RelativeDays[w] // "ver el mar mañana"
		return !day && strings.HasPrefix(after, w) && boundary(after, 0, len(w), w)
	})
}

func (r *reading) takeDay(d dayRead) {
	r.take(d.span)
	for _, s := range d.also {
		for s.from < s.to { // 下个月 of 下个月底 without its 月, which is taken
			if n := strings.Index(r.low[s.from:s.to], blank); n < 0 {
				r.take(s)
				break
			} else if n > 0 {
				r.take(span{s.from, s.from + n})
			}
			s.from += len(r.low[s.from:s.to]) - len(strings.TrimLeft(r.low[s.from:s.to], blank))
		}
	}
}

// days are all the days the text names, the most exact form first.
func (r *reading) days(clocks []clockRead) []dayRead {
	var out []dayRead
	add := func(d dayRead) {
		if !slices.ContainsFunc(out, func(o dayRead) bool { return o.overlaps(d.span) }) {
			out = append(out, d)
		}
	}
	number := func(s string) int { n, _ := strconv.Atoi(s); return n }
	today := midnight(r.now)
	date := func(m match, y, mo, d int, also ...span) {
		v := time.Date(y, time.Month(mo), d, 0, 0, 0, 0, r.loc)
		read := dayRead{span: m.span, Time: v, kind: calendarDay, also: also, dom: d}
		if mo < 1 || mo > 12 || v.Day() != d {
			read.err = ErrInvalidDate
		}
		add(read)
	}
	// a date without a year: the next one there is
	yearly := func(m match, mo, d int) {
		y := r.now.Year()
		if year, ok := r.ahead(r.w.YearsAhead, m.span); ok {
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
	var last []match // those with the year behind
	for m := range r.find(threeDate) {
		a, b, c := number(m.g["a"]), number(m.g["b"]), number(m.g["c"])
		switch y, ok := r.year(m.g["a"]); {
		case m.g["sep"] != m.g["sep2"]:
		case ok && (len(m.g["a"]) == 4 || b <= 12 && c <= 31):
			date(m, y, b, c)
		case len(m.g["a"]) <= 2 && (len(m.g["c"]) == 4 || a <= 12 || b <= 12):
			last = append(last, m)
		}
	}
	for i := range out {
		out[i].iso = true
	}
	for _, m := range last {
		if y, ok := r.year(m.g["c"]); ok {
			mo, d := r.monthAndDay(number(m.g["a"]), number(m.g["b"]), m.g["sep"] == ".")
			date(m, y, mo, d)
		}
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
		mo, d := r.monthAndDay(number(m.g["mo"]), number(m.g["d"]), false)
		yearly(m, mo, d)
	}

	weekday := func(at span, wd time.Weekday) {
		if d, ok := r.nthWeekday(at, wd); ok { // "이번 달 마지막 금요일", "the first monday of may"
			add(d)
			return
		}
		if from, n, ok := r.weekBefore(at.from); ok { // "next wednesday", "이번주 금요일"
			add(dayRead{span: span{from, at.to}, Time: weekdayIn(r.now, wd, n), kind: weekDay})
			return
		}
		for after, w := range r.words(slices.Collect(maps.Keys(r.w.WeekAfter))) { // "friday next week"
			if after.from >= at.to && strings.TrimSpace(r.low[at.to:after.from]) == "" {
				add(dayRead{span: span{at.from, after.to}, Time: weekdayIn(r.now, wd, r.w.WeekAfter[w]), kind: weekDay})
				return
			}
		}
		v := today.AddDate(0, 0, (int(wd)-int(r.now.Weekday())+7)%7)
		add(dayRead{span: at, Time: v, next: func() time.Time { return v.AddDate(0, 0, 7) }, kind: weekDay})
	}
	var weekdays []dayRead
	for wd := range 7 {
		for at := range r.words(r.w.Weekdays[wd]) {
			weekdays = append(weekdays, dayRead{span: at, word: strconv.Itoa(wd)})
		}
		for at, w := range r.words(r.w.WeekdayShort[wd]) { // "fri 9am", "fri night": only right beside a time
			beside := func(c clockRead) bool { return at.gap(c.span) <= 2 }
			if first, _ := utf8.DecodeRuneInString(w); latin(first) && (slices.ContainsFunc(clocks, beside) || r.partAfter(at.to)) {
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
		if r.inPhrase(at) {
			continue
		}
		d := dayRead{span: at, Time: today.AddDate(0, 0, r.w.RelativeDays[w]), word: w}
		for i, o := range out { // "어제 금요일": not the next one
			if d.Before(today) && o.kind == weekDay && strings.Trim(r.low[min(d.to, o.to):max(d.from, o.from)], " ,、，") == "" {
				out[i].err = ErrPast
			}
		}
		add(d)
	}

	monthly := func(m match, d int) {
		first := time.Date(r.now.Year(), r.now.Month(), 1, 0, 0, 0, 0, r.loc)
		if month, ok := r.ahead(r.w.MonthsAhead, m.span); ok {
			add(dayRead{span: m.span, Time: dayInMonth(first.AddDate(0, month.n, 0), d), kind: calendarDay, also: []span{month.span}, dom: d})
			return
		}
		v, next := dayInMonth(first, d), dayInMonth(first.AddDate(0, 1, 0), d)
		if v.Before(today) {
			v = next
		}
		add(dayRead{span: m.span, Time: v, next: func() time.Time { return next }, kind: calendarDay, dom: d})
	}
	for m := range r.find(r.w.DayOfMonth...) {
		if d := number(m.g["d"]); d < 1 || d > 31 {
			add(dayRead{span: m.span, kind: calendarDay, err: ErrInvalidDate})
		} else {
			monthly(m, d)
		}
	}
	for m := range r.find(r.w.MonthEnd...) {
		monthly(m, 31)
	}
	return out
}

// year reads the year of a date in numbers. One with two digits is this year or the next: 26.10.5, not version 2.3.1.
func (r *reading) year(s string) (int, bool) {
	n, _ := strconv.Atoi(s)
	switch now := r.now.Year(); {
	case len(s) == 4:
		return n, n >= 2000 && n < 2200
	case len(s) == 2 && (n == now%100 || n == (now+1)%100):
		return now - now%100 + n, true
	}
	return 0, false
}

// monthAndDay tells which of two numbers is the month: "5/10" is in October in Spanish, "5.10.2026" and "20/10" are
// everywhere.
func (r *reading) monthAndDay(a, b int, dayFirst bool) (month, day int) {
	if b <= 12 && (a > 12 || dayFirst || r.w.DayFirst) {
		return b, a
	}
	return a, b
}

// withoutOver leaves out the days that are over and only describe something, when the text says a clock time: "어제 회의록 9시에
// 정리". One said together with that time stays, and is refused.
func (r *reading) withoutOver(said []dayRead, clocks []clockRead) []dayRead {
	if len(clocks) == 0 {
		return said
	}
	return slices.DeleteFunc(said, func(d dayRead) bool {
		if d.err != nil && d.err != ErrPast || d.err == nil && !d.Before(midnight(r.now)) {
			return false
		}
		return !slices.ContainsFunc(clocks, func(c clockRead) bool {
			if d.to <= c.from {
				return r.small(r.low[d.to:c.from], r.halves()) == ""
			}
			return r.small(r.low[min(c.to, d.from):d.from], r.halves()) == "" && r.small(r.low[d.to:], nil) == ""
		})
	})
}

// valid are the days without those that are none.
func valid(said []dayRead) []dayRead {
	return slices.DeleteFunc(slices.Clone(said), func(d dayRead) bool { return d.err != nil })
}

// again reports whether a day or a clock time is said to come again and again in words no rule reads: "격월 9시". Better
// refused than reminded of once.
func (r *reading) again(said []dayRead, clocks []clockRead) bool {
	return slices.ContainsFunc(said, func(d dayRead) bool { return r.around(d.span, r.w.Again) }) ||
		slices.ContainsFunc(clocks, func(c clockRead) bool { return r.around(c.span, r.w.Again) })
}

// nthWeekday reads a weekday that is said as one of a month: "이번 달 마지막 금요일", "the first monday of may", "셋째 주
// 금요일". The month stands beside it. Without one, and with "of the month", it is this month's, or the next month's
// once that has passed.
func (r *reading) nthWeekday(at span, wd time.Weekday) (dayRead, bool) {
	from, w, alone := r.wordBefore(at.from, maps.Keys(r.w.Nth))
	n := r.w.Nth[w]
	if !alone {
		var ok bool
		if from, w, ok = r.wordBefore(at.from, maps.Keys(r.w.NthOf)); !ok {
			return dayRead{}, false
		}
		n = r.w.NthOf[w]
	}
	d := dayRead{span: span{from, at.to}, kind: weekDay, nth: true}
	today := midnight(r.now)
	first := time.Date(r.now.Year(), r.now.Month(), 1, 0, 0, 0, 0, r.loc)
	for month, w := range r.words(slices.Collect(maps.Keys(r.w.MonthsAhead))) {
		if r.beside(month, d.span) {
			d.Time, d.also = nthOfMonth(first.AddDate(0, r.w.MonthsAhead[w], 0), wd, n), []span{month}
			return d, true
		}
	}
	for m := range r.find(r.w.NthMonth...) {
		mo, _ := r.number(m.g["mo"])
		if name := m.g["mon"]; name != "" {
			mo = float64(monthOf(name, r.w.Months))
		}
		named := m.g["mo"] != "" || m.g["mon"] != ""
		if !r.beside(m.span, d.span) || named && (mo < 1 || mo > 12) {
			continue
		}
		d.also, alone = []span{m.span}, true
		if named {
			if d.Time = nthOfMonth(first.AddDate(0, int(mo)-int(first.Month()), 0), wd, n); d.Before(today) {
				d.Time = nthOfMonth(first.AddDate(1, int(mo)-int(first.Month()), 0), wd, n)
			}
			return d, true
		}
		break
	}
	if !alone {
		d.err = ErrPast
		return d, true
	}
	next := nthOfMonth(first.AddDate(0, 1, 0), wd, n)
	d.next = func() time.Time { return next }
	if d.Time = nthOfMonth(first, wd, n); d.Before(today) {
		d.Time = next
	}
	return d, true
}

// nthOfMonth is the nth such weekday of the month that begins at first, or its last one (-1).
func nthOfMonth(first time.Time, wd time.Weekday, n int) time.Time {
	if n < 0 {
		last := first.AddDate(0, 1, -1)
		return last.AddDate(0, 0, -((int(last.Weekday()) - int(wd) + 7) % 7))
	}
	return first.AddDate(0, 0, (int(wd)-int(first.Weekday())+7)%7+7*(n-1))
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
		d.span = at
		r.takeDay(d)
		return slices.DeleteFunc(slices.Delete(slices.Clone(said), i, i+1), func(o dayRead) bool { return o.from < at.to && at.from < o.to })
	}
	return said
}

// repeatDays picks the days a repetition may begin on: one said to be its beginning ("내일부터", "starting monday"), one
// that completes it ("한 달에 한 번 5일"), or one said together with its time of day. Any other day is part of what to
// remind ("매일 밤 11시 내일 준비물 챙기기"). once is true when it is the other way round, and the words of the repetition
// are part of what to remind on the day said ("내일 3시 매일 먹는 약 사기").
func (r *reading) repeatDays(said []dayRead, clocks []clockRead) (start []dayRead, once bool) {
	if r.rep.Kind == RepeatMonthly && r.rep.Day == 0 {
		for _, d := range said { // "매달 마지막 금요일": there is no rule for that
			if d.kind == weekDay && (d.nth || r.beside(d.span, r.rule)) {
				r.rep.Kind = RepeatOther
			}
		}
	}
	describes := len(said) > 0 && r.around(r.rule, r.w.RepeatOf) && // "내일 3시 매일 먹는 약 사기"
		!slices.ContainsFunc(said, func(d dayRead) bool { // not "el último viernes de cada mes"
			return d.to < r.rule.from && r.beside(d.span, r.rule) && strings.Trim(r.low[d.to:r.rule.from], " "+blank) != ""
		})
	if r.rep.Kind == RepeatOther && !describes { // it is refused, whatever its day
		return valid(said), false
	}
	for _, d := range said {
		if marks := r.beginning(d.span, clocks); len(marks) > 0 {
			d.also = append(slices.Clone(d.also), marks...)
			return []dayRead{d}, false
		}
	}
	if r.rep.Kind == RepeatOther {
		return nil, true
	}
	first := time.Date(r.now.Year(), r.now.Month(), 1, 0, 0, 0, 0, r.loc)
	for _, whole := range []struct { // "다음 주부터", "starting next month"
		words map[string]int
		start func(n int) time.Time
	}{
		{r.w.Weeks, func(n int) time.Time { return weekdayIn(r.now, time.Monday, n) }},
		{r.w.MonthsAhead, func(n int) time.Time { return first.AddDate(0, n, 0) }},
		{r.w.YearsAhead, func(n int) time.Time { return first.AddDate(n, 1-int(first.Month()), 0) }},
	} {
		for at, w := range r.words(slices.Collect(maps.Keys(whole.words))) {
			n := whole.words[w]
			d := dayRead{span: at, Time: whole.start(n), also: r.beginning(at, clocks)}
			switch {
			case len(d.also) > 0:
			case at.to <= r.rule.from && r.beside(at, r.rule): // "다음 주 월수금 7시": that week and no longer
				if n < 0 {
					d.err = ErrPast
				} else if r.rep.Until.IsZero() && r.rep.during == (amount{}) {
					r.rep.Until = whole.start(n+1).AddDate(0, 0, -1)
				}
			default:
				continue
			}
			return []dayRead{d}, false
		}
	}

	if describes {
		return nil, true
	}
	for _, d := range said {
		if r.rep.Kind == RepeatWeekly && len(r.rep.Weekdays) == 0 && d.kind == weekDay ||
			r.rep.Kind == RepeatMonthly && r.rep.Day == 0 && d.kind == calendarDay {
			start = append(start, d)
		}
	}
	if len(start) > 0 {
		if len(start) == 1 && r.rep.Kind == RepeatMonthly {
			r.rep.Day = start[0].dom
		}
		return start, false
	}
	near := func(a, b span) bool {
		if b.from < a.from {
			a, b = b, a
		}
		return a.to >= b.from || r.small(r.low[a.to:b.from], r.halves()) == ""
	}
	for _, d := range said {
		if d.err != nil {
			continue
		}
		before := d.to <= r.rule.from
		// the clock time said with this day, and whether the repetition has another one
		with, taken := span{}, false
		for _, c := range clocks {
			switch {
			case near(d.span, c.span) && (before || d.from < c.from):
				with = c.span
			case near(c.span, r.rule):
				taken = true
			}
		}
		beside := near(d.span, r.rule) || with.to > 0 && near(with, r.rule)
		// a day the rule leaves out is not where it begins
		other := len(r.rep.Weekdays) > 0 && !slices.Contains(r.rep.Weekdays, int(d.Weekday())) || r.rep.Day > 0 && r.rep.Day != d.Day()
		switch {
		case !other && before && near(d.span, r.rule): // "내일 매일 9시"
			return []dayRead{d}, false
		case taken || with.to == 0 && !(before && beside):
		case other || before && !beside && r.small(r.low[r.rule.to:], nil) != "": // "tomorrow at 3 buy every day cream"
			return nil, true
		default: // "내일 8시 매일 약 먹기", "tomorrow at 8 take pills every day"
			return []dayRead{d}, false
		}
	}
	return nil, false
}

// beginning finds the words around a day, a week or a month that say something begins then. Its time of day may stand
// between: "내일 아침 8시부터", "from 9am tomorrow".
func (r *reading) beginning(at span, clocks []clockRead) (marks []span) {
	t := text{low: r.low}
	for _, c := range clocks {
		t.take(c.span)
	}
	times := append(r.halves(), slices.Collect(maps.Keys(r.w.DayParts))...)
	for m := range t.words(r.w.FromBefore) {
		if m.to <= at.from && r.small(t.low[m.to:at.from], times) == "" {
			marks = append(marks, m)
			break
		}
	}
	for m, w := range t.words(r.w.FromAfter) {
		next, _ := utf8.DecodeRuneInString(t.low[m.to:])
		if utf8.RuneCountInString(w) == 1 && unicode.IsLetter(next) {
			continue // 起 in 起床
		}
		if m.from >= at.to && r.small(t.low[at.to:m.from], times) == "" {
			marks = append(marks, m)
			break
		}
	}
	return marks
}

type counted struct {
	span
	n int
}

// ahead finds a word that says how many months or years ahead of now a day is ("다음 달", "next year"). One that is over has
// to stand beside the day: "지난달 보고서 5일에 제출".
func (r *reading) ahead(words map[string]int, day span) (counted, bool) {
	for at, w := range r.words(slices.Collect(maps.Keys(words))) {
		if n := words[w]; n >= 0 || r.beside(at, day) {
			return counted{at, n}, true
		}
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
	maps.Copy(weeks, r.w.Weeks) // "the week after next on monday"
	from, w, ok := r.wordBefore(at, maps.Keys(weeks))
	if ok && weeks[w] < 0 && slices.ContainsFunc(r.halves(), func(h string) bool {
		return len(h) > len(w) && strings.HasSuffix(h, w) && strings.HasSuffix(r.low[:from+len(w)], h)
	}) {
		return 0, 0, false // 上 in 早上
	}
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
			if o.from <= at.from && at.to <= o.to && o != at {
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
