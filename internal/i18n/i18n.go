// Package i18n resolves message keys against the embedded catalogs (15장).
// Missing keys fall back to English, then to a safe generic string; a raw key never reaches the user surface.
package i18n

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io/fs"
	"iter"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"

	"masamong/locales"
)

// Catalog is the program's own texts and what LoadFS put over them.
type Catalog struct {
	mu    sync.RWMutex
	added map[string]map[string]string // locale -> key -> text
}

// embedded reads the program's own texts, each language when it is first asked for and only once: the many catalogs of
// one process share them, and a command that says one sentence does not read all the languages.
var embedded = func() map[string]func() map[string]string {
	entries, err := fs.ReadDir(locales.FS, ".")
	if err != nil {
		panic(fmt.Sprintf("i18n: %v", err))
	}
	files := make(map[string]func() map[string]string, len(entries))
	for _, e := range entries {
		locale, ok := canonical(strings.TrimSuffix(e.Name(), ".json"))
		if !ok {
			panic("i18n: invalid catalog filename " + e.Name())
		}
		files[locale] = sync.OnceValue(func() map[string]string {
			texts, err := parse(locales.FS, e.Name())
			if err != nil {
				panic(fmt.Sprintf("i18n: embedded catalog invalid: %v", err)) // a build error: the tests read them all
			}
			return texts
		})
	}
	return files
}()

func parse(fsys fs.FS, name string) (map[string]string, error) {
	b, err := fs.ReadFile(fsys, name)
	if err != nil {
		return nil, err
	}
	texts := map[string]string{}
	if err := json.Unmarshal(b, &texts); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return texts, nil
}

// New is a catalog of the embedded texts.
func New() *Catalog { return &Catalog{} }

// at is key's text in exactly this locale. The caller holds mu.
func (c *Catalog) at(locale, key string) (string, bool) {
	if text, ok := c.added[locale][key]; ok {
		return text, true
	}
	if texts := embedded[locale]; texts != nil {
		text, ok := texts()[key]
		return text, ok
	}
	return "", false
}

// all are the texts of exactly this locale. The caller holds mu.
func (c *Catalog) all(locale string) iter.Seq2[string, string] {
	return func(yield func(string, string) bool) {
		if texts := embedded[locale]; texts != nil {
			for key, text := range texts() {
				if _, covered := c.added[locale][key]; !covered && !yield(key, text) {
					return
				}
			}
		}
		for key, text := range c.added[locale] {
			if !yield(key, text) {
				return
			}
		}
	}
}

// has reports whether any text of locale is loaded. The caller holds mu.
func (c *Catalog) has(locale string) bool {
	_, ok := c.added[locale]
	return ok || embedded[locale] != nil
}

// LoadFS merges every *.json in fsys. Separate calls may override keys, but files within
// one FS must have distinct normalized locales. An invalid load changes nothing.
func (c *Catalog) LoadFS(fsys fs.FS) error {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return err
	}
	incoming := make(map[string]map[string]string)
	seen := make(map[string]string)
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		locale, ok := canonical(strings.TrimSuffix(e.Name(), ".json"))
		if !ok {
			return fmt.Errorf("invalid catalog filename %q", e.Name())
		}
		if previous, exists := seen[locale]; exists {
			return fmt.Errorf("catalogs %q and %q both normalize to %q", previous, e.Name(), locale)
		}
		seen[locale] = e.Name()
		if incoming[locale], err = parse(fsys, e.Name()); err != nil {
			return err
		}
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	next := &Catalog{added: make(map[string]map[string]string, len(c.added)+len(incoming))}
	for _, loaded := range []map[string]map[string]string{c.added, incoming} {
		for locale, texts := range loaded {
			if next.added[locale] == nil {
				next.added[locale] = make(map[string]string, len(texts))
			}
			maps.Copy(next.added[locale], texts)
		}
	}
	all := next.Locales()
	for _, texts := range incoming {
		for key := range texts { // in every language: a new English text decides about the others as well
			base, inEnglish := next.at("en", key)
			for _, locale := range all {
				text, ok := next.at(locale, key)
				if ok && brokenPlural.MatchString(text) && brokenPlural.MatchString(placeholderPattern.ReplaceAllString(text, "")) {
					return fmt.Errorf("catalog %s key %s: words for one and many are written {n|# vote|# votes}", locale, key)
				}
				if ok && inEnglish && !SamePlaceholders(base, text) {
					return fmt.Errorf("catalog %s key %s: placeholders differ from English", locale, key)
				}
			}
		}
	}
	c.added = next.added
	return nil
}

// T resolves key for locale. args are name/value pairs substituted into {name} placeholders.
// Unresolved placeholders are removed so a template never leaks to the screen. A command named in the text,
// {/reminders}, is written as args say, else as its slash command in locale.
func (c *Catalog) T(locale, key string, args ...any) string {
	locale = Normalize(locale)
	c.mu.RLock()
	text, _ := c.at(locale, key)
	if text == "" {
		text, _ = c.at("en", key)
	}
	if text == "" {
		text, _ = c.at("en", "generic.error")
	}
	for _, name := range commandsIn(text) {
		word := "discord.command." + name + ".name"
		own, _ := c.at(locale, word)
		english, _ := c.at("en", word)
		args = append(args[:len(args):len(args)], "/"+name, "/"+cmp.Or(own, english, name))
	}
	c.mu.RUnlock()
	if text == "" {
		text = "An error occurred."
	}
	return Fill(text, args...)
}

// CommandsIn lists the commands key's text names ({/reminders}), for a caller that knows how the reader calls them.
func (c *Catalog) CommandsIn(key string) []string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	text, _ := c.at("en", key)
	return commandsIn(text)
}

func commandsIn(text string) []string {
	if !strings.Contains(text, "{/") {
		return nil
	}
	var names []string
	for _, m := range commandPattern.FindAllStringSubmatch(text, -1) {
		names = append(names, m[1])
	}
	return names
}

// Lookup returns key's text in exactly this locale (no fallback), for callers that build per-locale
// maps such as Discord name localizations.
func (c *Catalog) Lookup(locale, key string) (string, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	v, ok := c.at(Normalize(locale), key)
	return v, ok && v != ""
}

// Prefixed returns locale's keys that start with prefix, with the prefix removed (no fallback): data
// kept as one entry per item, such as the currency names.
func (c *Catalog) Prefixed(locale, prefix string) map[string]string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := map[string]string{}
	for k, v := range c.all(Normalize(locale)) {
		if rest, ok := strings.CutPrefix(k, prefix); ok && rest != "" && v != "" {
			out[rest] = v
		}
	}
	return out
}

// Has reports whether key exists in the English base catalog.
func (c *Catalog) Has(key string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	_, ok := c.at("en", key)
	return ok
}

// Locales lists the loaded bundles.
func (c *Catalog) Locales() []string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := slices.Collect(maps.Keys(embedded))
	for locale := range c.added {
		if embedded[locale] == nil {
			out = append(out, locale)
		}
	}
	sort.Strings(out)
	return out
}

// MissingKeys returns English keys absent from locale (used by locales check).
func (c *Catalog) MissingKeys(locale string) []string {
	locale = Normalize(locale)
	c.mu.RLock()
	defer c.mu.RUnlock()
	var out []string
	for k := range c.all("en") {
		if _, ok := c.at(locale, k); !ok {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// Fill substitutes the {name} placeholders of text from name/value pairs. {n|# vote|# votes} is the words for one and
// for every other number, with # for the number. A placeholder without a value is left out, with one of the spaces
// around it. What a value holds is never read as a placeholder: people write braces too.
func Fill(text string, args ...any) string {
	var b strings.Builder
	left := false
	for {
		m := placeholderPattern.FindStringSubmatchIndex(text)
		if m == nil {
			break
		}
		part := func(i int) string { return text[m[2*i]:m[2*i+1]] }
		b.WriteString(text[:m[0]])
		value, ok := argOf(args, part(1))
		switch {
		case !ok:
			left = true
			if s := b.String(); s == "" || strings.HasSuffix(s, " ") {
				m[1] += len(text[m[1]:]) - len(strings.TrimPrefix(text[m[1]:], " "))
			}
		case m[4] < 0:
			b.WriteString(value)
		case value == "1":
			b.WriteString(strings.ReplaceAll(part(2), "#", value))
		default:
			b.WriteString(strings.ReplaceAll(part(3), "#", value))
		}
		text = text[m[1]:]
	}
	b.WriteString(text)
	if left {
		return strings.TrimSpace(b.String())
	}
	return b.String()
}

func argOf(args []any, name string) (string, bool) {
	for i := 0; i+1 < len(args); i += 2 {
		if args[i] == name {
			return fmt.Sprint(args[i+1]), true
		}
	}
	return "", false
}

// Normalize maps requested tags to catalog/pack filenames: ordinary region variants
// use the primary language (fr-CA → fr); Unicode/private-use extensions
// are validated then ignored (fr-u-nu-latn → fr). zh, zh-CN, zh-SG and
// zh-Hans use zh-Hans, while traditional Chinese uses zh-Hant. Filename
// collisions after normalization are invalid within one FS; support is decided
// by Resolve/Get, not Normalize. Empty requests map to en; malformed ones
// produce an unloaded tag and therefore fall back to English via Resolve/T.
func Normalize(tag string) string {
	if strings.TrimSpace(tag) == "" {
		return "en"
	}
	locale, ok := canonical(tag)
	if !ok {
		return ""
	}
	return locale
}

func canonical(tag string) (string, bool) {
	t := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(tag, "_", "-")))
	parts := strings.Split(t, "-")
	if len(parts[0]) < 2 || len(parts[0]) > 8 || !asciiLetters(parts[0]) {
		return "", false
	}
	baseEnd := len(parts)
	seenExtensions := map[string]bool{}
	for i := 1; i < len(parts); {
		part := parts[i]
		if len(part) == 1 {
			if !asciiAlnum(part) || seenExtensions[part] || i+1 == len(parts) {
				return "", false
			}
			if baseEnd == len(parts) {
				baseEnd = i
			}
			seenExtensions[part] = true
			i++
			if part == "x" { // private-use subtags may be one character long
				for ; i < len(parts); i++ {
					if len(parts[i]) < 1 || len(parts[i]) > 8 || !asciiAlnum(parts[i]) {
						return "", false
					}
				}
				break
			}
			count := 0
			for i < len(parts) && len(parts[i]) != 1 {
				if len(parts[i]) < 2 || len(parts[i]) > 8 || !asciiAlnum(parts[i]) {
					return "", false
				}
				count++
				i++
			}
			if count == 0 {
				return "", false
			}
			continue
		}
		if baseEnd != len(parts) || len(part) < 2 || len(part) > 8 || !asciiAlnum(part) {
			return "", false
		}
		i++
	}
	base := parts[:baseEnd]
	if base[0] != "zh" {
		return base[0], true
	}
	if len(base) == 1 || base[1] == "hans" || base[1] == "cn" || base[1] == "sg" {
		return "zh-Hans", true
	}
	if base[1] == "hant" || base[1] == "tw" || base[1] == "hk" || base[1] == "mo" {
		return "zh-Hant", true
	}
	return strings.Join(base, "-"), true // an unknown variant must not select Simplified Chinese
}

func asciiAlnum(s string) bool {
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}

func asciiLetters(s string) bool {
	for _, r := range s {
		if r < 'a' || r > 'z' {
			return false
		}
	}
	return true
}

var (
	commandPattern     = regexp.MustCompile(`\{/([a-z][a-z-]*)\}`)
	placeholderPattern = regexp.MustCompile(`\{([A-Za-z_][A-Za-z0-9_]*|/[a-z][a-z-]*)(?:\|([^{}|]*)\|([^{}|]*))?\}`)
	brokenPlural       = regexp.MustCompile(`\{[A-Za-z_][A-Za-z0-9_]*\|`)
)

// placeholdersOf lists the placeholders of a text. The words for one and many count as their number where they show it:
// {n|# vote|# votes} is {n}, while the second one of "{n} rooms {n|is|are} open" only chooses a word.
func placeholdersOf(text string) []string {
	var out []string
	for _, m := range placeholderPattern.FindAllStringSubmatch(text, -1) {
		if m[3] == "" || strings.Contains(m[3], "#") {
			out = append(out, m[1])
		}
	}
	return out
}

// SamePlaceholders compares names AND multiplicity, ignoring JSON braces and
// schema examples such as {"key":...} or {...} rather than treating them as arguments.
func SamePlaceholders(english, translated string) bool {
	counts := make(map[string]int)
	for _, name := range placeholdersOf(english) {
		counts[name]++
	}
	for _, name := range placeholdersOf(translated) {
		counts[name]--
	}
	for _, count := range counts {
		if count != 0 {
			return false
		}
	}
	return true
}

// Resolve normalizes a tag and falls back to English when that locale is not loaded, so callers
// can hand it straight to T without producing untranslated keys.
func (c *Catalog) Resolve(tag string) string {
	norm := Normalize(tag)
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.has(norm) {
		return norm
	}
	return "en"
}
