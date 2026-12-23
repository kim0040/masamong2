package application_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"masamong/internal/action"
	"masamong/internal/application"
	"masamong/internal/clock"
	"masamong/internal/config"
)

// areaRow is one warning row for an area inside a parent area, both with their code and name.
func areaRow(parentCode, parent, code, name string) string {
	return strings.Replace(warning(code, parent, name, "건조", "주의", "발표"), `"REG_UP":"L1000000"`, fmt.Sprintf(`"REG_UP":%q`, parentCode), 1)
}

// learnAreas lets the watcher read one KMA answer with these rows, so the bot knows their areas.
func learnAreas(t *testing.T, svc *application.Service, now time.Time, rows ...string) {
	t.Helper()
	feed := &kmaFeed{warnings: rows}
	pointAt(t, svc, "kma", feed.server(t).URL, "KMA_TEST_KEY", "k")
	svc.Clock = clock.Fixed{T: now}
	application.DisasterTickForTest(svc, context.Background())
}

func areaItems(t *testing.T, svc *application.Service) []map[string]any {
	t.Helper()
	var items []map[string]any
	list, _ := out(t, svc, "dashboard.overview", nil)["attention"].([]any)
	for _, a := range list {
		if m := a.(map[string]any); strings.HasPrefix(m["key"].(string), "disaster_area") {
			items = append(items, m)
		}
	}
	return items
}

// A saved area that matches none of the areas KMA has reported comes back with the known areas it most
// likely means: names that begin alike first, then the closest ones, never unrelated ones.
func TestDisasterWatchAreasSuggestKnownAreas(t *testing.T) {
	t.Parallel()
	svc := setupSvc(t)
	svc.SetDiscord(&postingGateway{})
	levels := map[string]int{"공주": 4, "대구시": 4, "L1030270": 3, "L1990300": 3, "충청남도 공주시": 4, "곰주시": 4, "경남": 4, "Busan": 4, "보령시": 4}
	configure := func() map[string]any {
		t.Helper()
		r := exec(svc, "channels.configure", map[string]any{"guild_id": "g1", "id": "c1", "respond": "mention", "watch_level": levels})
		if !r.OK {
			t.Fatal(r.Error)
		}
		return r.Output["watch_areas"].(map[string]any)
	}
	if got := fmt.Sprint(configure()["suggestions"]); got != "map[]" {
		t.Fatalf("suggestions before KMA reported any area: %s", got)
	}
	rows := []string{
		areaRow("L1030000", "대전·세종·충청남도", "L1030200", "공주시"),
		areaRow("L1030000", "대전·세종·충청남도", "L1030700", "보령시"),
		areaRow("L1070000", "대구광역시", "L1070100", "대구동남권"),
		areaRow("L1070000", "대구광역시", "L1070200", "대구동북권"),
		areaRow("L1070000", "대구광역시", "L1070300", "대구서남권"),
		areaRow("L1070000", "대구광역시", "L1070400", "대구서북권"),
		areaRow("L1070000", "대구광역시", "L1070500", "대구도심권"),
		areaRow("L1080000", "부산·울산·경상남도", "L1080100", "부산"),
		areaRow("L1080000", "부산·울산·경상남도", "L1080700", "경주"),
		areaRow("L1000000", "전국", "L1082000", "경상남도"),
	}
	learnAreas(t, svc, time.Date(2026, 10, 1, 3, 10, 0, 0, time.UTC), rows...)
	suggested := configure()["suggestions"].(map[string][]string)
	for key, want := range map[string]string{"공주": "공주시", "대구시": "대구광역시", "충청남도 공주시": "공주시", "곰주시": "공주시",
		"경남": "경상남도"} {
		if got := suggested[key]; len(got) == 0 || got[0] != want {
			t.Errorf("%s: suggested %q, want %q first", key, got, want)
		}
	}
	if got := suggested["공주"]; len(got) != 1 {
		t.Errorf("공주 means one known area, got %q", got)
	}
	if got := suggested["대구시"]; len(got) != 5 {
		t.Errorf("at most five suggestions, got %q", got)
	}
	// codes of neighbouring areas differ in one digit: a wrong or outdated one says nothing about the area meant,
	// and one click on a suggestion would send the room another area's warnings
	for _, key := range []string{"Busan", "보령시", "L1030270", "L1990300"} {
		if got, ok := suggested[key]; ok {
			t.Errorf("%s has nothing to suggest, got %q", key, got)
		}
	}
}

// disasters.alerts lists the areas the watcher knows only when asked: the console offers them while an
// area is typed.
func TestDisasterAlertsListKnownAreas(t *testing.T) {
	t.Parallel()
	svc := setupSvc(t)
	svc.SetDiscord(&postingGateway{})
	if r := exec(svc, "channels.configure", map[string]any{"guild_id": "g1", "id": "c1", "respond": "mention"}); !r.OK {
		t.Fatal(r.Error)
	}
	if got := fmt.Sprint(out(t, svc, "disasters.alerts", map[string]any{"areas": true})["areas"]); got != "[]" {
		t.Fatalf("no area is known yet: %s", got)
	}
	learnAreas(t, svc, time.Date(2026, 10, 1, 3, 10, 0, 0, time.UTC),
		areaRow("L1030000", "대전·세종·충청남도", "L1030200", "공주시"), areaRow("L1030000", "대전·세종·충청남도", "L1030700", "보령시"))
	if _, ok := out(t, svc, "disasters.alerts", nil)["areas"]; ok {
		t.Fatal("the status carries the area list without being asked")
	}
	got := fmt.Sprint(out(t, svc, "disasters.alerts", map[string]any{"areas": true})["areas"])
	want := "[map[code:L1030200 name:공주시] map[code:L1030000 name:대전·세종·충청남도] map[code:L1030700 name:보령시]]"
	if got != want {
		t.Fatalf("known areas: %s, want %s", got, want)
	}
}

// Rooms whose area matches nothing get no weather warnings, so the operators hear about it: one item for
// all rooms with the room, the area and what it probably means. It goes away when the areas are right.
func TestDisasterAreaThatMatchesNothingIsReported(t *testing.T) {
	t.Parallel()
	svc, gw, advance := alertSvc(t)
	ctx := context.Background()
	setRoom := func(guild, id string, fields map[string]any) {
		t.Helper()
		in := map[string]any{"guild_id": guild, "id": id, "respond": "mention"}
		for k, v := range fields {
			in[k] = v
		}
		if r := exec(svc, "channels.configure", in); !r.OK {
			t.Fatal(r.Error)
		}
	}
	setRoom("g1", "c1", map[string]any{"watch_level": map[string]int{"공주": 4, "보령시": 4}})
	setRoom("g1", "c2", map[string]any{"watch_level": map[string]int{"대구시": 4}})
	setRoom("g1", "c3", map[string]any{"watch_level": map[string]int{"안동": 1}}) // level 1 asks for no weather warnings
	setRoom("g1", "c4", map[string]any{"watch_level": map[string]int{"안동": 4}, "disaster_alerts": "off"})
	if items := areaItems(t, svc); len(items) != 0 {
		t.Fatalf("reported before the watcher knew any area: %v", items)
	}
	svc.SetDiscord(&areaGateway{dmGateway: gw})
	learnAreas(t, svc, time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC),
		areaRow("L1030000", "대전·세종·충청남도", "L1030200", "공주시"), areaRow("L1030000", "대전·세종·충청남도", "L1030700", "보령시"),
		areaRow("L1070000", "대구광역시", "L1070100", "대구동남권"))
	items := areaItems(t, svc)
	if len(items) != 1 {
		t.Fatalf("one item for all rooms, got %v", items)
	}
	args := items[0]["args"].(map[string]any)
	if items[0]["severity"] != "warn" || items[0]["route"] != "/rooms/g1/c1?tab=behavior" ||
		args["n"] != float64(2) || args["room"] != "#lobby" || args["area"] != "공주" || args["suggestion"] != "공주시" {
		t.Fatalf("the item names the room, the area and the likely one: %v", items[0])
	}
	svc.AlertTickForTest(ctx)
	texts, _ := gw.take()
	if len(texts) != 2 || !strings.Contains(texts[0], "#lobby") || !strings.Contains(texts[0], "‘공주’") || !strings.Contains(texts[0], "‘공주시’") {
		t.Fatalf("the operators' message: %q", texts)
	}
	// fixing one room leaves the other's problem on the console without a second message
	setRoom("g1", "c1", map[string]any{"watch_level": map[string]int{"공주시": 4, "보령시": 4}})
	items = areaItems(t, svc)
	if len(items) != 1 || items[0]["args"].(map[string]any)["area"] != "대구시" || items[0]["route"] != "/rooms/g1/c2?tab=behavior" {
		t.Fatalf("the other room is still wrong: %v", items)
	}
	advance(time.Minute)
	svc.AlertTickForTest(ctx)
	if texts, _ := gw.take(); len(texts) != 0 {
		t.Fatalf("told again about the same problem: %q", texts)
	}
	setRoom("g1", "c2", map[string]any{"watch_level": map[string]int{"대구광역시": 4}})
	if items := areaItems(t, svc); len(items) != 0 {
		t.Fatalf("every area matches now: %v", items)
	}
	// nobody is told about areas while warnings are off
	setRoom("g1", "c2", map[string]any{"watch_level": map[string]int{"대구시": 4}})
	applyDoc(t, svc, func(d *config.Document) { off := false; d.DisasterAlerts.Warnings = &off })
	if items := areaItems(t, svc); len(items) != 0 {
		t.Fatalf("warnings are off: %v", items)
	}
}

// An area can be right and simply have had no warning since the bot began watching. Without a known
// area that begins alike the console says so quietly and no message goes out.
func TestDisasterAreaNotSeenYetIsOnlyOnTheConsole(t *testing.T) {
	t.Parallel()
	svc, gw, _ := alertSvc(t)
	if r := exec(svc, "channels.configure", map[string]any{"guild_id": "g1", "id": "c1", "respond": "mention", "watch_level": map[string]int{"제주도서부": 4}}); !r.OK {
		t.Fatal(r.Error)
	}
	svc.SetDiscord(&areaGateway{dmGateway: gw})
	learnAreas(t, svc, time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC), areaRow("L1030000", "대전·세종·충청남도", "L1030700", "보령시"))
	items := areaItems(t, svc)
	if len(items) != 1 || items[0]["severity"] != "info" || items[0]["key"] != "disaster_area_unseen" {
		t.Fatalf("items: %v", items)
	}
	svc.AlertTickForTest(context.Background())
	texts, _ := gw.take()
	if strings.Contains(strings.Join(texts, "\n"), "제주도서부") {
		t.Fatalf("a message about an area that may be right: %q", texts)
	}
}

// KMA replaces an area's code when it merges areas. The old code brings no warnings any more and looks as
// right as the new one, so the operators hear of an unknown code although nothing can be suggested for it.
func TestAnUnknownAreaCodeIsTold(t *testing.T) {
	t.Parallel()
	for _, code := range []string{"L1030790", "l1030790"} {
		svc, gw, _ := alertSvc(t)
		if r := exec(svc, "channels.configure", map[string]any{"guild_id": "g1", "id": "c1", "respond": "mention",
			"watch_level": map[string]int{code: 4, "가나다": 4}}); !r.OK {
			t.Fatal(r.Error)
		}
		svc.SetDiscord(&areaGateway{dmGateway: gw})
		learnAreas(t, svc, time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC), areaRow("L1030000", "대전·세종·충청남도", "L1030700", "보령시"))
		items := areaItems(t, svc)
		if len(items) != 1 || items[0]["severity"] != "warn" || items[0]["key"] != "disaster_area_unseen" || items[0]["args"].(map[string]any)["area"] != code {
			t.Fatalf("%s: items: %v", code, items)
		}
		svc.AlertTickForTest(context.Background())
		if texts, _ := gw.take(); !strings.Contains(strings.Join(texts, "\n"), code) {
			t.Fatalf("%s: the operators were not told: %q", code, texts)
		}
	}
}

// areaGateway is a connected Discord that takes direct messages and channel posts, with one named room.
type areaGateway struct{ *dmGateway }

func (g *areaGateway) PostChannel(context.Context, string, string, string, *action.Card) (string, error) {
	return "m1", nil
}

func (g *areaGateway) Channels(guild string) []application.ChannelInfo {
	if guild != "g1" {
		return nil
	}
	return []application.ChannelInfo{{ID: "c1", Name: "lobby", Type: "text"}}
}
