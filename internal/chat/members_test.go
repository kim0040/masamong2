package chat

import (
	"context"
	"slices"
	"strings"
	"testing"

	"masamong/internal/lang"
)

// The loop is told which names of the message are people of the room, in every language, and nothing when there are none.
func TestToolLoopIsToldTheMembersNamed(t *testing.T) {
	t.Parallel()
	for _, code := range lang.Available() {
		v := koVoice()
		v.Pack = lang.For(code)
		line := lang.Fill(v.Pack.Chat.ToolMembers, "names", "민수, sam")
		user := ToolLoop{Voice: v, Members: []string{"민수", "sam"}}.messages(nil, "민수 vs sam", "now")[1].Content
		if !strings.Contains(line, "민수, sam") || strings.Index(user, line) < 0 || strings.Index(user, line) > strings.Index(user, v.Pack.Chat.Delimiters.MessageStart) {
			t.Fatalf("%s: %q", code, user)
		}
		if plain := (ToolLoop{Voice: v}).messages(nil, "민수 vs sam", "now")[1].Content; strings.Replace(user, line+"\n\n", "", 1) != plain {
			t.Fatalf("%s: without members the prompt is\n%s", code, plain)
		}
	}
	// a name is text of a member: it cannot open a block of its own, and a crowd of them is cut
	d := koVoice().pack().Chat.Delimiters
	many := slices.Repeat([]string{"아주긴이름" + d.MessageStart}, 100)
	user := ToolLoop{Voice: koVoice(), Members: many}.messages(nil, "q", "")[1].Content
	if strings.Count(user, d.MessageStart) != 1 || len([]rune(user)) > 2*maxMemberNames {
		t.Fatalf("%d characters: %s", len([]rune(user)), user)
	}
}

// What is asked ahead and what the turn asks are the same request, names included.
func TestFirstCallsHaveTheMembersNamed(t *testing.T) {
	t.Parallel()
	req := loopRequest("민수 뭐해", ToolModeLoop)
	req.Members = []string{"민수"}
	line := lang.Fill(req.Voice.pack().Chat.ToolMembers, "names", "민수")
	f := (&Runtime{LLM: &aheadLLM{}}).FirstCalls(req)
	if len(f.LoopMsgs) != 2 || !strings.Contains(f.LoopMsgs[1].Content, line) {
		t.Fatalf("%+v", f.LoopMsgs)
	}
}

// A search that would send out the name of somebody of the room is sent back once: nothing has run, the model is told
// of the name and decides. What it asks for after that runs, the same words included.
func TestASearchThatNamesAMemberIsSentBackOnce(t *testing.T) {
	t.Parallel()
	ask := func(replies ...LoopReply) ([]string, *LoopTrace, *loopLLM) {
		t.Helper()
		llm, rec := &loopLLM{replies: replies}, &recorder{}
		req := loopRequest("저 말 진짜야?", ToolModeLoop)
		req.Members = []string{"민수", "sam"}
		for i, x := range req.Tools.Enabled {
			if x.ID == webSearchTool {
				req.Tools.Enabled[i].Params = append(x.Params, ToolParam{Name: "queries", Type: "array"})
			}
		}
		out, err := (&Runtime{LLM: llm, Tools: rec.run}).Answer(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		return rec.tools(), out.ToolLoop, llm
	}
	search := func(ids ...string) LoopReply {
		var r LoopReply
		for i, args := range ids {
			r.Calls = append(r.Calls, call(string(rune('a'+i)), "search__web", args))
		}
		return r
	}
	named, plain := `{"query":"민수 어제 울었음"}`, `{"query":"KTX 요금 인상"}`

	// about the friend: it stops there, and nothing went out
	ran, tr, llm := ask(search(named))
	if len(ran) != 0 || tr.Steps[0].State != "refused" || tr.Steps[0].Reason != "names_member" || tr.Stop != "answered" {
		t.Fatalf("ran %v, trace %+v", ran, tr)
	}
	if last := llm.loopMsgs[1][len(llm.loopMsgs[1])-1]; last.Role != "tool" || !strings.Contains(last.Content, "민수") {
		t.Fatalf("the model was not told of the name: %+v", last)
	}
	// a public person of that name: the same search again is no repeat, and it is asked about once a turn
	if ran, tr, _ = ask(search(named), search(named), search(`{"query":"sam 새 앨범"}`)); len(ran) != 2 || tr.Refused != 1 {
		t.Fatalf("ran %v, trace %+v", ran, tr)
	}
	// every search of that round with a name in it, in any case and among the other queries; the one without runs
	if ran, tr, _ = ask(search(named, plain, `{"query":"new album","queries":["SAM album"]}`)); len(ran) != 1 || tr.Refused != 2 {
		t.Fatalf("ran %v, trace %+v", ran, tr)
	}
	// in the last round there is nobody left to ask
	if ran, tr, _ = ask(search(plain), search(`{"query":"KTX 운임"}`), search(named)); len(ran) != 3 || tr.Refused != 0 {
		t.Fatalf("ran %v, trace %+v", ran, tr)
	}
}

// What a friend said of themselves has their name only as the speaker's; and a name inside another word is not it.
func TestTheNameOfWhoJustSpokeIsAskedAboutToo(t *testing.T) {
	t.Parallel()
	history := []Turn{{Role: "user", Speaker: "지우", Content: "안녕"}, {Role: "user", Speaker: "Sam", Content: "hi"}, {Role: "user", Speaker: "준호", Content: "나 어제 울었어"},
		{Role: "assistant", Content: "왜"}, {Role: "user", Speaker: "영희", Content: "에이"}}
	for query, asked := range map[string]bool{"준호 어제 울었음": true, "준호가 울었다": true, "SAM crying": true, "samsung phone": false, "지우 근황": false, "눈물 나는 영화": false} {
		llm := &loopLLM{replies: []LoopReply{{Calls: []LoopCall{call("a", "search__web", `{"query":"`+query+`"}`)}}}}
		req := loopRequest("저 말 진짜야?", ToolModeLoop)
		req.History = history
		out, err := (&Runtime{LLM: llm, Tools: (&recorder{}).run}).Answer(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		if got := out.ToolLoop.Steps[0].Reason == "names_member"; got != asked {
			t.Errorf("%q: asked %v, want %v", query, got, asked)
		}
	}
}
