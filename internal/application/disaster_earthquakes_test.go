package application_test

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"masamong/internal/action"
	"masamong/internal/application"
	"masamong/internal/clock"
	"masamong/internal/config"
	"masamong/internal/providers/kma"
)

// eqkNotice is an item of KMA's earthquake list, published at the minute fc about an earthquake at at.
func eqkNotice(kind int, fc, at, place string, lat, lon, magnitude float64, depth string) string {
	return fmt.Sprintf(`{"tmFc":%q,"tmSeq":1,"tmEqk":%q,"loc":%q,"lat":%v,"lon":%v,"mt":%v,"dep":%q,"rem":"","cor":"","fcTp":%d}`, fc, at, place, lat, lon, magnitude, depth, kind)
}

// quakeGateway is a Discord on which posts and edits can fail. arrived says that the failed posts got there all the same:
// a post with the same nonce then returns the message that is there.
type quakeGateway struct {
	postingGateway
	failPosts, failEdits int
	arrived              bool
	editErr              error    // why the edits fail; nil: Discord did not answer in time
	nonces               []string // of every attempt to post
	there                map[string]string
	before               func() // runs ahead of each post
}

func (g *quakeGateway) PostChannel(ctx context.Context, channelID, _, _ string, card *action.Card) (string, error) {
	return g.PostCard(ctx, channelID, "", card)
}

func (g *quakeGateway) PostCard(ctx context.Context, channelID, nonce string, card *action.Card) (string, error) {
	if g.before != nil {
		g.before()
	}
	g.nonces = append(g.nonces, nonce)
	failed := g.failPosts > 0
	if failed {
		if g.failPosts--; !g.arrived {
			return "", application.ErrNotDelivered
		}
	}
	id, err := g.there[nonce], error(nil)
	if id == "" || nonce == "" {
		id, err = g.postingGateway.PostChannel(ctx, channelID, "", "", card)
	}
	if g.there == nil {
		g.there = map[string]string{}
	}
	if g.there[nonce] = id; failed {
		return "", errors.New("no answer")
	}
	return id, err
}

func (g *quakeGateway) EditChannel(ctx context.Context, channelID, messageID string, card *action.Card) error {
	if g.failEdits > 0 {
		g.failEdits--
		return cmp.Or(g.editErr, error(context.DeadlineExceeded))
	}
	return g.postingGateway.EditChannel(ctx, channelID, messageID, card)
}

// quakeWatch is a bot that watches a KMA of the test for its rooms.
type quakeWatch struct {
	t    *testing.T
	svc  *application.Service
	feed *kmaFeed
	gw   *quakeGateway
	now  time.Time
}

func watchQuakes(t *testing.T, rooms ...string) *quakeWatch {
	t.Helper()
	w := &quakeWatch{t: t, svc: setupSvc(t), feed: &kmaFeed{}, gw: &quakeGateway{}, now: time.Date(2026, 10, 1, 2, 30, 0, 0, kma.KST)}
	pointAt(t, w.svc, "kma", w.feed.server(t).URL, "KMA_TEST_KEY", "k")
	for _, room := range rooms {
		if r := exec(w.svc, "channels.configure", map[string]any{"id": room, "guild_id": "g1", "respond": "mention"}); !r.OK {
			t.Fatal(r.Error)
		}
	}
	applyDoc(t, w.svc, func(d *config.Document) {
		g := d.Guilds["g1"]
		g.Locale = "en"
		d.Guilds["g1"] = g
	})
	w.svc.SetDiscord(w.gw)
	return w
}

// check lets the check run at that time of the day with KMA's list as it is then. It returns what the rooms got, one line
// for each post or edit.
func (w *quakeWatch) check(at string, list ...string) string {
	w.t.Helper()
	clockTime, err := time.Parse("15:04", at)
	if err != nil {
		w.t.Fatal(err)
	}
	w.now = time.Date(w.now.Year(), w.now.Month(), w.now.Day(), clockTime.Hour(), clockTime.Minute(), 0, 0, kma.KST)
	w.svc.SetClockForTest(clock.Fixed{T: w.now})
	w.feed.mu.Lock()
	w.feed.quakes = list
	w.feed.mu.Unlock()
	posts, edits := len(w.gw.posts), len(w.gw.edits)
	application.DisasterTickForTest(w.svc, context.Background())
	var got []string
	for _, p := range w.gw.posts[posts:] {
		got = append(got, "post "+p)
	}
	for _, e := range w.gw.edits[edits:] {
		got = append(got, "edit "+e)
	}
	return strings.ReplaceAll(strings.Join(got, "\n"), "🌏 ", "")
}

// expect compares the first line of each message, and how many earthquakes it says there were.
func (w *quakeWatch) expect(step, got string, want ...string) {
	w.t.Helper()
	var lines []string
	for _, l := range strings.Split(got, "\n") {
		if strings.HasPrefix(l, "post ") || strings.HasPrefix(l, "edit ") || strings.Contains(l, "earthquakes in the same area") {
			lines = append(lines, l)
		}
	}
	if !slices.Equal(lines, want) {
		w.t.Errorf("%s:\n got %q\nwant %q", step, lines, want)
	}
}

var (
	rapid   = eqkNotice(14, "202610010236", "20261001023535", "Chungju N21", 37.13, 127.75, 4.2, "")
	checked = eqkNotice(3, "202610010241", "20261001023537", "Chungju N20", 37.12, 127.74, 3.1, "9")
)

// KMA publishes an earthquake within seconds and again once an analyst has looked at it. The rooms get one card, and it is
// corrected.
func TestACorrectedEarthquakeStaysOneCard(t *testing.T) {
	t.Parallel()
	w := watchQuakes(t, "c1", "c2")
	w.expect("nothing yet", w.check("02:30"))
	w.expect("the rapid notice", w.check("02:36", rapid),
		"post c1|Earthquake in Korea|**Magnitude 4.2 · Chungju N21 · 10-01 02:35**", "post c2|Earthquake in Korea|**Magnitude 4.2 · Chungju N21 · 10-01 02:35**")
	w.expect("the same list", w.check("02:37", rapid))
	const now = "|Earthquake in Korea|**Magnitude 3.1 (first reported as 4.2) · Chungju N20 (first reported as Chungju N21) · 10-01 02:35 · depth 9 km**"
	w.expect("the checked notice", w.check("02:41", checked, rapid), "edit c1|m1"+now, "edit c2|m2"+now)
	w.expect("the same list again", w.check("02:42", checked, rapid))
	w.expect("the rapid notice has left the list", w.check("02:43", checked))
	reissued := eqkNotice(5, "202610010300", "20261001023537", "Chungju N20", 37.12, 127.74, 3.2, "12")
	const later = "|Earthquake in Korea|**Magnitude 3.2 (first reported as 4.2) · Chungju N20 (first reported as Chungju N21) · 10-01 02:35 · depth 12 km**"
	w.expect("a correction of it", w.check("03:00", reissued, checked), "edit c1|m1"+later, "edit c2|m2"+later)
	if len(w.gw.plain) != 0 {
		t.Errorf("times Discord does not know as times: %v", w.gw.plain)
	}
}

// KMA can answer with an older list for once. It takes no correction back, and an earthquake that turned out to be weak is no
// news again.
func TestAnOlderListOfEarthquakesChangesNothing(t *testing.T) {
	t.Parallel()
	w := watchQuakes(t, "c1")
	w.check("02:30")
	w.check("02:36", rapid)
	w.expect("the checked notice", w.check("02:41", checked, rapid),
		"edit c1|m1|Earthquake in Korea|**Magnitude 3.1 (first reported as 4.2) · Chungju N20 (first reported as Chungju N21) · 10-01 02:35 · depth 9 km**")
	w.expect("a list without it", w.check("02:42", rapid))
	w.expect("the whole list again", w.check("02:43", checked, rapid))
	reissued := eqkNotice(5, "202610010300", "20261001023537", "Chungju N20", 37.12, 127.74, 3.2, "12")
	w.expect("a correction of it", w.check("03:00", reissued, checked, rapid),
		"edit c1|m1|Earthquake in Korea|**Magnitude 3.2 (first reported as 4.2) · Chungju N20 (first reported as Chungju N21) · 10-01 02:35 · depth 12 km**")

	early := eqkNotice(14, "202610010401", "20261001040000", "Jeju", 33.20, 126.30, 4.3, "")
	weak := eqkNotice(3, "202610010405", "20261001040001", "Jeju", 33.21, 126.31, 3.4, "10")
	w.expect("another one, seen when it was checked already", w.check("04:05", weak, early, reissued, checked, rapid))
	w.expect("a list without that notice", w.check("04:06", early, reissued, checked, rapid))
	w.expect("the whole list", w.check("04:07", weak, early, reissued, checked, rapid))
}

// Two earthquakes can be published in the wrong order. Neither is lost.
func TestAnEarthquakePublishedLateIsAnnounced(t *testing.T) {
	t.Parallel()
	w := watchQuakes(t, "c1")
	w.check("02:30")
	second := eqkNotice(3, "202610010310", "20261001030500", "Gyeongju", 35.78, 129.17, 4.5, "12")
	first := eqkNotice(3, "202610010312", "20261001030300", "Jeju", 33.20, 126.30, 4.1, "10")
	near := eqkNotice(3, "202610010314", "20261001030100", "Pohang", 36.00, 129.30, 4.3, "11")
	w.expect("the second one", w.check("03:10", second), "post c1|Earthquake in Korea|**Magnitude 4.5 · Gyeongju · 10-01 03:05 · depth 12 km**")
	w.expect("the first one, far from it", w.check("03:12", first, second), "post c1|Earthquake in Korea|**Magnitude 4.1 · Jeju · 10-01 03:03 · depth 10 km**")
	w.expect("an earlier one next to the second", w.check("03:14", near, first, second),
		"edit c1|m1|Earthquake in Korea|**Magnitude 4.5 · Gyeongju · 10-01 03:05 · depth 12 km**", "2 earthquakes in the same area (latest first)")
	w.expect("all of them again", w.check("03:15", near, first, second))
}

// An aftershock within two minutes is an earthquake of its own, not a correction of the one before.
func TestAnAftershockIsNoCorrection(t *testing.T) {
	t.Parallel()
	w := watchQuakes(t, "c1")
	w.check("02:30")
	main := eqkNotice(3, "202610010310", "20261001030500", "Gyeongju", 35.78, 129.17, 4.5, "12")
	after := eqkNotice(3, "202610010311", "20261001030630", "Gyeongju", 35.78, 129.17, 4.0, "12")
	w.expect("the first", w.check("03:10", main), "post c1|Earthquake in Korea|**Magnitude 4.5 · Gyeongju · 10-01 03:05 · depth 12 km**")
	w.expect("90 seconds later", w.check("03:11", after, main),
		"edit c1|m1|Earthquake in Korea|**Magnitude 4.5 · Gyeongju · 10-01 03:05 · depth 12 km**", "2 earthquakes in the same area (latest first)")
}

// The next earthquake can follow so soon that KMA's automatic notice about it is within two minutes of one that is checked
// already. It is not about that one: the card says at once that there were two, and keeps what KMA found out about the first.
func TestTheNextEarthquakeRightAfterACheckedOne(t *testing.T) {
	t.Parallel()
	const card, two = "edit c1|m1|Earthquake in Korea|**Magnitude ", "2 earthquakes in the same area (latest first)"
	first := eqkNotice(3, "202610010237", "20261001023537", "Chungju N20", 37.12, 127.74, 4.5, "9")
	for _, tc := range []struct {
		name                          string
		soon, checked                 float64 // the magnitudes of the next one
		at, corrected, below, belowIt string  // the first line of the card and one below it, after each of its notices
	}{
		{"a stronger one", 5.4, 5.2,
			"5.4 · Chungju N19 · 10-01 02:37**", "5.2 (first reported as 5.4) · Chungju N19 · 10-01 02:37 · depth 8 km**",
			"- Magnitude 4.5 (first reported as 4.2) · Chungju N20", "- Magnitude 4.5 (first reported as 4.2) · Chungju N20"},
		{"a weaker one", 4.1, 4.3,
			"4.5 (first reported as 4.2) · Chungju N20 (first reported as Chungju N21) · 10-01 02:35 · depth 9 km**",
			"4.5 (first reported as 4.2) · Chungju N20 (first reported as Chungju N21) · 10-01 02:35 · depth 9 km**",
			"- Magnitude 4.1 · Chungju N19", "- Magnitude 4.3 (first reported as 4.1) · Chungju N19"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := watchQuakes(t, "c1")
			w.check("02:30")
			w.check("02:36", rapid)
			w.expect("the first is checked", w.check("02:37", first, rapid),
				card+"4.5 (first reported as 4.2) · Chungju N20 (first reported as Chungju N21) · 10-01 02:35 · depth 9 km**")
			soon := eqkNotice(14, "202610010238", "20261001023707", "Chungju N19", 37.11, 127.74, tc.soon, "")
			got := w.check("02:38", soon, first, rapid)
			if w.expect("the next one", got, card+tc.at, two); !strings.Contains(got, tc.below) {
				t.Errorf("%q is not on the card:\n%s", tc.below, got)
			}
			after := eqkNotice(3, "202610010243", "20261001023708", "Chungju N19", 37.11, 127.74, tc.checked, "8")
			got = w.check("02:43", after, soon, first, rapid)
			if w.expect("the next one is checked", got, card+tc.corrected, two); !strings.Contains(got, tc.belowIt) {
				t.Errorf("%q is not on the card:\n%s", tc.belowIt, got)
			}
			w.expect("the same list again", w.check("02:44", after, soon, first, rapid))
		})
	}
}

// The magnitude an earthquake turns out to have decides, not the one it had at first. A limit that is lowered later makes
// no news of what was already there.
func TestAnEarthquakeThatTurnsOutStrongerIsAnnounced(t *testing.T) {
	t.Parallel()
	w := watchQuakes(t, "c1")
	w.check("02:30")
	weak := eqkNotice(14, "202610010306", "20261001030500", "Gyeongju", 35.78, 129.17, 3.8, "")
	other := eqkNotice(3, "202610010307", "20261001030100", "Jeju", 33.20, 126.30, 3.7, "10")
	w.expect("below the limit", w.check("03:07", other, weak))
	strong := eqkNotice(3, "202610010310", "20261001030501", "Gyeongju", 35.78, 129.17, 4.1, "12")
	w.expect("stronger than reported", w.check("03:10", strong, other, weak),
		"post c1|Earthquake in Korea|**Magnitude 4.1 (first reported as 3.8) · Gyeongju · 10-01 03:05 · depth 12 km**")
	applyDoc(t, w.svc, func(d *config.Document) { d.DisasterAlerts.EarthquakeMinDomestic = 3 })
	w.expect("a lower limit", w.check("03:11", strong, other, weak))
}

// A card that did not get through is tried again twice while the earthquake is news, with the same nonce: when the first
// one did arrive, Discord does not post a second one.
func TestAnEarthquakePostIsTriedAgain(t *testing.T) {
	t.Parallel()
	list := []string{eqkNotice(3, "202610010305", "20261001030500", "Gyeongju", 35.78, 129.17, 4.5, "12")}
	stronger := []string{eqkNotice(5, "202610010306", "20261001030500", "Gyeongju", 35.78, 129.17, 4.7, "12"), list[0]}
	const card, corrected = "c1|Earthquake in Korea|**Magnitude 4.5 · Gyeongju · 10-01 03:05 · depth 12 km**",
		"c1|m1|Earthquake in Korea|**Magnitude 4.7 (first reported as 4.5) · Gyeongju · 10-01 03:05 · depth 12 km**"
	start := func(t *testing.T, fail int) *quakeWatch {
		w := watchQuakes(t, "c1")
		w.check("02:30")
		w.gw.failPosts = fail
		return w
	}
	tries := func(t *testing.T, w *quakeWatch, want int) {
		t.Helper()
		if n := len(w.gw.nonces); n != want || n > 0 && (w.gw.nonces[0] == "" || len(w.gw.nonces[0]) > 25 || len(slices.Compact(slices.Clone(w.gw.nonces))) != 1) {
			t.Errorf("posted with the nonces %q, want one nonce %d times", w.gw.nonces, want)
		}
	}
	t.Run("the next check delivers it", func(t *testing.T) {
		w := start(t, 1)
		w.expect("a failed post", w.check("03:06", list...))
		w.expect("the next check", w.check("03:07", list...), "post "+card)
		w.expect("the one after it", w.check("03:08", list...))
		tries(t, w, 2)
	})
	t.Run("given up after two more", func(t *testing.T) {
		w := start(t, 10)
		for _, at := range []string{"03:06", "03:07", "03:08", "03:09", "03:10"} {
			w.expect(at, w.check(at, list...))
		}
		tries(t, w, 3)
	})
	t.Run("no news any more", func(t *testing.T) {
		w := start(t, 1)
		w.expect("a failed post", w.check("03:34", list...))
		w.expect("30 minutes after the earthquake", w.check("03:35", list...))
		tries(t, w, 1)
	})
	t.Run("the first one had arrived", func(t *testing.T) {
		w := start(t, 1)
		w.gw.arrived = true
		w.expect("no answer", w.check("03:06", list...), "post "+card)
		w.expect("the next check", w.check("03:07", list...))
		w.expect("a correction of it", w.check("03:08", stronger...), "edit "+corrected)
		tries(t, w, 2)
	})
	t.Run("corrected before it was tried again", func(t *testing.T) {
		w := start(t, 1)
		w.gw.arrived = true
		w.expect("no answer", w.check("03:06", list...), "post "+card)
		w.expect("the next check", w.check("03:07", stronger...), "edit "+corrected)
		tries(t, w, 2)
	})
	t.Run("corrected while no answer came", func(t *testing.T) {
		w := start(t, 2)
		w.gw.arrived = true
		w.expect("no answer", w.check("03:06", list...), "post "+card)
		w.expect("nor to the correction", w.check("03:07", stronger...))
		w.gw.failEdits = 1
		w.expect("its message is there, but cannot be corrected yet", w.check("03:08", stronger...))
		w.expect("the next check", w.check("03:09", stronger...), "edit "+corrected)
		w.expect("the one after it", w.check("03:10", stronger...))
		tries(t, w, 3)
	})
	t.Run("a correction", func(t *testing.T) {
		w := start(t, 0)
		w.expect("the post", w.check("03:06", list...), "post "+card)
		w.gw.failEdits = 1
		w.expect("a failed edit", w.check("03:40", stronger...))
		w.expect("the next check", w.check("03:41", stronger...), "edit "+corrected)
		w.expect("the one after it", w.check("03:42", stronger...))
		tries(t, w, 1)
	})
	t.Run("a correction while Discord is away", func(t *testing.T) {
		w := start(t, 0)
		w.expect("the post", w.check("03:06", list...), "post "+card)
		w.gw.failEdits = 5
		for _, at := range []string{"03:40", "03:41", "03:42", "03:43", "03:44"} {
			w.expect(at, w.check(at, stronger...))
		}
		w.expect("it is back", w.check("03:45", stronger...), "edit "+corrected)
		w.expect("the one after it", w.check("03:46", stronger...))
		tries(t, w, 1)
	})
	t.Run("a correction of a card that is gone", func(t *testing.T) {
		w := start(t, 0)
		w.expect("the post", w.check("03:06", list...), "post "+card)
		w.gw.failEdits, w.gw.editErr = 1, errors.New("no such message")
		w.expect("the edit", w.check("03:40", stronger...))
		w.expect("the next check", w.check("03:41", stronger...))
		tries(t, w, 1)
	})
}

// The next earthquake of the same area belongs on the card that is there. A new one is posted only when that is gone, or
// when it still cannot be changed at the last try.
func TestAnAftershockGoesOnTheCardThatIsThere(t *testing.T) {
	t.Parallel()
	main := eqkNotice(3, "202610010305", "20261001030500", "Gyeongju", 35.78, 129.17, 4.5, "12")
	after := eqkNotice(3, "202610010320", "20261001032000", "Gyeongju", 35.78, 129.17, 4.1, "12")
	const card, two = "|Earthquake in Korea|**Magnitude 4.5 · Gyeongju · 10-01 03:05 · depth 12 km**", "2 earthquakes in the same area (latest first)"
	for name, c := range map[string]struct {
		fail int
		err  error
		got  [3][]string // by the checks after the aftershock
	}{
		"no answer once":  {1, nil, [3][]string{nil, {"edit c1|m1" + card, two}, nil}},
		"no answer twice": {2, nil, [3][]string{nil, nil, {"edit c1|m1" + card, two}}},
		"no answer":       {3, nil, [3][]string{nil, nil, {"post c1" + card, two}}},
		"it was deleted":  {1, errors.New("no such message"), [3][]string{{"post c1" + card, two}, nil, nil}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := watchQuakes(t, "c1")
			w.check("02:30")
			w.expect("the first", w.check("03:06", main), "post c1"+card)
			w.gw.failEdits, w.gw.editErr = c.fail, c.err
			for i, at := range []string{"03:21", "03:22", "03:23"} {
				w.expect(at, w.check(at, after, main), c.got[i]...)
			}
			w.expect("later", w.check("03:24", after, main))
		})
	}
}

// The card is corrected for as long as KMA lists one of its earthquakes, and still shows the older ones then.
func TestALateCorrectionKeepsTheOlderEarthquakesOnTheCard(t *testing.T) {
	t.Parallel()
	w := watchQuakes(t, "c1")
	w.check("02:30")
	main := eqkNotice(3, "202610010305", "20261001030500", "Gyeongju", 35.78, 129.17, 5.1, "12")
	w.check("03:06", main)
	w.now = w.now.AddDate(0, 0, 3)
	after := eqkNotice(3, "202610040205", "20261004020000", "Gyeongju", 35.78, 129.17, 4.1, "12")
	const card, two = "edit c1|m1|Earthquake in Korea|**Magnitude 5.1 · Gyeongju · 10-01 03:05 · depth 12 km**", "2 earthquakes in the same area (latest first)"
	w.expect("71 hours later", w.check("02:06", after), card, two)
	w.now = w.now.AddDate(0, 0, 1)
	w.expect("the first is four days old", w.check("04:00", after))
	reissued := eqkNotice(5, "202610050430", "20261004020000", "Gyeongju", 35.78, 129.17, 4.3, "12")
	w.expect("a correction of the second", w.check("04:31", reissued, after), card, two)
	w.now = w.now.AddDate(0, 0, 4)
	w.expect("both are old", w.check("04:00"))
	var record string
	if err := w.svc.Store.Reader().QueryRow(`SELECT v FROM admin_state WHERE k='disaster:earthquakes'`).Scan(&record); err != nil || strings.Contains(record, "Gyeongju") {
		t.Errorf("they are still remembered: %v %s", err, record)
	}
}

// A bot that dies while it posts does not post the earthquake once more when it is back.
func TestAnEarthquakeIsNotRepeatedAfterACrash(t *testing.T) {
	t.Parallel()
	w := watchQuakes(t, "c1")
	w.check("02:30")
	w.gw.before = func() { panic("the bot dies here") }
	func() {
		defer func() { _ = recover() }()
		w.check("02:36", rapid)
	}()
	w.gw.before = nil
	if err := w.svc.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := application.ReopenForTest(w.svc, clock.Fixed{T: w.now}, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = again.Close() })
	again.SetDiscord(w.gw)
	w.svc = again
	w.expect("after the restart", w.check("02:37", rapid))
	w.expect("a new one", w.check("03:06", eqkNotice(3, "202610010305", "20261001030500", "Jeju", 33.20, 126.30, 4.5, "12"), rapid),
		"post c1|Earthquake in Korea|**Magnitude 4.5 · Jeju · 10-01 03:05 · depth 12 km**")
}

// The version before remembered the time of the newest earthquake and the messages. What it had announced is not announced
// or edited again, and its messages go on.
func TestEarthquakesOfAnOlderVersion(t *testing.T) {
	t.Parallel()
	w := watchQuakes(t, "c1")
	at := func(s string) time.Time {
		v, err := time.ParseInLocation("20060102150405", s, kma.KST)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for key, value := range map[string]string{
		"disaster:eqk_mark": `"` + at("20261001023535").UTC().Format(time.RFC3339) + `"`,
		"disaster:eqk_msgs": fmt.Sprintf(`{"%d:c1":"old1","%d:c1":"gone"}`, at("20261001023535").Unix(), at("20260928010000").Unix()),
	} {
		if _, err := w.svc.Store.DB.Exec(`INSERT INTO admin_state(k,v,updated_at) VALUES(?,?,?)`, key, value, w.now.Format(time.RFC3339)); err != nil {
			t.Fatal(err)
		}
	}
	missed := eqkNotice(3, "202610010240", "20261001020000", "Jeju", 33.20, 126.30, 4.4, "10") // it came out late, so the old version left it out
	list := []string{missed, checked, rapid}
	w.expect("the first check", w.check("02:42", list...))
	w.expect("the second", w.check("02:43", list...))
	reissued := eqkNotice(5, "202610010300", "20261001023537", "Chungju N20", 37.12, 127.74, 3.4, "9")
	w.expect("a correction", w.check("03:00", append([]string{reissued}, list...)...),
		"edit c1|old1|Earthquake in Korea|**Magnitude 3.4 (first reported as 4.2) · Chungju N20 (first reported as Chungju N21) · 10-01 02:35 · depth 9 km**")
	after := eqkNotice(3, "202610010310", "20261001030500", "Chungju N19", 37.11, 127.74, 4.0, "10")
	w.expect("an aftershock", w.check("03:10", append([]string{after, reissued}, list...)...),
		"edit c1|old1|Earthquake in Korea|**Magnitude 4.0 · Chungju N19 · 10-01 03:05 · depth 10 km**", "2 earthquakes in the same area (latest first)")
}

// KMA's first answer after the update can lack what the older version had announced. When it is listed again, it is no news.
func TestEarthquakesOfAnOlderVersionThatAreListedAgain(t *testing.T) {
	t.Parallel()
	w := watchQuakes(t, "c1")
	if _, err := w.svc.Store.DB.Exec(`INSERT INTO admin_state(k,v,updated_at) VALUES('disaster:eqk_mark','"2026-09-30T17:35:35Z"',?)`, w.now.Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	w.expect("the first check", w.check("02:42"))
	w.expect("the old one is back", w.check("02:43", rapid))
	late := eqkNotice(3, "202610010250", "20261001020000", "Jeju", 33.20, 126.30, 4.4, "10")
	w.expect("one from before that is published only now", w.check("02:51", late, rapid),
		"post c1|Earthquake in Korea|**Magnitude 4.4 · Jeju · 10-01 02:00 · depth 10 km**")
	next := eqkNotice(3, "202610010310", "20261001030500", "Chungju N19", 37.11, 127.74, 4.0, "10")
	w.expect("the next one", w.check("03:10", next, late, rapid), // the card leads with the strongest
		"post c1|Earthquake in Korea|**Magnitude 4.2 · Chungju N21 · 10-01 02:35**", "2 earthquakes in the same area (latest first)")
}

// KMA's answer lacks the first earthquake and has the next one, half a minute later. It is no correction of the first one's
// card.
func TestACheckedEarthquakeIsNoCorrectionOfTheOneBefore(t *testing.T) {
	t.Parallel()
	w := watchQuakes(t, "c1")
	w.check("02:30")
	w.check("02:36", rapid)
	w.check("02:41", checked, rapid)
	next := eqkNotice(3, "202610010242", "20261001023610", "Chungju N19", 37.11, 127.74, 4.5, "10")
	w.expect("the next one alone", w.check("02:42", next),
		"edit c1|m1|Earthquake in Korea|**Magnitude 4.5 · Chungju N19 · 10-01 02:36 · depth 10 km**", "2 earthquakes in the same area (latest first)")
}

// An older version that is put back goes by the time of the newest earthquake that was announced. It announces every
// listed one after it, so the time moves on with each announcement.
func TestAnOlderVersionKnowsWhatWasAnnounced(t *testing.T) {
	t.Parallel()
	w := watchQuakes(t, "c1")
	mark := func(step, want string) {
		t.Helper()
		var got string
		if err := w.svc.Store.Reader().QueryRow(`SELECT COALESCE((SELECT v FROM admin_state WHERE k='disaster:eqk_mark'),'')`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%s: the time is %s, want %s", step, got, want)
		}
	}
	w.check("02:31")
	mark("nothing announced yet", "")
	w.check("02:37", rapid)
	mark("announced", `"2026-09-30T17:35:35Z"`)
	w.check("02:42", checked, rapid)
	mark("KMA corrected it to a small one", `"2026-09-30T17:35:35Z"`)
	reissued := eqkNotice(5, "202610010245", "20261001023537", "Chungju N20", 37.12, 127.74, 4.0, "9")
	w.check("02:46", reissued, checked, rapid)
	mark("KMA corrected its time", `"2026-09-30T17:35:37Z"`)
	small := eqkNotice(3, "202610010250", "20261001024500", "Jeju", 33.20, 126.30, 2.1, "10")
	early := eqkNotice(3, "202610010252", "20261001020000", "Ulleung", 37.50, 130.90, 4.4, "10") // came out late
	if got := w.check("02:53", early, small, reissued, checked, rapid); !strings.Contains(got, "Ulleung") || strings.Contains(got, "Jeju") {
		t.Errorf("announced %q, want only the one off Ulleung", got)
	}
	mark("an earlier one and a small one", `"2026-09-30T17:35:37Z"`)
}

// A person who asks hears of each earthquake once as well.
func TestTheEarthquakeAnswerNamesEachOnce(t *testing.T) {
	t.Parallel()
	w := watchQuakes(t, "c1")
	w.check("02:42", checked, rapid)
	quakes, _ := out(t, w.svc, "disasters.query", nil)["earthquakes"].([]any)
	if len(quakes) != 1 {
		t.Fatalf("%d earthquakes: %v", len(quakes), quakes)
	}
	if q := quakes[0].(map[string]any); q["magnitude"] != 3.1 || q["first_reported_magnitude"] != 4.2 || q["location"] != "Chungju N20" {
		t.Errorf("the earthquake is %v", q)
	}
}
