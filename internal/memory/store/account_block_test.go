package store

import (
	"database/sql"
	"strconv"
	"strings"
	"testing"
	"time"

	"masamong/internal/memory/corpus"
)

// messageAt is the ID Discord gives a message written at t.
func messageAt(t time.Time) string {
	return strconv.FormatInt((t.UnixMilli()-discordEpoch)<<22, 10)
}

func inWriter(t *testing.T, st *Store, fn func(tx *sql.Tx) error) {
	t.Helper()
	if err := st.DB.WithWriter(fn); err != nil {
		t.Fatal(err)
	}
}

// The account's tombstone refuses what was written up to its time, and everything whose time is not known. The statement
// over many rows says the same as the check of one message, and where it cannot (a time an old release wrote another way)
// it refuses more, never less.
func TestTheAccountsTombstoneRefusesWhatWasWrittenUpToIt(t *testing.T) {
	st := openStore(t)
	until := time.Date(2026, 12, 1, 10, 0, 0, 500e6, time.UTC)
	fixed := until.Format(tombstoneTime)
	for _, c := range []struct {
		name, native, at string
		refused          bool
		stricter         bool // the statement refuses it too
	}{
		{"before", messageAt(until.Add(-time.Hour)), fixed, true, false},
		{"in the same millisecond", messageAt(until), fixed, true, false},
		{"a millisecond later", messageAt(until.Add(time.Millisecond)), fixed, false, false},
		{"a year later", messageAt(until.AddDate(1, 0, 0)), fixed, false, false},
		{"a command, later", "dc:" + messageAt(until.Add(time.Second)), fixed, false, false},
		{"a command, before", "dc:" + messageAt(until.Add(-time.Second)), fixed, true, false},
		{"no ID", "", fixed, true, false},
		{"not Discord's number", "m1", fixed, true, false},
		{"a number that holds no time", "1234", fixed, true, false},
		{"a signed number", "+" + messageAt(until.Add(time.Second)), fixed, true, false},
		{"another prefix", "xx:" + messageAt(until.Add(time.Second)), fixed, true, false},
		{"more than an ID can hold", messageAt(until.Add(time.Second)) + "0000", fixed, true, false},
		{"beyond the largest ID", "9999999999999999999", fixed, true, false},
		{"an unreadable tombstone", messageAt(until.Add(time.Second)), "at some time", true, false},
		{"an empty tombstone", messageAt(until.Add(time.Second)), "", true, false},
		{"a tombstone of whole seconds, before", messageAt(until.Add(-time.Second)), "2026-12-01T10:00:00Z", true, false},
		{"a tombstone of whole seconds, the same second", messageAt(until), "2026-12-01T10:00:00Z", false, true},
		{"a tombstone of whole seconds, the next second", messageAt(until.Add(time.Second)), "2026-12-01T10:00:00Z", false, false},
		{"a tombstone in another zone", messageAt(until.Add(time.Second)), "2026-12-01T19:00:00.5+09:00", false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			inWriter(t, st, func(tx *sql.Tx) error {
				if _, err := tx.Exec(`INSERT OR REPLACE INTO privacy_tombstones(kind,source_id,at) VALUES('account','100100000000000102',?)`, c.at); err != nil {
					return err
				}
				one, err := AccountBlocked(tx, c.native, "100100000000000102")
				if err != nil {
					return err
				}
				var many bool
				if err := tx.QueryRow(`SELECT `+AccountCoversSQL("m.native", "m.account")+` FROM (SELECT ? AS native,'100100000000000102' AS account) m`, c.native).Scan(&many); err != nil {
					return err
				}
				if one != c.refused || many != (c.refused || c.stricter) {
					t.Errorf("refused: %v, by the statement: %v", one, many)
				}
				if other, err := AccountBlocked(tx, c.native, "100100000000000103"); err != nil || other {
					t.Errorf("someone else's message is refused (%v)", err)
				}
				return nil
			})
		})
	}
}

// While a person does not consent, the time of the withdrawal does not matter: nothing of theirs is stored or used.
func TestNothingIsStoredWhileAPersonDoesNotConsent(t *testing.T) {
	st := openStore(t)
	const user = "100100000000000102"
	withdrawn := time.Now().Add(-time.Hour)
	inWriter(t, st, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`CREATE TABLE consent_state(user_id TEXT, scope TEXT, status TEXT, granted_at TEXT, withdrawn_at TEXT)`); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO consent_state VALUES(?,'memory','withdrawn','',?)`, user, withdrawn.UTC().Format(time.RFC3339)); err != nil {
			return err
		}
		return Tombstone(tx, "account", user, withdrawn.UTC().Format(time.RFC3339Nano))
	})
	says := func(at time.Time) string {
		t.Helper()
		o := corpus.Observation{ObservationID: "o" + messageAt(at), Platform: "discord", Collection: "g", SourceRoom: "discord:g:c", NativeMessageID: messageAt(at),
			ActorAccount: user, ActorLabel: "member", Content: "said at " + at.String(), ParsedTime: at.UTC().Format(time.RFC3339Nano), RecordKind: corpus.HumanText}
		res, err := st.InsertObservations([]corpus.Observation{o}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Repeat("stored", res.Inserted) + strings.Repeat("refused", res.Skipped)
	}
	gap := withdrawn.Add(20 * time.Minute)
	if got := says(gap); got != "refused" {
		t.Fatalf("a message without consent was %s", got)
	}
	again := withdrawn.Add(30 * time.Minute)
	inWriter(t, st, func(tx *sql.Tx) error {
		if blocked, err := AccountBlocked(tx, messageAt(gap), user); err != nil || !blocked {
			t.Errorf("a turn on a message without consent is not refused (%v)", err)
		}
		if _, err := tx.Exec(`UPDATE consent_state SET status='granted',granted_at=?`, again.UTC().Format(time.RFC3339)); err != nil {
			return err
		}
		return AgreeAgain(tx, user, again)
	})
	if got := says(gap.Add(time.Second)); got != "refused" {
		t.Fatalf("a message from before the new consent was %s", got)
	}
	if got := says(again.Add(time.Minute)); got != "stored" {
		t.Fatalf("a message written after the new consent was %s", got)
	}
	// retention takes the tombstone one day; the consent still says from when on
	inWriter(t, st, func(tx *sql.Tx) error { _, err := tx.Exec(`DELETE FROM privacy_tombstones`); return err })
	if got := says(gap.Add(2 * time.Second)); got != "refused" {
		t.Fatalf("without the tombstone, a message from before the new consent was %s", got)
	}
	if got := says(again.Add(2 * time.Minute)); got != "stored" {
		t.Fatalf("without the tombstone, a message written after the new consent was %s", got)
	}
	inWriter(t, st, func(tx *sql.Tx) error { _, err := tx.Exec(`UPDATE consent_state SET granted_at='once'`); return err })
	if got := says(again.Add(3 * time.Minute)); got != "refused" {
		t.Fatalf("with a consent whose time cannot be read, a message was %s", got)
	}
}

// A consent counts from the moment it was given, one that an earlier release wrote down in whole seconds from the end of
// its second. Such a time comes after those of its second as text, too.
func TestAConsentCountsFromItsMoment(t *testing.T) {
	second := time.Date(2026, 12, 1, 10, 0, 3, 0, time.UTC)
	at := func(ms int) time.Time { return second.Add(time.Duration(ms) * time.Millisecond) }
	for _, c := range []struct {
		stored string
		until  int // the last millisecond from which nothing is stored
	}{
		{ConsentTime(at(400)), 400},
		{ConsentTime(second), 0},
		{"2026-12-01T10:00:03Z", 999},
		{"2026-12-01T19:00:03+09:00", 999},
		{"2026-12-01T10:00:03.4+00:00", 400},
	} {
		since, err := AgreedSince(c.stored)
		consent := memoryConsent{again: true, since: since}
		if err != nil || !consent.refuses(messageAt(at(c.until))) || consent.refuses(messageAt(at(c.until+1))) {
			t.Errorf("%s counts from %v (%v), want the end of millisecond %d", c.stored, since, err, c.until)
		}
	}
	if whole := second.Format(time.RFC3339); ConsentTime(at(999)) >= whole || whole >= ConsentTime(at(1000)) {
		t.Error("the two forms are not in order as text")
	}
}

// Once a person who agreed again is reopened, what is about them is kept again, except by a turn that began before: it may
// have read what is gone. A new withdrawal closes them again.
func TestAReopenedPersonRefusesOnlyTurnsFromBefore(t *testing.T) {
	st := openStore(t)
	const user = "100100000000000102"
	ref := PersonRef(user)
	withdraw := func() {
		t.Helper()
		for _, kind := range []string{"source", "erased"} {
			tombstone(t, st, kind, ref)
		}
		tombstone(t, st, "account", user)
	}
	blocked := func(asOf int64) (one, plain, turn bool) {
		t.Helper()
		inWriter(t, st, func(tx *sql.Tx) (err error) {
			if one, err = SourceBlocked(tx, ref); err != nil {
				return err
			}
			plain, err = SourcesBlocked(tx, []string{ref})
			return err
		})
		return one, plain, blockedAsOf(t, st, asOf, ref)
	}
	withdraw()
	before := SettledMark(st.DB)
	if one, plain, turn := blocked(before); !one || !plain || !turn {
		t.Fatalf("after a withdrawal: %v %v %v, want all refused", one, plain, turn)
	}
	for range 2 { // withdraw and agree, twice
		inWriter(t, st, func(tx *sql.Tx) error {
			if err := AgreeAgain(tx, user, time.Now()); err != nil {
				return err
			}
			return ReopenPerson(tx, user)
		})
		after := SettledMark(st.DB)
		if one, plain, turn := blocked(after); one || plain || turn {
			t.Fatalf("a turn that began after it: %v %v %v, want none refused", one, plain, turn)
		}
		if _, _, turn := blocked(before); !turn {
			t.Fatal("a turn that began before is not refused")
		}
		if _, _, turn := blocked(0); !turn {
			t.Fatal("a turn that does not know when it began is not refused")
		}
		withdraw()
		if one, plain, turn := blocked(after); !one || !plain || !turn {
			t.Fatalf("withdrawn again: %v %v %v, want all refused", one, plain, turn)
		}
		before = after
	}
}

// What is about a person who agreed again rests on something said since then, by them or by others.
func TestWhatIsAboutAPersonRestsOnMessagesSinceTheyAgreedAgain(t *testing.T) {
	st := openStore(t)
	const user, other = "100100000000000102", "100100000000000103"
	agreed := time.Now().Add(-time.Hour)
	var obs []corpus.Observation
	for id, at := range map[string]time.Time{"old": agreed.Add(-time.Minute), "new": agreed.Add(time.Minute)} {
		obs = append(obs, corpus.Observation{ObservationID: id, Platform: "discord", Collection: "g", SourceRoom: "discord:g:c", NativeMessageID: messageAt(at),
			ActorAccount: other, ActorLabel: "other", Content: id + " words about them", ParsedTime: at.UTC().Format(time.RFC3339Nano), RecordKind: corpus.HumanText})
	}
	if res, err := st.InsertObservations(obs, nil); err != nil || res.Inserted != 2 {
		t.Fatalf("%+v %v", res, err)
	}
	check := func(want bool, evidence ...string) {
		t.Helper()
		inWriter(t, st, func(tx *sql.Tx) error {
			if got, err := PersonBlocked(tx, PersonRef(user), evidence); err != nil || got != want {
				t.Errorf("resting on %v: refused %v, want %v (%v)", evidence, got, want, err)
			}
			return nil
		})
	}
	check(false, "old") // they never withdrew
	tombstone(t, st, "account", user)
	tombstone(t, st, "source", PersonRef(user))
	check(true, "new")
	inWriter(t, st, func(tx *sql.Tx) error {
		if err := AgreeAgain(tx, user, agreed); err != nil {
			return err
		}
		return ReopenPerson(tx, user)
	})
	check(true, "old")
	check(true)
	check(false, "new")
	check(false, "old", "new")
}
