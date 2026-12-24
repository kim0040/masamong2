package application

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sync"
	"unicode/utf8"

	"masamong/internal/chat"
	"masamong/internal/config"
	"masamong/internal/lang"
)

// What a turn's record says about how its answer came about, beside what was said: with it the answers before and after
// a change can be told apart. Names from code and config, numbers, closed values and short hashes only, so a room whose
// words are not kept has it too. It is for the record alone: never part of a prompt, a recipe or a key.

// turnMade is filled in while the turn runs.
type turnMade struct {
	trigger string
	with    map[string]any // nil when the turn ended before it had a persona
	steps   []chat.Span    // what the turn did before and after the runtime made the answer (step)
	early   bool           // the first part of the answer went out before the rest was written (earlyReply)
	ahead   map[string]any // what became of the model calls made ahead (ahead.go); nil when none was
}

// noteAhead keeps how many calls were made ahead, how many of them the turn took and what the rest cost, and the same
// for the answer.
func (m *turnMade) noteAhead(made, used int, lostUSD float64, answer *chat.AheadTrace) {
	if m == nil || made == 0 && answer == nil {
		return
	}
	m.ahead = map[string]any{"calls": made, "used": used, "lost_usd": lostUSD}
	if answer != nil {
		m.ahead["answer"] = answer
	}
}

// triggerScheduled is the trigger of a task's run (runTask); every other turn has turnTrigger's.
const triggerScheduled = "scheduled"

// turnTrigger is what made the bot speak: call, follow, chime_in or banter.
func turnTrigger(in ChatInput) string {
	switch {
	case in.banter:
		return "banter"
	case in.Proactive:
		return "chime_in"
	case in.FollowUp:
		return "follow"
	}
	return "call"
}

// madeWith names the version of everything that shapes an answer. The persona and the language's texts are there by a
// short hash, which tells two texts apart and repeats neither.
func madeWith(revision int, doc config.Document, pack *lang.Pack, personaRef, persona string) map[string]any {
	effort := map[string]string{}
	for _, role := range []string{"planner", "response", "vision"} {
		if m, ok := modelOf(doc, role); ok {
			effort[role] = cmp.Or(m.Effort, "low")
		}
	}
	return map[string]any{"version": Version, "config": revision, "pack": pack.Tag + ":" + packHash(pack), "persona": personaRef + ":" + textMark(persona), "effort": effort}
}

// addedColumnFill is what a new column can still be told from the records there are, once, when it is added: the turns
// of the last month have their detail. Only the new column is written.
var addedColumnFill = map[string]string{
	"turn_log.trigger_kind": `UPDATE turn_log SET trigger_kind='scheduled' WHERE body<>'{}' AND json_valid(body) AND json_extract(body, '$.scheduled') IS NOT NULL`,
	"turn_log.answer_chars": `UPDATE turn_log SET answer_chars=LENGTH(json_extract(body, '$.answer'))
		WHERE outcome='answered' AND body<>'{}' AND json_valid(body) AND COALESCE(json_extract(body, '$.answer'), '')<>''`,
	"turn_log.first_ms": `UPDATE turn_log SET first_ms=json_extract(body, '$.timing_ms.first_send')
		WHERE body<>'{}' AND json_valid(body) AND json_extract(body, '$.timing_ms.first_send')>0`,
}

// textMark tells two texts apart without repeating them.
func textMark(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:4])
}

var packHashes sync.Map // *lang.Pack → string; a loaded pack never changes

// packHash covers all texts of a language: which of them reach an answer's prompt is the prompt's business.
func packHash(p *lang.Pack) string {
	if h, ok := packHashes.Load(p); ok {
		return h.(string)
	}
	raw, _ := json.Marshal(p)
	h := textMark(string(raw))
	packHashes.Store(p, h)
	return h
}

// record puts it into a turn's body, with the kind of question when the planner told it.
func (m turnMade) record(body map[string]any, res chat.Result) {
	if m.with != nil {
		body["made_with"] = m.with
	}
	if m.early {
		body["early_start"] = true
	}
	if m.ahead != nil {
		body["ahead"] = m.ahead
	}
	if res.Intent.Kind != "" && res.Intent.Source != "none" {
		body["question_kind"] = res.Intent.Kind
	}
}

// answerChars is the length of an answer in characters. It has a column of its own: when answers grow longer after a
// change, the lengths show it long after the texts are gone.
func answerChars(res chat.Result, outcome string) int {
	if outcome != "answered" {
		return 0
	}
	return utf8.RuneCountInString(res.Answer)
}
