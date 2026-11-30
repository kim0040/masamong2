package application

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"masamong/internal/action"
	"masamong/internal/chat"
	"masamong/internal/config"
	"masamong/internal/lang"
	"masamong/internal/memory/engine"
	"masamong/internal/memory/search"
	"masamong/internal/tools"
)

// Scene details: a picture draws on the room's memory. Right before the picture is made (the same "read
// at send time" rule as the subjects' reference, so a queued job and the command both get it, and a
// hide, forget, exclusion or deletion committed while the picture waited is honoured), the room's memory
// is searched with the request and the drawn people's names, a cheap model picks from the hits the short
// visual details that fit the request (setting, objects, food, clothes, mood, events, running jokes), and
// those lines follow the person reference under the pack's "reference, not instructions" header.
//
// How much is drawn on is the operator's setting tools.images.generate.defaults.memory_detail (off, light,
// rich; unset or unknown = rich); the model never sets it. Nothing is drawn on in a direct message, in
// the practice instance, where a chat turn would not search memory (the channel's memory use, the
// memory.search switch, the instance's retrieve mode, an index not ready), in a server with the strict
// privacy options no_sensitive or own_card_only (scene details come from raw conversation, which those
// keep out of pictures), or for a requester who is blocked or withdrew memory. The search writes nothing
// of its own: no reprocess, no embedding of stored text, no summary; spend is recorded as for any search
// and model call. A failure, a timeout or an empty search only leaves the details out: the picture is
// drawn as it would be without them.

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
	imageSceneSearchTimeout = 20 * time.Second
	imageSceneBriefTimeout  = 30 * time.Second
	imageSceneRerankUSD     = 0.01 // the most the reranker may spend on one picture's search
	imageSceneHitRunes      = 600  // one hit as the brief reads it
	imageSceneMemoryRunes   = 4000 // all hits as the brief reads them
	imageSceneLineRunes     = 200  // a detail line longer than this is left out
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

// imageReferenced is the request followed by the person reference and the scene details, read now under
// the current settings, and what they drew on.
func (s *Service) imageReferenced(ctx context.Context, prompt string, sub imageSubjects) (string, imageRefCounts) {
	doc := s.Doc()
	var c imageRefCounts
	out := prompt
	ref, names, people := s.imageReference(ctx, sub, doc, prompt)
	c.people = people
	if ref != "" {
		out += "\n\n" + ref
	}
	if scene, hits, lines := s.imageScene(ctx, sub, doc, prompt, names); scene != "" {
		out += "\n\n" + scene
		c.sceneHits, c.sceneLines = hits, lines
	} else {
		c.sceneHits = hits
	}
	return out, c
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
	// where a chat turn would not search memory, neither does a picture (turnTools)
	if doc.Memory.Retrieve == "off" || s.channelPolicy(sub.guild, sub.channel).MemoryUse == "off" {
		return "channel"
	}
	r, ok := tools.Find(s.toolRegistry(), "memory.search")
	if !ok || !r.Enabled {
		return "channel"
	}
	if ok, _ := s.toolAllowedHere(r, &action.Invoker{Via: viaChat, GuildID: sub.guild, ChannelID: sub.channel, UserID: sub.user}); !ok {
		return "channel"
	}
	return ""
}

// imageScene is the scene block to append after a picture's person reference ("" when nothing applies),
// how many memory hits the brief read and how many detail lines it holds.
func (s *Service) imageScene(ctx context.Context, sub imageSubjects, doc config.Document, request string, names []string) (string, int, int) {
	lv := sub.levelOf()
	note := func(skip string, hits, lines, chars int, cost float64) {
		if s.Log != nil {
			s.Log.InfoContext(ctx, "image: scene", "detail_level", lv.name, "skip", skip, "hits", hits, "lines", lines, "chars", chars, "cost_usd", cost)
		}
	}
	if why := s.imageSceneSkip(sub, doc, lv); why != "" {
		note(why, 0, 0, 0, 0)
		return "", 0, 0
	}
	pack := lang.For(append(append([]string{}, doc.Memory.Languages...), doc.I18n.DefaultLocale)...)
	if pack == nil || pack.Features.ImageScene == "" || pack.Features.ImageSceneBrief == "" {
		note("pack", 0, 0, 0, 0)
		return "", 0, 0
	}
	rooms := s.channelRooms(sub.guild, sub.channel)
	if len(rooms) == 0 {
		note("channel", 0, 0, 0, 0)
		return "", 0, 0
	}
	eng, err := s.MemoryEngine()
	if err != nil {
		note("not_ready", 0, 0, 0, 0)
		return "", 0, 0
	}
	if err := eng.EnsureLoaded(); err != nil {
		note("not_ready", 0, 0, 0, 0)
		return "", 0, 0
	}
	hits, cost, err := s.imageSceneSearch(ctx, eng, sub, lv, request, names, rooms)
	if err != nil {
		note("search", 0, 0, 0, cost)
		return "", 0, 0
	}
	if len(hits) == 0 {
		note("", 0, 0, 0, cost)
		return "", 0, 0
	}
	bctx, cancel := context.WithTimeout(ctx, durationOr(s.hooks.imageSceneBrief, imageSceneBriefTimeout))
	defer cancel()
	prompt := lang.Fill(pack.Features.ImageSceneBrief, "request", request, "memory", imageSceneMemory(hits))
	answer, spent, err := s.featureText(bctx, "summary", "image_scene", pack.Features.ImageSceneSystem, prompt, lv.briefTokens, 0)
	cost += spent
	if err != nil {
		note("brief", len(hits), 0, 0, cost)
		return "", len(hits), 0
	}
	lines := imageSceneLines(answer, lv.sceneRunes)
	if len(lines) == 0 {
		note("", len(hits), 0, 0, cost)
		return "", len(hits), 0
	}
	body := strings.Join(lines, "\n")
	note("", len(hits), len(lines), len([]rune(body)), cost)
	return lang.Fill(pack.Features.ImageScene, "details", body), len(hits), len(lines)
}

// imageSceneSearch is the room's memory hits for a picture: the operator's exclusions and corrections
// applied (reviewedSearch), only hits of the channel's rooms, under its own time limit, and what the
// search's reranker spent.
func (s *Service) imageSceneSearch(ctx context.Context, eng *engine.Engine, sub imageSubjects, lv imageLevel, request string, names, rooms []string) ([]search.Hit, float64, error) {
	sctx, cancel := context.WithTimeout(ctx, durationOr(s.hooks.imageSceneSearch, imageSceneSearchTimeout))
	defer cancel()
	query := strings.Join(append([]string{request}, names...), " ")
	res, _, err := s.reviewedSearch(sctx, eng, engine.SearchRequest{Query: query, Intent: search.Intent{Kind: "other", Source: "none"},
		Rooms: rooms, Ranking: s.retrieveMode(), TopK: lv.topK, RemainingUSD: imageSceneRerankUSD, Now: s.Clock.Now()})
	cost, _ := res.Trace["rerank_cost_usd"].(float64)
	if err == nil && sctx.Err() != nil {
		err = sctx.Err()
	}
	if err != nil {
		return nil, cost, err
	}
	// the last boundary: a hit of another room, or one an operator excluded, never reaches the brief
	excluded := map[string]bool{}
	for _, r := range s.memoryReviewList("") {
		if r.Kind == "exclude" {
			excluded[r.LeafID] = true
		}
	}
	var out []search.Hit
	for _, h := range res.Hits {
		if !slices.Contains(rooms, h.Room) || excluded[h.DocID] || slices.ContainsFunc(h.MergedLeafIDs, func(id string) bool { return excluded[id] }) {
			continue
		}
		if out = append(out, h); len(out) == lv.topK {
			break
		}
	}
	return out, cost, nil
}

// imageSceneMemory is the hits as the brief reads them: one dated entry each, its summary and excerpt
// clipped, within imageSceneMemoryRunes in all.
func imageSceneMemory(hits []search.Hit) string {
	var b strings.Builder
	for i, h := range hits {
		text := strings.TrimSpace(h.Summary)
		if ex := strings.TrimSpace(h.Excerpt); ex != "" && ex != text {
			if text != "" {
				text += "\n"
			}
			text += ex
		}
		if text == "" {
			continue
		}
		entry := fmt.Sprintf("[%d] %s\n%s\n", i+1, strings.TrimSpace(h.Date), clipRunes(text, imageSceneHitRunes))
		if len([]rune(b.String()))+len([]rune(entry)) > imageSceneMemoryRunes {
			break
		}
		b.WriteString(entry)
	}
	return strings.TrimSpace(b.String())
}

// clipRunes is text cut to at most n runes.
func clipRunes(text string, n int) string {
	if r := []rune(text); len(r) > n {
		return string(r[:n]) + "…"
	}
	return text
}

// imageSceneLines are the brief's detail lines that may go into a picture: one per line, without bullets,
// never empty or NONE, never one that reads like an instruction or holds a word the picture filter
// refuses, never too long, never twice; as "- detail" lines within limit runes joined by newlines (the
// cut is at a line boundary).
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
		if imageBlocked(l) || chat.InstructionLike(allPacks(), l) {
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
