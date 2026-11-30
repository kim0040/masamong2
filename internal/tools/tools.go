// Package tools is the product tool registry: which Actions the bot can use as tools, how each is
// switched on (instance, chat planner, Discord commands, per channel), how often it may run, and
// operator-defined tools (config `tools:` with an `http:` block) that need no code.
//
// A built-in tool is an existing catalog Action; this package only describes it. Planner text for
// built-ins comes from the language pack (internal/lang); config can override it per tool.
package tools

import (
	"errors"
	"fmt"
	"maps"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"masamong/internal/catalog"
	"masamong/internal/providers/websearch"
	"masamong/internal/secrets"
)

// Limits cap how often a tool runs. Zero means no limit. Days are calendar days in the instance
// time zone (i18n.timezone).
type Limits struct {
	PerDay           int `yaml:"per_day,omitempty" json:"per_day,omitempty"`                   // every caller together
	PerUserPerDay    int `yaml:"per_user_per_day,omitempty" json:"per_user_per_day,omitempty"` // one Discord user
	PerChannelPerDay int `yaml:"per_channel_per_day,omitempty" json:"per_channel_per_day,omitempty"`
	CooldownSec      int `yaml:"cooldown_sec,omitempty" json:"cooldown_sec,omitempty"` // between two calls of one user
}

// Zero reports whether no limit is set.
func (l Limits) Zero() bool { return l == Limits{} }

// Param is one parameter of an operator-defined tool.
type Param struct {
	Name        string `yaml:"name" json:"name"`
	Required    bool   `yaml:"required,omitempty" json:"required,omitempty"`
	Description string `yaml:"description,omitempty" json:"description,omitempty"`
}

// HTTP defines an operator tool that GETs one https endpoint. {param} placeholders in URL are
// URL-escaped parameter values; {credential} (URL or header values) is the secret behind
// CredentialRef, which never appears in config, logs or tool output.
type HTTP struct {
	URL           string            `yaml:"url" json:"url"`
	Headers       map[string]string `yaml:"headers,omitempty" json:"headers,omitempty"`
	CredentialRef string            `yaml:"credential_ref,omitempty" json:"credential_ref,omitempty"`
	TimeoutSec    int               `yaml:"timeout_sec,omitempty" json:"timeout_sec,omitempty"` // default 10
	MaxChars      int               `yaml:"max_chars,omitempty" json:"max_chars,omitempty"`     // output cap, default 3000
	Pick          []string          `yaml:"pick,omitempty" json:"pick,omitempty"`               // JSON fields to keep (a.b.c paths)
}

// Settings is config `tools.<id>`. Pointers are tri-state: unset keeps the built-in default.
type Settings struct {
	Enabled     *bool          `yaml:"enabled,omitempty" json:"enabled,omitempty"`   // false: refused everywhere (chat, commands, CLI, GUI)
	Chat        *bool          `yaml:"chat,omitempty" json:"chat,omitempty"`         // the conversation planner may call it
	Commands    *bool          `yaml:"commands,omitempty" json:"commands,omitempty"` // Discord !prefix and slash command
	Aliases     []string       `yaml:"aliases,omitempty" json:"aliases,omitempty"`   // !prefix words (replace the built-in list)
	Description string         `yaml:"description,omitempty" json:"description,omitempty"`
	Route       string         `yaml:"route,omitempty" json:"route,omitempty"` // one "when to use" hint for the planner
	Defaults    map[string]any `yaml:"defaults,omitempty" json:"defaults,omitempty"`
	Params      []Param        `yaml:"params,omitempty" json:"params,omitempty"` // operator tools only
	Limits      Limits         `yaml:"limits,omitempty" json:"limits,omitempty"`
	HTTP        *HTTP          `yaml:"http,omitempty" json:"http,omitempty"` // present = operator-defined tool
}

// Input is one input of a built-in tool. The console builds a tool's test form and its default-value
// form from these, so a tool's inputs are described once, here, next to the Action that reads them.
type Input struct {
	Name     string   `json:"name"`
	Type     string   `json:"type"` // text | number | select | bool | url | provider (a configured provider of the tool) | list (up to Max texts)
	Required bool     `json:"required,omitempty"`
	Options  []string `json:"options,omitempty"` // select values; labels are the console's toolp.<name>.<value>
	Min      int      `json:"min,omitempty"`
	Max      int      `json:"max,omitempty"`
	Example  string   `json:"example,omitempty"` // language-neutral placeholder; the console may have a localized one
	// Operator marks a setting of the tool that only the operator sets (a default in the console): the
	// chat model is never offered it, and the console's test form leaves it out.
	Operator bool `json:"operator,omitempty"`
}

// Builtin describes a product Action used as a tool.
type Builtin struct {
	ID          string
	Feature     string   // features.<name> switch that also gates it ("" = none)
	Chat        bool     // offered to the planner unless config says otherwise
	Command     bool     // has a Discord command
	Implemented bool     // false: fixture output only; never offered to the planner by default
	Required    []string // parameters that must be real values
	Scoped      bool     // acts on the calling channel (scope is injected, never taken from the planner)
	Writes      bool     // creates state; not executed by a dry-run chat turn
	// Once: in a chat turn, a call that succeeded closes the tool for the turn's later rounds. Several
	// calls in one round still make several (two reminders asked at once); a second call in a later
	// round would be the same request made twice (a second confirmation card for one reminder).
	Once bool
	// Final: in a chat turn, a tool whose one result is the answer. A loop round whose calls are all of
	// such tools and all found what they looked for ends the loop without asking the model again.
	Final bool
	// Parallel: in a chat turn, calls of this tool in one round run at once instead of one after another.
	// Only read-only lookups that may run twice side by side (a search, a forecast, a quote); never a tool
	// that writes or is Once.
	Parallel bool
	// MaxFeeUSD is the most one call pays a service of its own (0 = nothing or not known). Under a money cap
	// a call holds it instead of making the turn's next steps wait for its fee (chat Guard holds). A chat
	// turn replaces the bound of search.web and finance.quote with what the configured search order may
	// cost for the call's depth (application searchFees).
	MaxFeeUSD float64
	Sample    map[string]any
	Inputs    []Input
	// Providers are the provider kinds the tool calls; any one of them with a key is enough (weather:
	// keyless Open-Meteo or KMA; search: whichever search services have keys). Empty: no provider.
	Providers []string
	// Uses says where a tool without a keyed provider gets its answer: "model" (a model role, its
	// cost counts toward the budget) or "web" (public pages read directly). Empty: neither.
	Uses string
	// Role is the model role the tool cannot work without ("response", "summary", "image", or "embed"
	// for the memory index). The console and the dashboard read a tool's readiness from it.
	Role string
	// OptIn tools stay off until the operator turns them on: they hand what people post (a link) to
	// an outside service, which nobody agreed to by installing the bot.
	OptIn bool
	// WebContent tools return text written by anyone on the open web (search results, a read page),
	// which may carry planted instructions: once one has answered, the chat tool loop stops offering
	// tools that write (Writes) for the rest of the turn.
	WebContent bool
}

var (
	days14    = []string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9", "10", "11", "12", "13"}
	fresh     = []string{"day", "week", "month"}
	ratios    = []string{"1:1", "16:9", "9:16", "4:3", "3:4"}
	subscribe = []string{"status", "subscribe", "unsubscribe"}
)

// Builtins lists the built-in tools in planner-menu order.
func Builtins() []Builtin {
	return []Builtin{
		{ID: "memory.search", Chat: true, Implemented: true, Role: "embed", Inputs: []Input{{Name: "query", Type: "text", Required: true}}},
		{ID: "weather.query", Feature: "weather", Chat: true, Command: true, Implemented: true, Parallel: true, Sample: map[string]any{}, Providers: []string{"open_meteo", "kma"},
			Inputs: []Input{{Name: "region", Type: "text", Example: "Seoul · Tokyo · Paris"}, {Name: "day_offset", Type: "select", Options: days14}}},
		{ID: "disasters.query", Feature: "disasters", Chat: true, Command: true, Implemented: true, Parallel: true, Sample: map[string]any{}, Providers: []string{"kma"},
			Inputs: []Input{{Name: "days", Type: "number", Min: 1, Max: 7, Example: "3"}}},
		{ID: "finance.quote", Feature: "finance", Chat: true, Command: true, Implemented: true, Parallel: true,
			// a quote the service cannot give is looked up with one standard web search
			MaxFeeUSD: 0.01, Required: []string{"symbol"}, Sample: map[string]any{"symbol": "AAPL"}, Providers: []string{"finnhub"},
			Inputs: []Input{{Name: "symbol", Type: "text", Required: true, Example: "AAPL · 005930.KS"}, {Name: "krw", Type: "bool"}}},
		{ID: "finance.fx", Feature: "finance", Chat: true, Command: true, Implemented: true, Parallel: true, Required: []string{"base"}, Sample: map[string]any{"base": "USD"}, Providers: []string{"exchangerate"},
			Inputs: []Input{{Name: "base", Type: "text", Required: true, Example: "USD"}, {Name: "symbols", Type: "text", Example: "KRW, JPY, EUR"},
				// an amount of the base to state in each symbol ("50,000"); text, so a decimal or a thousands comma reads
				{Name: "amount", Type: "text", Example: "50000"}}},
		{ID: "search.web", Feature: "search", Chat: true, Command: true, Implemented: true, WebContent: true, Parallel: true, MaxFeeUSD: 0.06, Required: []string{"query"}, Sample: map[string]any{"query": "masamong", "size": 1},
			Providers: websearch.Kinds,
			Inputs: []Input{{Name: "query", Type: "text", Required: true}, {Name: "size", Type: "number", Min: 1, Max: 10, Example: "5"},
				{Name: "fresh", Type: "select", Options: fresh},
				// quick: one fact; deep: a wider, slower look (a digest, a comparison); news: press coverage; research: papers
				{Name: "depth", Type: "select", Options: []string{"quick", "standard", "deep"}},
				{Name: "topic", Type: "select", Options: []string{"general", "news", "research"}},
				// with depth deep: the same question asked from other angles, searched in the same call
				{Name: "queries", Type: "list", Max: 3},
				// how many result pages are read for passages; 0 keeps the search to snippets (searchPages)
				{Name: "pages", Type: "number", Min: 0, Max: 10, Example: "3"},
				{Name: "provider", Type: "provider"}}},
		{ID: "places.search", Feature: "search", Chat: true, Command: true, Implemented: true, Final: true, Parallel: true, Required: []string{"query"}, Sample: map[string]any{"query": "강남역 맛집", "size": 3},
			Providers: []string{"kakao_search"},
			Inputs:    []Input{{Name: "query", Type: "text", Required: true, Example: "강남역 맛집 · Hongdae cafe"}, {Name: "size", Type: "number", Min: 1, Max: 15, Example: "5"}}},
		{ID: "web.read", Feature: "search", Chat: true, Implemented: true, OptIn: true, WebContent: true, Parallel: true, Required: []string{"url"}, Sample: map[string]any{"url": "https://example.com", "max_chars": 600},
			Providers: []string{"jina_reader"},
			Inputs:    []Input{{Name: "url", Type: "url", Required: true, Example: "https://…"}, {Name: "max_chars", Type: "number", Min: 500, Max: 20000, Example: "2800"}}},
		{ID: "images.generate", Feature: "images", Chat: true, Command: true, Uses: "model", Role: "image", Implemented: true, Required: []string{"prompt"}, Writes: true, Once: true,
			Inputs: []Input{{Name: "prompt", Type: "text", Required: true}, {Name: "aspect_ratio", Type: "select", Options: ratios},
				// subjects: who is drawn, by name or <@id> (at most 3); the server adds what they said about their looks,
				// likes, traits and nicknames as reference text (image_subjects.go)
				{Name: "subjects", Type: "list", Max: 3, Example: "names or <@id> of the people drawn"},
				// async: a picture asked for in chat is drawn in the background (default on; imagequeue.go)
				{Name: "async", Type: "bool", Operator: true},
				// memory_detail: how much of the room's memory a picture draws on (off, light, rich; unset = rich;
				// image_scene.go)
				{Name: "memory_detail", Type: "select", Options: []string{"off", "light", "rich"}, Operator: true}}},
		{ID: "polls.create", Feature: "polls", Chat: true, Command: true, Implemented: true, Required: []string{"question"}, Scoped: true, Writes: true, Once: true,
			Inputs: []Input{{Name: "question", Type: "text", Required: true}, {Name: "options_text", Type: "text"},
				{Name: "options", Type: "list", Max: 10},
				{Name: "duration_hours", Type: "number", Min: 1, Max: 768, Example: "24"}, {Name: "allow_multiselect", Type: "bool"}}},
		{ID: "help.version", Chat: true, Command: true, Implemented: true, Sample: map[string]any{}},
		{ID: "activity.ranking", Chat: true, Command: true, Implemented: true, Scoped: true, Sample: map[string]any{"period": "week"},
			Inputs: []Input{{Name: "period", Type: "select", Options: []string{"today", "week", "month", "all"}}}},
		{ID: "summaries.channel", Feature: "summaries", Chat: true, Uses: "model", Role: "summary", Command: true, Implemented: true, Scoped: true,
			Inputs: []Input{{Name: "refresh", Type: "bool"}}},
		{ID: "polls.vote", Feature: "polls", Implemented: true, Scoped: true, Writes: true,
			Inputs: []Input{{Name: "id", Type: "text", Required: true}, {Name: "option_ids_text", Type: "text", Required: true}}},
		{ID: "polls.close", Feature: "polls", Implemented: true, Scoped: true, Writes: true, Inputs: []Input{{Name: "id", Type: "text", Required: true}}},
		{ID: "polls.result", Feature: "polls", Implemented: true, Inputs: []Input{{Name: "id", Type: "text", Required: true}}},
		{ID: "fortune.query", Feature: "fortune", Command: true, Uses: "model", Role: "response", Implemented: true,
			Inputs: []Input{{Name: "what", Type: "select", Options: []string{"today", "detail", "month", "year", "zodiac", "ranking", "animals"}},
				// the natal hour pillar's solar-time correction in minutes (application/fortune.go hourCorrection)
				{Name: "hour_correction_minutes", Type: "number", Min: -120, Max: 120, Example: "30", Operator: true}}},
		{ID: "fortune.subscribe", Feature: "fortune", Command: true, Uses: "model", Role: "response", Implemented: true, Writes: true,
			Inputs: []Input{{Name: "op", Type: "select", Options: subscribe}, {Name: "time", Type: "text", Example: "08:00"}}},
		{ID: "notices.status", Feature: "notices", Command: true, Uses: "web", Implemented: true,
			Inputs: []Input{{Name: "kind", Type: "select", Options: []string{"school", "transfer"}}}},
		{ID: "notices.subscribe", Feature: "notices", Command: true, Uses: "web", Implemented: true, Writes: true,
			Inputs: []Input{{Name: "op", Type: "select", Options: subscribe}, {Name: "kind", Type: "select", Options: []string{"school", "transfer"}},
				{Name: "universities", Type: "text"}, {Name: "time", Type: "text", Example: "08:00"}}},
		{ID: "transfer.recent", Feature: "notices", Command: true, Uses: "web", Implemented: true,
			Inputs: []Input{{Name: "universities", Type: "text"}, {Name: "days", Type: "number", Min: 1, Max: 365, Example: "30"}}},
		{ID: "reminders.propose", Feature: "reminders", Chat: true, Command: true, Implemented: true, Writes: true, Once: true,
			Inputs: []Input{{Name: "when", Type: "text", Required: true}, {Name: "what", Type: "text"},
				// repeating: the rule, and an optional end
				{Name: "repeat", Type: "select", Options: []string{"daily", "weekly", "monthly", "hours"}},
				{Name: "weekdays", Type: "text", Example: "mon,wed"},
				{Name: "day", Type: "number", Min: 1, Max: 31},
				{Name: "every", Type: "number", Min: 1, Max: 48},
				{Name: "until", Type: "text", Example: "2026-12-31"},
				{Name: "count", Type: "number", Min: 1, Max: 366},
				// the reminder points at what was just said: keep the last lines of the conversation with it
				{Name: "with_context", Type: "bool"},
				// a scheduled task (reminders_task.go): the bot does task when due and posts the answer;
				// ask is the one question to put first when the request misses something the run needs
				{Name: "kind", Type: "select", Options: []string{"reminder", "task"}},
				{Name: "task", Type: "text"}, {Name: "ask", Type: "text"}}},
		{ID: "reminders.update", Feature: "reminders", Chat: true, Command: true, Implemented: true, Writes: true,
			Inputs: []Input{{Name: "op", Type: "select", Options: []string{"list", "cancel", "pause", "resume"}}, {Name: "id", Type: "text"},
				// the words that name the reminder when no id is known ("뉴스")
				{Name: "match", Type: "text"}}},
		{ID: "chat.respond", Implemented: true, Role: "response"}, // the conversation itself: limits apply to replies
	}
}

// Lookup finds a built-in tool.
func Lookup(id string) (Builtin, bool) {
	for _, b := range Builtins() {
		if b.ID == id {
			return b, true
		}
	}
	return Builtin{}, false
}

var (
	customIDRE = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z0-9_]+)+$`)
	aliasRE    = regexp.MustCompile(`^[^\s!/]{1,32}$`)
	paramRE    = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
	placeRE    = regexp.MustCompile(`\{([a-z][a-z0-9_]*)\}`)
)

// Validate checks one `tools.<id>` entry. It also refuses a key written into an operator tool's headers or
// web address (DirectSecret): a change must put it in credential_ref.
func Validate(id string, s Settings) error {
	if err := validate(id, s, false); err != nil {
		return err
	}
	if s.HTTP != nil {
		return DirectSecret(id, s.HTTP)
	}
	return nil
}

// validate checks an entry; skipURL leaves the web address policy to ValidateLenient. It does not look for
// keys written into the entry (DirectSecret): a configuration an earlier release accepted may hold one, and
// it still loads (the tool warns when it runs).
func validate(id string, s Settings, skipURL bool) error {
	skipURL = skipURL || s.Enabled != nil && !*s.Enabled // a tool that is switched off calls nothing
	if s.HTTP == nil {
		if _, ok := Lookup(id); !ok {
			return fmt.Errorf("tools.%s: not a built-in tool (an operator tool needs an http: block)", id)
		}
		if len(s.Params) > 0 {
			return fmt.Errorf("tools.%s.params: only operator tools declare params", id)
		}
	} else {
		if !customIDRE.MatchString(id) {
			return fmt.Errorf("tools.%s: operator tool IDs look like group.name (lowercase, at least one dot)", id)
		}
		if _, ok := catalog.Lookup(id); ok {
			return fmt.Errorf("tools.%s: collides with a product Action", id)
		}
		if strings.TrimSpace(s.Description) == "" {
			return fmt.Errorf("tools.%s.description: required (the planner decides from it)", id)
		}
		if err := validateHTTP(id, s, skipURL); err != nil {
			return err
		}
	}
	l := s.Limits
	if l.PerDay < 0 || l.PerUserPerDay < 0 || l.PerChannelPerDay < 0 || l.CooldownSec < 0 || l.CooldownSec > 86400 {
		return fmt.Errorf("tools.%s.limits: values must be 0 (no limit) or positive; cooldown_sec at most 86400", id)
	}
	for _, a := range s.Aliases {
		if !aliasRE.MatchString(a) {
			return fmt.Errorf("tools.%s.aliases: %q must be one word without ! or /", id, a)
		}
	}
	if len([]rune(s.Description)) > 600 || len([]rune(s.Route)) > 200 {
		return fmt.Errorf("tools.%s: description at most 600 and route at most 200 characters", id)
	}
	return nil
}

// checkToolURL applies the web address policy to an operator tool's URL (placeholders removed).
func checkToolURL(id string, s Settings) error {
	u, err := url.Parse(strings.NewReplacer("{", "", "}", "").Replace(s.HTTP.URL))
	if err != nil || u.Host == "" {
		return fmt.Errorf("tools.%s.http.url: not a URL", id)
	}
	if err := ValidateHTTPURL(u.String()); err != nil {
		return &URLPolicyError{Path: "tools." + id + ".http.url", Reason: err}
	}
	return nil
}

func validateHTTP(id string, s Settings, skipURL bool) error {
	h := s.HTTP
	if u, err := url.Parse(strings.NewReplacer("{", "", "}", "").Replace(h.URL)); err != nil || u.Host == "" {
		return fmt.Errorf("tools.%s.http.url: not a URL", id)
	}
	if !skipURL {
		if err := checkToolURL(id, s); err != nil {
			return err
		}
	}
	_, hostPart, _ := strings.Cut(h.URL, "://")
	if i := strings.IndexAny(hostPart, "/?#"); i >= 0 {
		hostPart = hostPart[:i]
	}
	if strings.ContainsAny(hostPart, "{}") {
		return fmt.Errorf("tools.%s.http.url: the host cannot contain placeholders", id)
	}
	if h.CredentialRef != "" && !secrets.ValidRef(h.CredentialRef) {
		return fmt.Errorf("tools.%s.http.credential_ref must be %s, never the secret", id, secrets.Hint)
	}
	uses := strings.Contains(h.URL, "{credential}")
	for _, v := range h.Headers {
		uses = uses || strings.Contains(v, "{credential}")
	}
	if uses && h.CredentialRef == "" {
		return fmt.Errorf("tools.%s.http: {credential} used without credential_ref", id)
	}
	if h.TimeoutSec < 0 || h.TimeoutSec > 60 || h.MaxChars < 0 || h.MaxChars > 20000 {
		return fmt.Errorf("tools.%s.http: timeout_sec 0–60, max_chars 0–20000", id)
	}
	names := map[string]bool{}
	for _, p := range s.Params {
		if !paramRE.MatchString(p.Name) || p.Name == "credential" || names[p.Name] {
			return fmt.Errorf("tools.%s.params: bad or duplicate name %q", id, p.Name)
		}
		names[p.Name] = true
	}
	for _, m := range placeRE.FindAllStringSubmatch(h.URL, -1) {
		if m[1] != "credential" && !names[m[1]] {
			return fmt.Errorf("tools.%s.http.url: {%s} is not a declared param", id, m[1])
		}
	}
	return nil
}

// Header and query names that carry a key. Names are compared normalized (lowercase, - and _ dropped:
// X-Auth-Key, authKey and api_key are one name to a service). A header is one when its name is listed
// or holds one of secretNameParts; a query parameter when its name is listed. Export masking
// (config.show) uses the same classifiers so what validation refuses is what an export hides.
var (
	secretHeaders   = []string{"authorization", "proxyauthorization", "cookie"}
	secretNameParts = []string{"key", "token", "secret", "auth", "signature", "password"}
	secretQuery     = []string{"key", "apikey", "token", "accesstoken", "authtoken", "auth", "authkey",
		"servicekey", "secret", "clientsecret", "password", "passwd", "signature", "sig", "appkey", "appsecret"}
	wholePlaceRE  = regexp.MustCompile(`^\{[a-z][a-z0-9_]*\}$`)
	credPlaceRE   = regexp.MustCompile(`\{credential\}`)
	credQuotedRE  = regexp.MustCompile(`"\{credential\}"|'\{credential\}'`)
	literalPairRE = regexp.MustCompile(`=[^\s=;&]+`)

	// Words that may stand beside a {credential} reference without being read as a key: the
	// authentication schemes a service asks for (Authorization: Bearer {credential}). Compared
	// normalized, like header names. The word right before the reference may name a scheme the list
	// does not know (ApiKey, Key, Client-ID); it only has to be one scheme-shaped word.
	authSchemes = []string{"basic", "bearer", "bot", "digest", "hoba", "mutual", "negotiate", "oauth",
		"privatetoken", "scramsha1", "scramsha256", "token", "aws4hmacsha256"}
	// An unknown scheme word is letters with at most one hyphen and short (ApiKey, Key, Client-ID,
	// GenieKey). Keys are long or carry digits, so a word that looks like one stays a literal.
	schemeWordRE = regexp.MustCompile(`^[A-Za-z]{1,16}(-[A-Za-z]{1,16})?$`)
)

// normalizedSecretName folds a header or query name for comparison: lowercase, - and _ dropped.
func normalizedSecretName(name string) string {
	return strings.NewReplacer("-", "", "_", "").Replace(strings.ToLower(strings.TrimSpace(name)))
}

// SecretHeaderName reports whether a header name carries a key: an authorization or cookie header,
// or a key-like name (X-API-Key, X-Auth-Key, authKey).
func SecretHeaderName(name string) bool {
	n := normalizedSecretName(name)
	if slices.Contains(secretHeaders, n) {
		return true
	}
	for _, part := range secretNameParts {
		if strings.Contains(n, part) {
			return true
		}
	}
	return false
}

// SecretQueryName reports whether a query parameter name carries a key.
func SecretQueryName(name string) bool {
	return slices.Contains(secretQuery, normalizedSecretName(name))
}

// DirectHeaderValue reports whether a header value holds a key itself. Any literal is one; a
// {credential} placeholder alone (Bearer {credential}, a cookie's session={credential}) is the
// reference it should be, with or without quotes around it (session="{credential}"). What stands
// beside the placeholder must be syntax — the name it is assigned to (session=), a separator or a
// scheme word; a single word right before the reference reads as the scheme even when the list does
// not know it (Authorization: ApiKey {credential}). Any other literal is a key kept in the
// configuration, with or without an = segment (session={credential}; fallback=x, Bearer
// lit{credential}, Bearer lit {credential}).
func DirectHeaderValue(value string) bool {
	v := strings.TrimSpace(value)
	if v == "" {
		return false
	}
	if !strings.Contains(v, "{credential}") {
		return true
	}
	v = credQuotedRE.ReplaceAllString(v, "{credential}") // the quotes around the reference alone hold nothing
	before, after, _ := strings.Cut(v, "{credential}")
	after = credPlaceRE.ReplaceAllString(after, "")
	if literalPairRE.MatchString(before + after) {
		return true
	}
	breaks := func(r rune) bool { return r == ';' || unicode.IsSpace(r) }
	beforeSegs := strings.FieldsFunc(before, breaks)
	bare := 0
	scheme := ""
	for _, seg := range beforeSegs {
		if !strings.HasSuffix(seg, "=") {
			bare++
			scheme = seg
		}
	}
	// the word stands free as the scheme only when it is the single word before the reference and a
	// space sets it off from it (lit{credential} stays a literal)
	// and only spaces stand between them (lit; {credential} stays a literal)
	if bare != 1 || len(before) == 0 || !unicode.IsSpace(rune(before[len(before)-1])) || len(scheme) > 16 ||
		!schemeWordRE.MatchString(scheme) || !strings.HasSuffix(strings.TrimRightFunc(before, unicode.IsSpace), scheme) {
		scheme = ""
	}
	direct := func(segs []string) bool {
		for _, seg := range segs {
			if strings.HasSuffix(seg, "=") || slices.Contains(authSchemes, normalizedSecretName(seg)) {
				continue
			}
			if seg == scheme {
				scheme = ""
				continue
			}
			return true
		}
		return false
	}
	return direct(beforeSegs) || direct(strings.FieldsFunc(after, breaks))
}

// DirectSecretError says which field of an operator tool holds a key written into the configuration. The
// caller shows it in the person's language from Tool, Field and Param (never the value); Error is the
// English text for logs and the CLI.
type DirectSecretError struct {
	Tool  string
	Field string // headers.<name>, or url
	Param string // the query parameter, when Field is url
}

func (e *DirectSecretError) Error() string {
	if e.Param != "" {
		return fmt.Sprintf("tools.%s.http.url: the %s parameter holds a key written into the configuration; put the key in credential_ref and write %s={credential}", e.Tool, e.Param, e.Param)
	}
	return fmt.Sprintf("tools.%s.http.%s: holds a key written into the configuration; put the key in credential_ref and write {credential} here", e.Tool, e.Field)
}

// Where is the field as a person reads it: the header's name, or the web address's parameter.
func (e *DirectSecretError) Where() string {
	if e.Param != "" {
		return "url: " + e.Param
	}
	return e.Field
}

// DirectSecret refuses a key written straight into an operator tool's headers or web address: such a value
// is exported and backed up as if it were not a secret. A header that carries a key must hold {credential}
// (the value of credential_ref); a query parameter that carries one must be {credential} or a declared
// parameter's placeholder. The error names the tool and the field.
func DirectSecret(id string, h *HTTP) error {
	if h == nil {
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(h.Headers)) {
		if SecretHeaderName(name) && DirectHeaderValue(h.Headers[name]) {
			return &DirectSecretError{Tool: id, Field: "headers." + name}
		}
	}
	if _, query, ok := strings.Cut(h.URL, "?"); ok {
		query, _, _ = strings.Cut(query, "#")
		for _, pair := range strings.Split(query, "&") {
			name, v, _ := strings.Cut(pair, "=")
			// a parameter name can be percent-encoded (api%5Fkey); classify what it decodes to
			if unescaped, err := url.QueryUnescape(name); err == nil {
				name = unescaped
			}
			if v == "" || v == "{credential}" || wholePlaceRE.MatchString(v) || !SecretQueryName(name) {
				continue
			}
			return &DirectSecretError{Tool: id, Field: "url", Param: name}
		}
	}
	return nil
}

// ValidateHTTPURL allows trusted HTTPS endpoints and explicit local HTTP endpoints only.
//
// The error names the rule that failed, because the address may be one an earlier release accepted:
// a message that says "must use https" about an https address (one with a user name in it) sends the
// operator looking in the wrong place.
func ValidateHTTPURL(raw string) error {
	u, err := url.Parse(raw)
	switch {
	case err != nil || u.Host == "" || u.Hostname() == "" || u.Opaque != "":
		return fmt.Errorf("not a valid web address")
	case u.User != nil:
		return fmt.Errorf("the address contains a user name or password (user:pass@host); keep the key in credential_ref and remove it from the address")
	case u.Scheme != "http" && u.Scheme != "https":
		return fmt.Errorf("the address scheme %q is not allowed; use https", u.Scheme)
	case u.Scheme == "https":
		return nil
	}
	host := u.Hostname()
	if ip := net.ParseIP(host); strings.EqualFold(host, "localhost") || ip != nil && ip.IsLoopback() {
		return nil
	}
	if strings.Contains(strings.ToLower(host), "localhost") || strings.HasPrefix(host, "127.") {
		return fmt.Errorf("plain http is only allowed for localhost, 127.x.x.x and [::1]; %q only looks like one (a look-alike name resolves elsewhere); use https", host)
	}
	return fmt.Errorf("plain http is only allowed for localhost, 127.x.x.x and [::1], not for %q; use https", host)
}

// URLPolicyError is a web address the URL policy refuses. Configurations an earlier release accepted
// can hold one, so loading a committed configuration treats it differently from a new change
// (config.ParseCommitted).
type URLPolicyError struct {
	Path   string // providers.<id>.base_url, tools.<id>.http.url
	Reason error
}

func (e *URLPolicyError) Error() string { return e.Path + ": " + e.Reason.Error() }
func (e *URLPolicyError) Unwrap() error { return e.Reason }

// ValidateLenient is Validate that reports a refused web address separately instead of failing on it:
// problem is non-nil when the only thing wrong is the address; err when anything else is.
func ValidateLenient(id string, s Settings) (problem *URLPolicyError, err error) {
	if err := validate(id, s, true); err != nil {
		return nil, err
	}
	if s.HTTP != nil && (s.Enabled == nil || *s.Enabled) {
		if err := checkToolURL(id, s); err != nil {
			var pe *URLPolicyError
			if errors.As(err, &pe) {
				return pe, nil
			}
			return nil, err
		}
	}
	return nil, nil
}

// RequiredParams lists required parameters of an operator tool.
func (s Settings) RequiredParams() []string {
	var out []string
	for _, p := range s.Params {
		if p.Required {
			out = append(out, p.Name)
		}
	}
	return out
}

// Custom reports whether the entry defines an operator tool.
func (s Settings) Custom() bool { return s.HTTP != nil }

// Resolved is a tool's effective state after merging built-in defaults, config and feature flags.
type Resolved struct {
	ID          string         `json:"id"`
	Kind        string         `json:"kind"` // builtin | http
	Enabled     bool           `json:"enabled"`
	Reason      string         `json:"reason,omitempty"` // why disabled: config | feature_flag
	Chat        bool           `json:"chat"`
	Commands    bool           `json:"commands"`
	CanChat     bool           `json:"can_chat"`    // the model may be offered it (a built-in made for conversation)
	CanCommand  bool           `json:"can_command"` // it has a Discord command
	Implemented bool           `json:"implemented"`
	Aliases     []string       `json:"aliases,omitempty"`
	Description string         `json:"description,omitempty"` // config override ("" = language pack)
	Route       string         `json:"route,omitempty"`
	Required    []string       `json:"required,omitempty"`
	Defaults    map[string]any `json:"defaults,omitempty"`
	Limits      Limits         `json:"limits"`
	Scoped      bool           `json:"scoped,omitempty"`
	Writes      bool           `json:"writes,omitempty"`
	Once        bool           `json:"-"` // Builtin.Once
	Final       bool           `json:"-"` // Builtin.Final
	Parallel    bool           `json:"-"` // Builtin.Parallel
	MaxFeeUSD   float64        `json:"-"` // Builtin.MaxFeeUSD
	Inputs      []Input        `json:"inputs,omitempty"`
	Providers   []string       `json:"providers,omitempty"` // provider kinds, any one with a key is enough
	Uses        string         `json:"uses,omitempty"`
	Role        string         `json:"role,omitempty"`
	OptIn       bool           `json:"opt_in,omitempty"`
	WebContent  bool           `json:"web_content,omitempty"`
	Sample      map[string]any `json:"sample,omitempty"`
	HTTP        *HTTP          `json:"-"`
}

func boolOr(p *bool, def bool) bool {
	if p == nil {
		return def
	}
	return *p
}

// Resolve merges built-ins with config. features is config `features` (nil = all on). Operator
// tools follow built-ins in ID order.
func Resolve(cfg map[string]Settings, features map[string]bool) []Resolved {
	var out []Resolved
	for _, b := range Builtins() {
		s := cfg[b.ID]
		r := Resolved{ID: b.ID, Kind: "builtin", Implemented: b.Implemented, Required: b.Required, Scoped: b.Scoped, Writes: b.Writes, Once: b.Once, Final: b.Final,
			Parallel: b.Parallel, MaxFeeUSD: b.MaxFeeUSD, Description: s.Description, Route: s.Route, Defaults: s.Defaults, Limits: s.Limits, Inputs: b.Inputs, Providers: b.Providers, Uses: b.Uses, Role: b.Role, OptIn: b.OptIn, Sample: b.Sample,
			WebContent: b.WebContent}
		r.Enabled = boolOr(s.Enabled, !b.OptIn)
		if !r.Enabled && s.Enabled == nil {
			r.Reason = "opt_in"
		} else if !r.Enabled {
			r.Reason = "config"
		} else if b.Feature != "" && features != nil {
			if on, ok := features[b.Feature]; ok && !on {
				r.Enabled, r.Reason = false, "feature_flag"
			}
		}
		// a built-in is offered in conversation or as a command only where it was made for it (fortune
		// and notices go through consent); config can only turn it off. Pictures are drawn in
		// conversation too: the previous bot's logs show people ask for them there ("고양이 그려줘"),
		// and each is held by the image tool's own daily limits and the monthly budget.
		r.CanChat, r.CanCommand = b.Chat && b.Implemented, b.Command
		r.Chat = r.Enabled && r.CanChat && boolOr(s.Chat, true)
		r.Commands = r.Enabled && r.CanCommand && boolOr(s.Commands, true)
		if len(s.Aliases) > 0 {
			r.Aliases = s.Aliases
		}
		out = append(out, r)
	}
	var custom []string
	for id, s := range cfg {
		if s.Custom() {
			custom = append(custom, id)
		}
	}
	slices.Sort(custom)
	for _, id := range custom {
		s := cfg[id]
		r := Resolved{ID: id, Kind: "http", Implemented: true, Description: s.Description, Route: s.Route, Required: s.RequiredParams(),
			Defaults: s.Defaults, Limits: s.Limits, Aliases: s.Aliases, HTTP: s.HTTP, WebContent: true} // whatever the endpoint returns
		for _, p := range s.Params {
			r.Inputs = append(r.Inputs, Input{Name: p.Name, Type: "text", Required: p.Required})
		}
		r.Enabled = boolOr(s.Enabled, true)
		if !r.Enabled {
			r.Reason = "config"
		}
		r.CanChat, r.CanCommand = true, true
		r.Chat = r.Enabled && boolOr(s.Chat, true)
		r.Commands = r.Enabled && boolOr(s.Commands, len(s.Aliases) > 0)
		out = append(out, r)
	}
	return out
}

// Find returns one resolved tool.
func Find(all []Resolved, id string) (Resolved, bool) {
	for _, r := range all {
		if r.ID == id {
			return r, true
		}
	}
	return Resolved{}, false
}
