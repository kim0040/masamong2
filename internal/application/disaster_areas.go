package application

import (
	"maps"
	"slices"
	"strings"

	"golang.org/x/text/unicode/norm"

	"masamong/internal/config"
)

// The KMA areas the bot knows, and what a room's area setting (watch_level) may mean.
//
// The bot ships no area list. It remembers every code and name it has read in KMA's warnings
// (learnWarningAreas, disaster:wrn_areas), so the list is empty on a new installation and grows with the
// warnings; an area that has had none so far is not in it. Whether a warning goes to a room is an exact
// comparison (disasterChannel.watches). Nothing here sends anything: it finds the right name for a person
// to choose, and tells the operators about a room that gets no warnings because of its setting.

const (
	areaSuggestionsMax = 5
	// areaSameStart is how many characters a key and an area share at the start to begin alike.
	areaSameStart = 2
	// areasMostKnown is a good part of the few hundred areas KMA has. Once the watcher knows this many, a
	// key it has never seen is more likely wrong than an area without a warning so far.
	areasMostKnown = 100
)

// knownArea is one area as KMA's warnings named it; Name is the code when they gave no name.
type knownArea struct {
	Code string `json:"code,omitempty"`
	Name string `json:"name"`
}

// warningAreas is what the watcher has learned: every code and name KMA reported → "name (code)".
func (s *Service) warningAreas() map[string]string {
	known := map[string]string{}
	_, _ = s.kvGet("disaster:wrn_areas", &known)
	return known
}

// knownAreas lists each area of known once, by name. The entry under an area's code stands for it; the
// one under its name only repeats the label.
func knownAreas(known map[string]string) []knownArea {
	areas := make([]knownArea, 0, len(known)/2)
	for key, label := range known {
		if name, ok := strings.CutSuffix(label, " ("+key+")"); ok {
			areas = append(areas, knownArea{Code: key, Name: name})
		} else if label == key {
			areas = append(areas, knownArea{Name: key})
		}
	}
	slices.SortFunc(areas, func(a, b knownArea) int {
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		return strings.Compare(a.Code, b.Code)
	})
	return areas
}

// areaMatch is how near a known area's name comes to the key a room asks for.
type areaMatch struct {
	name     string
	start    int  // characters both share at the start
	short    bool // the key is the name with characters left out
	distance int  // characters to add, remove or replace to turn one into the other
}

// likely says the area is probably the one meant: its name begins like the key, or the key shortens it.
func (m areaMatch) likely() bool { return m.start >= areaSameStart || m.short }

func (m areaMatch) before(o areaMatch) bool {
	if a, b := m.likely(), o.likely(); a != b {
		return a
	}
	if m.distance != o.distance {
		return m.distance < o.distance
	}
	if m.start != o.start {
		return m.start > o.start
	}
	return m.name < o.name
}

// suggestAreas are the known areas a key that matches none may mean, the nearest first: those that begin
// like it or that it shortens, then those with the fewest different characters. The comparison knows no
// language. An area with little in common is left out, so a key that resembles nothing gets no suggestion;
// next to likely ones the merely similar are left out as well.
// Only names are compared: neighbouring areas have codes that differ in one digit, so an outdated code
// would suggest a wrong area.
func suggestAreas(key string, areas []knownArea) []areaMatch {
	key = norm.NFC.String(strings.TrimSpace(key))
	nearest := map[string]areaMatch{}
	for _, area := range areas {
		if m, near := compareArea(key, area.Name); near {
			nearest[area.Name] = m
		}
	}
	found := slices.SortedFunc(maps.Values(nearest), func(a, b areaMatch) int {
		if a.before(b) {
			return -1
		}
		return 1
	})
	if len(found) > 0 && found[0].likely() {
		found = slices.DeleteFunc(found, func(m areaMatch) bool { return !m.likely() })
	}
	return found[:min(len(found), areaSuggestionsMax)]
}

// compareArea measures a key against an area's name. near is whether they are worth showing side by side:
// they begin alike, one shortens or holds the other, or at least half of the longer one is the same.
func compareArea(key, name string) (m areaMatch, near bool) {
	a, b := []rune(key), []rune(name)
	short, long := min(len(a), len(b)), max(len(a), len(b))
	m.name = name
	if short == 0 {
		return m, false
	}
	for m.start < short && a[m.start] == b[m.start] {
		m.start++
	}
	m.short = shortens(a, b)
	m.distance = runeDistance(a, b)
	inside := short >= areaSameStart && (strings.Contains(key, name) || strings.Contains(name, key))
	return m, m.likely() || inside || 2*m.distance <= long
}

// shortens says whether a is b with characters left out, from the first one on.
func shortens(a, b []rune) bool {
	if len(a) < areaSameStart || len(a) >= len(b) || a[0] != b[0] {
		return false
	}
	i := 0
	for _, r := range b {
		if i < len(a) && r == a[i] {
			i++
		}
	}
	return i == len(a)
}

// looksLikeCode says whether a key is written like one of the known codes: letters and digits in the same
// places.
func looksLikeCode(key string, areas []knownArea) bool {
	shape := func(s string) string {
		return strings.Map(func(r rune) rune {
			switch {
			case r >= '0' && r <= '9':
				return '0'
			case r >= 'A' && r <= 'Z':
				return 'A'
			}
			return r
		}, s)
	}
	key = shape(strings.ToUpper(strings.TrimSpace(key))) // typed in small letters it is a code all the same
	return slices.ContainsFunc(areas, func(a knownArea) bool { return a.Code != "" && shape(a.Code) == key })
}

// runeDistance is the Levenshtein distance: the characters to add, remove or replace.
func runeDistance(a, b []rune) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := range a {
		diagonal := row[0]
		row[0] = i + 1
		for j := range b {
			replace := diagonal
			if a[i] != b[j] {
				replace++
			}
			diagonal = row[j+1]
			row[j+1] = min(replace, row[j]+1, row[j+1]+1)
		}
	}
	return row[len(b)]
}

// areaAttention is one item for all rooms that ask for the warnings of an area KMA has not reported so
// far: none has reached them for it, and nothing else would say so. It names one of them, preferably one
// whose likely meaning is known. An area can be right and merely have had no warning yet, so an item
// without that evidence stays on the console (info) until the watcher knows most areas. A code is told
// anyway: KMA replaces codes when it merges areas, and nobody can see from a code that it is an old one.
func (s *Service) areaAttention(doc config.Document) []attention {
	if !disasterAlertsOn(doc) || !doc.DisasterAlerts.WarningsOn() {
		return nil
	}
	known := s.warningAreas()
	if len(known) == 0 {
		return nil
	}
	areas := knownAreas(known)
	var room disasterChannel
	var area, meant string
	n, code := 0, false
	for _, ch := range disasterRooms(doc) {
		for _, key := range slices.Sorted(maps.Keys(ch.WatchLevel)) {
			if known[key] != "" || ch.WatchLevel[key] < 2 { // level 1 asks for no weather warnings
				continue
			}
			n++
			if meant != "" {
				continue
			}
			if found := suggestAreas(key, areas); len(found) > 0 && found[0].likely() {
				room, area, meant = ch, key, found[0].name
			} else if c := looksLikeCode(key, areas); area == "" || c && !code {
				room, area, code = ch, key, c
			}
		}
	}
	if n == 0 {
		return nil
	}
	item := attention{Severity: "info", Key: "disaster_area_unseen", Route: "/rooms/" + room.Guild + "/" + room.Channel + "?tab=behavior"}
	args := map[string]any{"n": n, "room": s.roomLabel(room.Guild, room.Channel), "area": clip(area, 60)}
	if meant != "" {
		item.Severity, item.Key = "warn", "disaster_area_unmatched"
		args["suggestion"] = meant
	} else if code || len(areas) >= areasMostKnown {
		item.Severity = "warn"
	}
	item.Args = args
	return []attention{item}
}

// roomLabel is a room as an operator reads it: "#name", or "#id" while Discord does not tell its name.
func (s *Service) roomLabel(guildID, channelID string) string {
	if s.Discord() != nil && s.Discord().Connected() {
		for _, c := range s.Discord().Channels(guildID) {
			if c.ID == channelID && c.Name != "" && c.Name != "___hidden___" { // Discord's word for a channel the bot cannot see
				return "#" + c.Name
			}
		}
	}
	return "#" + channelID
}
