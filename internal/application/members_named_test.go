package application

import (
	"slices"
	"strings"
	"testing"
	"time"

	"masamong/internal/chat"
	"masamong/internal/memory/engine"
)

// The names the tool loop is told: as the message writes them, of people of this room only.
func TestMembersNamed(t *testing.T) {
	t.Parallel()
	s := resolverService(t)
	e, err := s.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	for i, p := range []struct{ id, name string }{{"101", "민수"}, {"101", "김민수"}, {"202", "Sam"}, {"303", "영희"}, {"404", "새봄"}, {"505", "새봄"}, {"606", "지우"}, {"707", "하나"}, {"808", "Bora"}, {"909", "철수"}, {"909", "진호"}} {
		ok, err := e.Capture(engine.LiveMessage{GuildID: "g", ChannelID: "c", AuthorID: p.id, AuthorName: p.name, MessageID: p.id + p.name, At: time.Now().Add(time.Duration(i) * time.Second), Content: "hello"})
		if err != nil || !ok {
			t.Fatalf("seed: %v %v", ok, err)
		}
	}
	d := s.Doc()
	d.Access.BlockedUsers = []string{"606"}
	s.setDoc(d, s.Revision())
	for _, tc := range []struct {
		msg  string
		want []string
	}{
		{"민수 정치성향 뭐임", []string{"민수"}},
		{"김민수는 요즘 뭐해", []string{"김민수"}},
		{"SAM이랑 민수 중에 누가 더 게으름", []string{"sam", "민수"}},
		{"민수 하나 bora sam 중에 누가 제일 게으름", []string{"민수", "하나", "bora", "sam"}}, // more than the cards of a turn
		{"진호 철수 뭐해", []string{"진호", "철수"}},                                   // two names of one person
		{"<@101> 민수 정치성향 뭐임", []string{"민수"}},                                // mentioned and named
		{"갤럭시 S27 울트라", nil},
		{"영희는 어떤 사람이야", nil},    // the caller
		{"새봄이 어디 갔어", nil},      // two people's name
		{"지우 뭐해", nil},          // memory off
		{"<@101> 정치성향 뭐임", nil}, // a mention has no name to send out
		{"나 뭐 좋아해?", nil},
	} {
		for range 20 { // the request made ahead has to be the same one
			if got := s.membersNamed(s.Store, ChatInput{GuildID: "g", ChannelID: "c", Message: tc.msg, SpeakerID: "303"}, nil); !slices.Equal(got, tc.want) {
				t.Fatalf("%q: %q, want %q", tc.msg, got, tc.want)
			}
		}
	}
	// "is that true?" is about a line before it: the last three that people wrote are read too, the message first
	said := []chat.Turn{{Role: "user", Content: "하나 어제 지각함"}, {Role: "user", Content: "bora가 봤대"}, {Role: "assistant", Content: "sam은 몰랐대"},
		{Role: "user", Content: "민수 어제 울었음"}, {Role: "user", Content: "에이 설마"}}
	for msg, want := range map[string][]string{"저 말 진짜야?": {"민수", "bora"}, "진호 말 맞아?": {"진호", "민수", "bora"}, strings.Repeat("길다 ", 400) + "진호": {"민수", "bora"}} {
		if got := s.membersNamed(s.Store, ChatInput{GuildID: "g", ChannelID: "c", Message: msg, SpeakerID: "303"}, said); !slices.Equal(got, want) {
			t.Errorf("%q after talk: %q, want %q", msg, got, want)
		}
	}
	if got := s.membersNamed(s.Store, ChatInput{GuildID: "", ChannelID: "c", Message: "민수 뭐해", SpeakerID: "303"}, nil); got != nil {
		t.Errorf("in a DM: %q", got)
	}
}
