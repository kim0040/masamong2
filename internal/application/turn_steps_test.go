package application_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"masamong/internal/action"
	"masamong/internal/application"
	"masamong/internal/config"
	"masamong/internal/testutil"
)

// A model asked before the answer is made, whether a name was said to the bot or which earlier lines a message refers
// to, is time the person waits: the turn's time line has it, before the steps that make the answer.
func TestTheTimeBeforeTheAnswerIsOnTheTimeLine(t *testing.T) {
	t.Parallel()
	s, m, eng := memorySvc(t)
	applyDoc(t, s, func(d *config.Document) {
		c := d.Guilds["g"].Channels["c"]
		c.Respond, c.NameCall = "mention", "addressed"
		d.Guilds["g"].Channels["c"] = c
	})
	filler(eng)
	captureLine(t, s, "line", "carol", "a line for somebody else")
	m.seen = func(prompt string) {
		if strings.Contains(prompt, "refers_to") {
			time.Sleep(40 * time.Millisecond) // the model takes its time
		}
	}
	res, err := s.ChatTurn(context.Background(), application.ChatInput{GuildID: "g", ChannelID: "c", MessageID: "q", Message: "우리 등산 몇 시에 보기로 했지?", Speaker: "철수", SpeakerID: "u1"})
	if err != nil {
		t.Fatal(err)
	}
	at := map[string][2]int{}
	for i, sp := range res.Spans {
		at[sp.Name] = [2]int{sp.StartMS, sp.EndMS}
		if i > 0 && sp.StartMS < res.Spans[i-1].StartMS {
			t.Errorf("not in the order they began: %+v", res.Spans)
		}
	}
	ref, ok := at["references"]
	if !ok || ref[1]-ref[0] < 40 || ref[1] > at["planner"][0]+1 {
		t.Fatalf("the look at the earlier lines is not where it was: %+v", res.Spans)
	}
}

// The steps of a turn overlap, so their times added up are longer than the turn. A reply made for the operator says how
// long it took.
func TestAReplyForTheOperatorSaysHowLongItTook(t *testing.T) {
	t.Parallel()
	var plan, resp recordingServer
	slow := func(answer string) func(string) string {
		return func(string) string { time.Sleep(50 * time.Millisecond); return answer }
	}
	svc := routedSvc(t, plan.start(t, slow(`{"memory_requirement":"none","tool_plan":[]}`)), resp.start(t, slow("네")))
	began := time.Now()
	r := svc.Execute(context.Background(), action.Request{Action: "chat.respond", Input: testutil.MustJSON(t, map[string]any{"channel_id": "c", "message": "안녕"})})
	took := int(time.Since(began).Milliseconds())
	if !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	total, _ := r.Output["total_ms"].(int)
	if raw, _ := json.Marshal(r.Output["spans"]); total < 100 || total > took || !strings.Contains(string(raw), `"answer"`) {
		t.Fatalf("total %d of %d ms, spans %s", total, took, raw)
	}
}

// Every step the code times has a name in every language of the console: without one the page shows the word of the code.
func TestEveryTimedStepHasAName(t *testing.T) {
	t.Parallel()
	root := testutil.RepoRoot(t)
	timed := regexp.MustCompile(`(?:\bin\.step(?:ped)?\(|noteTurnTiming\(&?res, |Timing\[|sp\.begin\(|sp\.add\(|l\.add\()"([a-z_]+)"`)
	names := map[string]bool{}
	for _, dir := range []string{"application", "chat"} {
		files, err := filepath.Glob(filepath.Join(root, "internal", dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			for _, found := range timed.FindAllSubmatch(src, -1) {
				names[string(found[1])] = true
			}
		}
	}
	for _, sure := range []string{"planner", "answer", "queue_wait", "first_send", "references", "send", "send_first"} {
		if !names[sure] {
			t.Fatalf("%q was not found in the code: this proves nothing (%v)", sure, names)
		}
	}
	for _, tag := range []string{"ko", "en", "ja", "es", "zh-Hans"} {
		var texts map[string]string
		testutil.LoadJSON(t, filepath.Join(root, "locales", "ui", tag+".json"), &texts)
		for name := range names {
			if strings.TrimSpace(texts["timing."+name]) == "" {
				t.Errorf("%s has no name for the step %q", tag, name)
			}
		}
	}
}
