package discord

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/gorilla/websocket"

	"masamong/internal/application"
	"masamong/internal/config"
	"masamong/internal/memory/engine"
	"masamong/internal/testutil"
)

// socketSession is what the local gateway does with one connection. It reads the session's first packet
// (identify or resume), sends the events and holds the connection until drop closes. refuse answers a resume
// the way Discord answers one it no longer can: "invalid session", then the client identifies again. end does
// that to the running session, which goes on with the events of again.
type socketSession struct {
	refuse bool
	hold   chan struct{} // the answer to the first packet waits for it (nil = it does not wait)
	events []string
	drop   chan struct{} // nil = the connection stays
	end    chan struct{}
	again  []string
}

// socketSessions is a local gateway that plays one socketSession per connection, in the order they open.
func socketSessions(t *testing.T, sessions ...socketSession) string {
	t.Helper()
	var mu sync.Mutex
	next := 0
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		mu.Lock()
		if next >= len(sessions) {
			mu.Unlock()
			return
		}
		ses := sessions[next]
		next++
		mu.Unlock()
		if c.WriteMessage(websocket.TextMessage, []byte(`{"op":10,"d":{"heartbeat_interval":45000}}`)) != nil {
			return
		}
		if _, _, err := c.ReadMessage(); err != nil {
			return
		}
		if ses.hold != nil {
			<-ses.hold
		}
		play := func(events []string) bool {
			for _, e := range events {
				if c.WriteMessage(websocket.TextMessage, []byte(e)) != nil {
					return false
				}
			}
			return true
		}
		const invalid = `{"op":9,"d":false}`
		if ses.refuse {
			if !play([]string{invalid}) {
				return
			}
			if _, _, err := c.ReadMessage(); err != nil {
				return
			}
		}
		if !play(ses.events) {
			return
		}
		if ses.end != nil {
			<-ses.end
			if !play(append([]string{invalid}, ses.again...)) {
				return
			}
		}
		if ses.drop != nil {
			go func() { <-ses.drop; _ = c.Close() }()
		}
		for { // until either side closes
			if _, _, err := c.ReadMessage(); err != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

func readyEvent(session string) string {
	return dispatchEvent(1, "READY", `{"v":9,"user":{"id":"100100000000000500","username":"bot"},"session_id":"`+session+`","guilds":[]}`)
}

// channelHistory answers the history of the channel "room" as Discord does (the messages after or before an ID,
// newest first) and hands every other request on.
type channelHistory struct {
	next   http.RoundTripper
	mu     sync.Mutex
	msgs   []string      // raw messages, oldest first
	posted int           // how many of them were posted so far
	from   []string      // the IDs that were read on from
	back   []string      // the IDs that were read back from
	late   chan struct{} // the answer to the next one of these waits for it
}

func (h *channelHistory) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodGet || !strings.HasSuffix(req.URL.Path, "/channels/room/messages") {
		return h.next.RoundTrip(req)
	}
	h.mu.Lock()
	late := make(chan struct{})
	close(late)
	defer func() { h.mu.Unlock(); <-late }()
	var page []string
	if before := req.URL.Query().Get("before"); before != "" {
		h.back = append(h.back, before)
		if h.late != nil {
			late, h.late = h.late, nil
		}
		for _, m := range slices.Backward(h.msgs[:h.posted]) {
			if later(before, rawID(m)) && len(page) < 100 {
				page = append(page, m)
			}
		}
	} else {
		after := req.URL.Query().Get("after")
		h.from = append(h.from, after)
		for _, m := range h.msgs[:h.posted] {
			if later(rawID(m), after) && len(page) < 100 {
				page = append([]string{m}, page...)
			}
		}
	}
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader("[" + strings.Join(page, ",") + "]")), Request: req}, nil
}

func (h *channelHistory) post(n int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.posted = n
}

func (h *channelHistory) asked() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.from...)
}

func rawID(raw string) string {
	var m struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal([]byte(raw), &m)
	return m.ID
}

func later(a, b string) bool {
	x, _ := strconv.ParseUint(a, 10, 64)
	y, _ := strconv.ParseUint(b, 10, 64)
	return x > y
}

// awayRoom is a gateway whose channel "room" captures and holds the first of n messages, one a minute, the last one
// just now. The others are posted when the test says so.
func awayRoom(t *testing.T, n int) (*Gateway, *fakeDiscord, *channelHistory) {
	t.Helper()
	g, fake := privateCardGateway(t)
	doc := testDoc(t, g)
	doc.Memory.Capture = true
	doc.Discord.MessageContent = true
	doc.Guilds = map[string]config.GuildSettings{"g1": {Channels: map[string]config.ChannelPolicy{"room": {Respond: "command", Capture: true}}}}
	applyDoc(t, g, doc)
	history := &channelHistory{next: fake, posted: 1}
	now := time.Now()
	for i := 0; i < n; i++ {
		at := now.Add(-time.Duration(n-1-i) * time.Minute)
		history.msgs = append(history.msgs, `{"id":"`+discordSnowflake(at)+`","channel_id":"room","guild_id":"g1","timestamp":"`+at.UTC().Format(time.RFC3339)+
			`","type":0,"author":{"id":"100100000000000001","username":"member"},"content":"line `+strconv.Itoa(i)+`"}`)
	}
	g.sess.Client = &http.Client{Transport: history}
	g.sess.State.MaxMessageCount = stateMessages
	g.open = g.sess.Open
	g.catchUpWait = 100 * time.Millisecond
	g.svc.SetDiscord(g)
	t.Cleanup(func() { g.Wait(10 * time.Second) }) // a closed session alone would be opened again
	eng, err := g.svc.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	first := now.Add(-time.Duration(n-1) * time.Minute)
	if _, err := eng.Capture(engine.LiveMessage{GuildID: "g1", ChannelID: "room", MessageID: discordSnowflake(first), AuthorID: "100100000000000001",
		AuthorName: "member", Content: "line 0", At: first}); err != nil {
		t.Fatal(err)
	}
	return g, fake, history
}

func testDoc(t *testing.T, g *Gateway) config.Document {
	t.Helper()
	raw, err := config.Marshal(g.svc.Doc())
	if err != nil {
		t.Fatal(err)
	}
	doc, err := config.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func storedLines(t *testing.T, svc *application.Service) int {
	t.Helper()
	var n int
	if err := svc.Store.Reader().QueryRow(`SELECT COUNT(*) FROM memory_observations WHERE room='discord:g1:room' AND deleted_at=''`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// catchUpMarks are the channels whose missed messages are not all read yet.
func catchUpMarks(t *testing.T, svc *application.Service) int {
	t.Helper()
	var n int
	if err := svc.Store.Reader().QueryRow(`SELECT COUNT(*) FROM admin_state, json_each(v) WHERE k='backfill:rooms' AND json_extract(json_each.value,'$.from') IS NOT NULL`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func liveMessage(seq int, raw string) string { return dispatchEvent(seq, "MESSAGE_CREATE", raw) }

// The bot was away for 30 messages. Whatever arrives live once it is back must not hide them: a live message is
// newer than all of them, and the catch-up starts only seconds later.
func TestMissedMessagesAreReadAfterALiveOne(t *testing.T) {
	t.Parallel()
	g, fake, history := awayRoom(t, 32)
	g.registerHandlers(g.sess)
	history.post(32)
	fake.setResponse("/gateway", http.StatusOK, `{"url":"`+socketSessions(t,
		socketSession{events: []string{readyEvent("one"), liveMessage(2, history.msgs[31])}})+`"}`)
	g.startConnect()
	testutil.WaitFor(t, 20*time.Second, "all 32 messages", func() bool { return storedLines(t, g.svc) == 32 })
	testutil.WaitFor(t, 5*time.Second, "the mark to go", func() bool { return catchUpMarks(t, g.svc) == 0 })
}

// The same while the bot runs: the connection breaks, Discord refuses to resume the session, and the new one starts
// with a live message.
func TestMessagesMissedByALostConnectionAreReadAfterALiveOne(t *testing.T) {
	t.Parallel()
	g, fake, history := awayRoom(t, 32)
	g.registerHandlers(g.sess)
	cut := make(chan struct{})
	fake.setResponse("/gateway", http.StatusOK, `{"url":"`+socketSessions(t,
		socketSession{events: []string{readyEvent("one")}, drop: cut},
		socketSession{refuse: true, events: []string{readyEvent("two"), liveMessage(2, history.msgs[31])}})+`"}`)
	g.startConnect()
	testutil.WaitFor(t, 20*time.Second, "the first catch-up", func() bool { return len(history.asked()) == 1 && catchUpMarks(t, g.svc) == 0 })
	history.post(32)
	close(cut)
	testutil.WaitFor(t, 20*time.Second, "all 32 messages", func() bool { return storedLines(t, g.svc) == 32 })
	testutil.WaitFor(t, 5*time.Second, "the mark to go", func() bool { return catchUpMarks(t, g.svc) == 0 })
}

// What is edited or deleted while the connection is lost is not sent again, so it is looked up in the new session. The
// sticker of a message and the words of a forward are stored as text; they do not make it another one.
func TestEditsAndDeletionsMissedByALostConnectionAreApplied(t *testing.T) {
	t.Parallel()
	g, fake, history := awayRoom(t, 8)
	g.registerHandlers(g.sess)
	with := func(i int, fields string) {
		history.msgs[i] = strings.TrimSuffix(history.msgs[i], "}") + "," + fields + "}"
	}
	with(4, `"sticker_items":[{"id":"100100000000000900","name":"Wave","format_type":1}]`)
	history.msgs[5] = strings.Replace(history.msgs[5], `"content":"line 5"`, `"content":""`, 1)
	with(5, `"message_reference":{"type":1,"channel_id":"100100000000000901","message_id":"100100000000000902"},"message_snapshots":[{"message":{"content":"line 5"}}]`)
	events := []string{readyEvent("one")}
	for i, m := range history.msgs[1:] {
		events = append(events, liveMessage(2+i, m))
	}
	cut := make(chan struct{})
	fake.setResponse("/gateway", http.StatusOK, `{"url":"`+socketSessions(t,
		socketSession{events: events, drop: cut},
		socketSession{refuse: true, events: []string{readyEvent("two")}})+`"}`)
	stored := func() (lines []string) {
		rows, err := g.svc.Store.Reader().Query(`SELECT content||CASE WHEN edited_at='' THEN '' ELSE ' (edited)' END FROM memory_observations WHERE deleted_at='' ORDER BY native_message_id`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatal(err)
			}
			lines = append(lines, line)
		}
		return lines
	}
	history.post(1) // the catch-up of the first session is behind the messages that come in live
	g.startConnect()
	readBack := func() int {
		history.mu.Lock()
		defer history.mu.Unlock()
		return len(history.back)
	}
	testutil.WaitFor(t, 20*time.Second, "the live messages", func() bool {
		return len(stored()) == 8 && catchUpMarks(t, g.svc) == 0 && readBack() == 1 // the start is a gap as well
	})

	history.mu.Lock()
	edited := `"edited_timestamp":"` + time.Now().UTC().Format("2006-01-02T15:04:05.000000+00:00") + `"`
	history.msgs[3] = strings.Replace(history.msgs[3], "line 3", "line 3, better", 1)
	for _, i := range []int{3, 4, 5} {
		with(i, edited)
	}
	history.msgs = slices.Delete(history.msgs, 7, 8) // the last message the bot has seen
	history.msgs = slices.Delete(history.msgs, 2, 3)
	history.posted, history.back = len(history.msgs), nil
	history.mu.Unlock()
	close(cut)
	want := []string{"line 0", "line 1", "line 3, better (edited)", "line 4 [sticker: Wave]", "↪ forwarded: line 5", "line 6"}
	testutil.WaitFor(t, 20*time.Second, "the edit and the deletions", func() bool { return slices.Equal(stored(), want) })
	time.Sleep(100 * time.Millisecond)
	if got := stored(); !slices.Equal(got, want) {
		t.Errorf("the room holds %q, want %q", got, want)
	}
	if n := readBack(); n != 1 {
		t.Errorf("the history was read back %d times for one gap", n)
	}
}

// The connection is lost again while the bot still asks for what was edited or deleted in the gap before. The session goes
// on this time, and Discord says nothing about that older gap: the bot asks once more.
func TestAnOlderGapIsComparedAfterAResume(t *testing.T) {
	t.Parallel()
	g, fake, history := awayRoom(t, 4)
	g.registerHandlers(g.sess)
	events := []string{readyEvent("one")}
	for i, m := range history.msgs[1:] {
		events = append(events, liveMessage(2+i, m))
	}
	first, second, late := make(chan struct{}), make(chan struct{}), make(chan struct{})
	fake.setResponse("/gateway", http.StatusOK, `{"url":"`+socketSessions(t,
		socketSession{events: events, drop: first},
		socketSession{refuse: true, events: []string{readyEvent("two")}, drop: second},
		socketSession{events: []string{dispatchEvent(2, "RESUMED", `{}`)}})+`"}`)
	readBack := func() int {
		history.mu.Lock()
		defer history.mu.Unlock()
		return len(history.back)
	}
	g.startConnect()
	testutil.WaitFor(t, 20*time.Second, "the live messages", func() bool { return storedLines(t, g.svc) == 4 && readBack() == 1 })

	history.mu.Lock()
	history.msgs = slices.Delete(history.msgs, 2, 3)
	history.posted, history.back, history.late = len(history.msgs), nil, late
	history.mu.Unlock()
	close(first)
	testutil.WaitFor(t, 20*time.Second, "the question about the gap", func() bool { return readBack() == 1 })
	close(second)
	testutil.WaitFor(t, 20*time.Second, "the second loss", func() bool { _, lost := g.Session(); return !lost.IsZero() })
	close(late)
	testutil.WaitFor(t, 20*time.Second, "the deletion", func() bool { return storedLines(t, g.svc) == 3 })
	if n := readBack(); n != 2 {
		t.Errorf("the history was read back %d times, want once more after the resume", n)
	}
}

// A room's memory is switched on while the connection is away. The session goes on and brings what was posted in between:
// what is from before the switch stays out.
func TestAResumedSessionBringsNothingFromBeforeTheSwitchOn(t *testing.T) {
	t.Parallel()
	g, fake, history := awayRoom(t, 2)
	g.registerHandlers(g.sess)
	capture := func(on bool) {
		doc := testDoc(t, g)
		doc.Guilds["g1"].Channels["room"] = config.ChannelPolicy{Respond: "command", Capture: on}
		applyDoc(t, g, doc)
	}
	cut, on := make(chan struct{}), make(chan struct{})
	at := time.Now().Add(time.Minute) // sure to be after the switch
	later := strings.NewReplacer(rawID(history.msgs[1]), discordSnowflake(at), "line 1", "after the switch").Replace(history.msgs[1])
	fake.setResponse("/gateway", http.StatusOK, `{"url":"`+socketSessions(t,
		socketSession{events: []string{readyEvent("one")}, drop: cut},
		socketSession{hold: on, events: []string{liveMessage(2, history.msgs[1]), liveMessage(3, later), dispatchEvent(4, "RESUMED", `{}`)}})+`"}`)
	capture(false)
	g.startConnect()
	testutil.WaitFor(t, 20*time.Second, "the first session", g.Connected)
	close(cut)
	testutil.WaitFor(t, 20*time.Second, "the loss", func() bool { _, lost := g.Session(); return !lost.IsZero() })
	capture(true)
	close(on)
	testutil.WaitFor(t, 20*time.Second, "the message from after the switch", func() bool { return storedLines(t, g.svc) == 2 })
	time.Sleep(200 * time.Millisecond)
	var got string
	if err := g.svc.Store.Reader().QueryRow(`SELECT group_concat(content,'|') FROM (SELECT content FROM memory_observations ORDER BY native_message_id)`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if want := "line 0|after the switch"; got != want {
		t.Errorf("the room holds %q, want %q", got, want)
	}
}

// Discord can end a session without closing the connection. No lost connection is reported then, and the new session
// starts at once.
func TestMessagesMissedByAnInvalidatedSessionAreReadAfterALiveOne(t *testing.T) {
	t.Parallel()
	g, fake, history := awayRoom(t, 32)
	g.registerHandlers(g.sess)
	end := make(chan struct{})
	fake.setResponse("/gateway", http.StatusOK, `{"url":"`+socketSessions(t,
		socketSession{events: []string{readyEvent("one")}, end: end, again: []string{readyEvent("two"), liveMessage(2, history.msgs[31])}})+`"}`)
	g.startConnect()
	testutil.WaitFor(t, 20*time.Second, "the first catch-up", func() bool { return len(history.asked()) == 1 && catchUpMarks(t, g.svc) == 0 })
	history.post(32)
	close(end)
	testutil.WaitFor(t, 20*time.Second, "all 32 messages", func() bool { return storedLines(t, g.svc) == 32 })
	testutil.WaitFor(t, 5*time.Second, "the mark to go", func() bool { return catchUpMarks(t, g.svc) == 0 })
}

// A message of the new session comes in before the loss is noted. Stored first it would pass for the last one before the
// loss, as its time does here, and nothing would be read back.
func TestALiveMessageWaitsUntilTheLossIsNoted(t *testing.T) {
	t.Parallel()
	g, fake, history := awayRoom(t, 32)
	g.registerHandlers(g.sess)
	end := make(chan struct{})
	fake.setResponse("/gateway", http.StatusOK, `{"url":"`+socketSessions(t,
		socketSession{events: []string{readyEvent("one")}, end: end, again: []string{readyEvent("two"), liveMessage(2, history.msgs[31])}})+`"}`)
	g.startConnect()
	testutil.WaitFor(t, 20*time.Second, "the first catch-up", func() bool { return len(history.asked()) == 1 && catchUpMarks(t, g.svc) == 0 })
	first, _ := g.Session()
	busy := make(chan struct{})
	g.note(func(context.Context) { <-busy }) // the note of the loss comes after this one
	history.post(32)
	close(end)
	testutil.WaitFor(t, 20*time.Second, "the second session", func() bool { since, _ := g.Session(); return since.After(first) })
	time.Sleep(200 * time.Millisecond)
	if n := storedLines(t, g.svc); n != 1 {
		t.Errorf("a live message was stored before the loss was noted: %d lines", n)
	}
	close(busy)
	testutil.WaitFor(t, 20*time.Second, "all 32 messages", func() bool { return storedLines(t, g.svc) == 32 })
}

// A resumed session needs no catch-up: Discord sends what was missed. The marks of the loss go, so the next new
// session reads only what it missed itself.
func TestAResumedSessionTakesItsMarksBack(t *testing.T) {
	t.Parallel()
	g, fake, history := awayRoom(t, 32)
	g.registerHandlers(g.sess)
	cut, cutAgain := make(chan struct{}), make(chan struct{})
	var replay []string
	for i, m := range history.msgs[1:31] {
		replay = append(replay, liveMessage(2+i, m))
	}
	hold := make(chan struct{})
	fake.setResponse("/gateway", http.StatusOK, `{"url":"`+socketSessions(t,
		socketSession{events: []string{readyEvent("one")}, drop: cut},
		socketSession{events: append(replay, dispatchEvent(40, "RESUMED", `{}`)), hold: hold, drop: cutAgain},
		socketSession{refuse: true, events: []string{readyEvent("two")}})+`"}`)
	g.startConnect()
	testutil.WaitFor(t, 20*time.Second, "the first catch-up", func() bool { return len(history.asked()) == 1 && catchUpMarks(t, g.svc) == 0 })
	history.post(31)
	close(cut)
	testutil.WaitFor(t, 20*time.Second, "the mark of the loss", func() bool { return catchUpMarks(t, g.svc) == 1 })
	close(hold)
	testutil.WaitFor(t, 20*time.Second, "the mark to be taken back", func() bool { return catchUpMarks(t, g.svc) == 0 })
	testutil.WaitFor(t, 20*time.Second, "the replayed messages", func() bool { return storedLines(t, g.svc) == 31 })
	if n := len(history.asked()); n != 1 {
		t.Fatalf("a resumed session read the history: %d requests", n)
	}
	history.post(32)
	close(cutAgain)
	testutil.WaitFor(t, 20*time.Second, "the last message", func() bool { return storedLines(t, g.svc) == 32 })
	if from := history.asked()[1]; from != rawID(history.msgs[30]) {
		t.Errorf("the next catch-up read on from %s, want the last message before that loss, %s", from, rawID(history.msgs[30]))
	}
}

// holdWriter keeps the database's writer busy until release is called.
func holdWriter(t *testing.T, svc *application.Service) (release func()) {
	t.Helper()
	held, done, ended := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		_ = svc.Store.WithWriter(func(*sql.Tx) error { close(held); <-done; return nil })
	}()
	<-held
	release = sync.OnceFunc(func() { close(done); <-ended })
	t.Cleanup(release) // before the service closes
	return release
}

func readyBot() *discordgo.Ready {
	return &discordgo.Ready{User: &discordgo.User{ID: "100100000000000500", Username: "bot"}}
}

// disconnected waits until the handlers of n lost connections have run, and returns when the last one was lost.
func disconnected(t *testing.T, g *Gateway, n int64) time.Time {
	t.Helper()
	testutil.WaitFor(t, 10*time.Second, "the gateway to be disconnected", func() bool { return g.health.disconnects.Load() == n })
	_, lost := g.Session()
	return lost
}

// postAfter gives the messages of the room but the first new times, all after at.
func (h *channelHistory) postAfter(at time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := range h.msgs[1:] {
		at = at.Add(10 * time.Millisecond)
		h.msgs[i+1] = `{"id":"` + discordSnowflake(at) + `","channel_id":"room","guild_id":"g1","timestamp":"` + at.UTC().Format(time.RFC3339Nano) +
			`","type":0,"author":{"id":"100100000000000001","username":"member"},"content":"line ` + strconv.Itoa(i+1) + `"}`
	}
	h.posted = len(h.msgs)
}

// Discord resumes a lost session, and the connection is lost again at once. The database is busy until the next session:
// what is noted about it is written only then, and still in the order in which it happened. So the resume takes back the
// mark of the first loss only, and what was missed after the second is read although a live message comes in first.
func TestALossAfterAResumedOneIsNotForgotten(t *testing.T) {
	// sequential, on one processor: there the goroutine that was started last runs first
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	g, _, history := awayRoom(t, 32)
	eng, err := g.svc.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	g.session.begin(time.Now().Add(-time.Hour))
	release := holdWriter(t, g.svc)
	g.connectionLost(g.sess, &discordgo.Disconnect{})
	disconnected(t, g, 1)
	time.Sleep(50 * time.Millisecond) // the note of this loss waits for the database now
	g.sessionResumed(g.sess, &discordgo.Resumed{})
	g.connectionLost(g.sess, &discordgo.Disconnect{})
	lost := disconnected(t, g, 2)
	history.postAfter(lost)
	g.sessionBegun(g.sess, readyBot())
	release()
	if _, err := eng.Capture(engine.LiveMessage{GuildID: "g1", ChannelID: "room", MessageID: rawID(history.msgs[31]), AuthorID: "100100000000000001",
		AuthorName: "member", Content: "line 31", At: lost.Add(310 * time.Millisecond)}); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, 20*time.Second, "all 32 messages", func() bool { return storedLines(t, g.svc) == 32 })
	testutil.WaitFor(t, 5*time.Second, "the mark to go", func() bool { return catchUpMarks(t, g.svc) == 0 })
}
