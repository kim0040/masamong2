package discord

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"masamong/internal/action"
	"masamong/internal/errcode"
	"masamong/internal/lang"
)

// operatorWords are what only an operator can follow: the console, its pages, the log.
var operatorWords = []string{"콘솔", "로그에서", "설정에서", "초기 설정", "console", "Settings", "Connections", " log", "コンソール", "ログ", "設定で", "consola", "Ajustes", "Conexiones", "registro", "控制台", "日志", "在设置"}

func namesAny(text string, words []string) string {
	for _, w := range words {
		if strings.Contains(text, w) {
			return w
		}
	}
	return ""
}

// Something that is not set up: a member reads that it is not ready and whom to ask, an operator where to add it.
func TestOnlyOperatorsAreToldWhereToSetUp(t *testing.T) {
	cat := shippedCatalog()
	for name, act := range map[string]string{"weather": "weather.query", "alerts": "disasters.query", "quote": "finance.quote", "fx": "finance.fx",
		"search": "search.web", "places": "places.search", "image": "images.generate", "city.data": "city.data"} {
		cmd, ok := ByName(cat, name)
		if !ok {
			cmd = customCommand(ToolCommand{Tool: name, Aliases: []string{"버스"}, Custom: true})
		}
		res := action.Result{OK: true, Action: act, Output: map[string]any{"status": "unconfigured", "live": false}}
		for _, locale := range lang.Available() {
			member := Render(cat, res, cmd, locale).Embed
			if member.Description != cat.T(locale, "tool.not_ready") || namesAny(member.Description, operatorWords) != "" {
				t.Errorf("%s %s: a member reads %q", locale, name, member.Description)
			}
			operator := renderFor(cat, res, cmd, locale, true).Embed
			if namesAny(operator.Description, operatorWords) == "" || !strings.Contains(operator.Description, LocalName(cat, cmd, locale)) {
				t.Errorf("%s %s: an operator reads %q", locale, name, operator.Description)
			}
		}
	}
}

// A failure whose sentence is for operators has another one for members, in every language.
func TestAMembersFailureHasNoOperatorAdvice(t *testing.T) {
	cat := shippedCatalog()
	cmd, _ := ByName(cat, "search")
	for key, other := range memberTexts {
		for _, locale := range lang.Available() {
			if _, ok := cat.Lookup(locale, key); !ok {
				t.Errorf("%s has no %s", locale, key)
			}
			if _, ok := cat.Lookup(locale, other); !ok {
				t.Errorf("%s has no %s", locale, other)
			}
			res := action.Result{Action: "search.web", Error: &action.Error{Code: errcode.IO, MessageKey: key, Args: map[string]any{"provider": "finnhub", "tool": "버스"}}}
			text := Render(cat, res, cmd, locale).Embed.Description
			if w := namesAny(text, operatorWords); w != "" || strings.Contains(text, "finnhub") {
				t.Errorf("%s %s: a member reads %q (%s)", locale, key, text, w)
			}
			if own := cat.T(locale, key, "provider", "finnhub", "tool", "버스"); !strings.HasPrefix(renderFor(cat, res, cmd, locale, true).Embed.Description, own) {
				t.Errorf("%s %s: an operator does not read the detail", locale, key)
			}
		}
	}
}

// Every failure ends with what to do about it, once.
func TestAFailureSaysWhatToDoNext(t *testing.T) {
	cat := shippedCatalog()
	cmd, _ := ByName(cat, "search")
	next := func(name string) string { return cat.T("ko", "discord.render."+name) }
	for _, c := range []struct {
		what             string
		err              action.Error
		member, operator string // the last line
	}{
		{"a passing failure of a service", action.Error{Code: errcode.ProviderUnavailable, MessageKey: "generic.error", Retryable: true}, next("retry"), next("retry")},
		{"a service that refuses the key", action.Error{Code: errcode.ProviderRejected, MessageKey: "generic.error"}, next("service_problem"), cat.T("ko", "generic.error")},
		{"an unknown failure", action.Error{Code: errcode.IO, MessageKey: "generic.error"}, next("tell_operator"), cat.T("ko", "generic.error")},
		{"a key without a text", action.Error{Code: errcode.InvalidInput, MessageKey: "no.such.key"}, next("tell_operator"), cat.T("ko", "generic.error")},
		{"a tool that is off", action.Error{Code: errcode.FeatureDisabled, MessageKey: "tool.disabled", Args: map[string]any{"tool": "인터넷 검색"}}, next("ask_operator"), cat.T("ko", "tool.disabled", "tool", "인터넷 검색")},
		{"a wait that says how long", action.Error{Code: errcode.ToolLimited, MessageKey: "tool.cooldown", Retryable: true, Args: map[string]any{"tool": "인터넷 검색", "seconds": 7}},
			"인터넷 검색: 7초 뒤에 다시 쓸 수 있어요.", "인터넷 검색: 7초 뒤에 다시 쓸 수 있어요."},
		{"the month's budget", action.Error{Code: errcode.BudgetExceeded, MessageKey: "summary.budget"}, next("not_now"), cat.T("ko", "summary.budget")},
	} {
		res := action.Result{Action: "search.web", Error: &c.err}
		last := func(text string) string { return text[strings.LastIndex(text, "\n")+1:] }
		if got := last(Render(cat, res, cmd, "ko").Embed.Description); got != c.member {
			t.Errorf("%s: a member reads %q, want %q", c.what, got, c.member)
		}
		if got := last(renderFor(cat, res, cmd, "ko", true).Embed.Description); got != c.operator {
			t.Errorf("%s: an operator reads %q, want %q", c.what, got, c.operator)
		}
	}
}

// How to write a command is a hint, not an error card.
func TestAnInputErrorIsShownAsAHint(t *testing.T) {
	cat := shippedCatalog()
	cmd, _ := ByName(cat, "search")
	res := action.Result{Action: "search.web", Error: &action.Error{Code: errcode.InvalidInput, MessageKey: "usage.search", Args: map[string]any{"command": "!검색"}}}
	e := Render(cat, res, cmd, "ko").Embed
	if e.Color != colorNeutral || e.Title != "검색" || !strings.Contains(e.Description, "`!검색 ") || strings.Contains(e.Description, "\n") {
		t.Errorf("%+v", e)
	}
}

// What an operator's own tool answered is read by people: no Go or JSON syntax, no id, no host.
func TestAnOperatorsToolAnswersInLines(t *testing.T) {
	cat := shippedCatalog()
	cmd := customCommand(ToolCommand{Tool: "city.data", Aliases: []string{"버스", "bus"}, Custom: true, FirstParam: "stop"})
	show := func(out map[string]any) string {
		out["status"], out["live"], out["source"], out["tool"] = "ok", true, "http:api.example.com", "city.data"
		e := Render(cat, action.Result{OK: true, Action: "city.data", Output: out}, cmd, "ko").Embed
		if e.Title != "버스" {
			t.Errorf("title %q", e.Title)
		}
		if w := namesAny(e.Description, []string{"map[", "{", "city.data", "example.com", "e+", "<nil>"}); w != "" {
			t.Errorf("%q is shown: %s", w, e.Description)
		}
		return e.Description
	}
	if got, want := show(map[string]any{"data": map[string]any{"stop": "시청", "population": 12345678.0, "lines": []any{"9", "100"}, "none": nil,
		"arrivals": []any{map[string]any{"bus": "9", "min": 3.0}, map[string]any{"bus": "100", "min": 7.5}}}}),
		"**arrivals · 1 · bus**: 9\n**arrivals · 1 · min**: 3\n**arrivals · 2 · bus**: 100\n**arrivals · 2 · min**: 7.5\n**lines**: 9, 100\n**population**: 12345678\n**stop**: 시청"; got != want {
		t.Errorf("fields:\n%s\nwant:\n%s", got, want)
	}
	if got := show(map[string]any{"data_text": "곧 도착"}); got != "곧 도착" {
		t.Errorf("text: %q", got)
	}
	if got := show(map[string]any{"data": map[string]any{}}); got != cat.T("ko", "discord.render.search.none") {
		t.Errorf("nothing: %q", got)
	}
	many := map[string]any{}
	for i := range 80 {
		many[fmt.Sprintf("field%02d", i)] = i
	}
	if got := show(map[string]any{"data": many}); strings.Count(got, "\n") != toolLinesMax || !strings.HasSuffix(got, "…") {
		t.Errorf("a long answer: %d lines", strings.Count(got, "\n"))
	}
}

// An operator reads which service refused, and how.
func TestTheFailureNoteNamesTheService(t *testing.T) {
	for want, e := range map[string]action.Error{
		"PROVIDER_REJECTED · finnhub · HTTP 401": {Code: errcode.ProviderRejected, Args: map[string]any{"provider": "finnhub", "status": 401}},
		"PROVIDER_UNAVAILABLE · kma":             {Code: errcode.ProviderUnavailable, Args: map[string]any{"provider": "kma", "status": 0}},
		"INVALID_INPUT":                          {Code: errcode.InvalidInput},
	} {
		if got := failureNote(&e); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

// "!검색" alone is answered with how to write it: no chat turn, no model, no service.
func TestATypedCommandWithoutItsWordsIsAnswered(t *testing.T) {
	svc := svcForTest(t)
	banter := gatewayBanterService(t)
	d := newFXDelivery(t, svc, func(g *Gateway) {
		g.svc = banter
		g.cfg.RegisterCommands, g.cfg.MessageContent, g.cfg.CommandPrefix = true, true, "!"
	})
	d.prefix(t, "!투표")
	reply, ok := d.fake.find(http.MethodPost, "/channels/c/messages")
	if !ok {
		t.Fatalf("no reply: %+v", d.fake.calls)
	}
	if strings.Contains(reply.body, `"content":"reply"`) || !strings.Contains(reply.body, "`!poll ") {
		t.Errorf("reply: %s", reply.body)
	}
	if _, typing := d.fake.find(http.MethodPost, "/channels/c/typing"); typing {
		t.Error("the command carried on as a conversation")
	}
}
