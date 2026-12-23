package episodes

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// State is a room's live state (L1, docs/plan-memory-conversation.md §5.4.2): the topics in progress.
// Every entry carries the observation IDs it came from; people are stored references and texts use {@ref}
// for people. Open questions, the mood and running jokes are only read from what older versions stored, and
// leave with the room's next update: no answer ever used them, and writing them was a good part of the cost.
type State struct {
	Threads       []Thread   `json:"threads"`
	OpenQuestions []Question `json:"open_questions"`
	Mood          *Note      `json:"mood,omitempty"`
	Banter        *Note      `json:"banter,omitempty"`
}

// Thread is a topic in progress.
type Thread struct {
	Label  string   `json:"label"`
	Gist   string   `json:"gist,omitempty"`
	Who    []string `json:"who,omitempty"`
	Status string   `json:"status"` // active | cooling
	Last   string   `json:"last"`   // the latest evidence message
	LastAt string   `json:"last_at"`
	Ev     []string `json:"ev"`
}

// Question is a question nobody answered yet.
type Question struct {
	Q      string   `json:"q"`
	Who    []string `json:"who,omitempty"`
	LastAt string   `json:"last_at"`
	Ev     []string `json:"ev"`
}

// Note is the mood or a running joke.
type Note struct {
	Text   string   `json:"text"`
	LastAt string   `json:"last_at"`
	Ev     []string `json:"ev"`
}

// MaxThreads is how many topics the state keeps.
const MaxThreads = 4

// Ageing of the state: a topic cools when nobody mentioned it for CoolAfter and leaves the state after
// DropAfter (its content stays in the episodes). Questions and notes leave after DropAfter as well.
const (
	CoolAfter = 30 * time.Minute
	DropAfter = 3 * time.Hour
)

// Evidence lists every observation ID the state cites.
func (s State) Evidence() []string {
	seen := map[string]bool{}
	var out []string
	add := func(ids []string) {
		for _, id := range ids {
			if id != "" && !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	for _, t := range s.Threads {
		add(t.Ev)
	}
	for _, q := range s.OpenQuestions {
		add(q.Ev)
	}
	if s.Mood != nil {
		add(s.Mood.Ev)
	}
	if s.Banter != nil {
		add(s.Banter.Ev)
	}
	return out
}

// Refs lists every person reference the state names.
func (s State) Refs() []string {
	seen := map[string]bool{}
	var out []string
	add := func(refs []string) {
		for _, r := range refs {
			if r != "" && !seen[r] {
				seen[r] = true
				out = append(out, r)
			}
		}
	}
	for _, t := range s.Threads {
		add(t.Who)
		add(TextRefs(t.Label + " " + t.Gist))
	}
	for _, q := range s.OpenQuestions {
		add(q.Who)
		add(TextRefs(q.Q))
	}
	for _, n := range []*Note{s.Mood, s.Banter} {
		if n != nil {
			add(TextRefs(n.Text))
		}
	}
	return out
}

// Empty reports whether nothing is in progress.
func (s State) Empty() bool {
	return len(s.Threads) == 0 && len(s.OpenQuestions) == 0 && s.Mood == nil && s.Banter == nil
}

// Age cools and drops what nobody mentioned for a while.
func (s *State) Age(now time.Time) {
	old := func(at string, d time.Duration) bool {
		t, err := time.Parse(time.RFC3339, at)
		return err != nil || now.Sub(t) >= d
	}
	threads := s.Threads[:0:0]
	for _, t := range s.Threads {
		if old(t.LastAt, DropAfter) {
			continue
		}
		if old(t.LastAt, CoolAfter) {
			t.Status = "cooling"
		}
		threads = append(threads, t)
	}
	s.Threads = threads
	questions := s.OpenQuestions[:0:0]
	for _, q := range s.OpenQuestions {
		if !old(q.LastAt, DropAfter) {
			questions = append(questions, q)
		}
	}
	s.OpenQuestions = questions
	if s.Mood != nil && old(s.Mood.LastAt, DropAfter) {
		s.Mood = nil
	}
	if s.Banter != nil && old(s.Banter.LastAt, DropAfter) {
		s.Banter = nil
	}
}

// carried is an earlier state entry the model may continue ("from": "t1").
type carried struct {
	who    []string
	ev     []string
	last   string
	lastAt string
}

// Previous renders an earlier state for an incremental update: topics as [tN], people as the prompt's
// tokens. It returns "-" when there is nothing.
func (p *Prompt) Previous(prev State) string {
	p.prev, p.prevTopics = map[string]carried{}, prev.Threads
	var rows []string
	for i, t := range prev.Threads {
		label := topicLabel(i)
		p.prev[label] = carried{who: t.Who, ev: t.Ev, last: t.Last, lastAt: t.LastAt}
		row := "[" + label + "] " + p.tokensFor(t.Label)
		if t.Gist != "" {
			row += " — " + p.tokensFor(t.Gist)
		}
		var who []string
		for _, r := range t.Who {
			who = append(who, p.personOf(r).Token)
		}
		rows = append(rows, row+" ("+strings.Join(who, ", ")+"; "+t.Status+")")
	}
	if len(rows) == 0 {
		return "-"
	}
	return strings.Join(rows, "\n")
}

func topicLabel(i int) string { return "t" + strconv.Itoa(i+1) }

type rawThread struct {
	From   *string         `json:"from"`
	Label  string          `json:"label"`
	Gist   string          `json:"gist"`
	Who    json.RawMessage `json:"who"`
	Status string          `json:"status"`
	Ev     []string        `json:"ev"`
}

// completeThreads reads the topics that an answer which was cut off has in full.
func completeThreads(raw string) (threads []rawThread) {
	at := strings.Index(raw, "{")
	if at < 0 {
		return nil
	}
	dec := json.NewDecoder(strings.NewReader(raw[at:]))
	if _, err := dec.Token(); err != nil {
		return nil
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return threads
		}
		if key != "threads" {
			var other json.RawMessage
			if dec.Decode(&other) != nil {
				return threads
			}
			continue
		}
		if open, err := dec.Token(); err != nil || open != json.Delim('[') {
			return threads
		}
		for dec.More() {
			var t rawThread
			if dec.Decode(&t) != nil {
				return threads
			}
			threads = append(threads, t)
		}
		return threads
	}
	return threads
}

// ParseState validates a room-state answer like Parse does for episodes: every topic needs evidence from
// the input that is not the bot's (or continues an earlier topic, keeping that one's evidence), people
// must be known, texts must fit, at most MaxThreads topics. cut says that the answer was cut off at its
// length: the topics that are complete are read, the missing end is one of the problems, and an earlier topic the
// answer did not come to stays as it was.
func (p Prompt) ParseState(raw string, cut bool) (State, []string, error) {
	var doc struct {
		Threads *[]rawThread `json:"threads"`
	}
	var problems []string
	cutOff := false
	if obj, ok := JSONObject(raw); !ok || json.Unmarshal([]byte(obj), &doc) != nil || doc.Threads == nil {
		var whole []rawThread
		if cut {
			whole = completeThreads(raw)
		}
		if len(whole) == 0 {
			return State{}, nil, ErrParse
		}
		doc.Threads, cutOff = &whole, true
		problems = append(problems, fmt.Sprintf("cut off after %d topics", len(whole)))
	}
	var st State
	goesOn := map[string]bool{} // the earlier topics the answer continues
	for i, rt := range *doc.Threads {
		if len(st.Threads) == MaxThreads {
			problems = append(problems, fmt.Sprintf("thread %d: more than %d topics", i+1, MaxThreads))
			continue
		}
		label, err := p.storeText(strings.TrimSpace(rt.Label), MaxLabel)
		if err != "" {
			problems = append(problems, fmt.Sprintf("thread %d: label: %s", i+1, err))
			continue
		}
		t := Thread{Label: label, Status: "active"}
		if rt.Status == "cooling" {
			t.Status = "cooling"
		}
		if g := strings.TrimSpace(rt.Gist); g != "" {
			if t.Gist, err = p.storeText(g, MaxText); err != "" {
				problems = append(problems, fmt.Sprintf("thread %d: gist: %s", i+1, err))
				continue
			}
		}
		ev, last, lastAt, who, err := p.stateEvidence(rt.Ev, rt.From, rt.Who)
		if err != "" {
			problems = append(problems, fmt.Sprintf("thread %d: %s", i+1, err))
			continue
		}
		t.Ev, t.Last, t.LastAt, t.Who = ev, last, lastAt, who
		st.Threads = append(st.Threads, t)
		if rt.From != nil {
			goesOn[strings.TrimSpace(*rt.From)] = true
		}
	}
	for i, t := range p.prevTopics {
		if cutOff && !goesOn[topicLabel(i)] && !st.Empty() && len(st.Threads) < MaxThreads {
			st.Threads = append(st.Threads, t)
		}
	}
	return st, problems, nil
}

// stateEvidence validates the labels of one state entry, adding what an earlier entry ("from") had.
func (p Prompt) stateEvidence(labels []string, from *string, whoRaw json.RawMessage) (ev []string, last, lastAt string, who []string, problem string) {
	seen := map[string]bool{}
	var latest time.Time
	for _, label := range labels {
		id, ok := p.labels[strings.Trim(strings.TrimSpace(label), "[]")]
		if !ok {
			return nil, "", "", nil, "evidence not in the input"
		}
		m := p.byID[id]
		if m.Bot {
			return nil, "", "", nil, "evidence is the bot's line"
		}
		if !seen[id] {
			seen[id] = true
			ev = append(ev, id)
		}
		if !m.At.Before(latest) {
			latest, last = m.At, id
		}
	}
	if !latest.IsZero() {
		lastAt = latest.UTC().Format(time.RFC3339)
	}
	whoSeen := map[string]bool{}
	if from != nil && *from != "" {
		c, ok := p.prev[strings.TrimSpace(*from)]
		if !ok {
			return nil, "", "", nil, "from is not an earlier entry"
		}
		for _, id := range c.ev {
			if !seen[id] {
				seen[id] = true
				ev = append(ev, id)
			}
		}
		if last == "" {
			last, lastAt = c.last, c.lastAt
		}
		for _, r := range c.who {
			if !whoSeen[r] {
				whoSeen[r] = true
				who = append(who, r)
			}
		}
	}
	if len(ev) == 0 {
		return nil, "", "", nil, "no evidence"
	}
	toks, ok := tokenList(whoRaw)
	if !ok {
		return nil, "", "", nil, "who is not a list of people"
	}
	for _, tok := range toks {
		per, known := p.byToken[tok]
		if !known {
			return nil, "", "", nil, "unknown person in who"
		}
		if !whoSeen[per.Ref] {
			whoSeen[per.Ref] = true
			who = append(who, per.Ref)
		}
	}
	return ev, last, lastAt, who, ""
}

// Schedule decides when a room's state is updated (debounce) and when it is made again from the raw
// messages instead of updated (drift cut).
type Schedule struct {
	Quiet     time.Duration // the room is this quiet ... (3m)
	MinNew    int           // ... and has at least this many new messages (5)
	BusyEvery int           // or this many new messages arrived, quiet or not (40)
	FullEvery int           // every this many updates the state is made from the raw messages (6)
}

func (s Schedule) withDefaults() Schedule {
	if s.Quiet <= 0 {
		s.Quiet = 3 * time.Minute
	}
	if s.MinNew <= 0 {
		s.MinNew = 5
	}
	if s.BusyEvery <= 0 {
		s.BusyEvery = 40
	}
	if s.BusyEvery < s.MinNew {
		s.BusyEvery = s.MinNew
	}
	if s.FullEvery <= 0 {
		s.FullEvery = 6
	}
	return s
}

// Due reports whether a room with newMsgs messages since the last update, the last at last, is updated now.
func (s Schedule) Due(newMsgs int, last, now time.Time) bool {
	s = s.withDefaults()
	return newMsgs >= s.BusyEvery || (newMsgs >= s.MinNew && now.Sub(last) >= s.Quiet)
}

// Full reports whether the update after updates earlier ones regenerates the state from the raw messages.
func (s Schedule) Full(updates int) bool {
	s = s.withDefaults()
	return updates%s.FullEvery == 0
}
