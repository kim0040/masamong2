package application_test

import (
	"testing"
	"testing/fstest"

	"masamong/internal/application"
	"masamong/internal/config"
	"masamong/locales"
)

func loadWaitLineCatalog(t *testing.T, svc *application.Service) {
	t.Helper()
	files := fstest.MapFS{
		"en.json": {Data: []byte(`{
			"discord.chat.interim.1":"EN-P1",
			"discord.chat.interim.2":"EN-P2",
			"discord.chat.interim.3":"EN-P3",
			"discord.chat.interim.4":"EN-P4",
			"discord.chat.interim_more.1":"EN-M1",
			"discord.chat.interim_more.2":"EN-M2",
			"discord.chat.interim_casual.1":"EN-C1",
			"discord.chat.interim_casual.2":"EN-C2",
			"discord.chat.interim_more_casual.1":"EN-CM1"
		}`)},
		"fr.json": {Data: []byte(`{
			"discord.chat.interim.1":"FR-P1",
			"discord.chat.interim.2":"FR-P2",
			"discord.chat.interim.4":"FR-P4",
			"discord.chat.interim_casual.1":"FR-C1",
			"discord.chat.interim_more.1":"FR-M1"
		}`)},
		"nl.json": {Data: []byte(`{
			"discord.chat.interim.1":"NL-P1",
			"discord.chat.interim.2":"NL-P2"
		}`)},
		"de.json": {Data: []byte(`{"waitline.unrelated":"loaded"}`)},
	}
	if err := svc.I18n.LoadFS(files); err != nil {
		t.Fatal(err)
	}
}

func waitLineRoom(t *testing.T, svc *application.Service, personaRef string) {
	t.Helper()
	applyDoc(t, svc, func(d *config.Document) {
		if d.Guilds == nil {
			d.Guilds = map[string]config.GuildSettings{}
		}
		g := d.Guilds["g"]
		if g.Channels == nil {
			g.Channels = map[string]config.ChannelPolicy{}
		}
		ch := g.Channels["c"]
		ch.PersonaRef = personaRef
		g.Channels["c"] = ch
		d.Guilds["g"] = g
	})
}

func waitLinePersona(t *testing.T, svc *application.Service, id string, p config.Persona) {
	t.Helper()
	applyDoc(t, svc, func(d *config.Document) {
		if d.Personas == nil {
			d.Personas = map[string]config.Persona{}
		}
		d.Personas[id] = p
		if d.Guilds == nil {
			d.Guilds = map[string]config.GuildSettings{}
		}
		g := d.Guilds["g"]
		if g.Channels == nil {
			g.Channels = map[string]config.ChannelPolicy{}
		}
		ch := g.Channels["c"]
		ch.PersonaRef = id
		g.Channels["c"] = ch
		d.Guilds["g"] = g
	})
}

func pickIndex(idx int, seen *int) func(int) int {
	return func(n int) int {
		if seen != nil {
			*seen = n
		}
		return idx
	}
}

func TestWaitLineCustomLinesWin(t *testing.T) {
	t.Parallel()
	svc := setupSvc(t)
	loadWaitLineCatalog(t, svc)
	waitLinePersona(t, svc, "operator_voice", config.Persona{Register: "casual", WaitLines: []string{"custom one", "custom two"}})
	for _, more := range []bool{false, true} {
		if got := svc.WaitLine("g", "c", "en", more, pickIndex(1, nil)); got != "custom two" {
			t.Fatalf("custom lines must serve both stages (more=%v): %q", more, got)
		}
	}
}

func TestWaitLineBuiltinRegisters(t *testing.T) {
	t.Parallel()
	svc := setupSvc(t)
	loadWaitLineCatalog(t, svc)
	waitLineRoom(t, svc, "friendly_ko")
	if got := svc.WaitLine("g", "c", "en", false, pickIndex(1, nil)); got != "EN-C2" {
		t.Fatalf("friendly_ko must use the casual pool: %q", got)
	}
	if got := svc.WaitLine("g", "c", "en", true, pickIndex(0, nil)); got != "EN-CM1" {
		t.Fatalf("friendly_ko must use the casual second-round pool: %q", got)
	}
	waitLineRoom(t, svc, "warm_ko")
	if got := svc.WaitLine("g", "c", "en", false, pickIndex(1, nil)); got != "EN-P2" {
		t.Fatalf("warm_ko must use the polite pool: %q", got)
	}
	if got := svc.WaitLine("g", "c", "en", true, pickIndex(0, nil)); got != "EN-M1" {
		t.Fatalf("warm_ko must use the polite second-round pool: %q", got)
	}
}

func TestWaitLineCustomRegisterAndCasualFallback(t *testing.T) {
	t.Parallel()
	svc := setupSvc(t)
	loadWaitLineCatalog(t, svc)
	waitLinePersona(t, svc, "operator_voice", config.Persona{Register: "casual"})
	if got := svc.WaitLine("g", "c", "en", false, pickIndex(0, nil)); got != "EN-C1" {
		t.Fatalf("a custom casual persona must use casual keys: %q", got)
	}
	if got := svc.WaitLine("g", "c", "nl", false, pickIndex(1, nil)); got != "NL-P2" {
		t.Fatalf("an empty casual pool must fall back to the polite pool: %q", got)
	}
}

func TestWaitLineCountsUntilTheFirstGapAndRespectsPick(t *testing.T) {
	t.Parallel()
	svc := setupSvc(t)
	loadWaitLineCatalog(t, svc)
	waitLineRoom(t, svc, "warm_ko")
	count := 0
	if got := svc.WaitLine("g", "c", "fr", false, pickIndex(1, &count)); got != "FR-P2" || count != 2 {
		t.Fatalf("the count must stop before .4 at missing .3 and pick the second line: got %q count %d", got, count)
	}
}

func TestWaitLineEnglishFallback(t *testing.T) {
	t.Parallel()
	svc := setupSvc(t)
	loadWaitLineCatalog(t, svc)
	waitLineRoom(t, svc, "warm_ko")
	if got := svc.WaitLine("g", "c", "de", false, pickIndex(0, nil)); got != "EN-P1" {
		t.Fatalf("a loaded locale without lines must use English: %q", got)
	}
}

// With the shipped catalogs, each register reaches its whole pool in the room's language.
func TestWaitLineShippedPools(t *testing.T) {
	t.Parallel()
	svc := setupSvc(t)
	if err := svc.I18n.LoadFS(locales.FS); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		persona string
		more    bool
		want    int
	}{{"friendly_ko", false, 60}, {"friendly_ko", true, 30}, {"warm_ko", false, 60}, {"warm_ko", true, 30}}
	for _, c := range cases {
		waitLineRoom(t, svc, c.persona)
		var n int
		got := svc.WaitLine("g", "c", "ko", c.more, pickIndex(0, &n))
		if n != c.want || got == "" {
			t.Fatalf("%s more=%v: pool of %d, line %q; want %d lines", c.persona, c.more, n, got, c.want)
		}
	}
	waitLineRoom(t, svc, "friendly_ko")
	casual := svc.WaitLine("g", "c", "ko", false, pickIndex(3, nil))
	waitLineRoom(t, svc, "warm_ko")
	if polite := svc.WaitLine("g", "c", "ko", false, pickIndex(3, nil)); casual == polite {
		t.Fatalf("casual and polite pools give the same line %q", casual)
	}
}

// The lines about a picture the bot draws in a conversation are said the way the room speaks.
func TestPictureLinesFollowTheRoomsVoice(t *testing.T) {
	svc := setupSvc(t)
	for persona, want := range map[string]string{
		"friendly_ko": "그림이 잘 안 나왔어. 조금 있다가 다시 불러줘",
		"warm_ko":     "그림이 잘 안 나왔어요. 조금 뒤에 다시 불러 주세요.",
	} {
		waitLineRoom(t, svc, persona)
		if got := svc.RoomMsg("g", "c", "ko", "image.failed"); got != want {
			t.Errorf("%s: %q, want %q", persona, got, want)
		}
	}
	// every line with a casual form has one in each language, so no room falls back to English
	for _, key := range []string{"image.failed", "image.queue_mine", "image.queue_full"} {
		for _, locale := range svc.I18n.Locales() {
			if _, ok := svc.I18n.Lookup(locale, key+"_casual"); !ok {
				t.Errorf("%s has no %s_casual", locale, key)
			}
		}
	}
}
