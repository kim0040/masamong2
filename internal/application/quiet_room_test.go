package application_test

import (
	"context"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"masamong/internal/application"
	"masamong/internal/clock"
	"masamong/internal/config"
	"masamong/internal/memory/corpus"
	"masamong/internal/memory/engine"
)

// speak stores n messages in one channel, one second apart, the last of them at the given time.
func speak(t *testing.T, svc *application.Service, channel string, n int, last time.Time) {
	t.Helper()
	eng, err := svc.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	for i := range n {
		at := last.Add(-time.Duration(n-1-i) * time.Second)
		if ok, err := eng.Capture(engine.LiveMessage{GuildID: "g", ChannelID: channel, MessageID: fmt.Sprintf("%s-%d", channel, at.UnixNano()), AuthorID: "u",
			AuthorName: "철수", Content: fmt.Sprintf("가평 캠핑 얘기 %d", i), At: at}); !ok || err != nil {
			t.Fatal(ok, err)
		}
	}
}

// The background pass usually sees a conversation while it still goes on, so its last piece stays open. When nobody
// speaks there any more, a later pass closes and indexes it: the end of a talk holds the decision. It costs what it
// would have cost at the next message, once.
func TestTheEndOfAConversationIsIndexed(t *testing.T) {
	t.Parallel()
	f := &flakyEmbedder{}
	svc := embedSvc(t, t.TempDir(), f.server(t).URL)
	now := time.Now().Truncate(time.Second)
	pass := func(after time.Duration) int32 {
		t.Helper()
		svc.SetClockForTest(clock.Fixed{T: now.Add(after)})
		eng, err := svc.MemoryEngine()
		if err != nil {
			t.Fatal(err)
		}
		eng.Now = svc.Clock.Now
		before := f.calls.Load()
		svc.MemoryPassForTest(context.Background())
		return f.calls.Load() - before
	}
	speak(t, svc, "talk", 11, now)  // one full piece and three messages
	speak(t, svc, "short", 4, now)  // never had a full piece
	speak(t, svc, "single", 9, now) // the piece at the end is one message, which the next one joins
	pass(5 * time.Minute)
	if a, b, c := embedded(t, svc, "discord:g:talk"), embedded(t, svc, "discord:g:short"), embedded(t, svc, "discord:g:single"); a != 1 || b != 0 || c != 1 {
		t.Fatalf("while they talk: %d, %d and %d pieces", a, b, c)
	}
	if n := pass(25 * time.Minute); n != 0 {
		t.Fatalf("the talk is not over after 25 minutes, %d calls", n)
	}
	if pass(40*time.Minute) == 0 {
		t.Fatal("the end of the talk was not indexed")
	}
	if a, b, c := embedded(t, svc, "discord:g:talk"), embedded(t, svc, "discord:g:short"), embedded(t, svc, "discord:g:single"); a != 2 || b != 1 || c != 1 {
		t.Fatalf("after the talk: %d, %d and %d pieces", a, b, c)
	}
	if n := pass(50 * time.Minute); n != 0 {
		t.Fatalf("a pass with nothing to do made %d calls", n)
	}
	// the next conversation starts its own piece, so nothing is paid twice
	calls := f.calls.Load()
	speak(t, svc, "talk", 2, now.Add(3*time.Hour))
	pass(3*time.Hour + 5*time.Minute)
	if n := f.calls.Load() - calls; n != 0 || embedded(t, svc, "discord:g:talk") != 2 {
		t.Fatalf("the next message changed the piece before it: %d calls", n)
	}
}

// A room that went quiet is no reason to start on what nobody asked for: a room whose updates or whose capture are
// off, and one whose older pieces were never prepared.
func TestAQuietRoomStartsNothingElse(t *testing.T) {
	t.Parallel()
	f := &flakyEmbedder{}
	svc := embedSvc(t, t.TempDir(), f.server(t).URL)
	now := time.Now().Truncate(time.Second)
	for _, ch := range []string{"paused", "private"} {
		speak(t, svc, ch, 11, now)
	}
	svc.MemoryPassForTest(context.Background())
	if embedded(t, svc, "discord:g:paused") != 1 || embedded(t, svc, "discord:g:private") != 1 {
		t.Fatal("the full pieces are not indexed")
	}
	if res := exec(svc, "memory.blocks.update", map[string]any{"source_room": "discord:g:paused", "auto_update": false}); !res.OK {
		t.Fatalf("%+v", res.Error)
	}
	applyDoc(t, svc, func(d *config.Document) {
		p := config.DefaultChannelPolicy()
		p.Capture = false
		d.Guilds = map[string]config.GuildSettings{"g": {Channels: map[string]config.ChannelPolicy{"private": p}}}
	})
	// an unprepared history: its pieces were cut, but never embedded
	const history = "discord:g:history"
	eng, err := svc.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	var batch []corpus.Observation
	for i := range 20 {
		batch = append(batch, corpus.Observation{ObservationID: fmt.Sprintf("%s#%d", history, i), Platform: "discord", Collection: "t", SourceRoom: history,
			ActorLabel: "철수", ActorAccount: "u", Content: fmt.Sprintf("준비하지 않은 이야기 %d", i), ParsedTime: now.Add(time.Duration(i) * time.Second).UTC().Format(time.RFC3339), RecordKind: corpus.HumanText})
	}
	if _, err := eng.Store.InsertObservations(batch, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Store.SyncLeaves(history, eng.Settings.Recipe, now, nil); err != nil {
		t.Fatal(err)
	}
	_ = eng.DirtyRooms()

	calls := f.calls.Load()
	svc.SetClockForTest(clock.Fixed{T: now.Add(2 * time.Hour)})
	eng.Now = svc.Clock.Now
	svc.MemoryPassForTest(context.Background())
	if n := f.calls.Load() - calls; n != 0 {
		t.Fatalf("%d calls: paused %d, private %d, history %d pieces", n, embedded(t, svc, "discord:g:paused"),
			embedded(t, svc, "discord:g:private"), embedded(t, svc, history))
	}
	if q := eng.QueuedRooms(); len(q) != 0 {
		t.Fatalf("queued: %v", q)
	}
}

// The pass closes the end of a talk before it pays for its vector. A process that dies in between finds the room in the
// recorded queue: a closed piece is not looked for again by itself.
func TestTheEndOfAConversationOutlivesTheProcess(t *testing.T) {
	t.Parallel()
	f := &flakyEmbedder{}
	svc := embedSvc(t, t.TempDir(), f.server(t).URL)
	now := time.Now().Truncate(time.Second)
	speak(t, svc, "talk", 11, now)
	svc.MemoryPassForTest(context.Background())
	if q := svc.IndexQueueForTest(); len(q) != 0 {
		t.Fatalf("the queue is %v to begin with", q)
	}
	var recorded atomic.Pointer[[]string]
	asked := func() { q := svc.IndexQueueForTest(); recorded.Store(&q) }
	f.asked.Store(&asked)
	svc.SetClockForTest(clock.Fixed{T: now.Add(40 * time.Minute)})
	engineOf(t, svc).Now = svc.Clock.Now
	svc.MemoryPassForTest(context.Background())
	if q := recorded.Load(); q == nil || !slices.Equal(*q, []string{"discord:g:talk"}) {
		t.Fatalf("while the vector is on its way the queue is %v", q)
	}
	if q := svc.IndexQueueForTest(); len(q) != 0 || embedded(t, svc, "discord:g:talk") != 2 {
		t.Fatalf("after the pass the queue is %v", q)
	}
}
