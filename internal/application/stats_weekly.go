package application

import (
	"context"
	"database/sql"
	"slices"
	"time"

	"masamong/internal/action"
	"masamong/internal/errcode"
	"masamong/internal/storage"
)

// How much the members use the bot, week by week (stats.weekly): an operator who sees single days does not notice that
// people have stopped calling it, or that a change made the answers twice as long. Counts only, and none that would say
// who is meant.

const (
	usageWeeks       = 12
	usageQuietDays   = 14 // somebody who used to call and has not in these days counts as having stopped
	usageRegularDays = 28 // the days before them; "used to" is in two of these weeks or more
	usageFewCallers  = 5  // with fewer people than this, such a count would name them
)

// usageWeek is what the members did in one week.
type usageWeek struct {
	From        string   `json:"from"` // its Monday
	Calls       int      `json:"calls"`
	Callers     int      `json:"callers"`
	Messages    int      `json:"messages"`                // of everybody, in the same rooms
	Per100      *float64 `json:"calls_per_100,omitempty"` // calls for every 100 messages; none without messages
	AnswerChars int      `json:"answer_chars,omitempty"`  // the middle length of an answer; none when it is not known
	Partial     bool     `json:"partial,omitempty"`       // the running week, or one in which the records begin
}

// memberCalls picks the turns in which a member turned to the bot in a room: not the bot's own remarks, not the runs of
// tasks, not a message that only had its name in it. Turns from before trigger_kind was recorded count as calls.
const memberCalls = `lab=0 AND guild_id<>'' AND outcome NOT IN ('not_addressed','reacted') AND trigger_kind NOT IN ('chime_in','banter','scheduled')`

// statsWeekly answers stats.weekly {guild_id, channel_id}: the last twelve weeks of all rooms, of a server, or of one
// room with its threads.
func (s *Service) statsWeekly(ctx context.Context, req action.Request) action.Result {
	db, err := s.adminDB()
	if err != nil {
		return s.adminDBFail(req, err)
	}
	in := inputMap(req)
	zone := s.instanceZone()
	u := newWeeklyUse(s.Clock.Now().In(zone))
	if err := u.read(ctx, db, strVal(in, "guild_id", ""), strVal(in, "channel_id", "")); err != nil {
		return s.failErr(req, errcode.IO, "error.storage", err, nil)
	}
	out := map[string]any{"weeks": u.list(), "timezone": zone.String(), "quiet_days": usageQuietDays}
	if regular, stopped, ok := u.stopped(); ok {
		out["regulars"], out["stopped"] = regular, stopped
	}
	return action.OK(req, out)
}

// weeklyUse collects the days of the last weeks. Days are calendar days of the instance's time zone, as the records
// have them, and are counted at noon UTC so that no change of the clocks moves one.
type weeklyUse struct {
	today, monday time.Time // monday starts the first week
	weeks         []usageWeek
	callers       []map[string]bool
	lengths       [][]int
	calls         map[string][]time.Time // by person
	whole         time.Time              // from this day on both turns and messages were recorded
	turnsSince    time.Time              // the first day with a turn
}

func newWeeklyUse(now time.Time) *weeklyUse {
	u := &weeklyUse{today: time.Date(now.Year(), now.Month(), now.Day(), 12, 0, 0, 0, time.UTC), weeks: make([]usageWeek, usageWeeks),
		callers: make([]map[string]bool, usageWeeks), lengths: make([][]int, usageWeeks), calls: map[string][]time.Time{}}
	sinceMonday := (int(u.today.Weekday()) + 6) % 7
	u.monday = u.today.AddDate(0, 0, -sinceMonday-7*(usageWeeks-1))
	for i := range u.weeks {
		u.weeks[i].From = u.monday.AddDate(0, 0, 7*i).Format(time.DateOnly)
		u.callers[i] = map[string]bool{}
	}
	return u
}

// week is the place of a recorded day in the list, or -1.
func (u *weeklyUse) week(day string) (int, time.Time) {
	t, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return -1, t
	}
	t = t.Add(12 * time.Hour)
	if t.Before(u.monday) || t.After(u.today) {
		return -1, t
	}
	return int(t.Sub(u.monday).Hours()) / (24 * 7), t
}

func (u *weeklyUse) read(ctx context.Context, db *storage.Store, guild, channel string) error {
	room, args := "", []any{u.weeks[0].From}
	if guild != "" {
		room, args = " AND guild_id=?", append(args, guild)
	}
	if channel != "" {
		room, args = room+" AND (channel_id=? OR channel_id IN (SELECT thread_id FROM channel_threads WHERE parent_id=?))", append(args, channel, channel)
	}
	each := func(query string, args []any, row func(*sql.Rows) error) error {
		rows, err := db.Reader().QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			if err := row(rows); err != nil {
				return err
			}
		}
		return rows.Err()
	}
	if err := each(`SELECT day, speaker_ref, COUNT(*) FROM turn_log WHERE `+memberCalls+` AND day>=?`+room+` GROUP BY day, speaker_ref`, args, func(r *sql.Rows) error {
		var day, person string
		var n int
		if err := r.Scan(&day, &person, &n); err != nil {
			return err
		}
		if i, at := u.week(day); i >= 0 {
			u.weeks[i].Calls += n
			if person != "" {
				u.callers[i][person] = true
				u.calls[person] = append(u.calls[person], at)
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if err := each(`SELECT day, answer_chars FROM turn_log WHERE `+memberCalls+` AND answer_chars>0 AND day>=?`+room, args, func(r *sql.Rows) error {
		var day string
		var n int
		if err := r.Scan(&day, &n); err != nil {
			return err
		}
		if i, _ := u.week(day); i >= 0 {
			u.lengths[i] = append(u.lengths[i], n)
		}
		return nil
	}); err != nil {
		return err
	}
	if err := each(`SELECT day, SUM(n) FROM activity_counts WHERE day>=?`+room+` GROUP BY day`, args, func(r *sql.Rows) error {
		var day string
		var n int
		if err := r.Scan(&day, &n); err != nil {
			return err
		}
		if i, _ := u.week(day); i >= 0 {
			u.weeks[i].Messages += n
		}
		return nil
	}); err != nil {
		return err
	}
	// since when there are records at all, in any room
	return each(`SELECT * FROM (SELECT 'turns', day FROM turn_log WHERE lab=0 ORDER BY day LIMIT 1) AS t
		UNION ALL SELECT * FROM (SELECT 'messages', day FROM activity_counts ORDER BY day LIMIT 1) AS m`, nil, func(r *sql.Rows) error {
		var kind, day string
		if err := r.Scan(&kind, &day); err != nil {
			return err
		}
		_, at := u.week(day)
		if kind == "turns" {
			u.turnsSince = at
		}
		if at.After(u.whole) {
			u.whole = at
		}
		return nil
	})
}

// list is the weeks from the first one with anything in it.
func (u *weeklyUse) list() []usageWeek {
	for i := range u.weeks {
		w := &u.weeks[i]
		w.Callers = len(u.callers[i])
		if w.Messages > 0 {
			ratio := 100 * float64(w.Calls) / float64(w.Messages)
			w.Per100 = &ratio
		}
		if n := len(u.lengths[i]); n > 0 {
			slices.Sort(u.lengths[i])
			w.AnswerChars = (u.lengths[i][(n-1)/2] + u.lengths[i][n/2]) / 2
		}
		monday := u.monday.AddDate(0, 0, 7*i)
		w.Partial = i == len(u.weeks)-1 || monday.Before(u.whole)
	}
	first := slices.IndexFunc(u.weeks, func(w usageWeek) bool { return w.Calls+w.Messages > 0 })
	if first < 0 {
		return []usageWeek{}
	}
	return u.weeks[first:]
}

// stopped counts the people who used to call the bot, and those of them who have not in the last days. ok is false where
// the records do not go back far enough, or where so few people called that the count would name them.
func (u *weeklyUse) stopped() (regular, stopped int, ok bool) {
	quiet := u.today.AddDate(0, 0, 1-usageQuietDays) // the first of the last days
	from := quiet.AddDate(0, 0, -usageRegularDays)
	callers := 0
	for _, days := range u.calls {
		weeks, since := map[int]bool{}, false
		for _, day := range days {
			switch {
			case !day.Before(quiet):
				since = true
			case !day.Before(from):
				weeks[int(quiet.Sub(day).Hours()-1)/(24*7)] = true
			}
		}
		if len(weeks) > 0 {
			callers++
		}
		if len(weeks) >= 2 {
			regular++
			if !since {
				stopped++
			}
		}
	}
	return regular, stopped, callers >= usageFewCallers && !u.turnsSince.IsZero() && !u.turnsSince.After(from)
}
