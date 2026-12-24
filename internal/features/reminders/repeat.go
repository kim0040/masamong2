package reminders

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// RepeatOther is a repetition there is no rule for ("30분마다", "격주로").
const RepeatOther = "other"

// Repeat is the repetition a text asks for ("매일", "every weekday", "매달 25일"). The time of day is the candidates'.
type Repeat struct {
	Kind     string    `json:"kind"`               // daily, weekly, monthly, hours or RepeatOther
	Weekdays []int     `json:"weekdays,omitempty"` // weekly, when the text says them (0 = Sunday)
	Day      int       `json:"day,omitempty"`      // monthly, when the text says it
	Every    int       `json:"every,omitempty"`    // hours
	Until    time.Time `json:"until,omitzero"`     // its last day, when the text says it
	during   amount
}

// repeatKinds are the kinds of lang.Time.Repeat in the order they are looked for. The groups of their patterns: n (hours),
// days (weekly), d (monthly), and am, noon, pm or night around the part of the day in "every morning".
//
// days is several weekdays with no "every" ("월수금 7시", "mon to fri 8am"): a repetition when a clock time is said too, or
// a part of the day after them ("화목 저녁"), else a stretch of days ("토요일부터 일요일까지 여행").
// several is a repetition with more than one time ("하루 세 번"), and there is no rule for it either.
var repeatKinds = []string{"several", "hours", "two_days", "weekdays", "weekends", "weekly", "days", "month_end", "monthly", "daily", "other"}

// repetition reads the words of a repetition, and how long it goes on when they say so.
func (r *reading) repetition() {
	for _, kind := range repeatKinds {
		for m := range r.find(r.w.Repeat[kind]...) {
			rep := &Repeat{Kind: kind}
			switch kind {
			case "several":
				rep.Kind = RepeatOther
			case "hours":
				n, ok := r.number(m.g["n"])
				if rep.Every = int(n); !ok || n != math.Trunc(n) || n < 1 || n > MaxEveryHours {
					rep.Kind = RepeatOther
				}
			case "two_days":
				rep.Kind, rep.Every = RepeatHours, 48
			case "weekdays":
				rep.Kind, rep.Weekdays = RepeatWeekly, []int{1, 2, 3, 4, 5}
			case "weekends":
				rep.Kind, rep.Weekdays = RepeatWeekly, []int{0, 6}
			case "days":
				if clocks, _ := r.clocks(); len(clocks) == 0 && !r.workdays(m.g["days"], m.to) {
					continue
				}
				rep.Kind, rep.Weekdays = RepeatWeekly, r.weekdays(m.g["days"])
			case "weekly":
				rep.Weekdays = r.weekdays(m.g["days"])
			case "month_end":
				rep.Kind, rep.Day = RepeatMonthly, 31
			case "monthly":
				if m.g["d"] != "" {
					d, _ := r.number(m.g["d"])
					if rep.Day = int(d); rep.Day < 1 || rep.Day > 31 {
						continue
					}
				}
			}
			r.take(m.span)
			for _, half := range []string{"am", "noon", "pm", "night"} {
				if m.g[half] != "" {
					r.half, r.part = half, m.g[half]
				}
			}
			r.rep, r.rule = rep, m.span
			break
		}
		if r.rep != nil {
			break
		}
	}
	if r.rep == nil {
		return
	}
	for m := range r.find(r.w.Repeat["daily"]...) { // "평일 매일", "매일 아침마다"
		r.take(m.span)
	}
	for m := range r.find(r.w.During...) { // "3일 동안"
		if a, ok := r.amount(m); ok && a.exact == 0 {
			r.take(m.span)
			r.rep.during = a
			break
		}
	}
}

// workdays reports whether a part of the day follows the weekdays and makes them a repetition. From one day to another it
// does so when they begin on a Monday: "월~금 아침 운동", not "금요일부터 일요일까지 저녁 여행".
func (r *reading) workdays(days string, end int) bool {
	from := strings.TrimSpace(days)
	return r.partAfter(end) && (!r.hasWord(days, r.rangeWords()) ||
		slices.ContainsFunc(slices.Concat(r.w.Weekdays[1], r.w.WeekdayShort[1]), func(w string) bool { return strings.HasPrefix(from, w) }))
}

// weekdays are the weekdays of a list as people write it: "월수금", "mon, wed and fri", "월~금".
func (r *reading) weekdays(s string) []int {
	type word struct {
		w   string
		day int
	}
	var words []word
	for d := range 7 {
		for _, w := range slices.Concat(r.w.Weekdays[d], r.w.WeekdayShort[d]) {
			words = append(words, word{strings.ToLower(w), d})
		}
	}
	slices.SortStableFunc(words, func(a, b word) int { return cmp.Or(len(b.w)-len(a.w), a.day-b.day) })
	var out []int
	add := func(d int) {
		if !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	last, end := -1, 0
	for i := 0; i < len(s); {
		k := slices.IndexFunc(words, func(w word) bool { return strings.HasPrefix(s[i:], w.w) })
		if k < 0 {
			_, n := utf8.DecodeRuneInString(s[i:])
			i += n
			continue
		}
		if last >= 0 && slices.Contains(r.w.WeekdayRange, strings.TrimSpace(s[end:i])) {
			for d := (last + 1) % 7; d != words[k].day; d = (d + 1) % 7 {
				add(d)
			}
		}
		add(words[k].day)
		i += len(words[k].w)
		last, end = words[k].day, i
	}
	slices.Sort(out)
	return out
}

// open reports whether the day of the repetition is not said yet: "매주" with its weekday elsewhere.
func (p *Repeat) open() bool {
	return p.Kind == RepeatWeekly && len(p.Weekdays) == 0 || p.Kind == RepeatMonthly && p.Day == 0
}

// first is the first occurrence at or after a moment.
func (p *Repeat) first(t time.Time, loc *time.Location) time.Time {
	if len(p.Weekdays) == 0 && p.Day == 0 {
		return t
	}
	rule := Rule{Kind: p.Kind, Time: t.Format("15:04"), Weekdays: p.Weekdays, Day: p.Day}
	if first, ok := rule.Next(t.Add(-time.Nanosecond), loc); ok {
		return first
	}
	return t
}

// end works out the last day of a repetition that goes on for a time ("3일 동안") from its first occurrence.
func (p *Repeat) end(first time.Time) {
	if p.during != (amount{}) {
		p.Until = midnight(p.during.after(first).AddDate(0, 0, -1))
	}
}
