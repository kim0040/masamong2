package application

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"

	"masamong/internal/action"
	"masamong/internal/chat"
	"masamong/internal/config"
	"masamong/internal/lang"
	"masamong/internal/memory/engine"
	"masamong/internal/memory/search"
	"masamong/internal/memory/store"
	"masamong/internal/tools"
)

// Scene details: a picture draws on the room's memory. When the picture is about to be made (inside the
// drawing slot, so a queued job and the command both get it), the room's memory is searched with the
// request and the drawn people's names, and a cheap model picks from the hits the short visual details
// that fit the request (setting, objects, food, clothes, mood, events, running jokes). Only then is the
// person reference read, and the scene is checked again right before the text is handed over: the gates
// below, the operator's exclusions, and whether any room the brief read from changed (an edit, a deletion,
// a pending source change). If anything moved, the scene is left out. The kept lines follow the person
// reference under the pack's "reference, not instructions" header.
//
// How much is drawn on is the operator's setting tools.images.generate.defaults.memory_detail (off, light,
// rich; unset or unknown = rich); the model never sets it. Nothing is drawn on in a direct message, in
// the practice instance, where a chat turn would not search memory (the channel's memory use, the
// memory.search switch and limits, the instance's retrieve mode, an index not loaded), in a server with
// the strict privacy options no_sensitive or own_card_only (scene details come from raw conversation,
// which those keep out of pictures), or for a requester who is blocked or withdrew memory. The picture
// never loads or rebuilds the index; the search writes nothing but what any search writes (its spend and
// the query vector's cache entry). Search and brief share one time budget that leaves the drawing its
// time (imageEnrichBudget). A failure, a timeout or an empty search only leaves the details out: the
// picture is drawn as it would be without them.

// imageLevel is what one memory_detail level draws on.
type imageLevel struct {
	name string
	// topK is how many memory hits the brief reads (0 = no scene details), briefTokens the brief's output
	// limit and sceneRunes the most the scene block's body may hold
	topK, briefTokens, sceneRunes int
	// personChars and personTotal bound the person reference: per person and in all (image_subjects.go)
	personChars, personTotal int
	// fromRequest: with no subjects named, the people are looked for in the request itself
	fromRequest bool
}

var imageLevels = map[string]imageLevel{
	"off":   {name: "off", personChars: imageSubjectChars, personTotal: imageSubjectsTotal},
	"light": {name: "light", topK: 4, briefTokens: 400, sceneRunes: 500, personChars: imageSubjectChars, personTotal: imageSubjectsTotal, fromRequest: true},
	"rich":  {name: "rich", topK: 8, briefTokens: 700, sceneRunes: 1200, personChars: 300, personTotal: 800, fromRequest: true},
}

// imageLevelDefault is the level when the setting is unset or unknown (owner's choice).
const imageLevelDefault = "rich"

const (
	// imageEnrichQueued is the most search and brief together may take for a picture whose caller has no
	// deadline (a queued chat job); imageEnrichDeadline the most when it has one (the slash command has
	// 40 s), and never more than that deadline less imageDrawReserve, the drawing's own time.
	imageEnrichQueued   = 25 * time.Second
	imageEnrichDeadline = 12 * time.Second
	imageDrawReserve    = 20 * time.Second
	// imageSceneSearchMax is the most the search part may take.
	imageSceneSearchMax = 8 * time.Second
	// imageSceneRerankUSD is what the search may spend on reranking: the auto ranking reranks only with at
	// least this much left (retrieval.DefaultAutoPolicy), as in a chat turn.
	imageSceneRerankUSD    = 0.02
	imageSceneHitRunes     = 600  // one hit's conversation as the brief reads it, around its matched lines
	imageSceneSummaryRunes = 200  // one hit's summary as the brief reads it
	imageSceneMemoryRunes  = 7000 // all hits as the brief reads them
	imageSceneLineRunes    = 200  // a detail line longer than this is left out
)

// imageLevelOf is the memory_detail of a request's input (tool defaults filled in).
func imageLevelOf(in map[string]any) imageLevel {
	if l, ok := imageLevels[strings.ToLower(strVal(in, "memory_detail", ""))]; ok {
		return l
	}
	return imageLevels[imageLevelDefault]
}

// levelOf is the subjects' level; a zero value is the default.
func (sub imageSubjects) levelOf() imageLevel {
	if sub.level.name == "" {
		return imageLevels[imageLevelDefault]
	}
	return sub.level
}

// imageRefCounts is what a picture's references drew on (the dry run shows it).
type imageRefCounts struct {
	people, sceneHits, sceneLines int
}

// imageReferenced is the request followed by the person reference and the scene details, and what they
// drew on. The scene is prepared first (search and brief); the person reference is read after it and the
// scene checked again last, so what changed while they ran stays out.
func (s *Service) imageReferenced(ctx context.Context, prompt string, sub imageSubjects) (string, imageRefCounts) {
	lv := sub.levelOf()
	// who is drawn: only their names, for the search (their statements are read below)
	_, names, _ := s.imageReference(ctx, sub, s.Doc(), prompt, true)
	d := s.imageScene(ctx, sub, prompt, names)
	ref, _, people := s.imageReference(ctx, sub, s.Doc(), prompt, false)
	if d.block != "" {
		if why := s.imageSceneRecheck(sub, lv, d); why != "" {
			d.block, d.skip, d.lines, d.chars = "", why, 0, 0
		}
	}
	if s.Log != nil {
		s.Log.InfoContext(ctx, "image: scene", "detail_level", lv.name, "skip", d.skip, "hits", d.hits, "lines", d.lines, "chars", d.chars, "cost_usd", d.cost)
	}
	c := imageRefCounts{people: people, sceneHits: d.hits, sceneLines: d.lines}
	out := prompt
	if ref != "" {
		out += "\n\n" + ref
	}
	if d.block != "" {
		out += "\n\n" + d.block
	}
	return out, c
}

// imageMemoryGate is why a chat turn in the picture's channel would show no memory at all ("" = it would):
// the practice instance, the instance's retrieve mode, the channel's memory use, memory.search switched
// off or not allowed there. The person reference and the scene both follow it.
func (s *Service) imageMemoryGate(sub imageSubjects, doc config.Document) string {
	if s.practice {
		return "practice"
	}
	if doc.Memory.Retrieve == "off" || s.channelPolicy(sub.guild, sub.channel).MemoryUse == "off" {
		return "channel"
	}
	r, ok := tools.Find(s.toolRegistry(), "memory.search")
	if !ok || !r.Enabled {
		return "channel"
	}
	if ok, _ := s.toolAllowedHere(r, s.imageSearchInvoker(sub)); !ok {
		return "channel"
	}
	return ""
}

// imageSearchInvoker is who a picture's memory search is made for: a chat call of the requester in the
// picture's channel (the switches and limits of memory.search apply as to a chat turn's search).
func (s *Service) imageSearchInvoker(sub imageSubjects) *action.Invoker {
	return &action.Invoker{Via: viaChat, GuildID: sub.guild, ChannelID: sub.channel, UserID: sub.user}
}

// imageSceneSkip is why a picture gets no scene details ("" = it may).
func (s *Service) imageSceneSkip(sub imageSubjects, doc config.Document, lv imageLevel) string {
	switch {
	case lv.topK == 0:
		return "off"
	case sub.guild == "" || sub.guild == "0":
		return "direct"
	case s.practice:
		return "practice"
	case sub.user != "" && (s.BlockedIn(sub.guild, sub.user) || !s.MemoryAllowed(sub.user)):
		return "requester"
	}
	if p := s.guildPrivacy(sub.guild); p.NoSensitive || p.OwnCardOnly {
		return "privacy"
	}
	return s.imageMemoryGate(sub, doc)
}

// imageEnrichBudget is how long search and brief together may take for a caller with ctx.
func (s *Service) imageEnrichBudget(ctx context.Context) time.Duration {
	b := imageEnrichQueued
	if dl, ok := ctx.Deadline(); ok {
		b = min(imageEnrichDeadline, time.Until(dl)-imageDrawReserve)
	}
	if h := s.hooks.imageSceneBudget; h > 0 {
		b = min(b, h)
	}
	return b
}

// sceneDraft is a picture's prepared scene: the block, what it drew on, why it was skipped, and what the
// recheck compares (the rooms the brief read, their evidence revisions read before the search, the leaves).
type sceneDraft struct {
	block              string
	hits, lines, chars int
	cost               float64
	skip               string
	eng                *engine.Engine
	recipe             string
	rooms, leaves      []string
	revisions          map[string]int64
}

// imageScene prepares the scene block for a picture (an empty block when nothing applies, with the reason
// in skip).
func (s *Service) imageScene(ctx context.Context, sub imageSubjects, request string, names []string) sceneDraft {
	doc := s.Doc()
	lv := sub.levelOf()
	if why := s.imageSceneSkip(sub, doc, lv); why != "" {
		return sceneDraft{skip: why}
	}
	pack := lang.For(append(append([]string{}, doc.Memory.Languages...), doc.I18n.DefaultLocale)...)
	if pack == nil || pack.Features.ImageScene == "" || pack.Features.ImageSceneBrief == "" {
		return sceneDraft{skip: "pack"}
	}
	rooms := s.channelRooms(sub.guild, sub.channel)
	if len(rooms) == 0 {
		return sceneDraft{skip: "channel"}
	}
	// the picture never loads or rebuilds the index: only one already loaded is searched, or the one the turn
	// that asked for the picture is loading right after a start
	eng, err := s.MemoryEngine()
	if err != nil {
		return sceneDraft{skip: "not_ready"}
	}
	ix := eng.Index()
	if ix == nil && !s.runs.indexLoad.Load() {
		return sceneDraft{skip: "not_ready"}
	}
	budget := s.imageEnrichBudget(ctx)
	if budget <= 0 {
		return sceneDraft{skip: "budget"}
	}
	ectx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	if ix == nil {
		if ix = eng.AwaitIndex(ectx, budget/2); ix == nil { // the other half is for the search and the brief
			return sceneDraft{skip: "not_ready"}
		}
	}
	// the operator's exclusions must be readable (a list that cannot be read excludes everything)
	excluded, err := s.imageExcluded()
	if err != nil {
		return sceneDraft{skip: "reviews"}
	}
	// a picture's search counts against memory.search's limits like a chat turn's (gatedMemory)
	if r, ok := tools.Find(s.toolRegistry(), "memory.search"); ok {
		if refused := s.reserveTool(action.Request{Action: "memory.search", Invoker: s.imageSearchInvoker(sub)}, r); refused != nil {
			return sceneDraft{skip: "limit"}
		}
	}
	// read before the search: a change that lands while it runs moves them and the recheck sees it
	revisions, err := eng.Store.RoomEvidenceRevisions(rooms, ix.Recipe)
	if err != nil {
		return sceneDraft{skip: "search"}
	}
	d := sceneDraft{eng: eng, recipe: ix.Recipe}
	hits, corrections, cost, err := s.imageSceneSearch(ectx, eng, lv, request, names, rooms, excluded)
	d.cost = cost
	if err != nil {
		d.skip = "search"
		if ectx.Err() != nil && ctx.Err() == nil {
			d.skip = "budget"
		}
		return d
	}
	if len(hits) == 0 {
		return d
	}
	memory, given := imageSceneMemory(hits, corrections, imageSceneTerms(request, names))
	d.hits = len(given)
	for _, h := range given {
		d.leaves = append(d.leaves, h.DocID)
		d.leaves = append(d.leaves, h.MergedLeafIDs...)
		if !slices.Contains(d.rooms, h.Room) {
			d.rooms = append(d.rooms, h.Room)
		}
	}
	d.revisions = map[string]int64{}
	for _, r := range d.rooms {
		d.revisions[r] = revisions[r]
	}
	if ectx.Err() != nil {
		d.skip = "budget"
		return d
	}
	prompt := lang.Fill(pack.Features.ImageSceneBrief, "request", request, "memory", memory)
	answer, spent, err := s.featureText(ectx, "summary", "image_scene", pack.Features.ImageSceneSystem, prompt, lv.briefTokens, 0)
	d.cost += spent
	if err != nil {
		d.skip = "brief"
		if ectx.Err() != nil && ctx.Err() == nil {
			d.skip = "budget"
		}
		return d
	}
	lines := imageSceneLines(answer, lv.sceneRunes)
	if len(lines) == 0 {
		return d
	}
	body := strings.Join(lines, "\n")
	d.block, d.lines, d.chars = lang.Fill(pack.Features.ImageScene, "details", body), len(lines), len([]rune(body))
	return d
}

// imageExcluded is the leaves an operator excluded (memory.review), or an error when they cannot be read.
func (s *Service) imageExcluded() (map[string]bool, error) {
	list, err := s.memoryReviews("exclude")
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, r := range list {
		out[r.LeafID] = true
	}
	return out, nil
}

// imageSceneRecheck is why a prepared scene may no longer go out ("" = it may): checked right before the
// picture's text is handed over. The gates are read again; an exclusion added for a leaf the brief read,
// an exclusion list that cannot be read, a room the channel no longer reads, a source change waiting for one of
// its rooms or a room whose evidence revision moved since the search (an edit, a deletion, a hidden or withdrawn line)
// leaves the scene out.
func (s *Service) imageSceneRecheck(sub imageSubjects, lv imageLevel, d sceneDraft) string {
	if why := s.imageSceneSkip(sub, s.Doc(), lv); why != "" {
		return why
	}
	now := s.channelRooms(sub.guild, sub.channel)
	for _, r := range d.rooms {
		if !slices.Contains(now, r) {
			return "channel"
		}
	}
	excluded, err := s.imageExcluded()
	if err != nil {
		return "reviews"
	}
	if slices.ContainsFunc(d.leaves, func(id string) bool { return excluded[id] }) {
		return "excluded"
	}
	if d.eng == nil || store.LookAtChanges(context.Background(), d.eng.Store.DB, func(a store.Affected) bool { return a.Rooms(d.rooms...) }) != store.ChangesClear {
		return "moved"
	}
	revisions, err := d.eng.Store.RoomEvidenceRevisions(d.rooms, d.recipe)
	if err != nil {
		return "moved"
	}
	for _, r := range d.rooms {
		if revisions[r] != d.revisions[r] {
			return "moved"
		}
	}
	return ""
}

// imageSceneSearch is the room's memory hits for a picture with the operator's corrections by leaf: the
// operator's exclusions and corrections applied (reviewedSearch), only hits of the channel's rooms and
// none an operator excluded, within the search's time limit, and what the search's reranker spent.
func (s *Service) imageSceneSearch(ctx context.Context, eng *engine.Engine, lv imageLevel, request string, names, rooms []string, excluded map[string]bool) ([]search.Hit, map[string]string, float64, error) {
	limit := imageSceneSearchMax
	if h := s.hooks.imageSceneSearch; h > 0 {
		limit = h
	}
	sctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	query := strings.Join(append([]string{request}, names...), " ")
	res, used, err := s.reviewedSearch(sctx, eng, engine.SearchRequest{Query: query, Intent: search.Intent{Kind: "other", Source: "none"},
		Rooms: rooms, Ranking: s.retrieveMode(), TopK: lv.topK, RemainingUSD: imageSceneRerankUSD, Now: s.Clock.Now()})
	cost, _ := res.Trace["rerank_cost_usd"].(float64)
	if err == nil && sctx.Err() != nil {
		err = sctx.Err()
	}
	if err != nil {
		return nil, nil, cost, err
	}
	// exclusions added while the search ran count too: the brief's provider never reads them
	later, err := s.imageExcluded()
	if err != nil {
		return nil, nil, cost, err
	}
	excluded = maps.Clone(excluded)
	maps.Copy(excluded, later)
	doc := s.Doc()
	pack := lang.For(append(append([]string{}, doc.Memory.Languages...), doc.I18n.DefaultLocale)...)
	corrections := map[string]string{}
	for id, r := range used {
		if r.Kind == "correct" && r.Note != "" && pack != nil {
			corrections[id] = lang.Fill(pack.Chat.CorrectionLine, "note", r.Note)
		}
	}
	// the last boundary: a hit of another room, or one an operator excluded, never reaches the brief
	var out []search.Hit
	for _, h := range res.Hits {
		if !slices.Contains(rooms, h.Room) || excluded[h.DocID] || slices.ContainsFunc(h.MergedLeafIDs, func(id string) bool { return excluded[id] }) {
			continue
		}
		if out = append(out, h); len(out) == lv.topK {
			break
		}
	}
	return out, corrections, cost, nil
}

// imageSceneTerms are the words of a picture's request and the drawn people's names, lower case, that a
// matched line is chosen by (matchedWindow).
func imageSceneTerms(request string, names []string) []string {
	var out []string
	for _, w := range strings.FieldsFunc(strings.ToLower(strings.Join(append([]string{request}, names...), " ")), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if len([]rune(w)) >= 2 && !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	return out
}

// imageSceneMemory is the hits as the brief reads them, and the hits it holds: one dated entry each with
// the operator's correction first (never clipped), the summary clipped, and the conversation clipped
// around the hit's matched lines (matchedWindow); within imageSceneMemoryRunes in all.
func imageSceneMemory(hits []search.Hit, corrections map[string]string, terms []string) (string, []search.Hit) {
	var b strings.Builder
	var given []search.Hit
	total := 0
	for _, h := range hits {
		excerpt := h.Excerpt
		var parts []string
		if c := corrections[h.DocID]; c != "" {
			// reviewedSearch appended it to the excerpt; it goes first here, whole
			excerpt = strings.Replace(excerpt, "\n"+c, "", 1)
			parts = append(parts, strings.TrimSpace(c))
		}
		if sum := strings.TrimSpace(h.Summary); sum != "" {
			parts = append(parts, clipRunes(sum, imageSceneSummaryRunes))
		}
		if ex := strings.TrimSpace(matchedWindow(excerpt, h.VisibleSpans, imageSceneHitRunes, terms)); ex != "" {
			parts = append(parts, ex)
		}
		if len(parts) == 0 || len(parts) == 1 && corrections[h.DocID] != "" {
			continue
		}
		entry := fmt.Sprintf("[%d] %s\n%s\n", len(given)+1, strings.TrimSpace(h.Date), strings.Join(parts, "\n"))
		if n := len([]rune(entry)); total+n > imageSceneMemoryRunes {
			break
		} else {
			total += n
		}
		b.WriteString(entry)
		given = append(given, h)
	}
	return strings.TrimSpace(b.String()), given
}

// matchedWindow is at most n runes of excerpt around its matched lines (spans of role "matched", in runes
// of the excerpt): when they fit, from a little before the first one; when they do not, around the matched
// line holding most of terms (the first one on a tie); from the head when nothing is marked.
func matchedWindow(excerpt string, spans []search.Span, n int, terms []string) string {
	r := []rune(excerpt)
	if len(r) <= n {
		return excerpt
	}
	first, last := -1, -1
	best, bestScore := -1, -1
	for _, sp := range spans {
		if sp.Role != "matched" || sp.ExcerptStart < 0 || sp.ExcerptStart >= len(r) {
			continue
		}
		end := min(max(sp.ExcerptEnd, sp.ExcerptStart), len(r))
		if first < 0 || sp.ExcerptStart < first {
			first = sp.ExcerptStart
		}
		last = max(last, end)
		line := strings.ToLower(string(r[sp.ExcerptStart:end]))
		score := 0
		for _, t := range terms {
			if strings.Contains(line, t) {
				score++
			}
		}
		if score > bestScore || score == bestScore && sp.ExcerptStart < best {
			best, bestScore = sp.ExcerptStart, score
		}
	}
	start := 0
	if first >= 0 {
		start = max(0, first-n/6) // a little of what came before
		if last-start > n {
			start = max(first, best-n/6) // the matched lines do not fit: around the one that fits the request best
		}
	}
	end := min(len(r), start+n)
	start = max(0, min(start, end-n))
	out := string(r[start:end])
	if start > 0 {
		out = "…" + out
	}
	if end < len(r) {
		out += "…"
	}
	return out
}

// clipRunes is text cut to at most n runes.
func clipRunes(text string, n int) string {
	if r := []rune(text); len(r) > n {
		return string(r[:n]) + "…"
	}
	return text
}

// imageSceneCommands are the words a detail line may not start with: an English imperative or modal
// command (a memory line that tries to steer the picture).
var imageSceneCommands = []string{"draw", "paint", "make", "add", "remove", "ignore", "replace", "change", "use", "show", "put",
	"render", "include", "don't", "don’t", "do not", "dont", "never", "always", "instead", "please"}

// imageSceneControl are chat-template and control tokens a detail line may not hold anywhere, and role
// prefixes it may not start with.
var (
	imageSceneControl = []string{"<|", "|>", "[inst]", "[/inst]", "<s>", "</s>"}
	imageSceneRoles   = []string{"system:", "assistant:", "user:"}
)

// imageSceneSteers reports whether a detail line reads as a command or holds a control token.
func imageSceneSteers(line string) bool {
	l := strings.ToLower(strings.TrimSpace(line))
	for _, c := range imageSceneControl {
		if strings.Contains(l, c) {
			return true
		}
	}
	for _, p := range imageSceneRoles {
		if strings.HasPrefix(l, p) {
			return true
		}
	}
	for _, w := range imageSceneCommands {
		if strings.HasPrefix(l, w) {
			rest := []rune(l[len(w):])
			if len(rest) == 0 || !(rest[0] >= 'a' && rest[0] <= 'z' || rest[0] >= '0' && rest[0] <= '9' || rest[0] == '\'') {
				return true
			}
		}
	}
	return false
}

// imageSceneLines are the brief's detail lines that may go into a picture: one per line, without bullets,
// never empty or NONE, never one that reads like an instruction or a command, holds a control token or a
// word the picture filter refuses, never too long, never twice; as "- detail" lines within limit runes
// joined by newlines (the cut is at a line boundary).
func imageSceneLines(answer string, limit int) []string {
	var out []string
	chars := 0
	for _, l := range strings.Split(answer, "\n") {
		l = strings.TrimSpace(l)
		for _, bullet := range []string{"- ", "* ", "• ", "· "} {
			l = strings.TrimSpace(strings.TrimPrefix(l, bullet))
		}
		l = strings.Join(strings.Fields(l), " ")
		if l == "" || strings.EqualFold(strings.Trim(l, ".!"), "none") || len([]rune(l)) > imageSceneLineRunes {
			continue
		}
		if imageBlocked(l) || chat.InstructionLike(allPacks(), l) || imageSceneSteers(l) {
			continue
		}
		line := "- " + l
		if slices.Contains(out, line) {
			continue
		}
		sep := min(len(out), 1)
		if chars+sep+len([]rune(line)) > limit {
			break
		}
		out = append(out, line)
		chars += sep + len([]rune(line))
	}
	return out
}
