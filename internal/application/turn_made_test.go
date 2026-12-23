package application_test

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"masamong/internal/application"
	"masamong/internal/config"
	"masamong/internal/vision"
)

// A turn's record names the version of everything its answer was made with, in a room that keeps no words as well, and
// never repeats the persona's words: another persona text shows as another hash.
func TestTurnRecordSaysWhatTheAnswerWasMadeWith(t *testing.T) {
	t.Parallel()
	const answer = "대답이에요"
	var n atomic.Int32
	svc := routedSvc(t, chatServer(t, `{"memory_requirement":"none","question_kind":"casual","tool_plan":[]}`, "stop", &n), usageServer(t, answer))
	style := func(text string) {
		applyDoc(t, svc, func(d *config.Document) {
			d.Personas = map[string]config.Persona{"friend": {Locale: "ko", Label: "친구", Style: text}}
			d.Guilds = map[string]config.GuildSettings{"g": {Channels: map[string]config.ChannelPolicy{
				"open-room": {PersonaRef: "friend"},
				"off-room":  {PersonaRef: "friend", Logging: config.ChannelLogging{Level: "off"}},
			}}}
			m := d.Models["response"]
			m.Effort = "medium"
			d.Models["response"] = m
		})
	}
	turn := func(in application.ChatInput) (row, body map[string]any) {
		t.Helper()
		in.GuildID, in.Message, in.Speaker, in.SpeakerID = "g", "안녕", "철수", "u1"
		res, err := svc.ChatTurn(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		return turnRow(t, svc, res.TurnID)
	}
	style("바닷가 등대지기처럼 말해요")
	row, first := turn(application.ChatInput{ChannelID: "open-room", MessageID: "m1"})
	made, _ := first["made_with"].(map[string]any)
	hash := regexp.MustCompile(`^[a-z-]+:[0-9a-f]{8}$`)
	if made["version"] != application.Version || made["config"] != float64(svc.Revision()) || !hash.MatchString(asStr(made["pack"])) ||
		!strings.HasPrefix(asStr(made["pack"]), "ko:") || !strings.HasPrefix(asStr(made["persona"]), "friend:") || !hash.MatchString(asStr(made["persona"])) {
		t.Fatalf("made with: %v (revision %d)", made, svc.Revision())
	}
	if effort, _ := made["effort"].(map[string]any); effort["response"] != "medium" || effort["planner"] != "low" {
		t.Fatalf("effort per role: %v", made["effort"])
	}
	if row["trigger"] != "call" || first["question_kind"] != "casual" || row["answer_chars"] != float64(utf8.RuneCountInString(answer)) {
		t.Fatalf("trigger %v, kind of question %v, length %v", row["trigger"], first["question_kind"], row["answer_chars"])
	}
	if raw, _ := json.Marshal(first); strings.Contains(string(raw), "등대지기") {
		t.Fatal("the record repeats the persona's words")
	}

	row, quiet := turn(application.ChatInput{ChannelID: "off-room", MessageID: "m2", FollowUp: true})
	if q, _ := quiet["made_with"].(map[string]any); quiet["body_free"] == nil || q["persona"] != made["persona"] || row["trigger"] != "follow" || row["answer_chars"] == nil {
		t.Fatalf("a room without words keeps how its answers were made: %v", row)
	}

	style("도서관 사서처럼 말해요")
	_, third := turn(application.ChatInput{ChannelID: "open-room", MessageID: "m3"})
	next, _ := third["made_with"].(map[string]any)
	if next["persona"] == made["persona"] || next["pack"] != made["pack"] || next["config"] == made["config"] {
		t.Fatalf("another persona text is another hash: %v, before %v", next, made)
	}
}

// A lab turn answers with the drafted persona, so its record carries the draft's hash and not the room's.
func TestTurnRecordOfALabTurnNamesTheDraft(t *testing.T) {
	t.Parallel()
	var n atomic.Int32
	svc := routedSvc(t, chatServer(t, `{"memory_requirement":"none","tool_plan":[]}`, "stop", &n), usageServer(t, "대답"))
	persona := func(draft *string) any {
		t.Helper()
		res, err := svc.ChatTurn(context.Background(), application.ChatInput{GuildID: "g", ChannelID: "c", Message: "안녕", Speaker: "u", SpeakerID: "u1", DryRun: true, DraftStyle: draft})
		if err != nil {
			t.Fatal(err)
		}
		made, _ := turnBody(t, svc, res.TurnID)["made_with"].(map[string]any)
		return made["persona"]
	}
	draft := "짧게 말해요"
	if saved, drafted := persona(nil), persona(&draft); saved == nil || saved == drafted {
		t.Fatalf("saved %v, drafted %v", saved, drafted)
	}
}

// A turn that ended before an answer was made has no length, and still says what made the bot try.
func TestTurnRecordOfAFailedTurnHasNoLength(t *testing.T) {
	t.Parallel()
	svc := routedSvc(t, failingServer(t, 404), failingServer(t, 404))
	res, err := svc.ChatTurn(context.Background(), application.ChatInput{GuildID: "g", ChannelID: "c", Message: "안녕", Speaker: "철수", SpeakerID: "u1"})
	if err == nil {
		t.Fatal("expected a failed turn")
	}
	row, body := turnRow(t, svc, res.TurnID)
	if _, ok := row["answer_chars"]; ok || row["trigger"] != "call" || body["made_with"] == nil {
		t.Fatalf("record: %v", row)
	}
	if kind, ok := body["question_kind"]; ok {
		t.Fatalf("nobody told the kind of question, and the record says %v", kind)
	}
}

// A scheduled task writes its own record; it says so, and what it was made with.
func TestScheduledTaskRecordSaysItWasScheduled(t *testing.T) {
	t.Parallel()
	var svc *application.Service
	body := taskWithSearch(t, `{"memory_requirement":"none","question_kind":"other","tool_plan":[]}`, func(s *application.Service) { svc = s })
	made, _ := body["made_with"].(map[string]any)
	if made["version"] != application.Version || made["persona"] == nil {
		t.Fatalf("record of a task: %v", body)
	}
	for _, it := range out(t, svc, "turns.list", nil)["turns"].([]any) { // the list says it as well
		if row := it.(map[string]any); row["trigger"] != "scheduled" || row["answer_chars"] == nil {
			t.Fatalf("the task's turn: %v", row)
		}
	}
}

// turnRow is a recorded turn as the console reads it, and its detail.
func turnRow(t *testing.T, svc *application.Service, id string) (row, body map[string]any) {
	t.Helper()
	row = out(t, svc, "turns.get", map[string]any{"id": id})["turn"].(map[string]any)
	body, _ = row["body"].(map[string]any)
	return row, body
}

// A picture's description that ended at its length limit is marked: the answer read an unfinished one.
func TestTurnRecordMarksACutPictureDescription(t *testing.T) {
	t.Parallel()
	svc, h := visionSvc(t)
	h.blind.Store(true) // the answer model cannot see, so the picture is described
	url, _ := picture(t)
	mark := func(id, desc string) any {
		t.Helper()
		h.desc.Store(&desc)
		res, err := svc.ChatTurn(context.Background(), application.ChatInput{GuildID: "g", ChannelID: "c", MessageID: id, Message: "이거 뭐야?", Speaker: "철수", SpeakerID: "u1",
			Images: []vision.Ref{{URL: url, ContentType: "image/png", MessageID: id}}})
		if err != nil {
			t.Fatal(err)
		}
		v, _ := visionTurnBody(t, svc, res.TurnID)["vision"].(map[string]any)
		if v["mode"] != "described" {
			t.Fatalf("the picture is described: %v", v)
		}
		return v["cut"]
	}
	if got := mark("m1", "고양이가 소파에서 자고 있다."); got != nil {
		t.Fatalf("a whole description: cut=%v", got)
	}
	if got := mark("m2", strings.Repeat("고양이가 소파에서 자고 있다. ", 80)); got != true {
		t.Fatalf("a description longer than what the answer reads: cut=%v", got)
	}
}
