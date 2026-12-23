package chat

import (
	"bytes"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"masamong/internal/lang"
	"masamong/internal/memory/corpus"
	"masamong/internal/memory/retrieval"
	"masamong/internal/memory/search"
)

// ComposeSystem joins persona, channel rules, the global agent prompt and the fixed rule blocks of
// the voice's language. An empty persona uses the pack's default persona. Masamong is a friend, not
// a fact-checker: the pack's memory rules weave memories in casually, shrug off gaps, never narrate
// retrieval, and keep tool results factual.
func ComposeSystem(v Voice, persona, rules, agent string) string {
	c := v.pack().Chat
	if strings.TrimSpace(persona) == "" {
		persona = c.DefaultPersona
	}
	parts := []string{strings.TrimSpace(lang.Fill(persona, "bot", v.bot()))}
	if r := strings.TrimSpace(rules); r != "" {
		parts = append(parts, r)
	}
	if a := strings.TrimSpace(agent); a != "" {
		parts = append(parts, a)
	}
	parts = append(parts, c.ReplyLanguageRule, c.MemoryRules, c.SecurityRules)
	return strings.Join(parts, "\n\n")
}

// ToolResult is one executed tool (Action result subset).
type ToolResult struct {
	Tool   string         `json:"tool"`
	OK     bool           `json:"ok"`
	Status string         `json:"status,omitempty"`
	Data   map[string]any `json:"data,omitempty"`
	Error  string         `json:"error,omitempty"`
}

// How much of the answer prompt the tool results may take, in runes (toolBlockBudget).
const (
	// toolBlockMax is the room when no result carries text read from a page: snippets and short answers.
	toolBlockMax = 3500
	// toolBlockPages is the room when search results carry passages of their pages: about three pages of
	// 1,500 runes for each of two searches, with their snippets.
	toolBlockPages = 12000
	// toolBlockDeep is the room when the turn searched deep: more pages, longer passages, more results.
	toolBlockDeep = 20000
)

// toolBlockBudget is the room the tool results get: toolBlockMax unless a search result carries a passage,
// so a turn without page text renders exactly as before; more for passages, most for a deep search.
func toolBlockBudget(results []ToolResult, deep bool) int {
	switch {
	case !slices.ContainsFunc(results, hasPassages):
		return toolBlockMax
	case deep:
		return toolBlockDeep
	}
	return toolBlockPages
}

// hasPassages reports whether a result's results list carries text read from a page (passage).
func hasPassages(r ToolResult) bool {
	for _, it := range resultItems(r.Data) {
		if p, _ := it["passage"].(string); strings.TrimSpace(p) != "" {
			return true
		}
	}
	return false
}

// toolJSON renders the tool results for the answer prompt. When they do not fit in budget, the passages
// read from pages are cut first (fitPassages), so every search result keeps its title, url and snippet as
// long as passages are left to cut. When that is not enough, every result keeps its tool, ok, status and
// error, and the data that does not fit is cut from its end, the
// way a reader stops reading: a list loses its last items first, a text its last words ("…"). The block
// stays valid JSON, the results keep the order the service ranked them in (the first search hits stay
// whole), and one tool's long output no longer hides the outcome of the tools after it. Small results
// keep all their data; the room left goes to the large ones. Results that fit are rendered as before.
func toolJSON(usable, other []ToolResult, budget int) string {
	raw, _ := json.Marshal(map[string]any{"usable": usable, "not_success": other})
	if utf8.RuneCount(raw) <= budget {
		return string(raw)
	}
	usable, other, cut, fits := fitPassages(usable, other, budget)
	if fits {
		return cut
	}
	all := append(append([]ToolResult(nil), usable...), other...)
	// the envelopes first (tool, ok, status, error); the data shares what is left
	envs := make([]map[string]any, len(all))
	sizes := make([]int, len(all))
	for i, t := range all {
		m := map[string]any{"tool": t.Tool, "ok": t.OK}
		if t.Status != "" {
			m["status"] = t.Status
		}
		if t.Error != "" {
			e := []rune(t.Error)
			m["error"] = string(e[:min(200, len(e))])
		}
		envs[i] = m
		if len(t.Data) > 0 {
			sizes[i] = runeLen(t.Data)
		}
	}
	block := func(shares []int) string {
		for i, t := range all {
			m := envs[i]
			delete(m, "data")
			delete(m, "truncated")
			if len(t.Data) == 0 {
				continue
			}
			if sizes[i] <= shares[i] {
				m["data"] = t.Data
			} else if shares[i] > 0 {
				m["data"], m["truncated"] = fitTail(t.Data, shares[i]), true
			} else {
				m["truncated"] = true
			}
		}
		out, _ := json.Marshal(map[string]any{"usable": envs[:len(usable)], "not_success": envs[len(usable):]})
		return string(out)
	}
	empty := make([]int, len(all))
	room := budget - utf8.RuneCountInString(block(empty)) - 16*len(all) // "data":…,"truncated":true
	for room > 0 {
		shares := fillShares(sizes, room)
		out := block(shares)
		if n := utf8.RuneCountInString(out); n <= budget {
			return out
		} else {
			room -= n - budget
		}
	}
	out := []rune(block(empty))
	return string(out[:min(budget, len(out))])
}

// fitPassages cuts the passages of the results until the block takes at most budget runes, longest first:
// every passage longer than one common length is cut to it ("…"), so short passages stay whole and long ones
// lose the most; the length is the longest that fits, found by halving. Nothing else of a result changes.
// It returns the results with the cut passages (their data copied, never changed) and the block. When the
// block does not fit even without any passage, it returns the results without passages and fits false, and
// the caller cuts the rest; results without passages are returned as they came.
func fitPassages(usable, other []ToolResult, budget int) (u, o []ToolResult, block string, fits bool) {
	all := append(append([]ToolResult(nil), usable...), other...)
	type passage struct {
		item map[string]any
		text []rune
	}
	var refs []passage
	longest := 0
	for i, t := range all {
		if !hasPassages(t) {
			continue
		}
		data, ok := copyData(t.Data)
		if !ok {
			continue // what cannot be copied is not changed: the caller's cut handles it
		}
		for _, it := range resultItems(data) {
			if p, ok := it["passage"].(string); ok && p != "" {
				refs = append(refs, passage{it, []rune(p)})
				longest = max(longest, len(refs[len(refs)-1].text))
			}
		}
		all[i].Data = data
	}
	if len(refs) == 0 {
		return usable, other, "", false
	}
	render := func(limit int) string {
		for _, p := range refs {
			switch {
			case len(p.text) <= limit:
				p.item["passage"] = string(p.text)
			case limit <= 0:
				delete(p.item, "passage")
			default:
				p.item["passage"] = string(p.text[:limit]) + "…"
			}
		}
		out, _ := json.Marshal(map[string]any{"usable": all[:len(usable)], "not_success": all[len(usable):]})
		return string(out)
	}
	if utf8.RuneCountInString(render(0)) > budget {
		return all[:len(usable)], all[len(usable):], "", false
	}
	lo, hi := 0, longest
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if utf8.RuneCountInString(render(mid)) <= budget {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return all[:len(usable)], all[len(usable):], render(lo), true
}

// copyData is a deep copy of a tool's data in its JSON shape (numbers keep their exact text).
func copyData(data map[string]any) (map[string]any, bool) {
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var out map[string]any
	if dec.Decode(&out) != nil || out == nil {
		return nil, false
	}
	return out, true
}

// fillShares splits room between results: those smaller than an even share keep everything, the rest
// split what remains evenly.
func fillShares(sizes []int, room int) []int {
	shares := make([]int, len(sizes))
	left, open := room, 0
	for _, n := range sizes {
		if n > 0 {
			open++
		}
	}
	done := make([]bool, len(sizes))
	for open > 0 {
		even := left / open
		settled := false
		for i, n := range sizes {
			if n > 0 && !done[i] && n <= even {
				shares[i], done[i], left, open, settled = n, true, left-n, open-1, true
			}
		}
		if !settled {
			for i, n := range sizes {
				if n > 0 && !done[i] {
					shares[i] = even
				}
			}
			break
		}
	}
	return shares
}

func runeLen(v any) int {
	raw, _ := json.Marshal(v)
	return utf8.RuneCount(raw)
}

// fitTail returns v cut from its end until its JSON takes at most budget runes: a list drops its last
// items (one is kept and cut instead), an object cuts its largest value first, a text loses its end.
func fitTail(v any, budget int) any {
	if runeLen(v) <= budget {
		return v
	}
	switch x := v.(type) {
	case string:
		r := []rune(x)
		over := runeLen(x) - budget
		keep := len(r) - over - 1 // room for "…"
		if keep <= 0 {
			return "…"
		}
		return string(r[:keep]) + "…"
	case []any:
		items := append([]any(nil), x...)
		for len(items) > 1 && runeLen(items) > budget {
			items = items[:len(items)-1]
		}
		if runeLen(items) > budget {
			items[0] = fitTail(items[0], budget-2)
		} else if len(items) < len(x) {
			// the dropped item's room may hold the start of the next one
			if rest := budget - runeLen(items) - 1; rest > 40 {
				items = append(items, fitTail(x[len(items)], rest))
				if runeLen(items) > budget {
					items = items[:len(items)-1]
				}
			}
		}
		return items
	case map[string]any:
		m := make(map[string]any, len(x))
		for k, val := range x {
			m[k] = val
		}
		for runeLen(m) > budget {
			big, size := "", 0
			for k, val := range m {
				if n := runeLen(val); n > size || (n == size && k < big) {
					big, size = k, n
				}
			}
			if size <= 3 {
				break
			}
			m[big] = fitTail(m[big], max(1, size-(runeLen(m)-budget)))
			if runeLen(m[big]) >= size { // could not shrink further
				delete(m, big)
			}
		}
		return m
	default:
		// typed lists and structs (a tool's []map[string]any) are cut as their JSON shape
		if raw, err := json.Marshal(x); err == nil {
			var generic any
			if json.Unmarshal(raw, &generic) == nil {
				switch generic.(type) {
				case map[string]any, []any:
					return fitTail(generic, budget)
				}
			}
		}
		return x
	}
}

// AnswerInput is everything the answer prompt needs.
type AnswerInput struct {
	System     string
	History    []Turn
	MaxHistory int
	Hits       []search.Hit
	RagState   string
	Tools      []ToolResult
	Speaker    string
	Message    string
	Intent     search.Intent
	RecentRoom []corpus.Message // ambient recent messages of the channel (not addressed to the bot)
	Summary    string
	// RoomMemory is the rendered room memory (roommemory.go); "" leaves the prompt as evaluated.
	RoomMemory string
	// Now is the current time in the channel's zone; zero leaves the prompt as evaluated (no time line,
	// no line ages)
	Now time.Time
	// DeepSearch marks a turn whose web search looked deep (depth deep): the tool results get the most
	// room and the reply is asked for a synthesis (chat.tool_conclusion_deep) instead of a short answer.
	DeepSearch bool
	// ToolBudget, when above 0, is the room the tool results get instead of toolBlockBudget's (the retry of
	// an answer whose prompt was too long takes it back to toolBlockMax).
	ToolBudget int
}

// BuildAnswerMessages is engine._build_chat_messages with the friend framing.
func BuildAnswerMessages(v Voice, in AnswerInput) []Msg {
	c := v.pack().Chat
	var bits []string
	if in.Intent.Recent {
		bits = append(bits, "recent")
	}
	if in.Intent.Intro {
		bits = append(bits, "intro")
	}
	if in.Intent.Kind != "" && in.Intent.Kind != "other" && in.Intent.Kind != "person_intro" {
		bits = append(bits, in.Intent.Kind)
	}
	hint := "general"
	if len(bits) > 0 {
		hint = strings.Join(bits, ",")
	}
	var evidence []string
	for i, h := range in.Hits {
		speakers := strings.Join(h.Speakers, ", ")
		if speakers == "" {
			speakers = c.Unknown
		}
		date := h.Date
		if date == "" {
			date = c.Unknown
		}
		evidence = append(evidence, lang.Fill(c.EvidenceLine, "i", strconv.Itoa(i+1), "date", date, "speakers", speakers)+"\n"+h.Excerpt)
	}
	memory := strings.Join(evidence, "\n\n")
	if memory != "" && strings.TrimSpace(c.MemoryTail) != "" {
		memory += "\n\n" + c.MemoryTail
	}
	if memory == "" {
		state := in.RagState
		if state == string(retrieval.StateCandidates) { // found, and none of it is here: the answer is told, not given an empty block
			state = "memory_unavailable"
		}
		note, ok := c.RagNotes[state]
		if !ok {
			note = c.RagNotes["empty_in_allowed_scope"]
		}
		memory = note
	}
	var summaries []string
	for i, h := range in.Hits {
		if h.Summary != "" {
			summaries = append(summaries, lang.Fill(c.SummaryLine, "i", strconv.Itoa(i+1), "summary", h.Summary))
		}
	}
	summaryBlock := strings.Join(summaries, "\n")
	if summaryBlock == "" {
		summaryBlock = c.None
	}
	toolBlock := c.None
	if len(in.Tools) > 0 {
		var usable, other []ToolResult
		for _, t := range cleanToolResults(in.Tools) { // tool and web text is untrusted (untrusted.go)
			if t.OK {
				usable = append(usable, t)
			} else {
				other = append(other, t)
			}
		}
		budget := in.ToolBudget
		if budget <= 0 {
			budget = toolBlockBudget(append(append([]ToolResult(nil), usable...), other...), in.DeepSearch)
		}
		toolBlock = toolJSON(usable, other, budget)
		if assumedValues(in.Tools) && strings.TrimSpace(c.ToolAssumed) != "" {
			// a tool filled a value nobody said (the weather's area): the reply says so (principle 7)
			toolBlock += "\n" + c.ToolAssumed
		}
		if PictureComing(in.Tools) && strings.TrimSpace(c.ToolQueued) != "" {
			// a picture is being drawn in the background: one short line, nothing described as done
			toolBlock += "\n" + c.ToolQueued
		}
		if scheduleResults(in.Tools) && strings.TrimSpace(c.ToolSchedule) != "" {
			// a reminder or task: ask what is still missing, confirm only what the result says was set
			toolBlock += "\n" + c.ToolSchedule
		}
		if disputedAnswer(in.Tools) && strings.TrimSpace(c.ToolDisputed) != "" {
			// "that's wrong" about the last answer: neither simply agree nor insist
			toolBlock += "\n" + c.ToolDisputed
		}
		if conclusion := c.ToolConclusion; searchResults(in.Tools) {
			// a web search answered: the conclusion comes first, sources are not listed one by one. After a
			// deep search the conclusion leads a synthesis of what was asked, sources named in passing.
			if in.DeepSearch && strings.TrimSpace(c.ToolConclusionDeep) != "" {
				conclusion = c.ToolConclusionDeep
			}
			if strings.TrimSpace(conclusion) != "" {
				toolBlock += "\n" + conclusion
			}
		}
	}
	var recent []string
	for _, m := range in.RecentRoom {
		c := []rune(m.Content)
		recent = append(recent, m.ActorLabel+": "+string(c[:min(300, len(c))]))
	}
	recentBlock := strings.Join(recent, "\n")
	if recentBlock == "" {
		recentBlock = c.None
	}
	who := strings.TrimSpace(in.Speaker)
	if who == "" {
		who = c.DefaultSpeaker
	}
	msgs := []Msg{{Role: "system", Content: in.System}}
	// Marks are decided over the whole history before it is cut to MaxHistory: a line's mark is a
	// property of it and the line before it, so a line the cut puts first keeps the mark its own
	// predecessor gave it.
	marked := lineTimes(in)
	hist := in.History
	off := 0
	if in.MaxHistory > 0 && len(hist) > in.MaxHistory {
		off = len(hist) - in.MaxHistory // the newest MaxHistory rows
		hist = hist[off:]
	}
	if len(hist) > 0 {
		marked[off] = true // the first line shown is always marked
	}
	for j, t := range hist {
		c := strings.TrimSpace(t.Content)
		if (t.Role == "user" || t.Role == "assistant") && c != "" {
			r := []rune(c)
			text := string(r[:min(1500, len(r))])
			mark := lineTime(v, in.Now, t.At, marked[off+j])
			switch {
			case t.Role == "user" && t.Speaker != "":
				if mark != "" {
					mark = " " + mark
				}
				c = t.Speaker + mark + ": " + text
			case mark != "":
				c = mark + " " + text
			default:
				c = text
			}
			msgs = append(msgs, Msg{Role: t.Role, Content: c})
		}
	}
	user := lang.Fill(withRoomMemory(c.AnswerTemplate, in.RoomMemory), "room_memory", in.RoomMemory, "who", who, "hint", hint, "recent", recentBlock, "session", nonEmpty(in.Summary, c.None),
		"tools", toolBlock, "summaries", summaryBlock, "memory", memory, "message", in.Message)
	if !in.Now.IsZero() && strings.TrimSpace(c.AnswerNow) != "" {
		user = answerNow(v, in.Now) + "\n" + user
	}
	msgs = append(msgs, Msg{Role: "user", Content: user})
	// one cache breakpoint ends the stable prefix: the last history message before the final user
	// message, or the system message when there is no history (providers/openai sends it to the hosts
	// flagged for it in hosts.json; everywhere else the flag stays a no-op)
	msgs[len(msgs)-2].CachePoint = true
	return msgs
}

// answerNow is the time line that heads the answer's user message.
func answerNow(v Voice, now time.Time) string {
	weekday := now.Weekday().String()
	if w := v.pack().Chat.Weekdays; len(w) == 7 {
		weekday = w[now.Weekday()]
	}
	return lang.Fill(v.pack().Chat.AnswerNow, "time", now.Format("2006-01-02 15:04"), "weekday", weekday, "tz", now.Location().String())
}

// lineAgeAfter is how long after the line before it a line must come to carry its date and time on
// the prompt: a stretch of talk reads as one, so only the line that opens it is marked — plus the
// first answer a user gives a marked bot line.
const lineAgeAfter = 5 * time.Minute

// lineTimes marks the lines shown with their date and clock time: the first line of the history,
// every line that comes lineAgeAfter or more after the line before it, and the first user line after
// a bot line so marked — that line is someone's answer to what the bot said, and the time ties it to
// the turn. It is a property of the line and its predecessor over the whole history, so the mark
// never changes later — unlike the ages shown before, which moved with every turn's now and broke
// the cached prefix (the current time itself heads the final user message, so the model can still
// tell how old a line is).
func lineTimes(in AnswerInput) []bool {
	marked := make([]bool, len(in.History))
	var prev time.Time
	for i, t := range in.History {
		switch {
		case in.Now.IsZero() || t.At.IsZero():
		case i == 0:
			marked[i] = true
		case !prev.IsZero() && t.At.Sub(prev) >= lineAgeAfter:
			marked[i] = true
		case t.Role == "user" && in.History[i-1].Role == "assistant" && marked[i-1]:
			marked[i] = true
		}
		prev = t.At
	}
	return marked
}

// lineTime is "(11-20 23:40)" for a marked line — the line's own date and clock time in the channel's
// zone, in the pack's short form (chat.line_time). The date is always part of it, so no timestamp
// rewrites at midnight; the year stands in front when it is not this year's, so the marks are written
// anew on New Year's Day alone: "12-31" there would read as a day of the year that has just begun.
func lineTime(v Voice, now, at time.Time, show bool) string {
	if !show || now.IsZero() || at.IsZero() {
		return ""
	}
	tpl := v.pack().Chat.LineTime
	if strings.TrimSpace(tpl) == "" {
		return ""
	}
	lt := at.In(now.Location())
	date := lt.Format("01-02")
	if lt.Year() != now.Year() {
		date = lt.Format(time.DateOnly)
	}
	return "(" + lang.Fill(tpl, "date", date, "time", lt.Format("15:04")) + ")"
}

// disputedAnswer reports whether the person said the last answer was wrong and none of what the bot keeps
// is what they meant: the memory request's result (application/explicit.go) alone would not tell the model.
func disputedAnswer(results []ToolResult) bool {
	for _, r := range results {
		if r.Tool == "memory.explicit" && r.Status == "no_match" && r.Data["request"] == "wrong" {
			return true
		}
	}
	return false
}

// scheduleResults reports whether a reminder or task tool answered.
func scheduleResults(results []ToolResult) bool {
	for _, r := range results {
		if strings.HasPrefix(r.Tool, "reminders.") {
			return true
		}
	}
	return false
}

// searchPrefixes are the tools that look something up on the web (a search, a page, a place): the
// replies people read most, and the ones that turn into a list of sources when nothing says otherwise.
var searchPrefixes = []string{"search.", "web.", "places."}

// searchResults reports whether a search tool returned a usable result.
func searchResults(results []ToolResult) bool {
	for _, r := range results {
		if !r.OK {
			continue
		}
		for _, p := range searchPrefixes {
			if strings.HasPrefix(r.Tool, p) {
				return true
			}
		}
	}
	return false
}

// PictureComing reports whether a picture is being drawn in the background: it is posted after the reply.
func PictureComing(results []ToolResult) bool {
	for _, r := range results {
		if r.OK && (r.Status == "queued" || r.Status == "already_queued") {
			return true
		}
	}
	return false
}

// assumedValues reports whether a tool result carries a value the tool assumed (an assumed_* key).
func assumedValues(results []ToolResult) bool {
	for _, r := range results {
		for k := range r.Data {
			if strings.HasPrefix(k, "assumed_") {
				return true
			}
		}
	}
	return false
}

func nonEmpty(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}
