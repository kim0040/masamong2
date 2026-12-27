package chat

import (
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
