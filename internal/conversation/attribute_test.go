package conversation

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 10, 11, 21, 0, 0, 0, time.UTC)

func at(sec int) time.Time { return t0.Add(time.Duration(sec) * time.Second) }

const bot = "B0"

func ln(id, author string, sec int, text string, opts ...func(*Line)) Line {
	l := Line{ID: id, AuthorID: author, Author: map[string]string{"A": "Alex", "C": "Chris", "D": "Dana", "E": "Eli", bot: "Masamong"}[author], At: at(sec), Text: text, Bot: author == bot}
	for _, o := range opts {
		o(&l)
	}
	return l
}

func reply(id string) func(*Line) { return func(l *Line) { l.ReplyTo = id } }
func mention(ids ...string) func(*Line) {
	return func(l *Line) { l.Mentions = append(l.Mentions, ids...) }
}

func ids(a Attribution) string { return strings.Join(a.Included, ",") }

func TestOwnCountsDistinctRequests(t *testing.T) {
	lines := []Line{
		ln("q0", "A", 0, "zero"), ln("a0", bot, 1, "zero", reply("q0")),
		ln("q1", "A", 10, "one"), ln("a1", bot, 11, "one", reply("q1")),
		ln("q2", "A", 20, "two"), ln("a2", bot, 21, "part", reply("q2")),
		ln("b2", bot, 22, "rest", reply("q2")), ln("q3", "A", 3600, "next"),
	}
	a := Attribute(lines, []string{"q3"}, "A", Options{OwnWindow: time.Hour, OwnExchanges: 2})
	if got := ids(a); got != "q1,a1,q2,a2,b2,q3" {
		t.Fatalf("included %s", got)
	}
}

func TestBlankBotLineDoesNotBringItsRequest(t *testing.T) {
	for _, age := range []int{300, 3600} {
		lines := []Line{
			ln("good", "A", 0, "one"), ln("answer", bot, 1, "answer", reply("good")),
			ln("unrelated", "A", 60, "two"), ln("withdrawn", bot, 61, "", reply("unrelated")),
			ln("next", "A", age, "next", reply("withdrawn")),
		}
		lines[3].Withdrawn = true
		a := Attribute(lines, []string{"next"}, "A", Options{OwnWindow: time.Hour, OwnExchanges: 1, FollowGap: time.Second})
		if got := ids(a); got != "good,answer,next" {
			t.Fatalf("age %d: included %s", age, got)
		}
	}
}

func TestPictureOnlyAnswerBringsItsRequest(t *testing.T) {
	lines := []Line{ln("q", "A", 0, "PICTUREREQUEST"), ln("pic", bot, 10, "", reply("q")),
		ln("now", "B", 60, "RECOLOR", reply("pic"))}
	if got := ids(Attribute(lines, []string{"now"}, "B", Options{})); got != "q,pic,now" {
		t.Fatalf("picture reply includes %q", got)
	}
	lines[1].Withdrawn = true
	if got := ids(Attribute(lines, []string{"now"}, "B", Options{})); got != "now" {
		t.Fatalf("withdrawn picture still links its request: %q", got)
	}
}

// The case the user named: one friend talks to the bot while two others decide which game to play. The
// game lines carry no link to the bot conversation and must stay out, in Korean and in English alike
// (attribution never reads the words).
func TestGameTalkStaysOut(t *testing.T) {
	for _, words := range [][]string{
		{"@마사몽 내일 서울 비 와?", "오늘 롤 할 사람", "ㄴㄴ 발로란트 ㄱ", "내일 오후부터 비 소식 있어", "그럼 우산 챙겨야겠네", "발로 몇 시?"},
		{"@masamong will it rain in Seoul tomorrow?", "anyone up for LoL tonight", "nah valorant", "rain from tomorrow afternoon", "guess I need an umbrella", "valo at what time?"},
	} {
		lines := []Line{
			ln("1", "C", 0, words[0], mention(bot)),
			ln("2", "A", 5, words[1]),
			ln("3", "D", 9, words[2]),
			ln("4", bot, 12, words[3], reply("1")),
			ln("5", "A", 20, words[5]),
			ln("6", "C", 25, words[4], mention(bot)),
		}
		a := Attribute(lines, []string{"6"}, "C", Options{BotID: bot, Names: NamesFrom(lines)})
		if got := ids(a); got != "1,4,6" {
			t.Fatalf("included %s (reasons %v), want 1,4,6", got, a.Reasons)
		}
		if a.Excluded != 3 {
			t.Fatalf("excluded %d", a.Excluded)
		}
		// the game lines remain candidates the classifier may pick when the call points at them
		if !slices.Equal(a.Candidates, []string{"2", "3", "5"}) {
			t.Fatalf("candidates %v", a.Candidates)
		}
	}
}

// Replying to a friend's line while calling the bot brings that line in: it is what the call is about.
// What the call may need of the rest of the room: the last half hour with the bot's answers to other people, the
// newest of a room that writes fast. Nothing of somebody who withdrew, nothing empty.
func TestCandidatesAreTheRoomOfTheLastHalfHour(t *testing.T) {
	lines := []Line{
		ln("old", "A", 0, "long ago"),
		ln("ask", "A", 600, "@masamong are whales fish?", mention(bot)), ln("answer", bot, 605, "no, mammals", reply("ask")),
		ln("gone", "D", 700, "taken back"), ln("blank", "D", 710, ""), ln("talk", "E", 1500, "huh"),
		ln("call", "C", 1900, "@masamong is that right?", mention(bot)),
	}
	lines[3].Withdrawn = true
	a := Attribute(lines, []string{"call"}, "C", Options{BotID: bot})
	if !slices.Equal(a.Included, []string{"call"}) || !slices.Equal(a.Candidates, []string{"ask", "answer", "talk"}) {
		t.Fatalf("included %v, candidates %v", a.Included, a.Candidates)
	}
	var fast []Line
	for i := range 45 {
		fast = append(fast, ln("m"+strconv.Itoa(i), "A", i, "line"))
	}
	fast = append(fast, ln("call", "C", 60, "@masamong hm?", mention(bot)))
	if c := Attribute(fast, []string{"call"}, "C", Options{BotID: bot}).Candidates; len(c) != 30 || c[0] != "m15" || c[29] != "m44" {
		t.Fatalf("%d candidates: %v", len(c), c)
	}
}

func TestAroundAddsTheLinesNextToAPick(t *testing.T) {
	lines := []Line{ln("1", "A", 0, "a"), ln("2", "A", 170, "b"), ln("3", "D", 300, "c"), ln("4", "A", 310, "d"), ln("5", "D", 320, "e"),
		ln("6", "A", 330, "f"), ln("7", "D", 2000, "g"), ln("8", "D", 2010, "h")}
	for _, c := range []struct{ picked, want string }{
		{"4", "2,3,4,5,6"},   // two on either side
		{"3", "2,3,4,5"},     // the first is five minutes before it
		{"6", "4,5,6"},       // the next one came half an hour later
		{"6,4", "2,3,4,5,6"}, // each line once, in the order of the room
		{"8", "7,8"},
		{"9", ""}, {"", ""},
	} {
		if got := strings.Join(Around(lines, strings.Split(c.picked, ",")), ","); got != c.want {
			t.Errorf("around %q: %q, want %q", c.picked, got, c.want)
		}
	}
}

func TestReplyBringsTheTarget(t *testing.T) {
	lines := []Line{
		ln("1", "A", 0, "부산 국밥집 추천 좀"),
		ln("2", "D", 10, "아무거나"),
		ln("3", "C", 30, "@마사몽 여기 어디가 좋아?", reply("1"), mention(bot)),
	}
	a := Attribute(lines, []string{"3"}, "C", Options{BotID: bot})
	if ids(a) != "1,3" || a.Reasons["1"] != "replied_to" {
		t.Fatalf("got %s %v", ids(a), a.Reasons)
	}
}

// Two people ask the bot different things; answering one never mixes in the other's exchange.
func TestTwoCallersStaySeparate(t *testing.T) {
	lines := []Line{
		ln("1", "C", 0, "@bot what's the weather", mention(bot)),
		ln("2", "D", 3, "@bot recommend a game", mention(bot)),
		ln("3", bot, 6, "sunny, 21°", reply("1")),
		ln("4", bot, 8, "try Hades", reply("2")),
		ln("5", "D", 20, "@bot something co-op?", mention(bot)),
	}
	a := Attribute(lines, []string{"5"}, "D", Options{BotID: bot})
	if ids(a) != "2,4,5" {
		t.Fatalf("got %s %v", ids(a), a.Reasons)
	}
}

// One person's burst before the call joins it; a friend's line in between breaks the burst.
func TestBurst(t *testing.T) {
	lines := []Line{
		ln("1", "C", 0, "내일 부산 가는데"),
		ln("2", "C", 6, "@마사몽 비 와?", mention(bot)),
	}
	if a := Attribute(lines, []string{"2"}, "C", Options{BotID: bot}); ids(a) != "1,2" {
		t.Fatalf("burst: %s", ids(a))
	}
	lines = []Line{
		ln("1", "C", 0, "내일 부산 가는데"),
		ln("x", "A", 3, "ㅋㅋ"),
		ln("2", "C", 6, "@마사몽 비 와?", mention(bot)),
	}
	if a := Attribute(lines, []string{"2"}, "C", Options{BotID: bot}); ids(a) != "2" {
		t.Fatalf("broken burst: %s", ids(a))
	}
}

// After the bot answers, the caller's untagged follow-up belongs to the exchange; turning to a friend by
// name or by reply does not.
func TestFollowAndTurningAway(t *testing.T) {
	lines := []Line{
		ln("1", "C", 0, "@bot is the new Zelda out?", mention(bot)),
		ln("2", bot, 5, "yes, since May", reply("1")),
		ln("3", "C", 30, "nice, how long is it"),
		ln("4", "C", 50, "Alex you should get it"),
		ln("5", "A", 55, "maybe"),
		ln("6", "C", 70, "@bot price?", mention(bot)),
	}
	opt := Options{BotID: bot}
	opt.Names = NamesFrom(lines)
	a := Attribute(lines, []string{"6"}, "C", opt)
	if ids(a) != "1,2,3,6" {
		t.Fatalf("got %s %v", ids(a), a.Reasons)
	}
}

// Someone answering the caller (by mention) is part of the caller's conversation.
func TestToCaller(t *testing.T) {
	lines := []Line{
		ln("1", "A", 0, "@Chris it's on sale btw", mention("C")),
		ln("2", "C", 10, "@bot how much is it?", mention(bot)),
	}
	if a := Attribute(lines, []string{"2"}, "C", Options{BotID: bot}); ids(a) != "1,2" || a.Reasons["1"] != "to_caller" {
		t.Fatalf("got %s %v", ids(a), a.Reasons)
	}
}

// Lines older than the window and lines after the call are not looked at.
func TestWindowEdges(t *testing.T) {
	lines := []Line{
		ln("old", "C", -3600, "@bot old question", mention(bot)),
		ln("1", "C", 0, "@bot new question", mention(bot)),
		ln("later", "C", 60, "@bot after", mention(bot)),
	}
	if a := Attribute(lines, []string{"1"}, "C", Options{BotID: bot}); ids(a) != "1" {
		t.Fatalf("got %s", ids(a))
	}
}

func TestCallsName(t *testing.T) {
	cases := []struct {
		text, name string
		want       bool
	}{
		{"민수야 뭐해", "민수", true},
		{"김민수 왔어?", "민수", false},
		{"오늘 민수랑 롤함", "민수", true},
		{"hey sam!", "sam", true},
		{"samsung phone", "sam", false},
		{"ask sam.", "sam", true},
		{"みんすさん来た", "みんす", true},
		{"", "sam", false},
	}
	for _, c := range cases {
		if got := CallsName(c.text, c.name); got != c.want {
			t.Errorf("CallsName(%q,%q)=%v", c.text, c.name, got)
		}
	}
}

func TestSelectAndNumbered(t *testing.T) {
	var lines []Line
	for i := range 20 {
		lines = append(lines, ln(string(rune('a'+i)), "C", i*10, strings.Repeat("x", 100)))
	}
	kept, omitted := Select(lines, 500, 8, nil, nil)
	if len(kept) != 8 || omitted != 12 {
		t.Fatalf("kept %d omitted %d", len(kept), omitted)
	}
	kept, omitted = Select(lines[:3], 500, 8, nil, nil)
	if len(kept) != 3 || omitted != 0 {
		t.Fatalf("small: %d %d", len(kept), omitted)
	}
	text, labels := Numbered([]Line{ln("1", "A", 0, "hi"), ln("2", bot, 400, "yo", reply("1"))}, "Masamong", 50)
	if text != "[m1] Alex: hi\n[m2] (+6m) Masamong ↩m1: yo" || labels["m2"] != "2" {
		t.Fatalf("%q %v", text, labels)
	}
}

// In a transcript that is too long the lines next to a picked one go first, then the oldest of the conversation; what
// the call was found to need stays like its newest lines.
func TestSelectKeepsWhatWasPicked(t *testing.T) {
	long, short := strings.Repeat("x", 500), "short"
	lines := []Line{ln("pick", "A", 0, "whales are fish"), ln("next1", "A", 10, long), ln("next2", "B", 20, long)}
	for i := range 12 {
		lines = append(lines, ln(string(rune('a'+i)), "C", 100+i*10, short))
	}
	next := func(l Line) bool { return strings.HasPrefix(l.ID, "next") }
	names := func(max int) string {
		kept, omitted := Select(lines, max, 8, []string{"pick"}, next)
		if len(kept)+omitted != len(lines) {
			t.Fatalf("%d kept and %d left out of %d", len(kept), omitted, len(lines))
		}
		var ids []string
		for _, l := range kept {
			ids = append(ids, l.ID)
		}
		return strings.Join(ids, " ")
	}
	for max, want := range map[int]string{
		10:   "pick e f g h i j k l",
		160:  "pick d e f g h i j k l",
		700:  "pick next2 a b c d e f g h i j k l",
		5000: "pick next1 next2 a b c d e f g h i j k l",
		0:    "pick next1 next2 a b c d e f g h i j k l", // no limit
	} {
		if got := names(max); got != want {
			t.Errorf("%d characters: %s, want %s", max, got, want)
		}
	}
	var picked []string
	for _, l := range lines {
		picked = append(picked, l.ID)
	}
	if kept, _ := Select(lines, 10, 4, picked, nil); len(kept) != 8 { // the newest four of those picked, and four more
		t.Fatalf("%d lines past the limit", len(kept))
	}
}

// A line marked as said to the bot (its name in a call the bot took, a stored request) counts as one even
// without a mention or a reply: the caller's earlier call comes in, another person's stays their own.
func TestToBotMark(t *testing.T) {
	toBot := func(l *Line) { l.ToBot = true }
	lines := []Line{
		ln("1", "C", 0, "masamong find the paper", toBot),
		ln("2", "A", 5, "masamong what time is it", toBot),
		ln("3", "D", 9, "lunch?"),
		ln("4", "C", 60, "masamong summarize it", toBot),
	}
	a := Attribute(lines, []string{"4"}, "C", Options{BotID: bot, Names: NamesFrom(lines)})
	if got := ids(a); got != "1,4" || a.Reasons["1"] != "to_bot" {
		t.Fatalf("included %s (reasons %v), want 1,4", got, a.Reasons)
	}
	if a.CallerEarlier != 1 || a.Before != 0 || a.After != 0 {
		t.Fatalf("counts: caller earlier %d, before %d, after %d", a.CallerEarlier, a.Before, a.After)
	}
}
