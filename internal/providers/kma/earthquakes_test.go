package kma

import (
	"fmt"
	"strings"
	"testing"
)

// notice is an item of KMA's list. It came out in the minute fc, about an earthquake at the time at.
func notice(kind, seq int, fc, at, place string, lat, lon, magnitude, depth string) string {
	return fmt.Sprintf(`{"tmFc":%q,"tmSeq":%d,"tmEqk":%q,"loc":%q,"lat":%q,"lon":%q,"mt":%q,"dep":%q,"rem":"","cor":"","fcTp":%d}`, fc, seq, at, place, lat, lon, magnitude, depth, kind)
}

func listOf(t *testing.T, items ...string) []Earthquake {
	t.Helper()
	body := `{"response":{"header":{"resultCode":"00","resultMsg":"NORMAL_SERVICE"},"body":{"items":{"item":[` + strings.Join(items, ",") + `]}}}}`
	notices, err := ParseEarthquakes("application/json", []byte(body))
	if err != nil || len(notices) != len(items) {
		t.Fatalf("%d notices, %v", len(notices), err)
	}
	return earthquakes(notices)
}

// said is what the list says about each earthquake: time, magnitude, and what was reported at first.
func said(quakes []Earthquake) string {
	number := func(v *float64) string {
		if v == nil {
			return "-"
		}
		return fmt.Sprint(*v)
	}
	var out []string
	for _, e := range quakes {
		s := e.EventTime.Format("15:04:05") + " " + number(e.Magnitude) + " " + e.Location + " " + number(e.DepthKM)
		if e.First != nil {
			s += " (" + number(e.First.Magnitude) + " " + e.First.Location + ")"
		}
		out = append(out, s)
	}
	return strings.Join(out, ", ")
}

// KMA lists every notice about an earthquake. A reader gets each earthquake once, with the numbers of the newest notice.
func TestNoticesBecomeEarthquakes(t *testing.T) {
	early := notice(11, 1, "202610010235", "20261001023534", "Chungju N22", "37.14", "127.76", "4.2", "")
	rapid := notice(14, 1, "202610010236", "20261001023535", "Chungju N21", "37.13", "127.75", "4.2", "")
	checkedOne := notice(3, 1, "202610010241", "20261001023537", "Chungju N20", "37.12", "127.74", "3.1", "9")
	next := notice(14, 3, "202610010242", "20261001023707", "Chungju N19", "37.11", "127.74", "5.4", "")
	for _, tc := range []struct {
		name  string
		items []string
		want  string
	}{
		{"three notices", []string{checkedOne, early, rapid}, "02:35:37 3.1 Chungju N20 9 (4.2 Chungju N22)"},
		{"the checked one alone", []string{checkedOne}, "02:35:37 3.1 Chungju N20 9"},
		{"a correction of the closest one", []string{
			checkedOne,
			notice(3, 2, "202610010243", "20261001023650", "Chungju N19", "37.11", "127.74", "2.4", "8"),
			notice(5, 3, "202610010300", "20261001023652", "Chungju N18", "37.10", "127.74", "2.6", "7"),
		}, "02:36:52 2.6 Chungju N18 7 (2.4 Chungju N19), 02:35:37 3.1 Chungju N20 9"},
		{"checked notices with other times are earthquakes of their own", []string{
			checkedOne,
			notice(3, 2, "202610010241", "20261001023538", "Chungju N20", "37.12", "127.74", "2.9", "9"),
		}, "02:35:38 2.9 Chungju N20 9, 02:35:37 3.1 Chungju N20 9"},
		{"the automatic notice of an aftershock goes with it", []string{
			checkedOne, rapid,
			notice(14, 2, "202610010237", "20261001023702", "Chungju N19", "37.11", "127.74", "3.6", ""),
			notice(3, 2, "202610010245", "20261001023704", "Chungju N19", "37.11", "127.74", "3.3", "8"),
		}, "02:37:04 3.3 Chungju N19 8 (3.6 Chungju N19), 02:35:37 3.1 Chungju N20 9 (4.2 Chungju N21)"},
		{"an automatic notice after the checked one is about the next earthquake", []string{
			checkedOne, rapid, notice(11, 2, "202610010242", "20261001023706", "Chungju N18", "37.10", "127.74", "5.3", ""), next,
		}, "02:37:07 5.4 Chungju N19 - (5.3 Chungju N18), 02:35:37 3.1 Chungju N20 9 (4.2 Chungju N21)"},
		{"which is checked, too", []string{
			checkedOne, rapid, next, notice(3, 4, "202610010247", "20261001023708", "Chungju N19", "37.11", "127.74", "5.2", "8"),
		}, "02:37:08 5.2 Chungju N19 8 (5.4 Chungju N19), 02:35:37 3.1 Chungju N20 9 (4.2 Chungju N21)"},
		{"after one that was issued again", []string{
			notice(5, 2, "202610010241", "20261001023537", "Chungju N20", "37.12", "127.74", "3.0", "9"), next,
		}, "02:37:07 5.4 Chungju N19 -, 02:35:37 3 Chungju N20 9"},
		{"far away at the same moment", []string{
			rapid, notice(2, 1, "202610010250", "20261001023535", "Honshu", "35.0", "140.0", "7.1", "30"),
		}, "02:35:35 7.1 Honshu 30, 02:35:35 4.2 Chungju N21 -"},
		{"more than two minutes apart", []string{
			rapid, notice(3, 1, "202610010245", "20261001023736", "Chungju N20", "37.12", "127.74", "3.1", "9"),
		}, "02:37:36 3.1 Chungju N20 9, 02:35:35 4.2 Chungju N21 -"},
		{"no coordinates, the same place", []string{
			notice(14, 1, "202610010236", "20261001023535", "Chungju", "", "", "4.2", ""), notice(3, 1, "202610010241", "20261001023537", "Chungju", "", "", "3.1", "9"),
		}, "02:35:37 3.1 Chungju 9 (4.2 Chungju)"},
		{"no coordinates, other places", []string{
			notice(14, 1, "202610010236", "20261001023535", "Chungju", "", "", "4.2", ""), notice(3, 1, "202610010241", "20261001023537", "Jeju", "", "", "3.1", "9"),
		}, "02:35:37 3.1 Jeju 9, 02:35:35 4.2 Chungju -"},
		{"what the newest leaves out stays", []string{
			checkedOne, notice(5, 2, "202610010300", "20261001023537", "Chungju N20", "", "", "3.0", ""),
		}, "02:35:37 3 Chungju N20 9 (3.1 Chungju N20)"},
		{"the newest is told by number, then by kind", []string{
			notice(5, 3, "202610010241", "20261001023537", "C", "37.12", "127.74", "3.3", "9"),
			notice(3, 3, "202610010241", "20261001023537", "B", "37.12", "127.74", "3.2", "9"),
			notice(14, 2, "202610010241", "20261001023537", "A", "37.12", "127.74", "3.1", "9"),
		}, "02:35:37 3.3 C 9 (3.1 A)"},
	} {
		if got := said(listOf(t, tc.items...)); got != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", tc.name, got, tc.want)
		}
	}
}

// Two notices an analyst wrote with different times are about two earthquakes, also when one of them was reported by itself
// first and that fits the other.
func TestTheCheckedNoticesTellEarthquakesApart(t *testing.T) {
	rapid := notice(14, 1, "202610010236", "20261001023535", "Chungju N21", "37.13", "127.75", "4.2", "")
	checkedOne := notice(3, 1, "202610010241", "20261001023537", "Chungju N20", "37.12", "127.74", "3.1", "9")
	again := notice(5, 3, "202610010300", "20261001023539", "Chungju N20", "37.12", "127.74", "3.3", "9")
	next := notice(3, 2, "202610010242", "20261001023610", "Chungju N19", "37.11", "127.74", "4.5", "10")
	early := notice(3, 1, "202610010237", "20261001023537", "Chungju N20", "37.12", "127.74", "3.1", "9") // written within the minute
	one := func(items ...string) Earthquake {
		t.Helper()
		list := listOf(t, items...)
		if len(list) != 1 {
			t.Fatalf("%d earthquakes: %s", len(list), said(list))
		}
		return list[0]
	}
	for _, tc := range []struct {
		name string
		a, b Earthquake
		same bool
	}{
		{"checked after it was reported first", one(rapid), one(rapid, checkedOne), true},
		{"issued again with another time", one(rapid, checkedOne), one(rapid, checkedOne, again), true},
		{"the next earthquake", one(rapid, checkedOne), one(next), false},
		{"the next earthquake, after the first was issued again", one(checkedOne, again), one(next), false},
		{"the next earthquake, after the first had three notices", one(rapid, checkedOne, again), one(next), false},
		{"one of the three notices", one(rapid, checkedOne, again), one(checkedOne), true},
		{"the next one's first notice in the minute of the checked one", one(rapid, early),
			one(notice(14, 2, "202610010237", "20261001023650", "Chungju N19", "37.11", "127.74", "4.5", "")), false},
		{"the first notice came out in that minute as well", one(early), one(notice(14, 2, "202610010237", "20261001023540", "Chungju N21", "37.13", "127.75", "4.2", "")), true},
	} {
		for _, pair := range [][2]Earthquake{{tc.a, tc.b}, {tc.b, tc.a}} {
			if _, same := pair[0].Apart(pair[1]); same != tc.same {
				t.Errorf("%s: %v, want %v", tc.name, same, tc.same)
			}
		}
	}
}

// A list that does not say what its notices are puts only very close ones together.
func TestNoticesWithoutAKind(t *testing.T) {
	first := notice(0, 0, "202610010236", "20261001023500", "A", "37.00", "127.00", "4.2", "")
	for _, tc := range []struct {
		name, second string
		want         int
	}{
		{"a minute and 44 km", notice(0, 0, "202610010241", "20261001023600", "B", "37.40", "127.00", "3.1", "9"), 1},
		{"more than a minute", notice(0, 0, "202610010241", "20261001023601", "B", "37.00", "127.00", "3.1", "9"), 2},
		{"more than 50 km", notice(0, 0, "202610010241", "20261001023500", "B", "37.50", "127.00", "3.1", "9"), 2},
		{"an unknown kind", notice(7, 0, "202610010241", "20261001023601", "B", "37.00", "127.00", "3.1", "9"), 2},
	} {
		if got := listOf(t, first, tc.second); len(got) != tc.want {
			t.Errorf("%s: %s", tc.name, said(got))
		}
	}
}
