package application_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"masamong/internal/application"
	"masamong/internal/vision"
)

// pictureRoom is a room where the answer model takes no pictures, so each one is described once, for the turn
// it came with. see puts a message into the room's live window as the connector does; ask is a call the bot answers.
type pictureRoom struct {
	svc   *application.Service
	hosts *visionHosts
}

func newPictureRoom(t *testing.T) *pictureRoom {
	t.Helper()
	svc, h := visionSvc(t)
	h.blind.Store(true)
	return &pictureRoom{svc: svc, hosts: h}
}

func (r *pictureRoom) see(id, author, text, replyTo string) {
	m := application.ObservedMessage{GuildID: "g", ChannelID: "c", MessageID: id, AuthorID: author, AuthorName: author, Content: text,
		At: time.Now(), FromBot: author == "bot", ReplyTo: replyTo} // the real time, as the stored answers have: their order counts
	if author == "chris" {
		m.Mentions = []string{"bot"}
	}
	r.svc.Observe(m)
}

func (r *pictureRoom) ask(t *testing.T, id, who, text string, pictures []vision.Ref, fragments ...string) string {
	t.Helper()
	res, err := r.svc.ChatTurn(context.Background(), application.ChatInput{GuildID: "g", ChannelID: "c", MessageID: id, Message: text,
		Speaker: who, SpeakerID: who, Images: pictures, Fragments: fragments})
	if err != nil {
		t.Fatal(err)
	}
	return res.TurnID
}

func (r *pictureRoom) lastAnswerPrompt(t *testing.T) string {
	t.Helper()
	all := r.hosts.bodies(false)
	if len(all) == 0 {
		t.Fatal("the answer model was not asked")
	}
	return all[len(all)-1]
}

// Someone asks about a picture and then says that the answer is wrong. The room's live line of the first message
// holds only its words, so what was in the picture has to come from the stored request.
func TestAFollowUpStillKnowsWhatThePictureShowed(t *testing.T) {
	t.Parallel()
	r := newPictureRoom(t)
	url, hits := picture(t)
	r.see("m1", "chris", "이거 뭐야?", "")
	r.ask(t, "m1", "chris", "이거 뭐야?", []vision.Ref{{URL: url, ContentType: "image/png", MessageID: "m1"}})
	r.see("b1", "bot", "고양이가 소파에서 자고 있네!", "m1")
	fetched := hits.Load()
	r.see("m2", "chris", "그거 아닌데?", "")
	r.ask(t, "m2", "chris", "그거 아닌데?", nil)
	prompt := r.lastAnswerPrompt(t)
	if n := strings.Count(prompt, catDescription); n != 1 {
		t.Fatalf("the follow-up holds the picture's description %d times:\n%s", n, prompt)
	}
	if n := strings.Count(prompt, "이거 뭐야?"); n != 1 {
		t.Fatalf("the first message is shown %d times:\n%s", n, prompt)
	}
	if hits.Load() != fetched {
		t.Fatal("the picture was fetched again")
	}
	// the planner reads the same conversation
	plans := r.hosts.bodies(true)
	if !strings.Contains(plans[len(plans)-1], catDescription) {
		t.Fatal("the planner of the follow-up does not know what the picture showed")
	}
}

// The pieces of a burst are lines of their own; only the message the turn answered carries the description.
func TestThePicturesDescriptionDoesNotRepeatABurst(t *testing.T) {
	t.Parallel()
	r := newPictureRoom(t)
	url, _ := picture(t)
	r.see("m0", "chris", "이것 좀 봐", "")
	r.see("m1", "chris", "뭐 같아?", "")
	r.ask(t, "m1", "chris", "이것 좀 봐\n뭐 같아?", []vision.Ref{{URL: url, ContentType: "image/png", MessageID: "m0"}}, "m0")
	r.see("b1", "bot", "고양이가 소파에서 자고 있네!", "m1")
	r.see("m2", "chris", "그거 아닌데?", "")
	r.ask(t, "m2", "chris", "그거 아닌데?", nil)
	prompt := r.lastAnswerPrompt(t)
	for _, want := range []string{"이것 좀 봐", "뭐 같아?", catDescription} {
		if n := strings.Count(prompt, want); n != 1 {
			t.Fatalf("%q is shown %d times:\n%s", want, n, prompt)
		}
	}
}

// An answer built on the description is built on the message the picture came from: deleting that message takes
// the answer along, and the next one knows nothing of the picture.
func TestTheDescriptionFollowsItsPicturesDeletion(t *testing.T) {
	t.Parallel()
	r := newPictureRoom(t)
	url, _ := picture(t)
	r.see("p", "dana", "내 고양이", "")
	r.see("m1", "chris", "이거 뭐야?", "p")
	r.ask(t, "m1", "chris", "이거 뭐야?", []vision.Ref{{URL: url, ContentType: "image/png", MessageID: "p", AuthorID: "dana"}})
	r.see("b1", "bot", "고양이가 소파에서 자고 있네!", "m1")
	r.see("m2", "chris", "그거 아닌데?", "")
	second := r.ask(t, "m2", "chris", "그거 아닌데?", nil)
	if !strings.Contains(r.lastAnswerPrompt(t), catDescription) {
		t.Fatal("the follow-up does not hold the description: this proves nothing")
	}
	changeSource(t, r.svc, "delete", "p", "dana")
	if answerKept(t, r.svc, second) {
		t.Fatal("an answer that read the description stayed after its picture was deleted")
	}
	r.see("m3", "chris", "그럼 뭔데?", "")
	r.ask(t, "m3", "chris", "그럼 뭔데?", nil)
	if strings.Contains(r.lastAnswerPrompt(t), catDescription) {
		t.Fatal("the description outlived its picture")
	}
}

// An edited message is what its author wrote last: the description made for the words before is not put beside them.
func TestAnEditedMessageLosesThePicturesDescription(t *testing.T) {
	t.Parallel()
	r := newPictureRoom(t)
	url, _ := picture(t)
	r.see("m1", "chris", "이거 뭐야?", "")
	r.ask(t, "m1", "chris", "이거 뭐야?", []vision.Ref{{URL: url, ContentType: "image/png", MessageID: "m1"}})
	r.see("b1", "bot", "고양이가 소파에서 자고 있네!", "m1")
	changeSource(t, r.svc, "edit", "m1", "chris")
	r.see("m2", "chris", "그거 아닌데?", "")
	r.ask(t, "m2", "chris", "그거 아닌데?", nil)
	if strings.Contains(r.lastAnswerPrompt(t), catDescription) {
		t.Fatalf("the description stands beside edited words:\n%s", r.lastAnswerPrompt(t))
	}
}
