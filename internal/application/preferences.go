package application

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"masamong/internal/action"
	"masamong/internal/errcode"
	"masamong/internal/lang"
)

// preferences.set (19장 A35): a person's own settings, kept per Discord account.
//
//	locale          language of the bot's cards and DMs to them ("" = the channel's / Discord's)
//	timezone        IANA zone their subscription times are read in (default: the instance's)
//	quiet_start/end "HH:MM" window in which scheduled DMs wait until it ends
//	weather_region  used by the weather command when they name no place
//
// From Discord a person only reads and changes their own; the console can look anyone up and clear.

func init() {
	featureDDL = append(featureDDL, `CREATE TABLE IF NOT EXISTS user_prefs (
		user_id TEXT PRIMARY KEY,
		locale TEXT NOT NULL DEFAULT '',
		timezone TEXT NOT NULL DEFAULT '',
		quiet_start TEXT NOT NULL DEFAULT '',
		quiet_end TEXT NOT NULL DEFAULT '',
		weather_region TEXT NOT NULL DEFAULT '',
		update_news INTEGER NOT NULL DEFAULT 0,
		updated_at TEXT NOT NULL
	)`)
}

// UserPrefs is one person's settings ("" = not set).
type UserPrefs struct {
	UserID        string `json:"user_id"`
	Locale        string `json:"locale"`
	Timezone      string `json:"timezone"`
	QuietStart    string `json:"quiet_start"`
	QuietEnd      string `json:"quiet_end"`
	WeatherRegion string `json:"weather_region"`
	// UpdateNews is the person's own opt-in to a DM when the bot moves to a new release (updatenews.go).
	UpdateNews bool   `json:"update_news"`
	UpdatedAt  string `json:"updated_at,omitempty"`
}

var hhmm = regexp.MustCompile(`^([01]?\d|2[0-3]):([0-5]\d)$`)

// LocaleFor is the language a person's commands are answered in: the one they saved with their
// preferences, else fallback (the language Discord reported). A command is built, run and drawn in this
// one language.
func (s *Service) LocaleFor(userID, fallback string) string {
	if p := s.userPrefs(userID); p.Locale != "" {
		return p.Locale
	}
	return fallback
}

func (s *Service) userPrefs(userID string) UserPrefs {
	p := UserPrefs{UserID: userID}
	db, err := s.adminDB()
	if err != nil || userID == "" {
		return p
	}
	// beside the writes: a card's button has to be answered within three seconds
	_ = db.Reader().QueryRow(`SELECT locale, timezone, quiet_start, quiet_end, weather_region, update_news, updated_at FROM user_prefs WHERE user_id=?`, userID).
		Scan(&p.Locale, &p.Timezone, &p.QuietStart, &p.QuietEnd, &p.WeatherRegion, &p.UpdateNews, &p.UpdatedAt)
	return p
}

// Location is the zone the person's times are in.
func (s *Service) userLocation(p UserPrefs) *time.Location {
	if z := p.Timezone; z != "" {
		if loc, err := time.LoadLocation(z); err == nil {
			return loc
		} else {
			s.Log.Warn("preferences: unknown user timezone; using the instance timezone", "timezone", z, "err", err)
		}
	}
	return s.instanceZone()
}

// quietUntil returns when a DM due at t may go out: t itself, or the end of the person's quiet window.
func (s *Service) quietUntil(p UserPrefs, t time.Time) time.Time {
	if p.QuietStart == "" || p.QuietEnd == "" || p.QuietStart == p.QuietEnd {
		return t
	}
	loc := s.userLocation(p)
	lt := t.In(loc)
	at := func(v string, day time.Time) time.Time {
		m := hhmm.FindStringSubmatch(v)
		var h, mi int
		fmt.Sscanf(m[1], "%d", &h)
		fmt.Sscanf(m[2], "%d", &mi)
		return time.Date(day.Year(), day.Month(), day.Day(), h, mi, 0, 0, loc)
	}
	start, end := at(p.QuietStart, lt), at(p.QuietEnd, lt)
	if !start.After(end) { // same-day window, e.g. 13:00–14:00
		if !lt.Before(start) && lt.Before(end) {
			return end
		}
		return t
	}
	// overnight window, e.g. 23:00–07:00
	if !lt.Before(start) {
		return end.AddDate(0, 0, 1)
	}
	if lt.Before(end) {
		return end
	}
	return t
}

// applyUserDefaults fills a Discord request's missing inputs from the invoker's settings: their
// language for the reply, and their weather place.
func (s *Service) applyUserDefaults(req action.Request) action.Request {
	if req.Invoker == nil || req.Invoker.UserID == "" {
		return req
	}
	if p := s.userPrefs(req.Invoker.UserID); p.Locale != "" {
		req.Locale = p.Locale
	}
	if req.Action != "weather.query" {
		return req
	}
	in := inputMap(req)
	if strings.TrimSpace(strVal(in, "region", "")) != "" {
		return req
	}
	p := s.userPrefs(req.Invoker.UserID)
	if p.WeatherRegion == "" {
		return req
	}
	in["region"] = p.WeatherRegion
	in["region_source"] = "user" // the person's own place, not an assumption
	req.Input, _ = json.Marshal(in)
	return req
}

func (s *Service) preferencesAction(req action.Request) action.Result {
	in := inputMap(req)
	userID := strVal(in, "user_id", "")
	fromDiscord := req.Invoker != nil && req.Invoker.UserID != ""
	if fromDiscord {
		userID = req.Invoker.UserID
	}
	if userID == "" {
		return s.preferencesList(req)
	}
	p := s.userPrefs(userID)
	changed := false
	if boolVal(in, "reset") {
		p = UserPrefs{UserID: userID, UpdateNews: p.UpdateNews} // the news subscription has its own command
		changed = true
	}
	for _, f := range []struct {
		key   string
		dst   *string
		wrong string // the sentence about a value that cannot be used
		ok    func(string) bool
	}{
		{"locale", &p.Locale, "prefs.bad_language", s.speaks},
		{"timezone", &p.Timezone, "prefs.bad_timezone", func(v string) bool { _, err := time.LoadLocation(v); return err == nil }},
		{"quiet_start", &p.QuietStart, "prefs.quiet_pair", hhmm.MatchString},
		{"quiet_end", &p.QuietEnd, "prefs.quiet_pair", hhmm.MatchString},
		{"weather_region", &p.WeatherRegion, "prefs.region_long", func(v string) bool { return len([]rune(v)) <= 40 }},
	} {
		v, given := in[f.key]
		if !given {
			continue
		}
		val := ""
		if v != nil {
			val = strings.TrimSpace(fmt.Sprint(v))
		}
		if val != "" && !f.ok(val) {
			return s.refuse(req, errcode.InvalidInput, f.wrong, "value", clip(val, 40), "list", languageNames())
		}
		*f.dst, changed = val, true
	}
	if (p.QuietStart == "") != (p.QuietEnd == "") {
		return s.refuse(req, errcode.InvalidInput, "prefs.quiet_pair")
	}
	if changed {
		db, err := s.adminDB()
		if err != nil {
			return s.failErr(req, errcode.IO, "error.storage", err, nil)
		}
		p.UpdatedAt = s.Clock.Now().UTC().Format(time.RFC3339)
		err = db.WithWriter(func(tx *sql.Tx) error {
			if p == (UserPrefs{UserID: userID, UpdatedAt: p.UpdatedAt}) {
				_, err := tx.Exec(`DELETE FROM user_prefs WHERE user_id=?`, userID)
				return err
			}
			_, err := tx.Exec(`INSERT INTO user_prefs(user_id, locale, timezone, quiet_start, quiet_end, weather_region, update_news, updated_at) VALUES(?,?,?,?,?,?,?,?)
				ON CONFLICT(user_id) DO UPDATE SET locale=excluded.locale, timezone=excluded.timezone, quiet_start=excluded.quiet_start,
				quiet_end=excluded.quiet_end, weather_region=excluded.weather_region, update_news=excluded.update_news, updated_at=excluded.updated_at`,
				userID, p.Locale, p.Timezone, p.QuietStart, p.QuietEnd, p.WeatherRegion, p.UpdateNews, p.UpdatedAt)
			return err
		})
		if err != nil {
			return s.failErr(req, errcode.IO, "error.storage", err, nil)
		}
	}
	if fromDiscord { // the answer to "speak Japanese" is in Japanese, and without a choice in the language they get then
		req.Locale = cmp.Or(p.Locale, req.Invoker.DefaultLocale, req.Locale)
	}
	unset := s.msg(req, "prefs.unset")
	or := func(v string) string {
		if v == "" {
			return unset
		}
		return v
	}
	quiet := unset
	if p.QuietStart != "" {
		quiet = p.QuietStart + "–" + p.QuietEnd
	}
	card := action.Card{Title: s.msg(req, "prefs.title"), Tone: "neutral", Ephemeral: true, Footer: s.msg(req, "prefs.help"), Fields: []action.CardField{
		{Name: s.msg(req, "prefs.weather_region"), Value: or(p.WeatherRegion), Inline: true},
		{Name: s.msg(req, "prefs.timezone"), Value: or(p.Timezone), Inline: true},
		{Name: s.msg(req, "prefs.quiet"), Value: quiet, Inline: true},
		{Name: s.msg(req, "prefs.locale"), Value: or(languageName(p.Locale)), Inline: true},
	}}
	if changed {
		card.Title, card.Tone = s.msg(req, "prefs.saved"), "ok"
	}
	return action.WithCard(action.OK(req, map[string]any{"prefs": p, "changed": changed}), card)
}

// speaks reports whether the bot has texts in the language of tag.
func (s *Service) speaks(tag string) bool {
	tag = lang.Normalize(tag)
	return tag != "" && s.I18n.Resolve(tag) == tag
}

// languageName is what a language calls itself; a tag without a language pack stays as it is.
func languageName(tag string) string {
	if p, ok := lang.Get(tag); ok {
		return p.Name
	}
	return tag
}

// languageNames are the languages the bot speaks, each in its own words.
func languageNames() string {
	var names []string
	for _, tag := range lang.Available() {
		names = append(names, languageName(tag))
	}
	return strings.Join(names, ", ")
}

// preferencesList is everyone's settings (console).
func (s *Service) preferencesList(req action.Request) action.Result {
	db, err := s.adminDB()
	if err != nil {
		return s.failErr(req, errcode.IO, "error.storage", err, nil)
	}
	rows, err := db.Reader().Query(`SELECT user_id, locale, timezone, quiet_start, quiet_end, weather_region, update_news, updated_at FROM user_prefs ORDER BY updated_at DESC LIMIT 500`)
	if err != nil {
		return s.failErr(req, errcode.IO, "error.storage", err, nil)
	}
	defer rows.Close()
	list := []UserPrefs{}
	for rows.Next() {
		var p UserPrefs
		if rows.Scan(&p.UserID, &p.Locale, &p.Timezone, &p.QuietStart, &p.QuietEnd, &p.WeatherRegion, &p.UpdateNews, &p.UpdatedAt) == nil {
			list = append(list, p)
		}
	}
	return action.OK(req, map[string]any{"users": list})
}
