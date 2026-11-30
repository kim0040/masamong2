package application

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"unicode"

	"masamong/internal/action"
	"masamong/internal/chat"
	"masamong/internal/config"
	"masamong/internal/lang"
	"masamong/internal/memory/episodes"
	"masamong/internal/memory/store"
)

// images.generate subjects (person memory phase 3, contract person-memory-v170 §4). A picture may name
// who is drawn: names or mentions, at most imageSubjectsMax. The server resolves them with the same
// resolver a chat turn uses (resolvePeople: mentions, exact single-account alias matches, an ambiguous
// name resolves to nobody) and appends, after the request, what each person said about themselves, as
// reference text under the pack's "reference, not instructions" header. It is read when the picture is
// made, not when it is asked for (imageSubjects).
//
// Only a person's own statements are used (speaker = subject: self and explicit claims), only of the
// kinds that describe how someone looks (appearance, like, trait, nickname), never one tied to the person
// by a name match (link name), never pending or hidden, and only what the read gate lets a chat turn see.
// A line that reads like an instruction, or holds a word the picture filter refuses, is left out. At most
// imageSubjectChars per person and imageSubjectsTotal in all at the off and light levels, more at rich
// (imageLevels, image_scene.go). With no subjects named, the light and rich levels look for the people in
// the request itself with the same resolver. The turn's log records counts only.
const (
	imageSubjectsMax   = 3
	imageSubjectChars  = 200
	imageSubjectsTotal = 400
	imageSubjectRunes  = 80 // one asked subject: a name or a mention is never longer
)

// imageSubjectKinds are the claim kinds a picture may draw on.
var imageSubjectKinds = []string{"appearance", "like", "trait", "nickname"}

// imageSubjectsAsked is the subjects the call named: trimmed, distinct, at most imageSubjectsMax.
func imageSubjectsAsked(in map[string]any) []string {
	var out []string
	for _, v := range strSlice(in, "subjects") {
		v = strings.Join(strings.Fields(v), " ")
		if v == "" || len([]rune(v)) > imageSubjectRunes || slices.Contains(out, v) {
			continue
		}
		if out = append(out, v); len(out) == imageSubjectsMax {
			break
		}
	}
	return out
}

// imageSubjects is what a picture's reference is resolved from: the subjects the call named and who asked
// where (the requester's server, channel and account give the room scope and the read gate). It holds no
// memory text. The reference is read when the picture is about to be made (withImageReference): a queued
// job resolves it right before the provider request and the command after it won the drawing slot, so a
// hide, forget, withdrawal or deletion committed while the picture waited is honoured.
type imageSubjects struct {
	asked                []string
	guild, channel, user string
	level                imageLevel // how much of the room's memory the picture draws on (memory_detail, image_scene.go)
}

// imageSubjectsOf is the subjects of a picture request and who asked where.
func imageSubjectsOf(req action.Request, in map[string]any) imageSubjects {
	sub := imageSubjects{asked: imageSubjectsAsked(in), level: imageLevelOf(in)}
	if inv := req.Invoker; inv != nil {
		sub.guild, sub.channel, sub.user = inv.GuildID, inv.ChannelID, inv.UserID
	}
	return sub
}

// withImageReference is the request with its subjects' reference text and the room's scene details after
// it, read now under the current settings; the request alone when nothing applies.
func (s *Service) withImageReference(ctx context.Context, prompt string, sub imageSubjects) string {
	out, _ := s.imageReferenced(ctx, prompt, sub)
	return out
}

// imageReference is the reference text to append after a picture's request ("" when nothing applies):
// the pack's header with one line per resolved person that has something to say; with it the current
// names of the people drawn on and how many they are. Nothing is appended for a direct message or with
// person memory off. Without subjects the people are looked for in the request itself at the light and
// rich levels, by a mention or a member's current name only (imageNamedInRequest); at off nothing is (the
// request is then unchanged). Where a chat turn would show no person memory (imageMemoryGate: practice,
// the channel's memory use, the retrieve mode, memory.search) nothing is appended either. With namesOnly
// only the names are read (the scene search's query), and nothing is logged.
func (s *Service) imageReference(ctx context.Context, sub imageSubjects, doc config.Document, request string, namesOnly bool) (string, []string, int) {
	lv := sub.levelOf()
	asked := sub.asked
	text := strings.Join(asked, "\n")
	fromRequest := len(asked) == 0 && lv.fromRequest
	if fromRequest {
		text = request
	}
	if strings.TrimSpace(text) == "" {
		return "", nil, 0
	}
	if sub.guild == "" || sub.guild == "0" || sub.user == "" || !doc.Memory.PeopleOn() || s.Store == nil || !s.Store.IsSQLite() {
		return "", nil, 0
	}
	if s.imageMemoryGate(sub, doc) != "" {
		return "", nil, 0
	}
	pack := lang.For(append(append([]string{}, doc.Memory.Languages...), doc.I18n.DefaultLocale)...)
	if pack == nil || pack.Features.ImageReference == "" {
		return "", nil, 0
	}
	tx, err := s.Store.Reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return "", nil, 0
	}
	defer tx.Rollback()
	strict := s.guildPrivacy(sub.guild)
	// the room scope is the first read on tx: the thread deletion boundary relies on it (personRooms)
	rooms := s.personRooms(tx, sub.guild, sub.channel, strict.CardChannelOnly)
	if !tableExists(tx, "person_claim") {
		return "", nil, 0
	}
	// the subjects (or, without them, the request) are the only text the resolver reads: no message of
	// the turn, no reply target
	people, names := s.resolvePeople(tx, ChatInput{GuildID: sub.guild, ChannelID: sub.channel, SpeakerID: sub.user, Message: text}, rooms)
	if fromRequest {
		// an ordinary word never pulls a person in: only a mention, or a member's current name as a whole word
		people = slices.DeleteFunc(people, func(p turnPerson) bool {
			return p.link != store.LinkMention && (p.link != store.LinkName || !imageNamedInRequest(request, names.current[p.ref]))
		})
	}
	if len(people) == 0 {
		if len(asked) > 0 && !namesOnly {
			s.imageSubjectsNote(ctx, len(asked), 0, 0, 0)
		}
		return "", nil, 0
	}
	rawRooms, _ := json.Marshal(rooms)
	var lines, drawn []string
	used, chars := 0, 0
	for _, p := range people[:min(len(people), imageSubjectsMax)] {
		if names.current[p.ref] == "" || names.denied[p.ref] || strict.OwnCardOnly && !p.caller {
			continue
		}
		drawn = append(drawn, names.current[p.ref])
		if namesOnly {
			continue
		}
		// the body is the lines joined by newlines: a line after the first also costs its separator
		sep := min(len(lines), 1)
		left := min(lv.personChars, lv.personTotal-chars-sep)
		if left <= 0 {
			break
		}
		line, facts := s.imageSubjectLine(tx, sub.guild, p, names, string(rawRooms), strict.NoSensitive, left)
		if facts == 0 {
			continue
		}
		lines = append(lines, line)
		used += facts
		chars += sep + len([]rune(line))
	}
	if namesOnly {
		return "", drawn, 0
	}
	s.imageSubjectsNote(ctx, len(asked), len(people), len(lines), used)
	if len(lines) == 0 {
		return "", drawn, 0
	}
	return lang.Fill(pack.Features.ImageReference, "people", strings.Join(lines, "\n")), drawn, len(lines)
}

// imageNameParticles may follow a name that is a whole word in a request: Korean particles and endings of
// address ("민수랑", "민수를", "민수씨").
var imageNameParticles = []string{"이랑", "에게", "한테", "에서", "하고", "처럼", "이가", "이는", "이를", "이의", "이", "가", "은", "는", "을", "를",
	"의", "께", "랑", "와", "과", "도", "만", "아", "야", "님", "씨", "에"}

// imageNamedInRequest reports whether name appears in request as a whole word: nothing that is a letter or
// a digit right before it, and right after it the end, a character that is neither, or one particle
// (imageNameParticles) and then the end or such a character. "하늘" is in "하늘 그려줘" and "하늘이랑", not in
// "하늘색".
func imageNamedInRequest(request, name string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		return false
	}
	text := []rune(strings.ToLower(request))
	want := []rune(name)
	boundary := func(r []rune, i int) bool { return i >= len(r) || !unicode.IsLetter(r[i]) && !unicode.IsDigit(r[i]) }
	for i := 0; i+len(want) <= len(text); i++ {
		if string(text[i:i+len(want)]) != name || i > 0 && !boundary(text, i-1) {
			continue
		}
		after := i + len(want)
		if boundary(text, after) {
			return true
		}
		for _, p := range imageNameParticles {
			pr := []rune(p)
			if after+len(pr) <= len(text) && string(text[after:after+len(pr)]) == p && boundary(text, after+len(pr)) {
				return true
			}
		}
	}
	return false
}

// imageSubjectLine is "- <name>: fact; fact" of one person within limit runes, and how many facts it holds.
func (s *Service) imageSubjectLine(tx *sql.Tx, guild string, p turnPerson, names turnNames, rawRooms string, noSensitive bool, limit int) (string, int) {
	kinds, _ := json.Marshal(imageSubjectKinds)
	all, err := scanClaims(tx.Query(`SELECT `+claimColumns+` FROM person_claim WHERE guild_id=? AND subject_ref=? AND speaker_ref=subject_ref AND state=? AND link<>?
		AND kind IN (SELECT value FROM json_each(?)) AND room_id IN (SELECT key FROM json_each(?)) ORDER BY observed_at DESC, id LIMIT 50`,
		guild, p.ref, store.PersonActive, store.LinkName, string(kinds), rawRooms))
	if err != nil {
		return "", 0
	}
	head := "- " + names.current[p.ref] + ": "
	line, facts := head, 0
	var seen []string
	for _, c := range all {
		if !c.direct() || c.link == store.LinkName || !slices.Contains(imageSubjectKinds, c.kind) ||
			noSensitive && c.source != store.SourceExplicit && !s.classifiedSafe(c.text) || !usableClaim(tx, c, names.denied) {
			continue
		}
		known := true
		for _, ref := range c.refs() {
			known = known && names.label(ref) != ""
		}
		text := strings.Join(strings.Fields(episodes.StoredText(c.text, names.label, "")), " ")
		if !known || text == "" || slices.Contains(seen, text) || imageBlocked(text) || chat.InstructionLike(allPacks(), text) {
			continue
		}
		seen = append(seen, text)
		next := line + text
		if facts > 0 {
			next = line + "; " + text
		}
		if len([]rune(next)) > limit {
			continue
		}
		line, facts = next, facts+1
	}
	return line, facts
}

// allPacks are the embedded language packs (a text may be in any of them).
func allPacks() []*lang.Pack {
	var out []*lang.Pack
	for _, tag := range lang.Available() {
		if p, ok := lang.Get(tag); ok {
			out = append(out, p)
		}
	}
	return out
}

// imageSubjectsNote records, for the turn, how many subjects were asked, resolved, drawn on and how many
// statements went in. Counts only: no name, no text.
func (s *Service) imageSubjectsNote(ctx context.Context, asked, resolved, people, facts int) {
	if s.Log != nil {
		s.Log.InfoContext(ctx, "image: subjects", "asked", asked, "resolved", resolved, "people", people, "facts", facts)
	}
}
