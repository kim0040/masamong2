package kma

import (
	"cmp"
	"math"
	"slices"
	"strconv"
	"time"
)

// KMA publishes one earthquake several times: automatic notices within seconds, the one an analyst has checked some
// minutes later, and now and then a corrected one. Its list holds each of them as an item of its own, with a slightly
// different time, place and magnitude.

// The kinds of notices (fcTp). Another number, or none, says nothing about what a notice is.
const (
	kindOverseas      = 2  // checked by an analyst, abroad
	kindDomestic      = 3  // checked by an analyst, in Korea
	kindReissued      = 5  // issued again with other numbers, in Korea
	kindOnSite        = 10 // automatic, from the first stations that felt it
	kindEarlyDomestic = 11 // automatic, in Korea
	kindEarlyOverseas = 12 // automatic, abroad
	kindRapid         = 14 // automatic, in Korea
)

// kindDetail orders the kinds by how much work went into their numbers; 0 is an unknown one.
func kindDetail(kind int) int {
	switch kind {
	case kindOnSite:
		return 1
	case kindEarlyDomestic, kindEarlyOverseas:
		return 2
	case kindRapid:
		return 3
	case kindOverseas, kindDomestic:
		return 4
	case kindReissued:
		return 5
	}
	return 0
}

// checked says that a notice is the one the analyst writes, once for each earthquake.
func checked(kind int) bool { return kind == kindOverseas || kind == kindDomestic }

// automatic says that a notice came out by itself, before an analyst looked at the earthquake.
func automatic(kind int) bool {
	return kind == kindOnSite || kind == kindEarlyDomestic || kind == kindEarlyOverseas || kind == kindRapid
}

// compareIssued orders notices as they came out.
func compareIssued(a, b Earthquake) int {
	an, _ := strconv.Atoi(a.Sequence)
	bn, _ := strconv.Atoi(b.Sequence)
	return cmp.Or(cmp.Compare(a.NoticeTime, b.NoticeTime), cmp.Compare(an, bn), cmp.Compare(kindDetail(a.Kind), kindDetail(b.Kind)))
}

// earthquakes puts the notices about one earthquake together, newest earthquake first. Its numbers are those of the
// newest notice, and First is what KMA said at first.
func earthquakes(notices []Earthquake) []Earthquake {
	issued := slices.Clone(notices)
	slices.SortStableFunc(issued, compareIssued)
	// The checked notices come first, for each of them is an earthquake. Any other one belongs to the earthquake closest
	// to it in time.
	var found [][]int // the notices of each, as places in issued
	take := func(kinds func(kind int) bool) {
		for i, n := range issued {
			if !kinds(n.Kind) {
				continue
			}
			at, closest := -1, time.Duration(0)
			for j, q := range found {
				if gap, ok := n.Apart(issued[q[0]]); ok && (at < 0 || gap < closest) {
					at, closest = j, gap
				}
			}
			if at < 0 {
				found = append(found, []int{i})
			} else {
				found[at] = append(found[at], i)
			}
		}
	}
	take(checked)
	take(func(kind int) bool { return !checked(kind) && kind != kindReissued })
	take(func(kind int) bool { return kind == kindReissued })

	var out []Earthquake
	for _, q := range found {
		slices.Sort(q)
		e := issued[q[0]]
		for _, i := range q[1:] {
			e = issued[i].After(e)
		}
		out = append(out, e)
	}
	slices.SortStableFunc(out, func(a, b Earthquake) int { return b.EventTime.Compare(a.EventTime) })
	return out
}

// OlderThan says that the newest notice behind e came out before the one behind o.
func (e Earthquake) OlderThan(o Earthquake) bool { return compareIssued(e, o) < 0 }

// After is what is known about an earthquake once e has come out and before was known until then: what e leaves out stays
// as it was, and First is still what KMA said at first.
func (e Earthquake) After(before Earthquake) Earthquake {
	e.Location = cmp.Or(e.Location, before.Location)
	e.Magnitude = cmp.Or(e.Magnitude, before.Magnitude)
	e.DepthKM = cmp.Or(e.DepthKM, before.DepthKM)
	if e.Lat == nil || e.Lon == nil {
		e.Lat, e.Lon = before.Lat, before.Lon
	}
	again := e.NoticeTime == before.NoticeTime && e.Sequence == before.Sequence && e.Kind == before.Kind &&
		e.EventTime.Equal(before.EventTime) && e.SaysSame(before)
	switch {
	case before.First != nil:
		e.First = before.First
	case e.First == nil && !again:
		e.First = &before
	}
	if e.checkedAt().IsZero() {
		e.Checked = before.checkedAt()
	}
	return e
}

// SaysSame says whether both give the earthquake the same magnitude, place and depth.
func (e Earthquake) SaysSame(o Earthquake) bool {
	same := func(a, b *float64) bool { return a == b || a != nil && b != nil && *a == *b }
	return e.Location == o.Location && same(e.Magnitude, o.Magnitude) && same(e.DepthKM, o.DepthKM)
}

// Apart is how many seconds apart the two put the same earthquake; ok is false when they are two earthquakes. What KMA
// said first counts as well, so an earthquake is known again after its time or place was corrected.
func (e Earthquake) Apart(o Earthquake) (gap time.Duration, ok bool) {
	if e.follows(o) || o.follows(e) {
		return 0, false
	}
	if a, b := e.checkedAt(), o.checkedAt(); !a.IsZero() && !b.IsZero() && !a.Equal(b) {
		return 0, false // two earthquakes, even when what was said first about one of them fits the other
	}
	for _, a := range [...]*Earthquake{&e, e.First} {
		for _, b := range [...]*Earthquake{&o, o.First} {
			if a == nil || b == nil {
				continue
			}
			if d, one := noticesApart(*a, *b); one && (!ok || d < gap) {
				gap, ok = d, true
			}
		}
	}
	return gap, ok
}

// follows says that e is known from an automatic notice only, which came out after the analyst's one of o and has another
// time. The automatic notices of an earthquake come out before the analyst's, so e is the next one, however close it is.
func (e Earthquake) follows(o Earthquake) bool {
	switch {
	case !automatic(e.Kind) || !checked(o.Kind) && o.Kind != kindReissued || o.NoticeTime == "":
		return false
	case e.NoticeTime == o.NoticeTime: // only the minute is known: the two times of one earthquake are seconds apart
		return e.EventTime.Sub(o.EventTime) > 30*time.Second
	}
	return e.NoticeTime > o.NoticeTime && !e.EventTime.Equal(o.EventTime)
}

// checkedAt is the time the analyst's notice gives the earthquake, zero when none is known.
func (e Earthquake) checkedAt() time.Time {
	switch {
	case checked(e.Kind):
		return e.EventTime
	case e.First != nil && checked(e.First.Kind):
		return e.First.EventTime
	}
	return e.Checked
}

// noticesApart is Apart for two notices. Two checked ones with different times are about two earthquakes, however close
// they are: an aftershock can follow within a minute.
func noticesApart(a, b Earthquake) (gap time.Duration, ok bool) {
	if a.EventTime.IsZero() || b.EventTime.IsZero() {
		return 0, false
	}
	gap = a.EventTime.Sub(b.EventTime).Abs()
	within, km := 2*time.Minute, 100.0
	if kindDetail(a.Kind) == 0 || kindDetail(b.Kind) == 0 {
		within, km = time.Minute, 50 // nothing says whether they are two notices or two earthquakes
	}
	if gap > within || gap > 0 && checked(a.Kind) && checked(b.Kind) {
		return 0, false
	}
	return gap, a.Near(b, km)
}

// Near says whether the two epicentres are at most km apart. Without coordinates the names of the places have to be the
// same.
func (e Earthquake) Near(o Earthquake, km float64) bool {
	if e.Lat == nil || e.Lon == nil || o.Lat == nil || o.Lon == nil {
		return e.Location == o.Location
	}
	return haversineKM(*e.Lat, *e.Lon, *o.Lat, *o.Lon) <= km
}

func haversineKM(lat1, lon1, lat2, lon2 float64) float64 {
	const r = 6371.0
	toRad := func(d float64) float64 { return d * math.Pi / 180 }
	dLat, dLon := toRad(lat2-lat1), toRad(lon2-lon1)
	a := math.Sin(dLat/2)*math.Sin(dLat/2) + math.Cos(toRad(lat1))*math.Cos(toRad(lat2))*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * r * math.Asin(math.Sqrt(a))
}
