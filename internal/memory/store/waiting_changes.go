package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"masamong/internal/memory/corpus"
	"masamong/internal/storage"
)

// An edit or a deletion of a Discord message is first written as an event file, then applied in one transaction that
// writes its tombstones and its redaction job. Between the two the database still offers the old words and holds no sign
// that they changed. Usually that is a few milliseconds; it lasts while the database is locked, and until a retry
// succeeds when the transaction was refused. Whatever is about to read stored words asks here first (AwaitChanges),
// and is held back only when the words it reads can be those of such a message.
//
// A reader looks at the event files before it opens its snapshot of the database: a change that is gone by then has
// committed, so the snapshot has its tombstones.

// ChangeWait is the longest a reader waits for a change that is being applied.
const ChangeWait = 3 * time.Second

// WaitingChange is an edit or a deletion the database does not hold yet.
type WaitingChange struct {
	ID       string
	At       time.Time // when it came in
	Failed   bool      // refused by the database, and waiting for the next attempt
	Guild    string
	Channel  string
	Messages []string
}

// Known reports whether the change says which messages it is about.
func (c WaitingChange) Known() bool { return c.Channel != "" && len(c.Messages) > 0 }

// LiveCopies names the stored copies the capture makes of these messages of a channel or a thread (engine.Engine.capture),
// whether they are there or not. An answer in another room knows a message by that name only, and the copy is gone once the
// memory of its room was deleted.
func LiveCopies(guild, channel string, messages []string) []string {
	room := "discord:" + guildOr0(guild) + ":" + channel
	copies := make([]string, len(messages))
	for i, message := range messages {
		copies[i] = corpus.DiscordLiveObservationID(room, message)
	}
	return copies
}

// WaitingChanges lists the changes that wait, oldest first. A directory that cannot be read counts as one change
// nothing is known of.
func WaitingChanges(db *storage.Store) []WaitingChange {
	events, err := db.WaitingEvents("source-change")
	if err != nil {
		return []WaitingChange{{}}
	}
	changes := make([]WaitingChange, len(events))
	for i, e := range events {
		var p struct {
			Guild    string   `json:"guild"`
			Channel  string   `json:"channel"`
			Messages []string `json:"messages"`
		}
		if json.Unmarshal(e.Payload, &p) != nil {
			p.Channel = "" // half of it may have been read
		}
		changes[i] = WaitingChange{ID: e.ID, At: e.QueuedAt(), Failed: e.Failed, Guild: p.Guild, Channel: p.Channel, Messages: p.Messages}
	}
	return changes
}

// Affected is where the words of changed messages can be read: the channel they were posted in, the memory room an
// import may have put them in, and the conversations that quote them or hold a reply built on them. Keys are compared
// by their last part, the channel's ID, so a room key and a conversation key of the same channel are the same place.
type Affected struct {
	any     bool // not known: every place
	places  map[string]bool
	turns   map[string]bool
	guilds  map[string]bool
	sources []string // the messages and their stored copies, as an evidence holder names them
}

// place is the channel's ID at the end of a room key or a conversation key.
func place(key string) string { return key[strings.LastIndexByte(key, ':')+1:] }

// Anywhere reports whether any place is affected.
func (a Affected) Anywhere() bool { return a.any || len(a.places) > 0 }

// Rooms reports whether stored messages of these rooms are affected, or what is made of them. No room means any room.
func (a Affected) Rooms(rooms ...string) bool {
	if a.any || len(rooms) == 0 {
		return a.Anywhere()
	}
	for _, room := range rooms {
		if a.places[place(room)] {
			return true
		}
	}
	return false
}

// Turns reports whether the bot's stored conversation of this channel is affected.
func (a Affected) Turns(channelKey string) bool {
	return a.any || a.places[place(channelKey)] || a.turns[place(channelKey)]
}

// Guild reports whether anything of this server is affected.
func (a Affected) Guild(id string) bool { return a.any || a.guilds[""] || a.guilds[id] }

// Sources names the messages and their stored copies, for a caller with evidence holders of its own. known is false
// when the changes do not say which messages they are about.
func (a Affected) Sources() (ids []string, known bool) { return a.sources, !a.any }

// AffectedBy finds where the words of these changes can be read. What cannot be found out is taken for everywhere.
func AffectedBy(tx *sql.Tx, changes []WaitingChange) Affected {
	a := Affected{places: map[string]bool{}, turns: map[string]bool{}, guilds: map[string]bool{}}
	var messages []string
	for _, c := range changes {
		if !c.Known() {
			return Affected{any: true}
		}
		a.places[place(c.Channel)] = true
		a.guilds[guildOr0(c.Guild)] = true
		messages = append(messages, c.Messages...)
		a.sources = append(a.sources, LiveCopies(c.Guild, c.Channel, c.Messages)...)
	}
	if len(messages) == 0 {
		return a
	}
	if err := a.lookUp(tx, messages); err != nil {
		return Affected{any: true}
	}
	return a
}

// lookUp adds the places only the database knows of.
func (a *Affected) lookUp(tx *sql.Tx, changed []string) error {
	messages, err := json.Marshal(changed)
	if err != nil {
		return err
	}
	// unique (platform, native_message_id): one indexed lookup for each message
	var stored []string // an import gives its copies names of its own
	err = eachPair(tx, func(id, room string) {
		stored = append(stored, id)
		a.places[place(room)] = true
		a.addGuild(room)
	}, `SELECT observation_id,room FROM memory_observations WHERE platform='discord' AND native_message_id IN (SELECT value FROM json_each(?))`, string(messages))
	if err != nil {
		return err
	}
	a.sources = uniqueSources(changed, a.sources, stored)
	readers, err := ChatReaders(tx, a.sources)
	if err != nil {
		return err
	}
	links, err := json.Marshal(readers)
	if err != nil {
		return err
	}
	// the turns that are to go with the messages, and those written before there was a record of what a turn read
	return eachPair(tx, func(key, _ string) {
		a.turns[place(key)] = true
		a.addGuild(key)
	}, `SELECT DISTINCT channel_key,'' FROM chat_turns WHERE id IN (SELECT CAST(substr(value,6) AS INTEGER) FROM json_each(?))
		UNION SELECT DISTINCT channel_key,'' FROM chat_turns WHERE native_id IN (SELECT value FROM json_each(?))
		UNION SELECT DISTINCT channel_key,'' FROM chat_turns WHERE evidence_state=0`, string(links), string(messages))
}

func eachPair(tx *sql.Tx, each func(a, b string), query string, args ...any) error {
	rows, err := tx.Query(query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var a, b string
		if err := rows.Scan(&a, &b); err != nil {
			return err
		}
		each(a, b)
	}
	return rows.Err()
}

// addGuild adds the server a room key or a conversation key names (discord:<server>:<channel>). A room an import named
// itself does not say, and counts for every server.
func (a *Affected) addGuild(key string) {
	parts := strings.Split(key, ":")
	if len(parts) != 3 || parts[0] != "discord" {
		a.guilds[""] = true
		return
	}
	a.guilds[guildOr0(parts[1])] = true
}

// guildOr0 is the server as a room key writes it: a direct message has none, "0".
func guildOr0(id string) string {
	if id == "" {
		return "0"
	}
	return id
}

// ChangeState is what a reader finds when it looks at the waiting changes.
type ChangeState int

const (
	ChangesClear    ChangeState = iota // nothing waits that touches what it reads
	ChangesApplying                    // a change that does is just being applied: worth a short wait
	ChangesRefused                     // the database refused one that does: only a later attempt settles it
)

// LookAtChanges asks once which changes wait and whether one touches what the caller is about to read. A database or
// a file system that cannot answer holds the reader back. touches is asked only when something waits.
func LookAtChanges(ctx context.Context, db *storage.Store, touches func(Affected) bool) ChangeState {
	var applying, refused []WaitingChange
	for _, c := range WaitingChanges(db) {
		if c.Failed {
			refused = append(refused, c)
		} else {
			applying = append(applying, c)
		}
	}
	switch {
	case len(refused) > 0 && touches(affectedNow(ctx, db, refused)):
		return ChangesRefused
	case len(applying) > 0 && touches(affectedNow(ctx, db, applying)):
		return ChangesApplying
	}
	return ChangesClear
}

// AwaitChanges reports whether a reader may go on: no waiting change touches what it is about to read. It waits up to
// limit, within ctx, for a change that is just being applied, and not at all for one the database refused. The looks
// count: they take long when the database is busy.
func AwaitChanges(ctx context.Context, db *storage.Store, limit time.Duration, touches func(Affected) bool) bool {
	started := time.Now()
	var expired <-chan time.Time
	for {
		settled := db.EventsSettled() // before the look: a change settled in between is not missed
		state := LookAtChanges(ctx, db, touches)
		if state != ChangesApplying || limit <= 0 {
			return state == ChangesClear
		}
		if expired == nil {
			timer := time.NewTimer(limit - time.Since(started))
			defer timer.Stop()
			expired = timer.C
		}
		select {
		case <-settled:
		case <-expired:
			return false
		case <-ctx.Done():
			return false
		}
	}
}

// AffectedNow finds where the words of the changes waiting at this moment can be read; nowhere when none waits.
func AffectedNow(ctx context.Context, db *storage.Store) Affected {
	changes := WaitingChanges(db)
	if len(changes) == 0 {
		return Affected{}
	}
	return affectedNow(ctx, db, changes)
}

// affectedNow is AffectedBy on a snapshot of its own, closed before it returns: a small machine has two reader
// connections, and the caller goes on to read.
func affectedNow(ctx context.Context, db *storage.Store, changes []WaitingChange) Affected {
	if !db.IsSQLite() {
		return Affected{any: true}
	}
	tx, err := db.Reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Affected{any: true}
	}
	defer tx.Rollback()
	return AffectedBy(tx, changes)
}
