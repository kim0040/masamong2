package chat

import (
	"strings"
	"testing"
)

// The first part of an answer is found as soon as something of the next paragraph is there, and never before.
func TestFirstPart(t *testing.T) {
	t.Parallel()
	loop := strings.Repeat("같은 말을 자꾸 되풀이하는 모델은 끝까지 이 문장을 다시 쓴다. ", 20)
	for name, c := range map[string]struct {
		text    string
		part    string
		settled bool
	}{
		"nothing yet":                         {"", "", false},
		"in the middle of the first":          {"내일은 비 안 와", "", false},
		"the first is finished":               {"내일은 비 안 와.\n\n", "", false},
		"only space of the next":              {"내일은 비 안 와.\n\n  \n", "", false},
		"something of the next":               {"내일은 비 안 와.\n\n기", "내일은 비 안 와.", true},
		"one paragraph of several lines":      {"ㅋㅋㅋ 그거 나도 봤어\n내일 같이 갈래?\n응?", "", false},
		"several lines, then more":            {"ㅋㅋㅋ 그거 나도 봤어\n내일 같이 갈래?\n\n아니면 모레", "ㅋㅋㅋ 그거 나도 봤어\n내일 같이 갈래?", true},
		"japanese without spaces":             {"明日は雨が降りません。\n\n気象庁によると", "明日は雨が降りません。", true},
		"chinese":                             {"明天不下雨。\n\n不过", "明天不下雨。", true},
		"spanish":                             {"¡Claro! Mañana no llueve.\n\nAunque", "¡Claro! Mañana no llueve.", true},
		"an emoji line":                       {"🎉🎉\n\n축하해!", "🎉🎉", true},
		"line ends of windows":                {"Not tomorrow.\r\nSunday maybe.\r\n\r\nThe", "Not tomorrow.\r\nSunday maybe.", true},
		"a blank line with spaces in it":      {"하나 \n \t　\n둘", "하나", true},
		"many blank lines":                    {"하나\n\n\n\n둘", "하나", true},
		"a list right away":                   {"- 우유\n- 빵\n\n이 두 개야.\n\n끝", "", true},
		"a list after a sentence":             {"살 거 적어 줄게\n- 우유\n- 빵\n\n이 두 개야.\n\n끝", "", true},
		"a list in the next":                  {"두 개면 돼.\n\n- 우유\n- 빵", "두 개면 돼.", true},
		"numbers":                             {"1. 우유\n\n2. 빵\n\n3. 물", "", true},
		"a quote that begins with its mark":   {">>> \n옛말에 이런 게 있어.\n\n가는 말이 고와야\n\n오는", "", true},
		"a year is no number of a list":       {"2026년이야.\n\n맞지?", "2026년이야.", true},
		"a heading":                           {"## 내일 날씨\n\n비 안 와.\n\n끝", "", true},
		"a quote":                             {"> 비가 온다\n\n라고 했어.\n\n끝", "", true},
		"a table":                             {"| 날 | 비 |\n|---|---|\n\n그렇대.\n\n끝", "", true},
		"code":                                {"```go\nx := 1\n\ny := 2\n```\n\n끝", "", true},
		"code after a sentence":               {"이렇게 해\n```go\nx := 1\n\ny := 2\n```\n\n끝", "", true},
		"code in the next":                    {"이렇게 하면 돼.\n\n```go\nx", "이렇게 하면 돼.", true},
		"it introduces the next":              {"이유는 두 가지야:\n\n비가", "", false},
		"it goes out with what it introduces": {"이유는 두 가지야:\n\n비가 오고 바람이 불어.\n\n그래서", "이유는 두 가지야:\n\n비가 오고 바람이 불어.", true},
		"a wide colon":                        {"理由は二つ：\n\n雨と風です。\n\nだから", "理由は二つ：\n\n雨と風です。", true},
		"a colon in bold":                     {"**준비물:**\n\n물이면 돼.\n\n그리고", "**준비물:**\n\n물이면 돼.", true},
		"it introduces a list":                {"살 거야:\n\n- 우유\n- 빵\n\n끝", "", true},
		"both introduce something":            {"자:\n\n하나씩:\n\n우유\n\n빵", "", true},
		"a colon inside":                      {"지금 12:30이야.\n\n가자", "지금 12:30이야.", true},
		"a title in bold":                     {"**서울 날씨**\n\n맑고 낮 12도야.", "", false},
		"a title goes out with its text":      {"**서울 날씨**\n\n맑고 낮 12도야.\n\n바람은", "**서울 날씨**\n\n맑고 낮 12도야.", true},
		"a title with an emoji":               {"🌤️ **서울 날씨**\n\n맑고 낮 12도야.\n\n바람은", "🌤️ **서울 날씨**\n\n맑고 낮 12도야.", true},
		"an underlined title":                 {"__**Weather**__\n\nSunny.\n\nWind", "__**Weather**__\n\nSunny.", true},
		"a title at the end":                  {"정리해 줄게\n**서울 날씨**\n\n맑아.\n\n바람은", "정리해 줄게\n**서울 날씨**\n\n맑아.", true},
		"a title over a list":                 {"**살 거**\n\n- 우유\n- 빵\n\n끝", "", true},
		"a title under a title":               {"**날씨**\n\n**서울**\n\n맑아.", "", true},
		"a title and its text":                {"**서울 날씨**\n맑고 낮 12도야.\n\n바람은", "**서울 날씨**\n맑고 낮 12도야.", true},
		"a sentence in bold is no title":      {"**내일은 비 안 와!**\n\n기", "**내일은 비 안 와!**", true},
		"nor is one with bold at both ends":   {"**서울**은 비, 부산은 **맑음**\n\n기", "**서울**은 비, 부산은 **맑음**", true},
		"a quote of all that follows":         {">>> 비가 온다\n\n그친다\n\n끝", "", true},
		"such a quote after a sentence":       {"이렇게 말했어\n>>> 비가 온다\n\n그친다\n\n끝", "", true},
		"such a quote in the next":            {"이렇게 말했어.\n\n>>> 비가", "이렇게 말했어.", true},
		"as long as one message":              {strings.Repeat("가", 1900) + "\n\n나", strings.Repeat("가", 1900), true},
		"longer than one message":             {strings.Repeat("가", 1901) + "\n\n나", "", true},
		"longer, and still going on":          {strings.Repeat("가", 1901), "", true},
		"two that are short enough":           {"이유는:\n\n" + strings.Repeat("가", 594) + "\n\n나", "이유는:\n\n" + strings.Repeat("가", 594), true},
		"two that are too long":               {"이유는:\n\n" + strings.Repeat("가", 595) + "\n\n나", "", true},
		"it repeats itself":                   {loop + "\n\n끝", "", true},
		"it may not be shown":                 {"SECRET 이야.\n\n끝\n\n", "", false},
		"neither may the two":                 {"SECRET 이야.\n\n끝\n\n끝", "", true},
	} {
		part, settled := firstPart(c.text, func(s string) bool { return !strings.Contains(s, "SECRET") })
		if part != c.part || settled != c.settled {
			t.Errorf("%s: %.60q (settled %v), want %.60q (%v)", name, part, settled, c.part, c.settled)
		}
	}
	if part, _ := firstPart("SECRET 이야.\n\n끝", nil); part != "SECRET 이야." {
		t.Errorf("without a check every text may be shown: %q", part)
	}
}

// However the text is cut into pieces, the same first part goes out, once, before the end of the answer, and with the
// rest it is the answer.
func TestTheFirstPartGoesOutOnceHoweverTheTextComes(t *testing.T) {
	t.Parallel()
	for _, whole := range []string{
		"\n\n 내일은 비 안 와 🎉\n우산은 두고 가.\n\n기상청이 그러는데 낮에는 맑대.\n\n끝!\n",
		"理由は二つ：\r\n\r\n雨と風です。\r\n\r\nだから行きません。",
		"그냥 한 문단이야.\n두 줄이고.",
		"- 하나\n- 둘\n\n셋",
	} {
		want := ""
		for size := 1; size <= len(whole); size++ {
			var got []string
			o := &opening{first: &FirstPart{Send: func(r Result) { got = append(got, r.Answer) }}}
			for at := 0; at < len(whole); at += size {
				o.Text(whole[at:min(at+size, len(whole))])
			}
			if size == 1 && len(got) == 1 {
				want = got[0]
			}
			if len(got) > 1 || strings.Join(got, "") != want {
				t.Fatalf("pieces of %d bytes: %q, want %q", size, got, want)
			}
			if o.Void() != (want == "") {
				t.Fatalf("pieces of %d bytes: what was handed over can not be taken back, anything else can", size)
			}
		}
		answer := strings.TrimSpace(whole)
		if rest := AfterFirstPart(answer, want); want != "" && (rest == "" || !strings.HasPrefix(answer, want) || !strings.HasSuffix(answer, rest) ||
			strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(answer, want), rest)) != "") {
			t.Errorf("%q and %q are not %q", want, rest, answer)
		}
	}
}

// Another answer is asked for: the text of the lost one is forgotten.
func TestAVoidAnswerIsForgotten(t *testing.T) {
	t.Parallel()
	var got []string
	o := &opening{first: &FirstPart{Send: func(r Result) { got = append(got, r.Answer) }}, tools: []ToolResult{{Tool: "poll"}}}
	o.Text("잃어버린 답이야.\n")
	if !o.Void() || len(got) != 0 {
		t.Fatalf("nothing was handed over yet: %q", got)
	}
	o.Text("- 목록\n\n둘\n\n셋") // this one has no first part
	if !o.Void() {
		t.Fatal("an answer without a first part can be taken back")
	}
	o.Text("새 답이야.\n\n이어서")
	if len(got) != 1 || got[0] != "새 답이야." || o.Void() {
		t.Fatalf("%q", got)
	}
}

func TestAfterFirstPart(t *testing.T) {
	t.Parallel()
	for name, c := range map[string][3]string{
		"the rest":                          {"하나\n\n둘\n\n셋", "하나", "둘\n\n셋"},
		"cut right after the part":          {"하나", "하나", ""},
		"cut inside the part":               {"하나", "하나\n\n둘", ""},
		"another answer is not swallowed":   {"다른 답", "하나", "다른 답"},
		"only the mark of a cut-off answer": {"하나 (여기까지)", "하나", "(여기까지)"},
	} {
		if rest := AfterFirstPart(c[0], c[1]); rest != c[2] {
			t.Errorf("%s: %q, want %q", name, rest, c[2])
		}
	}
}

func TestListy(t *testing.T) {
	t.Parallel()
	for s, want := range map[string]bool{"- a": true, "* a": true, "• a": true, "> a": true, ">>> a": true, ">>>": true, ">": true, ">>>a": false, "---": false, "": false, "| a |": true, "12. b": true, "3) c": true, "2026년에": false, "# h": true, "그냥": false} {
		if Listy(s) != want {
			t.Errorf("%q", s)
		}
	}
}
