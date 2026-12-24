package episodes

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"masamong/internal/conversation"
)

// Limits of the derived sentences (ADR-17). A longer text is never cut: the item is rejected. Only the gist of a
// room-state topic is (MaxGist): it lasts a few hours, and without it the whole topic was lost.
const (
	MaxText     = 120 // an item, a title
	MaxGist     = 160 // a room-state topic's gist: the model is asked for 120 and often writes a little more
	MaxLabel    = 40  // a room-state topic label
	MaxWhenText = 60  // the original wording of a date
	MaxPlans    = 3   // open plans offered as link candidates
)

// Episode kinds, item kinds and statuses.
var (
	EpisodeKinds = []string{"plan", "decision", "event", "joke", "fact"}
	ItemKinds    = []string{"decision", "proposal", "open_question", "moment", "fact"}
)

// Person is one speaker of a segment: the token the model sees, the stored reference and the name.
type Person struct {
	Token string // p1, p2, ...
	Ref   string // what is stored (store.PersonRef for Discord accounts, kakao:<room>:<label> for Kakao)
	Label string
	// ID and Link are only read from Input.Mentioned. ID is the platform account a <@ID> in a line names
	// (it never reaches the prompt); empty for a person found by name. Link is how the person was tied to
	// the segment: "mention" (a <@ID>) or "name" (an exact single-account alias match). Empty = "mention"
	// when ID is set, "name" otherwise.
	ID   string
	Link string
}

// OpenPlan is an open or decided plan of the channel offered to the model as a link candidate.
type OpenPlan struct {
	ID       string
	Title    string // stored text: people as {@ref}
	Status   string
	Due      string
	WhenText string
	Revision int64
}

// Input is what an extraction (or a room-state update) prompt is built from.
type Input struct {
	Lines    []Message // the segment, bot lines included, in time order
	BotName  string
	Now      time.Time // the reference time (the segment's last message)
	Location *time.Location
	Plans    []OpenPlan
	// RefOf maps a speaker to its stored reference. Required: the package does not know the store's
	// hashing (Discord) or the room naming (Kakao).
	RefOf func(Message) string
	// LabelOf names a stored reference that is not among the lines (people of earlier plans or state).
	LabelOf  func(ref string) string
	MaxRunes int // per line; 0 = 400
	// Mentioned are people the caller tied to the segment without their writing in it: accounts named by
	// a <@id> in a line (shown as their label and pN token) and exact single-account alias matches
	// (listed with their token, Link "name"). The package only renders what it is given. A person whose
	// label is also another person's label gets no token (the model could not tell them apart).
	Mentioned []Person
	// BotRef is the bot's own stored reference: never a subject or a speaker of a person fact.
	BotRef string
	// Kakao marks a KakaoTalk segment: there is no person section in its prompt (FillExtract) and its
	// people answer is discarded (ParsePeople). Mentioned is ignored.
	Kakao bool
	// NoPeople is person memory switched off (memory.people: off): as for Kakao, the prompt has no person
	// section, the people answer is discarded and there is no people-only prompt (BuildPersonExtract).
	// The lines are shown as with person memory on.
	NoPeople bool
}

// Prompt is a built prompt plus the maps that turn the model's labels back into IDs and references.
type Prompt struct {
	Now   string
	Plans string
	Lines string

	labels  map[string]string // m3 -> message ID
	byID    map[string]Message
	people  []Person
	byToken map[string]Person
	byRef   map[string]Person
	plans   map[string]OpenPlan // e1 -> plan

	refBySpeaker map[string]string
	labelOf      func(string) string
	prev         map[string]carried // t1 -> earlier room-state entry (Previous)
	prevTopics   []Thread           // the same entries as they are stored, in that order

	linkOf   map[string]string // ref -> "mention" | "name": how a person was tied without writing a line
	botRef   string
	kakao    bool
	noPeople bool // Input.NoPeople
}

// PersonRefs lists the references of the prompt's people in token order.
func (p Prompt) PersonRefs() []Person { return append([]Person(nil), p.people...) }

// Build lays out the lines as "[mN] Name(pN) ↩mK: text" and assigns person tokens in order of first
// appearance. The model never sees platform IDs or stored references.
func Build(in Input) Prompt {
	p := Prompt{labels: map[string]string{}, byID: map[string]Message{}, byToken: map[string]Person{}, byRef: map[string]Person{}, plans: map[string]OpenPlan{}, refBySpeaker: map[string]string{},
		linkOf: map[string]string{}, botRef: in.BotRef, kakao: in.Kakao, noPeople: in.NoPeople}
	loc := in.Location
	if loc == nil {
		loc = time.UTC
	}
	maxRunes := in.MaxRunes
	if maxRunes <= 0 {
		maxRunes = 400
	}
	p.labelOf = in.LabelOf
	mt := newMentions(in)
	tokenOf := map[string]string{}
	lines := make([]conversation.Line, 0, len(in.Lines))
	for _, m := range in.Lines {
		p.byID[m.ID] = m
		name := m.Author
		if !m.Bot {
			spk := m.Speaker()
			tok, ok := tokenOf[spk]
			if !ok {
				ref := in.RefOf(m)
				per := p.person(ref, m.Author)
				p.refBySpeaker[spk] = ref
				tok = per.Token
				tokenOf[spk] = tok
			}
			name = m.Author + "(" + tok + ")"
		}
		lines = append(lines, conversation.Line{ID: m.ID, Author: name, Bot: m.Bot, ReplyTo: m.ReplyTo, At: m.At, Text: mt.render(&p, m.Text)})
	}
	mt.addNamed(&p)
	text, ids := conversation.Numbered(lines, in.BotName, maxRunes)
	p.Lines, p.labels = text, ids
	plans := in.Plans
	if len(plans) > MaxPlans {
		plans = plans[:MaxPlans]
	}
	var pl []string
	for i, op := range plans {
		label := "e" + strconv.Itoa(i+1)
		p.plans[label] = op
		title := p.tokensFor(op.Title)
		row := "[" + label + "] " + title + " (" + op.Status
		if op.Due != "" {
			row += ", " + op.Due
		}
		if op.WhenText != "" {
			row += ", " + op.WhenText
		}
		pl = append(pl, row+")")
	}
	p.Plans = strings.Join(pl, "\n")
	if p.Plans == "" {
		p.Plans = "-"
	}
	p.Now = in.Now.In(loc).Format("2006-01-02 15:04 (Mon) MST")
	return p
}

var storedRef = regexp.MustCompile(`\{@([^{}]+)\}`)

// person is the prompt's person for a stored reference, added with the next token when new.
func (p *Prompt) person(ref, label string) Person {
	if per, ok := p.byRef[ref]; ok {
		return per
	}
	per := Person{Token: "p" + strconv.Itoa(len(p.people)+1), Ref: ref, Label: label}
	p.people = append(p.people, per)
	p.byToken[per.Token] = per
	p.byRef[ref] = per
	return per
}

// personOf is person for a reference that is not among the lines (named by Input.LabelOf, else "?").
func (p *Prompt) personOf(ref string) Person {
	label := ""
	if _, ok := p.byRef[ref]; !ok && p.labelOf != nil {
		label = p.labelOf(ref)
	}
	if label == "" {
		label = "?"
	}
	return p.person(ref, label)
}

// tokensFor turns stored {@ref} back into the prompt's {pN} tokens (adding people the lines lack).
func (p *Prompt) tokensFor(text string) string {
	return storedRef.ReplaceAllStringFunc(text, func(m string) string {
		return "{" + p.personOf(storedRef.FindStringSubmatch(m)[1]).Token + "}"
	})
}

// People lists the prompt's people as "pN: name" lines.
func (p Prompt) People() string {
	var people []string
	for _, per := range p.people {
		people = append(people, per.Token+": "+per.Label)
	}
	return strings.Join(people, "\n")
}

// StoredText is a prompt-free rendering of stored text: {@ref} replaced by the name labelOf gives (or
// "someone"). Read paths use it to show items.
func StoredText(text string, labelOf func(string) string, unknown string) string {
	return storedRef.ReplaceAllStringFunc(text, func(m string) string {
		ref := storedRef.FindStringSubmatch(m)[1]
		if labelOf != nil {
			if l := labelOf(ref); l != "" {
				return l
			}
		}
		return unknown
	})
}

// TextRefs lists the references a stored text mentions.
func TextRefs(text string) []string {
	var out []string
	for _, m := range storedRef.FindAllStringSubmatch(text, -1) {
		out = append(out, m[1])
	}
	return out
}

// ---------------------------------------------------------------------------
// the model's answer
// ---------------------------------------------------------------------------

// Op is one validated operation.
type Op struct {
	Op           string // create | update | close
	LinkTo       string // the episode ID an update or close applies to
	LinkRevision int64  // the revision the model saw
	Kind         string
	Title        string // stored text ({@ref}); "" on an update that keeps the title
	Status       string // as asked (before the status machine)
	Due          string // YYYY-MM-DD or YYYY-MM-DDTHH:MM, "" when unknown
	WhenText     string
	Importance   int
	Items        []Item
	Participants []string // references of the human authors of the evidence
	Evidence     []string // all evidence message IDs
}

// Item is one validated item.
type Item struct {
	Kind     string
	Text     string   // stored text: people as {@ref}
	Evidence []string // message IDs, at least one
	By       []string // references of who said or decided it
}

// Result is the validated answer. Problems name what was rejected (no message text).
type Result struct {
	Ops      []Op
	Problems []string
	// PeopleLost: the answer broke off after a complete episodes list, inside what follows it (the
	// people list, cut by the output cap). The episodes are read; the people list is lost and is not
	// asked for again (a people failure never fails or re-asks the episode extraction).
	PeopleLost bool
}

// Clean reports whether nothing was rejected.
func (r Result) Clean() bool { return len(r.Problems) == 0 }

type rawItem struct {
	Kind string          `json:"kind"`
	Text string          `json:"text"`
	By   json.RawMessage `json:"by"`
	Ev   []string        `json:"ev"`
}

type rawOp struct {
	Op         string    `json:"op"`
	LinkTo     *string   `json:"link_to"`
	Kind       string    `json:"kind"`
	Title      string    `json:"title"`
	Items      []rawItem `json:"items"`
	Status     string    `json:"status"`
	Due        *string   `json:"due"`
	WhenText   string    `json:"when_text"`
	Importance float64   `json:"importance"`
}

// ErrParse means the answer was not the expected JSON at all.
var ErrParse = errors.New("episodes: the answer is not the expected JSON")

// JSONObject cuts the outermost JSON object out of a model answer (code fences, a leading sentence).
func JSONObject(raw string) (string, bool) {
	i, j := strings.IndexByte(raw, '{'), strings.LastIndexByte(raw, '}')
	if i < 0 || j <= i {
		return "", false
	}
	return raw[i : j+1], true
}

// episodesBeforeCut reads the "episodes" value of an answer whose JSON object does not decode as a whole:
// true when the object's members up to and including "episodes" decode, whatever follows it (cut off by
// the output cap, or broken).
func episodesBeforeCut(raw string) ([]rawOp, bool) {
	i := strings.IndexByte(raw, '{')
	if i < 0 {
		return nil, false
	}
	dec := json.NewDecoder(strings.NewReader(raw[i:]))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, false
	}
	for dec.More() {
		t, err := dec.Token()
		key, ok := t.(string)
		if err != nil || !ok {
			return nil, false
		}
		if key == "episodes" {
			var ops *[]rawOp
			if err := dec.Decode(&ops); err != nil || ops == nil {
				return nil, false
			}
			return *ops, true
		}
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return nil, false
		}
	}
	return nil, false
}

var promptToken = regexp.MustCompile(`\{(p\d+)\}`)

// Parse validates an extraction answer against the prompt. It never trusts the model: every item needs
// evidence that was in the input and is not the bot's, a person said to have said or decided something
// must be an author of its evidence, a decision needs two authors or the person confirming their own,
// texts must fit, people must be known. Rejected items and operations are listed in Problems.
func (p Prompt) Parse(raw string) (Result, error) {
	var res Result
	var doc struct {
		Episodes *[]rawOp `json:"episodes"`
	}
	if obj, ok := JSONObject(raw); !ok || json.Unmarshal([]byte(obj), &doc) != nil || doc.Episodes == nil {
		// a prompt that asks for people: an answer cut inside the people list after a whole episodes
		// list keeps its episodes
		ops, whole := episodesBeforeCut(raw)
		if !whole || p.kakao || p.noPeople {
			return Result{}, ErrParse
		}
		doc.Episodes, res.PeopleLost = &ops, true
	}
	usedLinks := map[string]bool{}
	for i, ro := range *doc.Episodes {
		op, problems := p.validateOp(ro, usedLinks)
		for _, pr := range problems {
			res.Problems = append(res.Problems, fmt.Sprintf("episode %d: %s", i+1, pr))
		}
		if op != nil {
			res.Ops = append(res.Ops, *op)
		}
	}
	return res, nil
}

func (p Prompt) validateOp(ro rawOp, usedLinks map[string]bool) (*Op, []string) {
	var problems []string
	op := &Op{Op: strings.TrimSpace(ro.Op), Kind: strings.TrimSpace(ro.Kind), Status: strings.TrimSpace(ro.Status), Importance: int(ro.Importance)}
	switch op.Op {
	case "create", "update", "close":
	default:
		return nil, []string{"unknown op"}
	}
	link := ""
	if ro.LinkTo != nil {
		link = strings.TrimSpace(*ro.LinkTo)
	}
	switch op.Op {
	case "create":
		if link != "" {
			return nil, []string{"create with link_to"}
		}
		if !contains(EpisodeKinds, op.Kind) {
			return nil, []string{"unknown kind"}
		}
	default:
		plan, ok := p.plans[link]
		if !ok {
			return nil, []string{"link_to is not an offered plan"}
		}
		if usedLinks[link] {
			return nil, []string{"plan linked twice"}
		}
		usedLinks[link] = true
		op.LinkTo, op.LinkRevision = plan.ID, plan.Revision
		op.Kind = ""
	}
	if t := strings.TrimSpace(ro.Title); t != "" {
		title, err := p.storeText(t, MaxText)
		if err != "" {
			if op.Op == "create" {
				return nil, []string{"title: " + err}
			}
			problems = append(problems, "title: "+err)
		} else {
			op.Title = title
		}
	} else if op.Op == "create" {
		return nil, []string{"title missing"}
	}
	if op.Importance < 1 {
		op.Importance = 2
	}
	op.Importance = min(op.Importance, 5)
	if ro.Due != nil {
		op.Due = NormalizeDue(*ro.Due)
	}
	if w := strings.TrimSpace(ro.WhenText); w != "" {
		if utf8.RuneCountInString(w) <= MaxWhenText && !strings.ContainsAny(w, "{}") {
			op.WhenText = w
		} else {
			problems = append(problems, "when_text too long")
		}
	}
	authors := map[string]bool{}
	evidence := map[string]bool{}
	for j, ri := range ro.Items {
		it, err := p.validateItem(ri)
		if err != "" {
			problems = append(problems, fmt.Sprintf("item %d: %s", j+1, err))
			continue
		}
		op.Items = append(op.Items, it)
		for _, id := range it.Evidence {
			if !evidence[id] {
				evidence[id] = true
				op.Evidence = append(op.Evidence, id)
			}
			ref := p.refOfLine(id)
			if ref != "" && !authors[ref] {
				authors[ref] = true
				op.Participants = append(op.Participants, ref)
			}
		}
	}
	switch op.Op {
	case "create":
		if len(op.Items) == 0 {
			return nil, append(problems, "no valid item")
		}
		switch op.Status {
		case "", "open":
			op.Status = Open
		case Decided, Done:
		default:
			problems = append(problems, "status not allowed on create")
			op.Status = Open
		}
	case "update":
		if len(op.Items) == 0 && op.Status == "" && op.Due == "" && op.Title == "" {
			return nil, append(problems, "empty update")
		}
		if op.Status == Dropped || op.Status == Expired {
			problems = append(problems, "update cannot drop or expire")
			op.Status = ""
		}
	case "close":
		if op.Status != Done && op.Status != Dropped {
			return nil, append(problems, "close needs status done or dropped")
		}
		if len(op.Items) == 0 {
			return nil, append(problems, "close without evidence")
		}
	}
	return op, problems
}

func (p Prompt) validateItem(ri rawItem) (Item, string) {
	it := Item{Kind: strings.TrimSpace(ri.Kind)}
	if !contains(ItemKinds, it.Kind) {
		return it, "unknown kind"
	}
	text, err := p.storeText(strings.TrimSpace(ri.Text), MaxText)
	if err != "" {
		return it, err
	}
	it.Text = text
	if len(ri.Ev) == 0 {
		return it, "no evidence"
	}
	authors := map[string]bool{}
	seen := map[string]bool{}
	for _, label := range ri.Ev {
		label = strings.Trim(strings.TrimSpace(label), "[]")
		id, ok := p.labels[label]
		if !ok {
			return it, "evidence not in the input"
		}
		if p.byID[id].Bot {
			return it, "evidence is the bot's line"
		}
		if !seen[id] {
			seen[id] = true
			it.Evidence = append(it.Evidence, id)
		}
		authors[p.refOfLine(id)] = true
	}
	by, ok := tokenList(ri.By)
	if !ok {
		return it, "by is not a list of people"
	}
	for _, tok := range by {
		per, known := p.byToken[tok]
		if !known {
			return it, "unknown person in by"
		}
		if !authors[per.Ref] {
			return it, "by is not an author of the evidence"
		}
		it.By = append(it.By, per.Ref)
	}
	if it.Kind == "decision" {
		single := len(authors) == 1 && len(it.By) == 1 && authors[it.By[0]]
		if len(authors) < 2 && !single {
			return it, "decision without two people or the person's own confirmation"
		}
	}
	return it, ""
}

// storeText checks a model text and maps its {pN} tokens to stored {@ref}.
func (p Prompt) storeText(t string, limit int) (string, string) {
	if t == "" {
		return "", "empty text"
	}
	if utf8.RuneCountInString(t) > limit {
		return "", "text too long"
	}
	if strings.Contains(t, "{@") {
		return "", "stored reference in text"
	}
	bad := ""
	out := promptToken.ReplaceAllStringFunc(p.braced(t), func(m string) string {
		per, ok := p.byToken[promptToken.FindStringSubmatch(m)[1]]
		if !ok {
			bad = "unknown person token"
			return m
		}
		return "{@" + per.Ref + "}"
	})
	if bad != "" {
		return "", bad
	}
	return out, ""
}

// braced writes a person the model named without the braces it was asked for ("p2는", "민석(p2)이") as {p2}: stored as
// it is, the note would say "p2" for good, and nobody could tell who that was. A token the messages themselves write
// (a "p1" somebody typed) stays a word.
func (p Prompt) braced(t string) string {
	if !strings.Contains(t, "p") {
		return t
	}
	for _, per := range p.people {
		if per.Label != "" && per.Label != "?" {
			t = strings.NewReplacer(per.Label+"("+per.Token+")", "{"+per.Token+"}", per.Label+"({"+per.Token+"})", "{"+per.Token+"}").Replace(t)
		}
	}
	return eachToken(t, func(tok string) string {
		if _, ok := p.byToken[tok]; !ok || p.written(tok) {
			return tok
		}
		return "{" + tok + "}"
	})
}

// written reports whether the prompt itself has the word tok: in a message, or in an older note that kept the number of
// another prompt, where it means somebody else.
func (p Prompt) written(tok string) bool {
	for _, m := range p.byID {
		if slices.Contains(BareTokens(m.Text), tok) {
			return true
		}
	}
	for _, plan := range p.plans {
		if slices.Contains(BareTokens(plan.Title), tok) {
			return true
		}
	}
	for _, th := range p.prevTopics {
		if slices.Contains(BareTokens(th.Label), tok) || slices.Contains(BareTokens(th.Gist), tok) {
			return true
		}
	}
	return false
}

// BareTokens lists the pN words of a text, each once, in the order they come.
func BareTokens(text string) []string {
	var out []string
	if strings.Contains(text, "p") {
		eachToken(text, func(tok string) string {
			if !slices.Contains(out, tok) {
				out = append(out, tok)
			}
			return tok
		})
	}
	return out
}

// NameTokens writes the people of a stored text that only has the numbers of its prompt: refs says who a token was.
func NameTokens(text string, refs map[string]string) string {
	return eachToken(text, func(tok string) string {
		if ref := refs[tok]; ref != "" {
			return "{@" + ref + "}"
		}
		return tok
	})
}

var bareToken = regexp.MustCompile(`p\d{1,3}`)

// eachToken calls f for every pN of t that stands alone and writes what it returns in its place. It does not when the
// characters around it make it part of a longer word (mp3, p2p, p1.5, /p1) or say that it is written as asked ({p1}).
// A Korean or Japanese particle follows a name directly, and p1/p2 are two people.
func eachToken(t string, f func(tok string) string) string {
	at := func(i int) byte {
		if i < 0 || i >= len(t) {
			return ' '
		}
		return t[i]
	}
	word := func(c byte) bool { return c == '_' || '0' <= c && c <= '9' || 'a' <= c|0x20 && c|0x20 <= 'z' }
	var b strings.Builder
	from := 0
	for _, m := range bareToken.FindAllStringIndex(t, -1) {
		before, after := at(m[0]-1), at(m[1])
		if word(before) || strings.IndexByte("{@#.-", before) >= 0 || before == '/' && !word(at(m[0]-2)) ||
			word(after) || after == '}' || after == '.' && word(at(m[1]+1)) {
			continue
		}
		b.WriteString(t[from:m[0]] + f(t[m[0]:m[1]]))
		from = m[1]
	}
	return b.String() + t[from:]
}

func (p Prompt) refOfLine(id string) string {
	m, ok := p.byID[id]
	if !ok || m.Bot {
		return ""
	}
	return p.refBySpeaker[m.Speaker()]
}

// tokenList reads "by"/"who": a list of "p1" or "{p1}" (null and a single string are accepted too).
func tokenList(raw json.RawMessage) ([]string, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, true
	}
	var list []string
	if err := json.Unmarshal(raw, &list); err != nil {
		var one string
		if err := json.Unmarshal(raw, &one); err != nil {
			return nil, false
		}
		list = []string{one}
	}
	var out []string
	for _, t := range list {
		t = strings.Trim(strings.TrimSpace(t), "{}")
		if t != "" {
			out = append(out, t)
		}
	}
	return out, true
}

// NormalizeDue keeps a date the model computed when it is well formed: YYYY-MM-DD or YYYY-MM-DDTHH:MM.
func NormalizeDue(s string) string {
	s = strings.TrimSpace(s)
	for _, layout := range []string{"2006-01-02", "2006-01-02T15:04", "2006-01-02 15:04", "2006-01-02T15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			if layout == "2006-01-02" {
				return t.Format("2006-01-02")
			}
			return t.Format("2006-01-02T15:04")
		}
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.Format("2006-01-02T15:04")
	}
	return ""
}

// DueTime reads a stored due in loc; a date alone is the end of that day.
func DueTime(due string, loc *time.Location) (time.Time, bool) {
	if loc == nil {
		loc = time.UTC
	}
	if t, err := time.ParseInLocation("2006-01-02T15:04", due, loc); err == nil {
		return t, true
	}
	if t, err := time.ParseInLocation("2006-01-02", due, loc); err == nil {
		return t.Add(24*time.Hour - time.Second), true
	}
	return time.Time{}, false
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
