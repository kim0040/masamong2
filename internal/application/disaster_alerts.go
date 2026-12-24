package application

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"

	"masamong/internal/action"
	"masamong/internal/config"
	"masamong/internal/errclass"
	"masamong/internal/providers/kma"
)

// Disaster alerts: the bot watches the Korea Meteorological Administration on its own and announces
// what it finds in the channels it answers in, as the previous bot did. Earthquakes are checked every
// minute; weather warnings every five, and after a failure the next minute (disaster_checks.go).
//
//   - Earthquakes (disaster_earthquakes.go): notices KMA marks 국내영향없음 are skipped, then the magnitude
//     floors (disaster_alerts.earthquake_min_domestic / _overseas, 4.0 and 7.0). Earthquakes within 72 hours
//     and 150 km of an incident's first one are one incident: its message in each channel is edited as
//     aftershocks come and when KMA corrects its numbers, a new incident gets a new message. What KMA has
//     listed is remembered and stored before sending, so a restart or a failed channel never announces an
//     earthquake twice. The first check only remembers: what was already published before the bot started
//     watching is not announced.
//   - Weather warnings: each room selects its watch level by KMA area; sea areas also require
//     disaster_alerts.marine. A warning that appears is announced as issued, one that
//     disappears as lifted. A rise in level for the same area and kind is one upgrade. The first check only
//     records what is active, and so does the first check on a set an older build stored.
//
// disaster_alerts.enabled / .warnings switch them off for the instance, a channel's disaster_alerts:
// off for that channel; the scheduler skips everything while the bot is paused.

const warningEvery = 5 * time.Minute

// disasterChannel is one channel announcements go to, with its server's language.
type disasterChannel struct {
	Guild, Channel, Locale string
	WatchLevel             map[string]int
}

// disasterChannels are the channels announcements go to now: disasterRooms minus the paused ones.
func (s *Service) disasterChannels(doc config.Document) []disasterChannel {
	pause := s.pauseState()
	if pause.All {
		return nil
	}
	return slices.DeleteFunc(disasterRooms(doc), func(ch disasterChannel) bool { return pause.Channels[ch.Guild+":"+ch.Channel] })
}

// disasterRooms are the channels the bot answers in on approved servers, minus those that turned
// announcements off. doc is the configuration snapshot the caller also reads its switches from.
func disasterRooms(doc config.Document) []disasterChannel {
	var out []disasterChannel
	for gid, g := range doc.Guilds {
		if !disasterGuildAllowed(doc, gid) {
			continue
		}
		loc := g.Locale
		if loc == "" {
			loc = doc.I18n.DefaultLocale
		}
		for cid, c := range g.Channels {
			if c.Respond == "off" || c.DisasterAlerts == "off" {
				continue
			}
			out = append(out, disasterChannel{Guild: gid, Channel: cid, Locale: loc, WatchLevel: c.WatchLevel})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Guild+out[i].Channel < out[j].Guild+out[j].Channel })
	return out
}

// disasterGuildAllowed is GuildAllowed read from doc, the check's configuration snapshot, so a server's
// approval never comes from another revision than its rooms. Keep it in step with GuildAllowed.
func disasterGuildAllowed(doc config.Document, guildID string) bool {
	return guildID == "" || !doc.Access.ApprovalRequired() || slices.Contains(doc.Access.Servers, guildID) || guildConfigured(doc, guildID)
}

// disasterFeatureOff is whether the features.disasters master switch (setup turns it off on installs
// outside Korea) is off; an unset switch is on.
func disasterFeatureOff(doc config.Document) bool {
	on, set := doc.Features["disasters"]
	return set && !on
}

// disasterAlertsOn is whether the bot posts disaster alerts on its own: the instance's alert switch
// and the features.disasters switch (off on installs outside Korea) must both be on. The watcher and the
// status Action read it the same way.
func disasterAlertsOn(doc config.Document) bool {
	return !disasterFeatureOff(doc) && doc.DisasterAlerts.On()
}

// disasterTick is one scheduler minute: earthquakes, and the warnings when they are due.
func (s *Service) disasterTick(ctx context.Context) {
	// one configuration snapshot for the whole check: the rooms' levels and the instance switches
	// (warnings, marine, magnitudes) always come from the same revision
	doc := s.Doc()
	cfg := doc.DisasterAlerts
	if s.practice || s.Store == nil || !disasterAlertsOn(doc) {
		return
	}
	r := s.Registry()
	if r == nil || r.KMA == nil || !r.KMA.Configured() || s.Discord() == nil || !s.Discord().Connected() {
		return
	}
	poster, ok := s.Discord().(ChannelPoster)
	if !ok {
		return
	}
	channels := s.disasterChannels(doc)
	if len(channels) == 0 {
		return
	}
	now := s.Clock.Now()
	s.runDisasterCheck(ctx, now, earthquakeCheck, func() (int, error) { return s.earthquakeTick(ctx, poster, channels, cfg) })
	// after a restart the warnings are asked for at once, which is harmless: the stored active set is what
	// announcements compare with
	if cfg.WarningsOn() && s.disasterState().Warning.due(now) {
		s.runDisasterCheck(ctx, now, warningCheck, func() (int, error) { return s.warningTick(ctx, poster, channels, doc) })
	}
}

// ---------------------------------------------------------------------------
// Weather warnings
// ---------------------------------------------------------------------------

// All rooms compare the same KMA observations, including advisories below a room's watch level.
type warningSnapshot map[string]kma.Warning

// warningStateVersion marks what the warning check stores in disaster:wrn_active. Builds before room
// watch levels stored a bare map that kept only what the global warning_regions and marine switches
// let through, so it cannot say which advisories were already in force. The first check that finds
// such a set (or any set without this version) records everything in force again and announces
// nothing, whatever the rooms are set to.
const warningStateVersion = 2

// warningState is what one warning check leaves for the next.
type warningState struct {
	Version int             `json:"version"`
	Active  warningSnapshot `json:"active"`
	// Sent is, for each area and kind in Active, the level each room (by channel ID) was last told is
	// in force. A lift goes only to the rooms told about that level, and an entry ends with its warning.
	Sent map[string]map[string]string `json:"sent,omitempty"`
}

// warningKey is the area and kind a warning's level belongs to.
func warningKey(w kma.Warning) string { return w.RegionCode + "|" + w.Kind }

// Lower levels are cumulative. Other advisories and warnings require level 5.
var warningWatchLevels = map[string]map[string]int{
	"N": {"2": 2, "3": 2},            // 지진해일
	"H": {"2": 4, "3": 3, "중대경보": 3}, // 폭염
	"S": {"2": 4, "3": 3},            // 대설
	"C": {"2": 4, "3": 3},            // 한파
	"T": {"2": 4, "3": 3},            // 태풍
	"R": {"3": 3},                    // 호우
	"O": {"3": 3},                    // 폭풍해일
	"Y": {"3": 4},                    // 황사
	"V": {"3": 4},                    // 풍랑
	"W": {"3": 4},                    // 강풍
}

func (ch disasterChannel) watches(w kma.Warning) bool {
	required := warningWatchLevels[w.Kind][w.Level]
	if required == 0 {
		required = 5
	}
	for _, region := range []string{w.RegionCode, w.Region, w.ParentCode, w.Parent} {
		if level, ok := ch.WatchLevel[region]; ok {
			return level >= required
		}
	}
	return false // unconfigured regions are level 1, earthquakes only
}

// Rank orders the levels locally. KMA sends the heat emergency as the literal "중대경보".
func warningRank(w kma.Warning) int {
	switch w.Level {
	case "2":
		return 2
	case "3":
		return 3
	case "중대경보":
		if w.Kind == "H" {
			return 4
		}
	}
	return 0
}

func warningCancelled(command string) bool {
	switch command {
	case "해제", "대치해제", "변경해제", "3", "4", "7":
		return true
	}
	return false
}

// warningLater says a takes effect after b, or at the same time but was announced later.
func warningLater(a, b kma.Warning) bool {
	return a.Effective > b.Effective || a.Effective == b.Effective && a.Announced > b.Announced
}

func (snapshot warningSnapshot) record(w kma.Warning) {
	key := warningKey(w)
	old := snapshot[key]
	if w.Effective < old.Effective || (w.Effective == old.Effective && w.Announced < old.Announced) {
		return
	}
	if w.Effective == old.Effective && w.Announced == old.Announced && warningRank(w) < warningRank(old) {
		return
	}
	snapshot[key] = w
}

// warningTick announces changes to the active level of each area's warning. doc is the check's
// configuration snapshot, the one channels were chosen from. It reads what KMA has in force, decides
// what changed against the stored set, sends the cards and records which rooms were told.
func (s *Service) warningTick(ctx context.Context, poster ChannelPoster, channels []disasterChannel, doc config.Document) (int, error) {
	all, err := s.readWarnings(ctx)
	if err != nil {
		return 0, err
	}
	current, cancelled := activeWarnings(all)
	var raw json.RawMessage
	seen, err := s.kvGet("disaster:wrn_active", &raw)
	if err != nil {
		return 0, err
	}
	var stored warningState
	if seen && (json.Unmarshal(raw, &stored) != nil || stored.Version != warningStateVersion) {
		// an older build's set: what it left out may have been in force for hours, so nothing is news yet
		s.Log.Info("disaster alerts: older warning state replaced; what is in force now is the starting point", "active", len(current))
		// It also kept no record of which rooms it told, so nothing in force now is counted as told: those
		// warnings end without a lift, as the starting point of a first check does.
		return 0, s.kvSet("disaster:wrn_active", warningState{Version: warningStateVersion, Active: current})
	}
	before := stored.Active
	if before == nil {
		before = warningSnapshot{}
	}
	// A room removed from the configuration, or one that watches no area any more (earthquakes only), is
	// told nothing more about weather: what it was told is dropped and it gets no lift. Lifts read told,
	// the stored record without those rooms.
	told := toldWatching(stored.Sent, watchingRooms(doc))
	next := warningState{Version: warningStateVersion, Active: current, Sent: deliveriesInForce(told, current)}
	// the set is stored only when it changed (or on the first check): most checks find the same warnings.
	// It is stored before anything is sent, so a crash or a failed channel never repeats a card.
	if !seen || !reflect.DeepEqual(before, current) || !reflect.DeepEqual(stored.Sent, next.Sent) {
		if err := s.kvSet("disaster:wrn_active", next); err != nil {
			return 0, err
		}
	}
	if !seen {
		return 0, nil // first check: what is already in force is the starting point
	}
	groups := warningChanges(current, before, cancelled, doc.DisasterAlerts.Marine)
	sent, recorded := s.postWarnings(ctx, poster, channels, groups, told, &next)
	if recorded {
		if err := s.kvSet("disaster:wrn_active", next); err != nil {
			s.Log.Warn("disaster alerts: could not record where warnings were announced", "err", err)
		}
	}
	return sent, nil
}

// readWarnings asks KMA for every warning row it lists now and remembers the areas it named.
func (s *Service) readWarnings(ctx context.Context) ([]kma.Warning, error) {
	r := s.Registry()
	if err := r.reserve(r.kmaID); err != nil {
		return nil, err
	}
	asked := time.Now()
	all, err := r.kmaForChecks().ActiveWarnings(ctx)
	s.noteKMA(ctx, kmaWarnings, time.Since(asked), err)
	s.noteProvider(r.kmaID, err)
	if err != nil {
		return nil, err
	}
	s.learnWarningAreas(all)
	return all, nil
}

// activeWarnings reduces KMA's rows to the level in force for each area and kind (current) and the
// latest cancellation of each (cancelled).
func activeWarnings(all []kma.Warning) (current, cancelled warningSnapshot) {
	current = warningSnapshot{}
	cancelled = warningSnapshot{}
	issued := map[string]kma.Warning{}   // the latest issue of each area, kind and level
	released := map[string]kma.Warning{} // the latest cancellation of each area, kind and level
	for _, w := range all {
		rank := warningRank(w)
		if rank == 0 {
			continue
		}
		latest := issued
		if warningCancelled(w.Command) {
			cancelled.record(w)
			latest = released
		}
		if l, ok := latest[warningKey(w)+"|"+w.Level]; !ok || warningLater(w, l) {
			latest[warningKey(w)+"|"+w.Level] = w
		}
	}
	// A release of a level published after its issue ends that level, even when the response still
	// lists the issue; another level of the same area and kind that is still issued stays in force.
	for k, w := range issued {
		if r, ok := released[k]; ok && warningLater(r, w) {
			continue
		}
		current.record(w)
	}
	return current, cancelled
}

// watchingRooms are the configured rooms that watch at least one area.
func watchingRooms(doc config.Document) map[string]bool {
	watching := map[string]bool{}
	for _, g := range doc.Guilds {
		for id, c := range g.Channels {
			if len(c.WatchLevel) > 0 {
				watching[id] = true
			}
		}
	}
	return watching
}

// toldWatching is the stored record of what each room was told, without the rooms that no longer watch.
func toldWatching(sent map[string]map[string]string, watching map[string]bool) map[string]map[string]string {
	told := map[string]map[string]string{}
	for k, rooms := range sent {
		for room, level := range rooms {
			if watching[room] {
				if told[k] == nil {
					told[k] = map[string]string{}
				}
				told[k][room] = level
			}
		}
	}
	return told
}

// deliveriesInForce keeps what each room was told only for the level still in force: a level that ended
// is gone with its lift, whether or not the lift reached the room, and a later issue of it needs its own
// delivery. It is nil when nothing is kept.
func deliveriesInForce(told map[string]map[string]string, current warningSnapshot) map[string]map[string]string {
	var kept map[string]map[string]string
	for k, rooms := range told {
		w, ok := current[k]
		if !ok {
			continue
		}
		for room, level := range rooms {
			if level != w.Level {
				continue
			}
			kept = noteDelivery(kept, k, room, level)
		}
	}
	return kept
}

// noteDelivery records that room was told level for the area and kind k, making the maps it needs.
func noteDelivery(sent map[string]map[string]string, k, room, level string) map[string]map[string]string {
	if sent == nil {
		sent = map[string]map[string]string{}
	}
	if sent[k] == nil {
		sent[k] = map[string]string{}
	}
	sent[k][room] = level
	return sent
}

// warningGroup is one card's worth of changes: one kind, level and change, and for an issue or an
// upgrade one effective time.
type warningGroup struct {
	kind, level, change, from string
	warnings                  []kma.Warning
	at                        string
}

// warningChanges compares the levels in force with the stored set and groups what changed into cards,
// in the order they are sent. Sea areas are left out unless marine is on.
func warningChanges(current, before, cancelled warningSnapshot, marine bool) []*warningGroup {
	groups := map[string]*warningGroup{}
	add := func(w kma.Warning, change, from string) {
		if !marine && strings.HasPrefix(w.RegionCode, "S") {
			return
		}
		k := strings.Join([]string{w.KindName, w.LevelName, change, from}, "|")
		if change != "lifted" {
			k += "|" + w.Effective // one card shows one effective time
		}
		g := groups[k]
		if g == nil {
			g = &warningGroup{kind: w.KindName, level: w.LevelName, change: change, from: from, at: w.Effective}
			groups[k] = g
		}
		g.warnings = append(g.warnings, w)
	}
	for k, w := range current {
		old, was := before[k]
		// Both commands can fall between polls. An explicit cancellation at the same
		// effective time supplies the old level even if the advisory was never observed.
		if ended, ok := cancelled[k]; !was && ok && w.Effective != "" && ended.Effective == w.Effective && warningRank(ended) < warningRank(w) {
			old, was = ended, true
		}
		switch {
		case !was:
			add(w, "issued", "")
		case warningRank(w) > warningRank(old):
			add(w, "upgraded", old.LevelName)
		case old.Level != w.Level:
			add(old, "lifted", "")
			add(w, "issued", "")
		}
	}
	for k, w := range before {
		if _, still := current[k]; !still {
			add(w, "lifted", "")
		}
	}
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	ordered := make([]*warningGroup, 0, len(keys))
	for _, k := range keys {
		ordered = append(ordered, groups[k])
	}
	return ordered
}

// shownTo is the part of a card's warnings a room hears about: a lift goes to the rooms that were told
// this level is in force, an issue or an upgrade to the rooms whose levels include it.
func (g *warningGroup) shownTo(ch disasterChannel, told map[string]map[string]string) []kma.Warning {
	var shown []kma.Warning
	for _, w := range g.warnings {
		if g.change == "lifted" && told[warningKey(w)][ch.Channel] == w.Level || g.change != "lifted" && ch.watches(w) {
			shown = append(shown, w)
		}
	}
	return shown
}

// postWarnings sends each card to the rooms it concerns and notes in next which rooms were told an
// issue or an upgrade. It reports how many cards went out and whether next gained a delivery.
func (s *Service) postWarnings(ctx context.Context, poster ChannelPoster, channels []disasterChannel, groups []*warningGroup, told map[string]map[string]string, next *warningState) (sent int, recorded bool) {
	for _, g := range groups {
		for _, ch := range channels {
			shown := g.shownTo(ch, told)
			if len(shown) == 0 {
				continue
			}
			card := s.warningCard(g, shown, ch.Locale)
			if _, err := poster.PostChannel(ctx, ch.Channel, "", "", &card); err != nil {
				s.Log.Warn("disaster alerts: warning post failed", "channel", ch.Channel, "err", err)
				s.LogProblem(ch.Guild, ch.Channel, logDisasterFailed, "", errclass.Of(err))
				continue
			}
			sent++
			if g.change == "lifted" {
				continue // the ended level's deliveries were already left out of next
			}
			for _, w := range shown {
				next.Sent = noteDelivery(next.Sent, warningKey(w), ch.Channel, w.Level)
				recorded = true
			}
		}
	}
	return sent, recorded
}

// warningCard is the card one room gets for a group: the regions it hears about, sorted, and for an
// issue or an upgrade the time it takes effect.
func (s *Service) warningCard(g *warningGroup, shown []kma.Warning, locale string) action.Card {
	regions := make([]string, 0, len(shown))
	for _, w := range shown {
		regions = append(regions, w.Region)
	}
	sort.Strings(regions)
	t := func(key string, args ...any) string { return s.I18n.T(locale, key, args...) }
	title := t("disaster.wrn."+g.change, "kind", g.kind, "level", g.level, "from", g.from)
	tone := "warn"
	if g.change == "lifted" {
		tone = "ok"
	}
	card := action.Card{Title: title, Text: clip(strings.Join(regions, ", "), 1500), Tone: tone, Footer: t("disaster.footer", "time", s.Clock.Now().In(kma.KST).Format("01-02 15:04"))}
	if at, ok := warningTime(g.at); ok && g.change != "lifted" {
		card.Text += "\n" + t("disaster.wrn.effective", "time", card.At(at.Format("01-02 15:04"), at))
	}
	return card
}

// warningAreasMax bounds the area names and codes the watcher remembers; KMA has a few hundred areas.
const warningAreasMax = 4000

// learnWarningAreas remembers every area code and name KMA reports (an area and the area it belongs
// to), each pointing at "name (code)". The bot ships no KMA area list, so this is what the console
// checks a room's watch_level keys against. It writes only when a new name or code appears.
func (s *Service) learnWarningAreas(all []kma.Warning) {
	known := s.warningAreas()
	added := false
	for _, w := range all {
		for _, area := range [][2]string{{w.RegionCode, w.Region}, {w.ParentCode, w.Parent}} {
			label := area[1] + " (" + area[0] + ")"
			if area[0] == "" || area[1] == "" {
				label = area[0] + area[1]
			}
			for _, key := range area {
				if key != "" && known[key] == "" && len(known) < warningAreasMax {
					known[key] = label
					added = true
				}
			}
		}
	}
	if added {
		if err := s.kvSet("disaster:wrn_areas", known); err != nil {
			s.Log.Warn("disaster alerts: could not remember KMA areas", "err", err)
		}
	}
}

// watchLevelCheck is a room's watch_areas for the console: which of its watch_level keys match an
// area KMA has reported so far ("matched": key → "name (code)"). A key that matches nothing yet is
// saved as it is, and the console flags it: it may be misspelled, or its area has had no warning since
// the bot began watching. "suggestions" holds the names of the known areas such a key may mean, the
// nearest first. "checked" is false until the watcher has seen any area at all.
func (s *Service) watchLevelCheck(levels map[string]int) map[string]any {
	if len(levels) == 0 {
		return nil
	}
	known := s.warningAreas()
	matched, suggestions := map[string]string{}, map[string][]string{}
	var areas []knownArea
	for key := range levels {
		if label := known[key]; label != "" {
			matched[key] = label
			continue
		}
		if areas == nil {
			areas = knownAreas(known)
		}
		for _, m := range suggestAreas(key, areas) {
			suggestions[key] = append(suggestions[key], m.name)
		}
	}
	return map[string]any{"checked": len(known) > 0, "matched": matched, "suggestions": suggestions}
}

// warningTime reads TM_EF (YYYYMMDDHHMM).
func warningTime(raw string) (time.Time, bool) {
	t, err := time.ParseInLocation("200601021504", strings.TrimSpace(raw), kma.KST)
	return t, err == nil
}

// ---------------------------------------------------------------------------
// disasters.alerts (console status)
// ---------------------------------------------------------------------------

// disasterWaiting is why the bot checks nothing now ("" while it does).
func (s *Service) disasterWaiting(doc config.Document) string {
	r := s.Registry()
	switch {
	case !doc.DisasterAlerts.On():
		return "off"
	case disasterFeatureOff(doc):
		return "feature_off"
	case r == nil || r.KMA == nil || !r.KMA.Configured():
		return "no_kma_key"
	case s.Discord() == nil || !s.Discord().Connected():
		return "discord_offline"
	case len(s.disasterChannels(doc)) == 0:
		return "no_channels"
	}
	return ""
}

// disasterAlertsStatus is what the watcher does, how its checks are doing and why it waits. With areas it
// also lists the KMA areas the watcher knows, which the console offers while a room's area is typed.
func (s *Service) disasterAlertsStatus(req action.Request) action.Result {
	st, now := s.disasterState(), s.Clock.Now()
	state := map[string]any{"earthquake": st.Earthquake.view(now), "warning": st.Warning.view(now)}
	// the last checks, successful or not; each check's last_ok_at is the last one KMA answered
	for key, at := range map[string]time.Time{"checked_at": st.Earthquake.triedAt, "warnings_checked_at": st.Warning.triedAt} {
		if !at.IsZero() {
			state[key] = at.UTC().Format(time.RFC3339)
		}
	}
	if st.LastSentAt != "" {
		state["last_sent_at"], state["last_sent_kind"], state["last_sent_channels"] = st.LastSentAt, st.LastSentKind, st.LastSentCount
	}
	doc := s.Doc()
	cfg := doc.DisasterAlerts
	regions := cfg.WarningRegions
	if regions == nil {
		regions = []string{}
	}
	// the console binds its switches to the stored settings (configured, warnings, marine) and shows
	// the effective state (enabled) separately: configured-on with the master feature off is not "off"
	out := map[string]any{"enabled": disasterAlertsOn(doc), "configured": cfg.On(), "warnings": cfg.WarningsOn(), "marine": cfg.Marine,
		"earthquake_min_domestic": cfg.MinMagnitude(true), "earthquake_min_overseas": cfg.MinMagnitude(false),
		"warning_regions": regions, "channels": len(s.disasterChannels(doc)), "waiting": s.disasterWaiting(doc), "state": state}
	if boolVal(inputMap(req), "areas") {
		out["areas"] = knownAreas(s.warningAreas())
	}
	return action.OK(req, out)
}

// disasterAttention is what the operators should know about the disaster alerts.
func (s *Service) disasterAttention() []attention {
	doc := s.Doc()
	return append(s.checkAttention(doc), s.areaAttention(doc)...)
}
