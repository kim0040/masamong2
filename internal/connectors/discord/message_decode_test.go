package discord

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/gorilla/websocket"

	"masamong/internal/config"
	"masamong/internal/testutil"
)

// gatewaySocket is a local websocket that speaks just enough of Discord's gateway for a real DiscordGo
// session: it says hello, reads the session's identify, then sends the events as Discord does.
func gatewaySocket(t *testing.T, events ...string) string {
	t.Helper()
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		if c.WriteMessage(websocket.TextMessage, []byte(`{"op":10,"d":{"heartbeat_interval":45000}}`)) != nil {
			return
		}
		if _, _, err := c.ReadMessage(); err != nil {
			return
		}
		for _, e := range events {
			if c.WriteMessage(websocket.TextMessage, []byte(e)) != nil {
				return
			}
		}
		for { // until the session closes
			if _, _, err := c.ReadMessage(); err != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

func dispatchEvent(seq int, kind, data string) string {
	return fmt.Sprintf(`{"op":0,"s":%d,"t":%q,"d":%s}`, seq, kind, data)
}

// openOnSocket opens g's real session on a local gateway socket that sends events. RESUMED is the first
// packet, so nothing a new session starts (READY) runs in the test.
func openOnSocket(t *testing.T, g *Gateway, fake *fakeDiscord, events ...string) {
	t.Helper()
	first := []string{dispatchEvent(1, "RESUMED", `{}`)}
	fake.setResponse("/gateway", http.StatusOK, `{"url":"`+gatewaySocket(t, append(first, events...)...)+`"}`)
	g.sess.ShouldReconnectOnError = false
	if err := g.sess.Open(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = g.sess.Close() })
}

// syncBuffer is a log sink several goroutines write to.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// unreadComponents are the shapes a message can carry a component DiscordGo does not know in: on the
// message itself, inside a container, on the message it replies to, and on a message it forwards.
func unreadComponents() []struct{ name, fields, want string } {
	card := func(content string) string {
		return `"id":"100100000000000900","channel_id":"room","timestamp":"2026-12-01T00:00:00Z","type":0,"content":"` + content +
			`","author":{"id":"100100000000000009","username":"cards","bot":true},"components":[{"type":18,"id":1,"label":"x","component":{"type":4,"custom_id":"a","style":1}}]`
	}
	return []struct{ name, fields, want string }{
		{"on the message", `"content":"line one","components":[{"type":18,"id":1,"label":"x"}]`, "line one"},
		{"another type", `"content":"line two","components":[{"type":20,"id":1,"options":[{"label":"x","value":"y"}]}]`, "line two"},
		{"inside a container", `"content":"line three","components":[{"type":17,"id":1,"components":[{"type":10,"id":2,"content":"known"},{"type":20,"id":3}]}]`, "line three"},
		{"on the message it replies to", `"content":"line four","type":19,"message_reference":{"message_id":"100100000000000900","channel_id":"room"},"referenced_message":{` + card("the card") + `}`, "line four"},
		{"on a forwarded message", `"content":"","message_reference":{"type":1,"message_id":"100100000000000900","channel_id":"room"},"message_snapshots":[{"message":{` + card("the forwarded card") + `}}]`, forwardMark + "the forwarded card"},
	}
}

func rawMessage(id, fields string) string {
	return `{"id":"` + id + `","channel_id":"room","guild_id":"g1","timestamp":"2026-12-02T00:00:00Z","type":0,` +
		`"author":{"id":"100100000000000001","username":"member"},"member":{"nick":"Member One"},"attachments":[],"mentions":[],"mention_roles":[],` + fields + `}`
}

// DiscordGo gives up on a whole message when it carries a component of a type it does not know, and hands
// the handlers an empty one: what the person said was lost. The bot does not read other messages'
// components, so it reads the message without them, once per message. The log names the type once and holds
// nothing of the message.
func TestMessagesWithUnknownComponentsAreRead(t *testing.T) {
	g, fake := privateCardGateway(t)
	var logs syncBuffer
	g.log = slog.New(slog.NewTextHandler(&logs, nil))
	raw, err := config.Marshal(g.svc.Doc())
	if err != nil {
		t.Fatal(err)
	}
	doc, err := config.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	doc.Memory.Capture = true
	doc.Guilds = map[string]config.GuildSettings{"g1": {Channels: map[string]config.ChannelPolicy{"room": {Respond: "command", Capture: true}}}}
	applyDoc(t, g, doc)
	g.svc.NoteThread("g1", "elsewhere", "room", false)
	g.registerHandlers(g.sess)

	shapes := unreadComponents()
	var events []string
	id := func(i int) string { return "10010000000000100" + strconv.Itoa(i) }
	for i, s := range shapes {
		events = append(events, dispatchEvent(10+i, "MESSAGE_CREATE", rawMessage(id(i), s.fields)))
	}
	// Discord replays an event after a resume: the second delivery is not a second message
	events = append(events, dispatchEvent(20, "MESSAGE_CREATE", rawMessage(id(0), shapes[0].fields)))
	// a message DiscordGo reads itself takes the usual path
	events = append(events, dispatchEvent(21, "MESSAGE_CREATE", rawMessage(id(9), `"content":"an ordinary line"`)))
	openOnSocket(t, g, fake, events...)

	stored := func(id string) (n int, text, author string) {
		t.Helper()
		if err := g.svc.Store.Reader().QueryRow(`SELECT COUNT(*), COALESCE(MAX(content),''), COALESCE(MAX(actor_label),'')
			FROM memory_observations WHERE native_message_id=?`, id).Scan(&n, &text, &author); err != nil {
			t.Fatal(err)
		}
		return n, text, author
	}
	testutil.WaitFor(t, 10*time.Second, "the ordinary message", func() bool { n, _, _ := stored(id(9)); return n == 1 })
	for i, s := range shapes {
		testutil.WaitFor(t, 5*time.Second, "the message with an unknown component "+s.name, func() bool { n, _, _ := stored(id(i)); return n > 0 })
		if n, text, author := stored(id(i)); n != 1 || text != s.want || author != "Member One" {
			t.Errorf("%s: stored %d times as %q by %q, want once as %q", s.name, n, text, author, s.want)
		}
	}
	out := logs.String()
	for _, typ := range []string{"18", "20"} {
		if n := strings.Count(out, "component_type="+typ); n != 1 {
			t.Errorf("component type %s is named %d times in the log, want once:\n%s", typ, n, out)
		}
	}
	if n := strings.Count(out, "component_type="); n != 2 {
		t.Errorf("%d component types are named, want the two unknown ones:\n%s", n, out)
	}
	for _, private := range []string{"line one", "line four", "the card", "Member One", id(0), "100100000000000001"} {
		if strings.Contains(out, private) {
			t.Errorf("the log holds %q of a message:\n%s", private, out)
		}
	}
}

// An edit of such a message is a change like any other: it is applied, and Wait joins it from the moment
// DiscordGo handed it over.
func TestEditWithUnknownComponentsIsAppliedAndCounted(t *testing.T) {
	g, fake := privateCardGateway(t)
	applying, release := make(chan messageReconciliation, 4), make(chan struct{})
	g.messageEventApply = func(e messageReconciliation) error {
		applying <- e
		<-release
		return nil
	}
	g.registerHandlers(g.sess)
	counted := make(chan int, 1)
	g.sess.AddHandler(func(_ *discordgo.Session, e *discordgo.Event) { // after the gateway's own, on the event loop
		if e.Type == "MESSAGE_UPDATE" {
			g.changes.mu.Lock()
			defer g.changes.mu.Unlock()
			counted <- g.changes.n
		}
	})
	openOnSocket(t, g, fake, dispatchEvent(5, "MESSAGE_UPDATE",
		rawMessage("100100000000001000", `"content":"the new words","edited_timestamp":"2026-12-02T00:01:00Z","components":[{"type":20,"id":1}]`)))
	select {
	case n := <-counted:
		if n == 0 {
			t.Error("the edit was not counted when DiscordGo had handed it over")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the edit never arrived")
	}
	select {
	case e := <-applying:
		if e.Operation != "edit" || e.Content != "the new words" || len(e.MessageIDs) != 1 || e.MessageIDs[0] != "100100000000001000" || e.ChannelID != "room" || e.GuildID != "g1" {
			t.Errorf("applied %+v", e)
		}
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("the edit was never applied")
	}
	if g.Wait(200 * time.Millisecond) {
		t.Error("Wait reported everything finished while the edit was being applied")
	}
	close(release)
	if !g.Wait(10 * time.Second) {
		t.Fatal("Wait did not finish after the edit was applied")
	}
	if len(applying) != 0 {
		t.Fatalf("the edit was applied %d times more", len(applying))
	}
}

// historyPage is a channel's history endpoint: it answers one page and keeps the query it was asked with.
type historyPage struct {
	mu    sync.Mutex
	body  string
	query string
}

func (h *historyPage) RoundTrip(req *http.Request) (*http.Response, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.query = req.URL.Query().Encode()
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(h.body)), Request: req}, nil
}

// One message the library cannot decode used to fail the page it is on, and with it the channel's whole
// catch-up. Each message of a page is read on its own: 99 others stay, the odd one is read without its
// components, and one that cannot be read at all keeps its place, so a full page still counts as full.
func TestHistoryReadsAPageWithAnUndecodableMessage(t *testing.T) {
	for _, tc := range []struct {
		name, odd string
		want      string // the odd message's text; "" = it could not be read
	}{
		{"unknown component", rawMessage("100100000000005050", `"content":"the odd one","components":[{"type":18,"id":1}]`), "the odd one"},
		{"nothing readable but the ID", `{"id":"100100000000005050","content":{"not":"a string"},"author":7}`, ""},
		{"not even an ID", `{"content":["?"]}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, _ := gatewayWithFakeDiscord(t)
			var logs syncBuffer
			g.log = slog.New(slog.NewTextHandler(&logs, nil))
			page := &historyPage{}
			var list []string
			for i := 99; i >= 0; i-- { // newest first, as Discord sends them
				id := strconv.Itoa(100100000000005000 + i)
				if i == 50 {
					list = append(list, tc.odd)
					continue
				}
				list = append(list, rawMessage(id, `"content":"line `+strconv.Itoa(i)+`"`))
			}
			page.body = "[" + strings.Join(list, ",") + "]"
			if !json.Valid([]byte(page.body)) {
				t.Fatal("the fixture is not JSON")
			}
			g.sess.Client = &http.Client{Transport: page}
			got, err := g.History(context.Background(), "room", "100100000000004999", 100)
			if err != nil {
				t.Fatalf("one message failed the whole page: %v", err)
			}
			if page.query != "after=100100000000004999&limit=100" {
				t.Fatalf("asked for %q", page.query)
			}
			if len(got) != 100 {
				t.Fatalf("%d messages, want the full page", len(got))
			}
			read := 0
			for _, m := range got {
				if m.ID == "100100000000005050" || m.ID == "" {
					if m.Content != tc.want || m.Unreadable != (tc.want == "") {
						t.Errorf("the odd message came back as %+v, want the text %q", m, tc.want)
					}
					continue
				}
				if !strings.HasPrefix(m.Content, "line ") || m.AuthorName != "Member One" || m.AuthorID != "100100000000000001" || m.At.IsZero() {
					t.Errorf("a readable message came back as %+v", m)
				}
				read++
			}
			if read != 99 {
				t.Errorf("%d of the other 99 messages were read", read)
			}
			if out := logs.String(); !strings.Contains(out, "level=WARN") || strings.Contains(out, "the odd one") || strings.Contains(out, "100100000000005050") {
				t.Errorf("the log must say so once without the message:\n%s", out)
			}
		})
	}
}

// A message edited before it is read back is stored only when it says which edit it has the words of.
func TestHistorySaysWhenAMessageWasEdited(t *testing.T) {
	g, _ := gatewayWithFakeDiscord(t)
	page := &historyPage{body: "[" + rawMessage("100100000000006002", `"content":"the new words","edited_timestamp":"2026-12-02T00:01:00.123000+00:00"`) + "," +
		rawMessage("100100000000006001", `"content":"never edited","edited_timestamp":null`) + "]"}
	g.sess.Client = &http.Client{Transport: page}
	got, err := g.History(context.Background(), "room", "1", 100)
	if err != nil || len(got) != 2 {
		t.Fatalf("%d messages, err=%v", len(got), err)
	}
	if want := time.Date(2026, 12, 2, 0, 1, 0, 123e6, time.UTC); !got[0].EditedAt.Equal(want) || !got[1].EditedAt.IsZero() {
		t.Fatalf("edited at %v and %v, want %v and never", got[0].EditedAt, got[1].EditedAt, want)
	}
}

// A sticker and a forwarded message have no text of their own: a catch-up reads them as live capture does.
func TestHistoryReadsAMessageAsLiveCaptureDoes(t *testing.T) {
	g, _ := gatewayWithFakeDiscord(t)
	page := &historyPage{body: "[" + rawMessage("100100000000006002", `"content":"","sticker_items":[{"id":"1","name":"wave"}]`) + "," +
		rawMessage("100100000000006001", `"content":"","message_reference":{"type":1},"message_snapshots":[{"message":{"content":"passed on"}}]`) + "]"}
	g.sess.Client = &http.Client{Transport: page}
	got, err := g.History(context.Background(), "room", "1", 100)
	if err != nil || len(got) != 2 {
		t.Fatalf("%d messages, err=%v", len(got), err)
	}
	if got[0].Content != "[sticker: wave]" || got[1].Content != forwardMark+"passed on" {
		t.Fatalf("read as %q and %q", got[0].Content, got[1].Content)
	}
}
