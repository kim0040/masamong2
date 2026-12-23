package application

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"masamong/internal/action"
	"masamong/internal/features/privacy"
	"masamong/internal/memory/engine"
	"masamong/internal/memory/episodes"
	"masamong/internal/memory/store"
	"masamong/internal/testutil"
)

// A person who withdrew their consent and agrees again is remembered from that moment on, and nothing they wrote before
// it comes back. These tests decide and write as Discord delivers it: every press, command and message has an ID that
// says when it was made, by one clock.

const againUser = "100100000000000102"

// discordClock hands out moments a second apart: what a person does next is later than what they did before.
type discordClock struct{ at time.Time }

func newDiscordClock() *discordClock { return &discordClock{time.Now().Add(-10 * time.Minute)} }

func (d *discordClock) next() time.Time {
	d.at = d.at.Add(time.Second)
	return d.at
}

func (d *discordClock) says(words string) HistoryMessage {
	at := d.next()
	return HistoryMessage{ID: snowflakeAt(at), AuthorID: againUser, AuthorName: "member", Content: words, At: at}
}

// decides is the person's own decision about conversation memory ("withdraw" or "grant").
func (d *discordClock) decides(t *testing.T, s *Service, decision string) action.Result {
	t.Helper()
	return decideAt(t, s, decision, d.next())
}

func decideAt(t *testing.T, s *Service, decision string, at time.Time) action.Result {
	t.Helper()
	r := s.Execute(context.Background(), action.Request{Action: "privacy.consent", RequestID: "dc:" + snowflakeAt(at),
		Invoker: &action.Invoker{Via: "command", GuildID: awayGuild, ChannelID: awayChannel, UserID: againUser},
		Input:   testutil.MustJSON(t, map[string]any{"scope": "memory", "decision": decision, "confirmed": true})})
	if !r.OK {
		t.Fatalf("%s: %+v", decision, r.Error)
	}
	return r
}

func erasuresDone(t *testing.T, s *Service) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := s.DrainRedactions(ctx); err != nil {
		t.Fatal(err)
	}
}

// remembers fails unless exactly these words are stored for the room and found by a search.
func remembers(t *testing.T, s *Service, want ...HistoryMessage) {
	t.Helper()
	rows, err := s.Store.Reader().Query(`SELECT content FROM memory_observations WHERE source_room=? AND content<>'' ORDER BY parsed_time`, awayRoomKey)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var words string
		if err := rows.Scan(&words); err != nil {
			t.Fatal(err)
		}
		got = append(got, words)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("stored: %q, want %d messages", got, len(want))
	}
	for i, m := range want {
		if got[i] != m.Content {
			t.Fatalf("stored: %q, want %q at %d", got, m.Content, i)
		}
		r := s.Execute(context.Background(), action.Request{Action: "messages.search",
			Input: testutil.MustJSON(t, map[string]any{"guild_id": awayGuild, "channel_id": awayChannel, "query": m.Content})})
		if hits, _ := r.Output["hits"].([]map[string]any); !r.OK || len(hits) == 0 || hits[0]["excerpt"] != m.Content {
			t.Fatalf("a search for %q finds %+v (%+v)", m.Content, r.Output["hits"], r.Error)
		}
	}
}

// personOpen reports whether anything about the person may be kept: no tombstone is left on their reference.
func personOpen(t *testing.T, s *Service) bool {
	t.Helper()
	var blocked bool
	if err := s.Store.WithWriter(func(tx *sql.Tx) (err error) {
		blocked, err = store.SourceBlocked(tx, personRef(againUser))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return !blocked
}

func waitingCapture(t *testing.T, s *Service, m HistoryMessage) {
	t.Helper()
	if _, err := s.Store.EnqueueEvent("capture", engine.LiveMessage{GuildID: awayGuild, ChannelID: awayChannel, MessageID: m.ID, AuthorID: m.AuthorID, AuthorName: m.AuthorName, Content: m.Content, At: m.At}); err != nil {
		t.Fatal(err)
	}
}

func replayCaptures(t *testing.T, s *Service) {
	t.Helper()
	eng, err := s.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.RetryCaptures(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// The clock of this computer need not agree with Discord's, by which the times of messages and presses go.
func TestAPersonWhoAgreesAgainIsRememberedFromThenOn(t *testing.T) {
	t.Parallel()
	for name, ahead := range map[string]time.Duration{"Discord's clock is behind": -10 * time.Minute, "Discord's clock is ahead": 10 * time.Minute} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, _ := awayService(t)
			d := &discordClock{time.Now().Add(ahead)}
			live(t, s, d.says("words of the first period"))
			d.decides(t, s, "withdraw")
			erasuresDone(t, s)
			live(t, s, d.says("words of the gap"))
			remembers(t, s)
			d.decides(t, s, "grant")
			erasuresDone(t, s)
			after := d.says("words after agreeing again")
			live(t, s, after)
			remembers(t, s, after)
		})
	}
}

// Whatever brings them back, the words from before the new consent stay out: a live event that comes late, one that waits
// in a file, a page of the channel's history, and all of that after a restart.
func TestNothingFromBeforeAgreeingAgainComesBack(t *testing.T) {
	t.Parallel()
	s, g := awayService(t)
	d := newDiscordClock()
	stored, late := d.says("stored in the first period"), d.says("on its way when they withdrew")
	live(t, s, stored)
	loseConnection(s, g)
	d.decides(t, s, "withdraw")
	gap := d.says("said without consent")
	d.decides(t, s, "grant")
	after := d.says("said after agreeing again")
	old := []HistoryMessage{stored, late, gap}
	comeBack := func(s *Service, g *awayGateway) {
		t.Helper()
		live(t, s, old...)
		for _, m := range old {
			waitingCapture(t, s, m)
		}
		replayCaptures(t, s)
		newSession(g)
		connectRun(t, s)
		erasuresDone(t, s)
	}
	g.post(append(old, after)...)
	comeBack(s, g)
	remembers(t, s, after)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := openHooked(s.DataRoot, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = again.Close() })
	again.SetDiscord(g)
	comeBack(again, g)
	remembers(t, again, after)
}

// Consent moves in an instant, the erasure of what was stored takes its time. It takes only what the person withdrew, also
// when they have agreed again and written on before it starts, and what is about them is open again when it is done.
func TestALateErasureLeavesWhatWasSaidSinceAgreeingAgain(t *testing.T) {
	t.Parallel()
	s, _ := awayService(t)
	d := newDiscordClock()
	first := d.says("words of the first period")
	live(t, s, first)
	noteLiveLine(s, first)
	s.HoldRedactionForTest(true)
	if _, err := s.decideConsent(againUser, privacy.Memory, privacy.Withdrawn, "test"); err != nil {
		t.Fatal(err) // decided, and nothing erased yet
	}
	d.decides(t, s, "grant")
	after := d.says("words after agreeing again")
	live(t, s, after)
	noteLiveLine(s, after)
	reminderLines(t, s, first, after)
	if personOpen(t, s) {
		t.Fatal("what is about them is kept again although their withdrawal has erased nothing yet")
	}
	s.HoldRedactionForTest(false)
	erasuresDone(t, s)
	if !personOpen(t, s) {
		t.Fatal("nothing about them is kept although everything of their withdrawal is erased")
	}
	remembers(t, s, after)
	for _, l := range s.liveLines(awayGuild, awayChannel) {
		if want := map[string]string{first.ID: "", after.ID: after.Content}[l.ID]; l.Text != want {
			t.Errorf("the live window shows %q, want %q", l.Text, want)
		}
	}
	if n := countWhere(t, s, `SELECT COUNT(*) FROM reminder_context WHERE message_id=?`, first.ID); n != 0 {
		t.Error("a reminder keeps a line of the first period")
	}
	if n := countWhere(t, s, `SELECT COUNT(*) FROM reminder_context WHERE message_id=?`, after.ID); n != 1 {
		t.Error("a reminder lost a line written after agreeing again")
	}
}

func noteLiveLine(s *Service, m HistoryMessage) {
	s.noteLive(ObservedMessage{GuildID: awayGuild, ChannelID: awayChannel, MessageID: m.ID, AuthorID: m.AuthorID, AuthorName: m.AuthorName, Content: m.Content, At: m.At})
}

// reminderLines gives a reminder these lines as what was said around it.
func reminderLines(t *testing.T, s *Service, lines ...HistoryMessage) {
	t.Helper()
	for i, m := range lines {
		if _, err := s.Store.DB.Exec(`INSERT INTO reminder_context(reminder_id,seq,message_id,author_id,author_name,text,at) VALUES('r1',?,?,?,?,?,?)`,
			i, m.ID, m.AuthorID, m.AuthorName, m.Content, m.At.UTC().Format(time.RFC3339)); err != nil {
			t.Fatal(err)
		}
	}
}

// What a message says is not shown either once its author has agreed again after it, whoever still holds it.
func TestLinesFromBeforeAgreeingAgainAreNotShown(t *testing.T) {
	t.Parallel()
	s, _ := awayService(t)
	d := newDiscordClock()
	first := d.says("words of the first period")
	d.decides(t, s, "withdraw")
	d.decides(t, s, "grant")
	erasuresDone(t, s)
	after := d.says("words after agreeing again")
	for _, m := range []HistoryMessage{first, after} { // both arrive now
		noteLiveLine(s, m)
	}
	var shown []string
	for _, l := range s.liveLines(awayGuild, awayChannel) {
		shown = append(shown, l.Text)
	}
	if strings.Join(shown, "|") != "|"+after.Content {
		t.Errorf("the live window shows %q", shown)
	}
	// a turn that was still answering when they withdrew hands the line to a reminder
	lines := []reminderContextLine{}
	for _, m := range []HistoryMessage{first, after} {
		lines = append(lines, reminderContextLine{MessageID: m.ID, AuthorID: m.AuthorID, Author: m.AuthorName, Text: m.Content, At: time.Now().UTC().Format(time.RFC3339)})
	}
	s.keepReminderContext(action.Request{Invoker: &action.Invoker{Via: "chat"}}, map[string]any{"context_lines": lines, "with_context": true}, "kept", false)
	if n := countWhere(t, s, `SELECT COUNT(*) FROM reminder_context WHERE reminder_id='kept'`); n != 1 {
		t.Errorf("%d lines kept, want the one written after agreeing again", n)
	}
	reminderLines(t, s, first, after) // and one that was kept all the same
	if got := s.reminderContextLines(reminder{ID: "r1", GuildID: awayGuild, ChannelID: awayChannel}); got != "> member: "+after.Content {
		t.Errorf("the reminder shows %q", got)
	}
}

// Requests are handled side by side, so what decides is when the person pressed, not which press is handled first.
func TestTheLatestDecisionHoldsInAnyOrder(t *testing.T) {
	t.Parallel()
	s, _ := awayService(t)
	d := newDiscordClock()
	agreed, withdrew := d.next(), d.next()
	decideAt(t, s, "withdraw", withdrew)
	if r := decideAt(t, s, "grant", agreed); s.MemoryAllowed(againUser) || r.Output["changed"] == true {
		t.Fatal("an agreement from before the withdrawal undid it")
	}
	live(t, s, d.says("words without consent"))
	remembers(t, s)
	decideAt(t, s, "grant", d.next())
	between := d.says("words after agreeing again")
	live(t, s, between)
	erasuresDone(t, s)
	remembers(t, s, between)
	d.decides(t, s, "grant") // pressing the button once more changes nothing
	live(t, s, between)
	remembers(t, s, between)
	older, last := d.next(), d.next()
	decideAt(t, s, "grant", last)
	decideAt(t, s, "withdraw", older) // it cannot be told what they want now: nothing is kept until they say so
	erasuresDone(t, s)
	if s.MemoryAllowed(againUser) {
		t.Fatal("a withdrawal was lost")
	}
	remembers(t, s)
}

// Withdraw, agree, withdraw and agree at once, with nothing erased in between.
func TestDecisionsFasterThanTheErasure(t *testing.T) {
	t.Parallel()
	s, _ := awayService(t)
	d := newDiscordClock()
	s.HoldRedactionForTest(true)
	for i := range 3 {
		live(t, s, d.says("words of period "+strconv.Itoa(i)))
		if _, err := s.decideConsent(againUser, privacy.Memory, privacy.Withdrawn, "test"); err != nil {
			t.Fatal(err)
		}
		live(t, s, d.says("words of gap "+strconv.Itoa(i)))
		d.decides(t, s, "grant")
	}
	after := d.says("words after the last agreement")
	live(t, s, after)
	s.HoldRedactionForTest(false)
	erasuresDone(t, s)
	remembers(t, s, after)
	if !personOpen(t, s) {
		t.Fatal("nothing about them is kept")
	}
	d.decides(t, s, "withdraw")
	erasuresDone(t, s)
	remembers(t, s)
	if personOpen(t, s) {
		t.Fatal("something about them is kept after they withdrew again")
	}
}

// Whoever agreed again while an earlier release ran is remembered from then on as soon as this one starts: that release
// left the tombstones of the withdrawal in place.
func TestAnAgreementUnderAnEarlierReleaseCounts(t *testing.T) {
	t.Parallel()
	s, g := awayService(t)
	d := newDiscordClock()
	live(t, s, d.says("words of the first period"))
	withdrew := d.next()
	d.decides(t, s, "withdraw")
	erasuresDone(t, s)
	gap := d.says("words of the gap")
	agreed := d.next()
	for _, q := range []string{`UPDATE privacy_tombstones SET at='` + withdrew.UTC().Format("2006-01-02T15:04:05.000000000Z") + `' WHERE kind IN ('account','source','erased')`,
		`UPDATE consent_state SET status='granted',granted_at='` + agreed.UTC().Format(time.RFC3339) + `' WHERE scope='memory'`} {
		if _, err := s.Store.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := openHooked(s.DataRoot, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = again.Close() })
	again.SetDiscord(g)
	erasuresDone(t, again)
	d.next()
	after := d.says("words after agreeing again")
	live(t, again, gap, after)
	remembers(t, again, after)
	if !personOpen(t, again) {
		t.Fatal("nothing about them is kept")
	}
}

// A new consent counts from the moment it was given, within its second too, and also when retention has taken the
// withdrawal's tombstone. An earlier release wrote down the second only: nothing written in that is stored.
func TestANewConsentCountsFromItsMoment(t *testing.T) {
	t.Parallel()
	for _, seconds := range []bool{false, true} {
		t.Run("written in whole seconds="+strconv.FormatBool(seconds), func(t *testing.T) {
			t.Parallel()
			s, g := awayService(t)
			second := time.Now().Add(-time.Minute).Truncate(time.Second)
			at := func(ms int) time.Time { return second.Add(time.Duration(ms) * time.Millisecond) }
			says := func(ms int, words string) HistoryMessage {
				return HistoryMessage{ID: snowflakeAt(at(ms)), AuthorID: againUser, AuthorName: "member", Content: words, At: at(ms)}
			}
			first := says(-5000, "words of the first period")
			live(t, s, first)
			loseConnection(s, g)
			decideAt(t, s, "withdraw", at(100))
			began := time.Now()
			decideAt(t, s, "grant", at(600))
			st, err := s.consentState(againUser, privacy.Memory)
			if err != nil || st.GrantedAt != store.ConsentTime(at(600)) {
				t.Errorf("the consent of %v is stored as %+v (%v)", at(600), st, err)
			}
			if recorded, err := time.Parse(time.RFC3339Nano, st.UpdatedAt); err != nil || recorded.Before(began) {
				t.Errorf("recorded at %s, before it was given (%v)", st.UpdatedAt, err)
			}
			erasuresDone(t, s)
			gap, since, next := says(200, "words without consent"), says(700, "words after agreeing again"), says(1000, "words of the next second")
			later, want := `DELETE FROM privacy_tombstones;`, []HistoryMessage{since, next}
			if seconds {
				later += `UPDATE consent_state SET granted_at='` + second.UTC().Format(time.RFC3339) + `'`
				want = want[1:]
			}
			if _, err := s.Store.DB.Exec(later); err != nil {
				t.Fatal(err)
			}
			g.post(first, gap, since, next)
			newSession(g)
			connectRun(t, s)
			remembers(t, s, want...)
		})
	}
}

// What the bot notes about a person who agreed again rests on what was said since then, not on what others said of them
// before: that was erased with the rest.
func TestNotesAboutAPersonStartWithTheNewConsent(t *testing.T) {
	t.Parallel()
	s, _ := awayService(t)
	d := newDiscordClock()
	by := func(words string) HistoryMessage {
		m := d.says(words)
		m.AuthorID, m.AuthorName = "100100000000000103", "other"
		return m
	}
	before := by("they like tea")
	live(t, s, before)
	d.decides(t, s, "withdraw")
	d.decides(t, s, "grant")
	erasuresDone(t, s)
	since := by("they like coffee")
	live(t, s, since)
	ref, other := personRef(againUser), personRef(before.AuthorID)
	for _, c := range []struct {
		m    HistoryMessage
		want int
	}{{before, 0}, {since, 1}} {
		var obs string
		if err := s.Store.DB.QueryRow(`SELECT observation_id FROM memory_observations WHERE native_message_id=?`, c.m.ID).Scan(&obs); err != nil {
			t.Fatal(err)
		}
		if err := s.Store.WithWriter(func(tx *sql.Tx) error {
			n, err := s.insertItems(tx, "ep1", []episodes.Item{{Kind: "fact", Text: "{@" + ref + "} said something", Evidence: []string{obs}, By: []string{other}}}, s.nowString())
			if err != nil || n != c.want {
				t.Errorf("%q: %d items kept, want %d (%v)", c.m.Content, n, c.want, err)
			}
			n, err = s.savePersonClaims(context.Background(), tx, []store.PersonClaim{{GuildID: awayGuild, SubjectRef: ref, SpeakerRef: other, Kind: "trait", Topic: c.m.Content,
				Text: "{@" + ref + "} likes something", Evidence: []string{obs}, Source: "extract:test", Link: store.LinkName}})
			if err != nil || n != c.want {
				t.Errorf("%q: %d claims kept, want %d (%v)", c.m.Content, n, c.want, err)
			}
			gone, err := s.relationGone(tx, awayGuild)
			if err != nil {
				return err
			}
			if got := gone(ref, c.m.At.UTC().Format(store.PersonClaimStamp)); got != (c.want == 0) {
				t.Errorf("%q: counted as an exchange with them: %v", c.m.Content, !got)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
}

// Their name is learned again from the first message they write, and an edit of it is finished like anyone's.
func TestThePersonIsKnownAgain(t *testing.T) {
	t.Parallel()
	s, _ := awayService(t)
	d := newDiscordClock()
	live(t, s, d.says("words of the first period"))
	d.decides(t, s, "withdraw")
	erasuresDone(t, s)
	name := func() (label string) {
		t.Helper()
		if err := s.Store.WithWriter(func(tx *sql.Tx) error {
			names, err := s.readPersonNames(tx, awayGuild, map[string]bool{awayRoomKey: true}, "")
			if err == nil {
				label = names.label(personRef(againUser))
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return label
	}
	if got := name(); got != "" {
		t.Fatalf("the bot still knows them as %q", got)
	}
	d.decides(t, s, "grant")
	erasuresDone(t, s)
	after := d.says("words after agreeing again")
	live(t, s, after)
	if got := name(); got != "member" {
		t.Fatalf("the bot knows them as %q", got)
	}
	if err := s.MessageEdited(awayGuild, awayChannel, after.ID, "the words as they meant them", d.next()); err != nil {
		t.Fatal(err)
	}
	erasuresDone(t, s)
	after.Content = "the words as they meant them"
	remembers(t, s, after)
	if n := countWhere(t, s, `SELECT COUNT(*) FROM privacy_settled WHERE source_id=?`, after.ID); n != 1 {
		t.Fatal("their edit is never finished: replies on the new words would be refused")
	}
}

// The database can refuse the pass that reopens the person. It is made up for by itself, not by their next decision or the
// next start.
func TestAFailedPassIsMadeUpForByItself(t *testing.T) {
	t.Parallel()
	s := hookedService(t, quickRetries(10*time.Millisecond))
	d := newDiscordClock()
	d.decides(t, s, "withdraw")
	erasuresDone(t, s)
	if _, err := s.Store.DB.Exec(`CREATE TRIGGER refuse_reopening BEFORE DELETE ON privacy_tombstones BEGIN SELECT RAISE(ABORT,'refused by the test'); END`); err != nil {
		t.Fatal(err)
	}
	d.decides(t, s, "grant")
	testutil.WaitFor(t, 10*time.Second, "the pass to fail", func() bool { return !s.redaction.running.Load() })
	if personOpen(t, s) {
		t.Fatal("the test did not keep the person closed")
	}
	if _, err := s.Store.DB.Exec(`DROP TRIGGER refuse_reopening`); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, 10*time.Second, "the next pass to reopen the person", func() bool { return personOpen(t, s) })
}

// A person who changes their mind again and again while they and others write: what counts in the end is the last time they
// agreed, for every message by its own time.
func TestDecisionsWhileMessagesArrive(t *testing.T) {
	t.Parallel()
	s, _ := awayService(t)
	var mu sync.Mutex
	d := newDiscordClock()
	next := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return d.next()
	}
	eng, err := s.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	var writers sync.WaitGroup
	for w := range 2 {
		writers.Go(func() {
			for i := range 30 {
				at := next()
				if _, err := eng.Capture(engine.LiveMessage{GuildID: awayGuild, ChannelID: awayChannel, MessageID: snowflakeAt(at), AuthorID: againUser, AuthorName: "member",
					Content: "words " + strconv.Itoa(w) + " " + strconv.Itoa(i), At: at}); err != nil {
					t.Error(err)
				}
			}
		})
	}
	var agreed time.Time
	for range 5 {
		decideAt(t, s, "withdraw", next())
		agreed = next()
		decideAt(t, s, "grant", agreed)
	}
	writers.Wait()
	after := HistoryMessage{AuthorID: againUser, AuthorName: "member", Content: "words after the last agreement", At: next()}
	after.ID = snowflakeAt(after.At)
	live(t, s, after)
	erasuresDone(t, s)
	rows, err := s.Store.Reader().Query(`SELECT native_message_id,content FROM memory_observations WHERE content<>''`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	found := false
	for rows.Next() {
		var id, words string
		if err := rows.Scan(&id, &words); err != nil {
			t.Fatal(err)
		}
		if !store.WrittenAfter(id, agreed) {
			t.Errorf("%q, written before the last agreement, is stored", words)
		}
		found = found || id == after.ID
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !found || !personOpen(t, s) {
		t.Fatal("what they write now is not remembered")
	}
}
