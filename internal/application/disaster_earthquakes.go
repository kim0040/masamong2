package application

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"masamong/internal/action"
	"masamong/internal/config"
	"masamong/internal/errclass"
	"masamong/internal/providers/kma"
)

const (
	eqkWindow      = 72 * time.Hour
	eqkRadiusKM    = 150.0
	eqkShownEvents = 6
	// eqkKept is how long an earthquake is remembered. KMA lists it for three days, so it is never new again.
	eqkKept = eqkWindow + 24*time.Hour
	// A card that did not get through is tried again by the next eqkTries checks, while its earthquake is news.
	eqkTries = 2
	eqkNews  = 30 * time.Minute
	// A correction is no news and cannot arrive twice, so the checks of the next half hour try it.
	eqkEdits = 30

	quakesKey    = "disaster:earthquakes"
	quakeMarkKey = "disaster:eqk_mark" // of versions before the record
)

// quakeRecord is what the earthquake check remembers.
type quakeRecord struct {
	Quakes    []knownQuake             `json:"quakes"`              // all that KMA listed lately, oldest first
	Incidents map[int64]*quakeIncident `json:"incidents,omitempty"` // the ones people were told of
	// Before is the time up to which a version from before the record had announced the earthquakes, and Taken when the
	// record took over from it (as KMA writes the time of a notice). One of them is no news when KMA lists it again only
	// later.
	Before time.Time `json:"before,omitzero"`
	Taken  string    `json:"taken,omitempty"`
}

// knownQuake is an earthquake as it was at the last check.
type knownQuake struct {
	kma.Earthquake
	// Incident is the card the earthquake is on, 0 for none. It is the time (Unix) the first earthquake of the incident
	// had when it was announced, and stays when that is corrected.
	Incident int64 `json:"incident,omitempty"`
}

// quakeIncident is where people were told of an incident, by channel.
type quakeIncident struct {
	Cards map[string]string     `json:"cards,omitempty"` // the message about it
	Again map[string]quakeRetry `json:"again,omitempty"` // it did not get through
}

type quakeRetry struct {
	// Nonce is that of the first try: if that did arrive after all, Discord answers with its message instead of posting a
	// second one. It is empty when only the numbers on an earlier card were to be corrected.
	Nonce   string    `json:"nonce,omitempty"`
	Changed bool      `json:"changed,omitempty"` // there is more to tell than at the first try
	Left    int       `json:"left"`              // the checks that try it again
	Until   time.Time `json:"until"`
}

// quakeNews is what one check has to tell about an incident.
type quakeNews struct {
	latest    time.Time             // the newest earthquake people have not been told of; zero when there is none
	corrected bool                  // another number or place than on the card
	again     map[string]quakeRetry // the channels the last card did not get through to
}

// earthquakeTick announces new earthquakes and corrects the cards about the ones it knows; it returns how many channel
// messages it sent or edited.
func (s *Service) earthquakeTick(ctx context.Context, poster ChannelPoster, channels []disasterChannel, cfg config.DisasterAlerts) (int, error) {
	listed, err := s.readEarthquakes(ctx)
	if err != nil {
		return 0, err
	}
	now := s.Clock.Now()
	listed = slices.DeleteFunc(listed, func(e kma.Earthquake) bool { return e.EventTime.IsZero() || now.Sub(e.EventTime) > eqkKept })
	slices.Reverse(listed) // oldest first
	worth := func(e kma.Earthquake) bool {
		return !e.NoDomesticImpact && e.Magnitude != nil && *e.Magnitude >= cfg.MinMagnitude(e.Domestic)
	}
	rec, stored, err := s.quakeRecord(listed, worth)
	if err != nil {
		return 0, err
	}
	news := rec.take(listed, worth)
	rec.forget(now, news)
	if next, err := json.Marshal(rec); err != nil || bytes.Equal(next, stored) {
		return 0, err
	}
	// The record is stored before anything is sent, without the cards that are tried again now: a crash or a failed
	// channel never repeats an alert.
	if err := s.kvSet(quakesKey, rec); err != nil {
		return 0, err
	}
	if err := s.moveQuakeMark(listed, worth); err != nil {
		s.Log.Warn("disaster alerts: could not record the newest earthquake for older versions", "err", err)
	}
	if len(news) == 0 {
		return 0, nil
	}
	sent := s.postQuakes(ctx, poster, channels, rec, news, now)
	if err := s.kvSet(quakesKey, rec); err != nil {
		s.Log.Warn("disaster alerts: could not record where earthquakes were announced", "err", err)
	}
	return sent, nil
}

// readEarthquakes asks KMA for the earthquakes of the last three days, newest first.
func (s *Service) readEarthquakes(ctx context.Context) ([]kma.Earthquake, error) {
	r := s.Registry()
	if err := r.reserve(r.kmaID); err != nil {
		return nil, err
	}
	asked := time.Now()
	listed, err := r.kmaForChecks().Earthquakes(ctx, 3)
	s.noteKMA(ctx, kmaEarthquakes, time.Since(asked), err)
	s.noteProvider(r.kmaID, err)
	return listed, err
}

// quakeRecord is the record the last check left, and how it is stored. The first check has none: what KMA has published
// until then is where the watching starts, not news. A version from before the record left the time of the newest
// earthquake it had announced, and its messages: everything up to that time counts as announced.
func (s *Service) quakeRecord(listed []kma.Earthquake, worth func(kma.Earthquake) bool) (rec *quakeRecord, stored []byte, err error) {
	rec = &quakeRecord{}
	var raw json.RawMessage
	found, err := s.kvGet(quakesKey, &raw)
	if err != nil {
		return nil, nil, err
	}
	if found {
		if json.Unmarshal(raw, rec) == nil {
			return rec, raw, nil
		}
		s.Log.Warn("disaster alerts: the record of the earthquakes is unreadable; what is listed now is the starting point")
		rec = &quakeRecord{}
	}
	var mark time.Time
	cards := map[string]string{}
	if !found {
		for key, into := range map[string]any{quakeMarkKey: &mark, "disaster:eqk_msgs": &cards} {
			if had, err := s.kvGet(key, into); err != nil && !had {
				return nil, nil, err
			}
		}
	}
	if !mark.IsZero() {
		rec.Before, rec.Taken = mark, s.Clock.Now().In(kma.KST).Format("200601021504")
	}
	for _, e := range listed {
		if mark.IsZero() || rec.announcedBefore(e) {
			rec.add(e, worth(e))
		}
	}
	rec.adopt(cards)
	return rec, nil, nil
}

// announcedBefore says that e counts as announced by a version from before the record.
func (rec *quakeRecord) announcedBefore(e kma.Earthquake) bool {
	began, notice := e.EventTime, e.NoticeTime
	if e.First != nil {
		notice = e.First.NoticeTime
		if e.First.EventTime.Before(began) {
			began = e.First.EventTime
		}
	}
	return !began.After(rec.Before) && notice <= rec.Taken
}

// moveQuakeMark keeps the time up to which a version from before the record counts earthquakes as announced. Without it
// such a version, put back within three days, would announce all of them once more.
func (s *Service) moveQuakeMark(listed []kma.Earthquake, worth func(kma.Earthquake) bool) error {
	var mark, newest time.Time
	if had, err := s.kvGet(quakeMarkKey, &mark); err != nil && !had {
		return err
	}
	for _, e := range listed {
		for _, notice := range []*kma.Earthquake{&e, e.First} { // to them a corrected earthquake is two
			if notice != nil && worth(*notice) && notice.EventTime.After(newest) {
				newest = notice.EventTime
			}
		}
	}
	if !newest.After(mark) {
		return nil
	}
	return s.kvSet(quakeMarkKey, newest.UTC().Format(time.RFC3339))
}

// add remembers a new earthquake. told says that it is on a card.
func (rec *quakeRecord) add(e kma.Earthquake, told bool) *knownQuake {
	rec.Quakes = append(rec.Quakes, knownQuake{Earthquake: e})
	q := &rec.Quakes[len(rec.Quakes)-1]
	if told {
		q.Incident = rec.incidentOf(e)
	}
	return q
}

// incidentOf is the incident e belongs to: the one whose first earthquake was within 72 hours and 150 km, or a new one.
func (rec *quakeRecord) incidentOf(e kma.Earthquake) int64 {
	var looked []int64
	for _, q := range rec.Quakes {
		if q.Incident == 0 || slices.Contains(looked, q.Incident) {
			continue // the first one of each counts
		}
		looked = append(looked, q.Incident)
		if e.EventTime.Sub(time.Unix(q.Incident, 0)).Abs() <= eqkWindow && e.Near(q.Earthquake, eqkRadiusKM) {
			return q.Incident
		}
	}
	id := e.EventTime.Unix()
	for rec.Incidents[id] != nil {
		id++ // another earthquake at the same moment, far away
	}
	put(&rec.Incidents, id, &quakeIncident{})
	return id
}

// put sets an entry of a map that may not be there: an empty one is not stored.
func put[K comparable, V any](m *map[K]V, key K, value V) {
	if *m == nil {
		*m = map[K]V{}
	}
	(*m)[key] = value
}

// adopt takes over the messages of an older version, which kept them by the time of the incident's first notice.
func (rec *quakeRecord) adopt(cards map[string]string) {
	for _, key := range slices.Sorted(maps.Keys(cards)) {
		at, channel, _ := strings.Cut(key, ":")
		unix, err := strconv.ParseInt(at, 10, 64)
		if err != nil {
			continue
		}
		var about *knownQuake
		closest := 2 * time.Minute
		for i := range rec.Quakes {
			for _, e := range []*kma.Earthquake{&rec.Quakes[i].Earthquake, rec.Quakes[i].First} {
				if e == nil {
					continue
				}
				if gap := e.EventTime.Sub(time.Unix(unix, 0)).Abs(); gap < closest {
					about, closest = &rec.Quakes[i], gap
				}
			}
		}
		if about == nil || about.Magnitude == nil {
			continue // KMA does not list it any more
		}
		if about.Incident == 0 {
			about.Incident = rec.incidentOf(about.Earthquake)
		}
		put(&rec.Incidents[about.Incident].Cards, channel, cards[key])
	}
}

// take brings the record up to what KMA lists now, oldest first, and returns what people are to be told, by incident.
func (rec *quakeRecord) take(listed []kma.Earthquake, worth func(kma.Earthquake) bool) map[int64]*quakeNews {
	news := map[int64]*quakeNews{}
	about := func(incident int64) *quakeNews {
		if news[incident] == nil {
			news[incident] = &quakeNews{}
		}
		return news[incident]
	}
	announce := func(q *knownQuake) {
		if n := about(q.Incident); q.EventTime.After(n.latest) {
			n.latest = q.EventTime
		}
	}
	for i, known := range rec.pair(listed) {
		if known < 0 {
			if q := rec.add(listed[i], worth(listed[i])); q.Incident != 0 && !rec.announcedBefore(listed[i]) {
				announce(q)
			}
			continue
		}
		q := &rec.Quakes[known]
		was := q.Earthquake
		if listed[i].OlderThan(was) {
			continue // this answer of KMA lacks a notice it had listed before
		}
		q.Earthquake = listed[i].After(was)
		switch {
		case q.Incident != 0 && !q.SaysSame(was):
			about(q.Incident).corrected = true
		case q.Incident == 0 && worth(q.Earthquake) && !worth(was):
			q.Incident = rec.incidentOf(q.Earthquake)
			announce(q)
		}
	}
	slices.SortStableFunc(rec.Quakes, func(a, b knownQuake) int { return a.EventTime.Compare(b.EventTime) })
	return news
}

// pair finds the known earthquake each listed one is, -1 for a new one. The closest pairs come first and each earthquake
// is in one pair only, so an aftershock a minute later is not taken for the one before it.
func (rec *quakeRecord) pair(listed []kma.Earthquake) []int {
	type match struct {
		gap           time.Duration
		listed, known int
	}
	var all []match
	for i, e := range listed {
		for j, q := range rec.Quakes {
			if gap, ok := e.Apart(q.Earthquake); ok {
				all = append(all, match{gap, i, j})
			}
		}
	}
	slices.SortStableFunc(all, func(a, b match) int { return cmp.Compare(a.gap, b.gap) })
	pairs := slices.Repeat([]int{-1}, len(listed))
	taken := make([]bool, len(rec.Quakes))
	for _, m := range all {
		if pairs[m.listed] < 0 && !taken[m.known] {
			pairs[m.listed], taken[m.known] = m.known, true
		}
	}
	return pairs
}

// forget drops what is too old to matter, and moves the cards that are tried again now from the record to news. The
// earthquakes on one card go together: it may still be corrected for the latest of them.
func (rec *quakeRecord) forget(now time.Time, news map[int64]*quakeNews) {
	old := func(q knownQuake) bool { return now.Sub(q.EventTime) > eqkKept }
	current := map[int64]bool{}
	for _, q := range rec.Quakes {
		if !old(q) {
			current[q.Incident] = q.Incident != 0
		}
	}
	rec.Quakes = slices.DeleteFunc(rec.Quakes, func(q knownQuake) bool { return old(q) && !current[q.Incident] })
	for id, inc := range rec.Incidents {
		if !slices.ContainsFunc(rec.Quakes, func(q knownQuake) bool { return q.Incident == id }) {
			delete(rec.Incidents, id)
			delete(news, id)
			continue
		}
		again := inc.Again
		inc.Again = nil
		maps.DeleteFunc(again, func(_ string, r quakeRetry) bool { return !now.Before(r.Until) })
		if len(again) == 0 {
			continue
		}
		if news[id] == nil {
			news[id] = &quakeNews{}
		}
		news[id].again = again
	}
}

// postQuakes sends each incident's card to the channels it is news for and brings the ones that are there up to date. The
// record learns which messages they are and which channels to try again.
func (s *Service) postQuakes(ctx context.Context, poster ChannelPoster, channels []disasterChannel, rec *quakeRecord, news map[int64]*quakeNews, now time.Time) (sent int) {
	for _, id := range slices.Sorted(maps.Keys(news)) {
		n, inc := news[id], rec.Incidents[id]
		isNews := !n.latest.IsZero()
		var quakes []kma.Earthquake
		for _, q := range rec.Quakes {
			if q.Incident == id {
				quakes = append(quakes, q.Earthquake)
			}
		}
		for _, ch := range channels {
			message := inc.Cards[ch.Channel]
			try, again := n.again[ch.Channel]
			changed := try.Changed || again && (isNews || n.corrected)
			switch {
			case isNews:
				try = quakeRetry{Nonce: cmp.Or(try.Nonce, newOpaqueID()), Left: eqkTries, Until: n.latest.Add(eqkNews)}
			case again:
				try.Left--
			case n.corrected && message != "":
				try = quakeRetry{Left: eqkEdits, Until: now.Add(eqkNews)}
			default:
				continue
			}
			try.Changed = changed
			more := try.Left > 0 && now.Before(try.Until) // the next check can try it again
			card := s.earthquakeCard(ch.Locale, quakes)
			posted, err := postQuake(ctx, poster, ch.Channel, message, try.Nonce, more, &card)
			if err != nil {
				s.Log.Warn("disaster alerts: earthquake post failed", "channel", ch.Channel, "tries_left", try.Left, "err", err)
				if more && (try.Nonce != "" || errclass.Of(err).Retryable()) {
					put(&inc.Again, ch.Channel, try)
				} else if try.Nonce != "" {
					s.LogProblem(ch.Guild, ch.Channel, logDisasterFailed, "", errclass.Of(err))
				}
				continue
			}
			if changed && posted != message {
				// if the first try did arrive, this is its message, with what was known then
				if _, err := postQuake(ctx, poster, ch.Channel, posted, "", false, &card); err != nil {
					put(&inc.Again, ch.Channel, quakeRetry{Left: eqkEdits, Until: now.Add(eqkNews)})
				}
			}
			put(&inc.Cards, ch.Channel, posted)
			sent++
		}
	}
	return sent
}

// postQuake edits the message about an incident in one channel. When there is none, or it cannot be edited, a new one is
// posted; not without a nonce, which means that there is no news, and not as long as the next check can edit it (more).
func postQuake(ctx context.Context, poster ChannelPoster, channel, message, nonce string, more bool, card *action.Card) (string, error) {
	if editor, ok := poster.(ChannelEditor); ok && message != "" {
		if err := editor.EditChannel(ctx, channel, message, card); err == nil || nonce == "" || more && errclass.Of(err).Retryable() {
			return message, err
		}
	}
	if nonce == "" {
		return message, nil
	}
	if p, ok := poster.(CardPoster); ok {
		return p.PostCard(ctx, channel, nonce, card)
	}
	return poster.PostChannel(ctx, channel, "", "", card)
}

// earthquakeCard is an incident's message: its strongest earthquake first, then the latest ones. Where KMA corrected
// itself, a line also says what it reported at first.
func (s *Service) earthquakeCard(locale string, inc []kma.Earthquake) action.Card {
	t := func(key string, args ...any) string { return s.I18n.T(locale, key, args...) }
	number := func(v *float64, digits int) string {
		if v == nil {
			return ""
		}
		return strconv.FormatFloat(*v, 'f', digits, 64)
	}
	strongest := 0
	for i, e := range inc {
		if *e.Magnitude > *inc[strongest].Magnitude {
			strongest = i
		}
	}
	card := action.Card{Title: t("disaster.eqk.title_overseas"), Tone: "quake", Footer: t("disaster.footer", "time", s.Clock.Now().In(kma.KST).Format("01-02 15:04"))}
	line := func(e kma.Earthquake) string {
		first := cmp.Or(e.First, &e)
		was := func(was, now string) string {
			if was == "" || was == now {
				return ""
			}
			return t("disaster.eqk.first", "was", was)
		}
		mag, depth := number(e.Magnitude, 1), number(e.DepthKM, 0)
		l := t("disaster.eqk.line", "mag", mag+was(number(first.Magnitude, 1), mag), "place", e.Location+was(first.Location, e.Location),
			"time", card.At(e.EventTime.In(kma.KST).Format("01-02 15:04"), e.EventTime))
		if depth != "" {
			l += t("disaster.eqk.depth", "km", depth) + was(number(first.DepthKM, 0), depth)
		}
		return l
	}
	var lines []string
	lines = append(lines, "**"+line(inc[strongest])+"**")
	if rem := strings.TrimSpace(inc[strongest].Remark); rem != "" {
		lines = append(lines, clip(rem, 300))
	}
	if len(inc) > 1 {
		lines = append(lines, "", t("disaster.eqk.sequence", "n", len(inc)))
		shown := 0
		for i := len(inc) - 1; i >= 0 && shown < eqkShownEvents; i-- {
			if i == strongest {
				continue
			}
			lines = append(lines, "- "+line(inc[i]))
			shown++
		}
		if rest := len(inc) - 1 - shown; rest > 0 {
			lines = append(lines, t("disaster.eqk.more", "n", rest))
		}
	}
	if inc[strongest].Domestic {
		card.Title = t("disaster.eqk.title_domestic")
	}
	card.Text = strings.Join(lines, "\n")
	return card
}
