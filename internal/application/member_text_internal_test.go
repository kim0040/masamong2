package application

import (
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"masamong/internal/action"
	"masamong/internal/config"
	"masamong/internal/errcode"
	"masamong/internal/features/reminders"
	"masamong/internal/lang"
	"masamong/internal/tools"
)

var internalName = regexp.MustCompile(`[a-z]+\.[a-z_]+`)

// asMember runs an action the way a member's command does.
func asMember(s *Service, act, locale string, in map[string]any, slash bool) action.Result {
	raw, _ := json.Marshal(in)
	return s.Execute(context.Background(), action.Request{Action: act, Locale: locale, Input: raw,
		Invoker: &action.Invoker{Via: "command", GuildID: "500000000000000009", ChannelID: "500000000000000008", UserID: "500000000000000007", Slash: slash}})
}

// openServers serves every server and lets typed commands run.
func openServers(t *testing.T, s *Service, edit func(*config.Document)) {
	t.Helper()
	if r := s.mutateConfig(action.Request{}, func(d *config.Document) error {
		off := false
		d.Access.ServerApproval, d.Discord.MessageContent = &off, true
		if edit != nil {
			edit(d)
		}
		return nil
	}); !r.OK {
		t.Fatalf("%+v", r.Error)
	}
}

// Every sentence about a tool calls it what people call it, in every language, never by its id.
func TestSentencesNameToolsInWords(t *testing.T) {
	t.Parallel()
	s := privacyService(t)
	registry := s.toolRegistry()
	if len(registry) < 10 {
		t.Fatalf("%d tools", len(registry))
	}
	for _, locale := range lang.Available() {
		for _, r := range registry {
			name := s.toolName(locale, r.ID)
			for _, key := range []string{"tool.limited", "tool.cooldown", "tool.disabled", "tool.channel_off", "tool.not_for_surface", "tool.http_failed", "tool.missing_params", "tool.key_too_short"} {
				if text := s.I18n.T(locale, key, "tool", name, "used", 3, "limit", 3, "seconds", 20, "params", "city"); internalName.MatchString(text) || strings.Contains(text, "{") {
					t.Errorf("%s %s of %s: %q", locale, key, r.ID, text)
				}
			}
		}
	}
}

// The result carries the name for the sentence and the id beside it.
func TestALimitedToolIsNamedInTheResult(t *testing.T) {
	t.Parallel()
	s := privacyService(t)
	openServers(t, s, func(d *config.Document) {
		d.Tools = map[string]tools.Settings{"help.version": {Limits: tools.Limits{PerDay: 1}},
			"city.data": {Aliases: []string{"버스"}, Description: "bus", Params: []tools.Param{{Name: "stop", Required: true, Description: "정류장 번호"}}, HTTP: &tools.HTTP{URL: "https://example.com/{stop}"}}}
	})
	if r := asMember(s, "help.version", "ko", nil, false); !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	r := asMember(s, "help.version", "ko", nil, false)
	if r.OK || r.Error.MessageKey != "tool.limited" || r.Error.Args["tool_id"] != "help.version" || r.Error.Args["tool"] != s.toolName("ko", "help.version") || internalName.MatchString(r.Error.Message) {
		t.Errorf("limited: %+v", r.Error)
	}
	// an operator's own tool goes by its command word, and its inputs by the operator's words for them
	r = asMember(s, "city.data", "ko", nil, false)
	if r.OK || r.Error.MessageKey != "tool.missing_params" || r.Error.Args["tool"] != "버스" || r.Error.Args["params"] != "정류장 번호" || !IsInputError(r) {
		t.Errorf("missing input: %+v", r.Error)
	}
}

// A command is written the way the person can send it: typed with the prefix, or as a slash command.
func TestCommandsAreWrittenAsThePersonCanSendThem(t *testing.T) {
	t.Parallel()
	s := privacyService(t)
	s.SetCommandMenu([]CommandHint{{Name: "search", Action: "search.web"}, {Name: "fortune", Action: "fortune.query"}, {Name: "zodiac", Action: "fortune.query"}})
	typed, slash := &action.Invoker{Via: "command", GuildID: "1", ChannelID: "2", UserID: "3"}, &action.Invoker{Via: "command", GuildID: "1", ChannelID: "2", UserID: "3", Slash: true}
	word := func(inv *action.Invoker, locale, name string) string {
		return s.commandWord(action.Request{Locale: locale, Invoker: inv}, name)
	}
	openServers(t, s, nil)
	for _, c := range []struct{ got, want, what string }{
		{word(typed, "ko", "search"), "!검색", "typed"},
		{word(slash, "ko", "search"), "/검색", "slash"},
		{word(nil, "ko", "search"), "!검색", "the console"},
		{word(typed, "en", "search"), "!search", "typed in English"},
	} {
		if c.got != c.want {
			t.Errorf("%s: %q, want %q", c.what, c.got, c.want)
		}
	}
	openServers(t, s, func(d *config.Document) {
		d.Discord.CommandPrefix = "?"
		d.Tools = map[string]tools.Settings{"search.web": {Aliases: []string{"찾아"}}, "fortune.query": {Aliases: []string{"점"}}}
	})
	if got := word(typed, "ko", "search"); got != "?찾아" {
		t.Errorf("the operator's word: %q", got)
	}
	// the operator's words replace those of the first command on a tool only
	if first, second := word(typed, "ko", "fortune"), word(typed, "ko", "zodiac"); first != "?점" || second == "?점" {
		t.Errorf("fortune %q zodiac %q", first, second)
	}
	openServers(t, s, func(d *config.Document) { d.Discord.MessageContent = false })
	if got := word(&action.Invoker{Via: "chat", GuildID: "1", ChannelID: "2", UserID: "3"}, "ko", "search"); got != "/검색" {
		t.Errorf("typed commands are not read here: %q", got)
	}
	if got := word(typed, "ko", "search"); got != "?찾아" {
		t.Errorf("one was just read: %q", got)
	}
	if got := word(&action.Invoker{Via: "command", ChannelID: "2", UserID: "3"}, "ko", "search"); got != "?찾아" {
		t.Errorf("a DM is read without the intent: %q", got)
	}
}

// A command sent without its words is answered with how to write it: nothing is looked up, counted or asked of a
// model.
func TestACommandWithoutItsWordsShowsHowToWriteIt(t *testing.T) {
	t.Parallel()
	s := privacyServiceEnv(t, map[string]string{"MASAMONG_OPENROUTER_KEY": "fixture-only"})
	openServers(t, s, func(d *config.Document) {
		d.Tools = map[string]tools.Settings{}
		for id := range wordsNeeded {
			d.Tools[id] = tools.Settings{Limits: tools.Limits{PerDay: 1}}
		}
	})
	for id, need := range wordsNeeded {
		for _, locale := range lang.Available() {
			for try := 0; try < 2; try++ { // twice: the first did not use the day's only call
				r := asMember(s, id, locale, map[string]any{need.input: "  "}, false)
				if r.OK || r.Error.MessageKey != need.key || !strings.Contains(r.Error.Message, "`"+s.commandWord(action.Request{Locale: locale}, need.command)+" ") {
					t.Fatalf("%s %s: %+v", locale, id, r.Error)
				}
				if !IsInputError(r) || Unanswered(r) {
					t.Errorf("%s: the sentence is the answer", id)
				}
			}
		}
	}
	// what the console or the conversation sends is told as before
	if r := s.Execute(t.Context(), action.Request{Action: "search.web", Input: []byte(`{"query":""}`)}); r.OK || r.Error.MessageKey == "usage.search" {
		t.Errorf("console: %+v", r.Error)
	}
}

// Only who can change the settings is told where.
func TestSetupAdviceIsForOperators(t *testing.T) {
	t.Parallel()
	s := privacyService(t)
	openServers(t, s, func(d *config.Document) { d.Access.Operators = []string{"500000000000000001"} })
	card := func(user string) string {
		req := action.Request{Action: "images.generate", Locale: "ko", Input: []byte(`{"prompt":"고양이"}`)}
		if user != "" {
			req.Invoker = &action.Invoker{Via: "command", GuildID: "1", ChannelID: "2", UserID: user}
		}
		c, _ := s.images(t.Context(), req).Output["card"].(action.Card)
		return c.Text
	}
	if got := card("500000000000000002"); got != s.I18n.T("ko", "tool.not_ready") {
		t.Errorf("member: %q", got)
	}
	for _, who := range []string{"", "500000000000000001"} {
		if got := card(who); got != s.I18n.T("ko", "image.unconfigured") {
			t.Errorf("%q: %q", who, got)
		}
	}
}

// What is wrong with a profile or a setting is said, with the values that were sent.
func TestWrongValuesAreNamed(t *testing.T) {
	t.Parallel()
	s := privacyService(t)
	for in, want := range map[string]string{"1990-13-40": "fortune.bad_date", "1990-01-01 25:00": "", "": "fortune.bad_date"} {
		if _, bad := s.parseProfile(map[string]any{"text": in}); bad != want {
			t.Errorf("%q: %q, want %q", in, bad, want)
		}
	}
	if _, bad := s.parseProfile(map[string]any{"birth_date": "1990-01-01", "birth_time": "25:00"}); bad != "fortune.bad_birth_time" {
		t.Errorf("birth time: %q", bad)
	}
	if _, bad := s.parseProfile(map[string]any{"birth_date": "1990-01-01", "gender": "?"}); bad != "fortune.bad_gender" {
		t.Errorf("gender: %q", bad)
	}
	for _, c := range []struct {
		in        map[string]any
		key, says string
	}{
		{map[string]any{"timezone": "Asia/Soul"}, "prefs.bad_timezone", "Asia/Soul"},
		{map[string]any{"locale": "xx"}, "prefs.bad_language", "Español"},
		{map[string]any{"quiet_start": "25:00", "quiet_end": "07:00"}, "prefs.quiet_pair", "23:00-07:00"},
		{map[string]any{"quiet_start": "23:00"}, "prefs.quiet_pair", "23:00-07:00"},
		{map[string]any{"weather_region": strings.Repeat("가", 41)}, "prefs.region_long", "40"},
	} {
		c.in["user_id"] = "500000000000000007"
		raw, _ := json.Marshal(c.in)
		r := s.Execute(t.Context(), action.Request{Action: "preferences.set", Locale: "ko", Input: raw})
		if r.OK || r.Error.Code != errcode.InvalidInput || r.Error.MessageKey != c.key || !strings.Contains(r.Error.Message, c.says) || !IsInputError(r) {
			t.Errorf("%v: %+v", c.in, r.Error)
		}
	}
}

// A room that saves nothing cannot be summarized. A member reads who can change that, and with which command; an
// operator reads what to switch on in the console.
func TestARoomThatSavesNothingSaysWhoCanChangeThat(t *testing.T) {
	t.Parallel()
	s := privacyServiceEnv(t, map[string]string{"MASAMONG_OPENROUTER_KEY": "fixture-only"})
	text := func(act string, slash bool) string {
		t.Helper()
		r := asMember(s, act, "ko", nil, slash)
		card, ok := r.Output["card"].(action.Card)
		if !r.OK || !ok {
			t.Fatalf("%+v %v", r.Error, r.Output)
		}
		return card.Text
	}
	openServers(t, s, func(d *config.Document) { d.Memory.Capture = true })
	if r := s.Execute(t.Context(), action.Request{Action: "channels.configure",
		Input: []byte(`{"guild_id":"500000000000000009","channel_id":"500000000000000008","capture":false}`)}); !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	if got := text("summaries.channel", true); !strings.Contains(got, "/관리") || strings.Contains(got, "콘솔") {
		t.Errorf("after a slash command: %q", got)
	}
	if got := text("summaries.channel", false); !strings.Contains(got, "!관리") {
		t.Errorf("after a typed command: %q", got)
	}
	openServers(t, s, func(d *config.Document) { d.Memory.Capture = false })
	if got := text("summaries.channel", true); strings.Contains(got, "/관리") || strings.Contains(got, "콘솔") || !strings.Contains(got, "봇 운영자") {
		t.Errorf("a server manager cannot change it: %q", got)
	}
	openServers(t, s, func(d *config.Document) {
		d.Memory.Capture, d.Access.Operators = true, []string{"500000000000000007"}
	})
	if got := text("summaries.channel", true); !strings.Contains(got, "콘솔") {
		t.Errorf("an operator: %q", got)
	}
}

// A text names a command as {/reminders}: written out it would be wrong for whoever cannot type "!" commands, or
// typed one when all others see slash commands. Left as they are: the consent notices, whose wording belongs to
// a policy version, and the texts that send people to a slash command because its answer is private.
func TestTextsNameCommandsByTheirToken(t *testing.T) {
	t.Parallel()
	s := privacyService(t)
	private := []string{"fortune.private_only", "fortune.register_first", "fortune.more_private", "notices.private_only", "notices.register_first.school"}
	for _, locale := range lang.Available() {
		var words []string
		for key, text := range s.I18n.Prefixed(locale, "discord.command.") {
			if name, field, _ := strings.Cut(key, "."); !strings.Contains(field, ".") && (field == "name" || field == "aliases") && name != "" {
				for _, w := range strings.Split(text, ",") {
					if w = strings.TrimSpace(w); w != "" {
						words = append(words, regexp.QuoteMeta(w))
					}
				}
			}
		}
		if len(words) < 30 {
			t.Fatalf("%s: %d command words", locale, len(words))
		}
		slices.SortFunc(words, func(a, b string) int { return len(b) - len(a) })
		typed := regexp.MustCompile(`(?:^|[\s\x60("'])[!/](?:` + strings.Join(words, "|") + `)(?:$|[\s\x60)."',])`)
		for key, text := range s.I18n.Prefixed(locale, "") {
			if strings.HasPrefix(key, "privacy.") && strings.HasSuffix(key, ".notice") || slices.Contains(private, key) {
				continue
			}
			if m := typed.FindString(text); m != "" {
				t.Errorf("%s: %s writes the command %q out: %s", locale, key, m, text)
			}
		}
	}
}

// What a text shows to write after a command ("{/admin} pause") is understood, and is in the text's own language: a
// reader cannot copy a word they do not have. The first word of an example of the settings is also the name of the
// slash command's option.
func TestExamplesAreInTheirLanguagesOwnWords(t *testing.T) {
	t.Parallel()
	s := privacyService(t)
	example := regexp.MustCompile("\\{/([a-z-]+)\\} ([^\\s`<>()]+)(?: ([^\\s`<>()]+))?")
	second := regexp.MustCompile("`/`([^`]+)`") // "{/admin} pause`/`resume`"
	seen := 0
	times, repeats := map[string]int{}, map[string]int{}
	for _, locale := range s.I18n.Locales() {
		// the words of a command by what they stand for: verb, mode, scope ...
		words := map[string]map[string]string{}
		for key, text := range s.I18n.Prefixed(locale, "discord.command.") {
			parts := strings.SplitN(key, ".", 3)
			if len(parts) < 3 || !slices.Contains([]string{"verb", "mode"}, parts[1]) {
				continue
			}
			kind := parts[0] + " " + parts[1]
			if words[kind] == nil {
				words[kind] = map[string]string{}
			}
			for _, w := range strings.Split(text, ",") {
				words[kind][strings.TrimSpace(w)] = parts[2]
			}
		}
		scopes := map[string]string{}
		for key, text := range s.I18n.Prefixed(locale, "privacy.scope.") {
			if scope, ok := strings.CutSuffix(key, ".aliases"); ok {
				for _, w := range strings.Split(text, ",") {
					scopes[strings.TrimSpace(w)] = scope
				}
			}
		}
		check := func(key, text string, known map[string]string, word string) string {
			seen++
			if known[word] == "" {
				t.Errorf("%s: %s shows %q, which is no word of that language: %s", locale, key, word, text)
			}
			return known[word]
		}
		for key, text := range s.I18n.Prefixed(locale, "") {
			if strings.HasPrefix(key, "privacy.") && strings.HasSuffix(key, ".notice") {
				continue // agreed to as they are
			}
			for _, m := range example.FindAllStringSubmatch(text, -1) {
				if m[1] == "remind" { // what follows is a time and what to remind, in words this language's readers understand
					said, _, _ := strings.Cut(text[strings.Index(text, m[0])+len("{/remind} "):], "`")
					pack, ok := lang.Get(locale)
					w, err := reminders.Parse(said, time.Date(2026, 9, 28, 10, 0, 0, 0, time.UTC), time.UTC, pack.Time, reminders.Options{})
					if !ok || err != nil || w.Rest == "" || strings.ContainsAny(w.Rest, "0123456789") {
						t.Errorf("%s: %s shows %q, which reads as %+v (%v)", locale, key, said, w, err)
					}
					times[locale]++
					if w.Repeat != nil {
						repeats[locale]++
					}
				}
				verbs := words[m[1]+" verb"]
				if verbs == nil {
					continue // it takes free text
				}
				verb := check(key, text, verbs, m[2])
				switch {
				case m[1] == "privacy":
					check(key, text, scopes, m[3])
				case m[1] == "admin" && m[3] != "" && !strings.HasPrefix(m[3], "@"):
					check(key, text, words["admin mode"], m[3])
				case m[1] == "mysettings":
					if name := s.commandText(locale, "mysettings", "option."+verb+".name"); name != m[2] {
						t.Errorf("%s: %s: the slash command's option is called %q, not %q", locale, key, name, m[2])
					}
				case m[1] == "transfer" && verb == "subscribe" && m[3] != "":
					c, _, err := s.noticeCatalog()
					if err != nil {
						t.Fatal(err)
					}
					if _, unknown := pickUniversities(c, m[3]); len(unknown) > 0 {
						t.Errorf("%s: %s names universities nobody finds: %q", locale, key, unknown)
					}
				}
			}
			if key == "access.help" {
				for _, m := range second.FindAllStringSubmatch(text, -1) {
					check(key, text, words["admin verb"], m[1])
				}
			}
		}
	}
	for _, locale := range s.I18n.Locales() {
		if times[locale] < 3 || repeats[locale] == 0 {
			t.Errorf("%s: %d examples of a time, %d of them of a repetition", locale, times[locale], repeats[locale])
		}
	}
	if seen < 150 {
		t.Fatalf("only %d words were looked at", seen)
	}
}

// The command a sentence names is the one the reader can use, also in a failure the card fills in again.
func TestCommandsInTextsFollowHowTheyWereAsked(t *testing.T) {
	t.Parallel()
	s := privacyService(t)
	inv := &action.Invoker{Via: "command", GuildID: statusGuild, ChannelID: statusChannel, UserID: statusUser}
	req := action.Request{Locale: "ko", Invoker: inv}
	typed := s.refuse(req, errcode.InvalidInput, "reminders.too_many", "n", 20).Error
	inv.Slash = true
	slash := s.refuse(req, errcode.InvalidInput, "reminders.too_many", "n", 20).Error
	for want, e := range map[string]*action.Error{"`!알림목록`": typed, "`/알림목록`": slash} {
		if !strings.Contains(e.Message, want) || !strings.Contains(e.Message, "20개") {
			t.Errorf("want %s: %s", want, e.Message)
		}
		if "`"+anyString(e.Args["/reminders"])+"`" != want {
			t.Errorf("the card fills the sentence from %v", e.Args)
		}
	}
	if text := s.I18n.T("ko", "updates.announce.dm_footer"); !strings.Contains(text, "`/업데이트`") {
		t.Errorf("a post nobody asked for: %s", text)
	}
}

// A failure's sentence with values in it carries them in the error's args too: a Discord card writes the sentence
// again in the reader's language, and without them it has gaps where the names and numbers were. s.refuse gives both
// the same values.
func TestFailuresCarryTheValuesOfTheirSentence(t *testing.T) {
	cat := privacyService(t).I18n
	isNil := func(e ast.Expr) bool { id, ok := e.(*ast.Ident); return ok && id.Name == "nil" }
	seen := 0
	for _, dir := range []string{".", "../connectors/discord", "../features/participation", "../transport/web", "../cli"} {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, file, nil, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			ast.Inspect(f, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				key, args := -1, -1
				switch {
				case sel.Sel.Name == "Fail" && len(call.Args) == 5: // action.Fail(req, code, key, msg, args)
					key, args = 2, 4
				case sel.Sel.Name == "failErr" && len(call.Args) >= 5: // s.failErr(req, code, key, err, args, pairs...)
					key, args = 2, 4
				default:
					return true
				}
				lit, ok := call.Args[key].(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				seen++
				k, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatal(err)
				}
				if text, _ := cat.Lookup("en", k); strings.Contains(text, "{") && isNil(call.Args[args]) {
					t.Errorf("%s: %q needs values (%s): use s.refuse, or give them as args", fset.Position(call.Pos()), k, text)
				}
				return true
			})
		}
	}
	if seen < 200 {
		t.Fatalf("only %d failures were read", seen)
	}
}
