package application

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"masamong/internal/features/privacy"
	"masamong/internal/lang"
	"masamong/internal/memory/corpus"
	"masamong/internal/memory/episodes"
	"masamong/internal/memory/search"
	"masamong/internal/memory/store"
)

// Person memory, write side (contract person-memory-v170 §2.1). Every path that writes a person claim —
// derivation from episode items, live extraction, "remember this" about someone else and the paid
// backfill — goes through savePersonClaims, inside the caller's write transaction. The gate re-reads
// everything a claim rests on under that transaction, so a deletion, an edit, a withdrawal, a forget or
// a hide that committed before it is never undone by a write that read the world earlier.

func init() {
	featureDDL = append(featureDDL, store.PersonClaimDDL...)
}

// savePersonClaims writes the claims that pass the gate and returns how many rows it inserted or
// upgraded. A claim that fails a check is skipped, never the transaction: the caller's other writes
// (an extraction's episodes) stand. The checks, per claim:
//
//   - shape: guild, Discord subject and speaker references (never kakao: or label:), a known kind, the
//     subject's {@ref} in a text of at most 120 runes, a topic of at most 20, at least one evidence id;
//   - a direct claim (subject = speaker) names nobody but its subject: one naming another person is what
//     the speaker said about them, never the speaker's own statement;
//   - the text writes out no known name of anyone but the subject (knownNames: every label person_alias
//     holds for the server, old ones included), outside its {@ref} tokens: such a person's forget, which
//     finds them by reference, would not reach it;
//   - evidence: every observation is a live human Discord line of this server, current (no pending
//     deletion or edit: store.ObservationCurrent), written by the speaker, with the text the writer read
//     (Lines) and not edited after it read it (ReadAt); all of it in one room;
//   - people: no tombstone on the subject, the speaker or anyone the text names; the subject has not
//     withdrawn profile, and none of them has withdrawn memory;
//   - person_memory_suppress: no forget or hide marker matches at or after the newest evidence time: all
//     (on the subject, the speaker or anyone the text names), the claim, the statement's text (another
//     writer citing other lines), for hearsay the topic, or a line the subject corrected an item of;
//   - no item a member corrected ("틀려": hidden in an episode never made again) rests on the same lines
//     and names the subject (the line rule, whatever the words), so a v1.6 correction is not undone by a
//     derivation or the backfill;
//   - an episode_item:<id> source is still an active item;
//   - the evidence index is written with indexCopy(guard=true), after a check that no key is blocked.
//
// The id is recomputed from guild, subject, speaker, kind, topic and evidence, so the same statement
// written by two paths is one row. An existing row keeps its state (a hidden claim stays hidden); a
// derived row (episode_item:) saying the same words on the same lines is taken over by a richer source.
func (s *Service) savePersonClaims(ctx context.Context, tx *sql.Tx, claims []store.PersonClaim) (int, error) {
	if len(claims) == 0 {
		return 0, nil
	}
	if !tableExists(tx, "person_claim") || !tableExists(tx, "memory_observations") {
		return 0, nil
	}
	memoryOut, err := withdrawnRefsTx(tx, privacy.Memory)
	if err != nil {
		return 0, err
	}
	profileOut, err := withdrawnRefsTx(tx, privacy.Profile)
	if err != nil {
		return 0, err
	}
	now := s.Clock.Now().UTC().Format(time.RFC3339)
	naive := s.naiveZone()
	names := s.knownNames()
	saved := 0
	for _, c := range claims {
		if err := ctx.Err(); err != nil {
			return saved, err
		}
		ok, err := s.personClaimPasses(tx, &c, memoryOut, profileOut, naive, names)
		if err != nil {
			return saved, err
		}
		if !ok {
			continue
		}
		n, err := writePersonClaim(tx, c, now)
		if err != nil {
			return saved, err
		}
		saved += n
	}
	return saved, nil
}

// withdrawnRefsTx are the person references of the accounts that withdrew scope.
func withdrawnRefsTx(tx *sql.Tx, scope string) (map[string]bool, error) {
	accounts, err := withdrawnTx(tx, scope)
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(accounts))
	for a := range accounts {
		out[personRef(a)] = true
	}
	return out, nil
}

// personClaimPasses applies the gate to one claim and fills its computed fields (id, normalized topic,
// observed_at, room, state). False means skip it. names are the server's known names (knownNames, one
// per write call).
func (s *Service) personClaimPasses(tx *sql.Tx, c *store.PersonClaim, memoryOut, profileOut map[string]bool, naive *time.Location, names *knownNames) (bool, error) {
	c.Text = strings.Join(strings.Fields(c.Text), " ")
	c.Topic = store.PersonTopic(c.Topic)
	c.Evidence = uniqueStrings(c.Evidence)
	slices.Sort(c.Evidence) // stored in order: the same lines are the same JSON
	switch {
	case c.GuildID == "" || c.GuildID == "0" || !store.DiscordPersonRef(c.SubjectRef) || !store.DiscordPersonRef(c.SpeakerRef),
		!slices.Contains(store.PersonKinds, c.Kind), c.Source == "", len(c.Evidence) == 0,
		c.Text == "" || utf8.RuneCountInString(c.Text) > store.PersonTextRunes,
		!strings.Contains(c.Text, "{@"+c.SubjectRef+"}"):
		return false, nil
	}
	switch c.Link {
	case store.LinkSelf, store.LinkMention, store.LinkReply, store.LinkName:
	default:
		return false, nil
	}
	if c.Link == store.LinkSelf && !c.Direct() {
		return false, nil
	}
	named := episodes.TextRefs(c.Text)
	if c.Direct() && slices.ContainsFunc(named, func(ref string) bool { return ref != c.SubjectRef }) {
		// a statement of one's own names only its subject: "{p1}가 전하길 {p2}는 …" filed under its speaker
		// is hearsay about p2, and as a direct claim it would be read server-wide as p1's own words
		return false, nil
	}
	if other, err := names.namesOther(tx, c.GuildID, c.SubjectRef, c.Text); err != nil || other {
		// a known name of someone else written out (not as a token): that person's forget would not reach
		// it, whoever wrote it (a renamed account's old label included)
		return false, err
	}
	people := uniqueStrings(append([]string{c.SubjectRef, c.SpeakerRef}, named...))
	for _, ref := range people {
		if !store.DiscordPersonRef(ref) || memoryOut[ref] {
			return false, nil
		}
		if blocked, err := store.SourceBlocked(tx, ref); err != nil || blocked {
			return false, err
		}
	}
	if profileOut[c.SubjectRef] {
		return false, nil
	}
	var readAt time.Time
	if c.ReadAt != "" {
		t, err := time.Parse(time.RFC3339Nano, c.ReadAt)
		if err != nil {
			return false, nil
		}
		readAt = t
	}
	var newest time.Time
	room := ""
	for _, id := range c.Evidence {
		var obsRoom, platform, account, kind, deleted, content, parsed, edited string
		err := tx.QueryRow(`SELECT room,platform,actor_account,record_kind,deleted_at,content,parsed_time,edited_at FROM memory_observations
			WHERE observation_id=? AND source_room=room`, id).Scan(&obsRoom, &platform, &account, &kind, &deleted, &content, &parsed, &edited)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if platform != "discord" || kind != corpus.HumanText || deleted != "" || strings.TrimSpace(content) == "" ||
			!strings.HasPrefix(obsRoom, "discord:"+c.GuildID+":") || account == "" || personRef(account) != c.SpeakerRef {
			return false, nil
		}
		if room != "" && obsRoom != room {
			return false, nil // one statement is made in one room
		}
		room = obsRoom
		if want, ok := c.Lines[id]; ok && strings.TrimSpace(content) != strings.TrimSpace(want) {
			return false, nil
		}
		if edited != "" && !readAt.IsZero() {
			if t, err := time.Parse(time.RFC3339Nano, edited); err != nil || t.After(readAt) {
				return false, nil
			}
		}
		if current, err := store.ObservationCurrent(tx, id); err != nil || !current {
			return false, err
		}
		t, ok := s.obsTime(parsed, naive)
		if !ok {
			return false, nil
		}
		if t.After(newest) {
			newest = t
		}
	}
	c.RoomID = room
	c.ObservedAt = newest.UTC().Format(store.PersonClaimStamp)
	c.ID = store.PersonClaimID(c.GuildID, c.SubjectRef, c.SpeakerRef, c.Kind, c.Topic, c.Evidence)
	if suppressed, err := personSuppressed(tx, *c); err != nil || suppressed {
		return false, err
	}
	if corrected, err := correctedLines(tx, c.SubjectRef, c.Evidence); err != nil || corrected {
		return false, err
	}
	if item, ok := strings.CutPrefix(c.Source, "episode_item:"); ok {
		var active bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM episode_item WHERE id=? AND state='active')`, item).Scan(&active); err != nil || !active {
			return false, err
		}
	}
	switch c.State {
	case "", store.PersonActive:
		c.State = store.PersonActive
		if s.guildPrivacy(c.GuildID).NoSensitive && c.Source != store.SourceExplicit {
			c.State = store.PersonPending // read only after the classifier passed it (an explicit fact was classified when it was asked for)
		}
	case store.PersonPending, store.PersonHidden:
	default:
		return false, nil
	}
	return true, nil
}

// personSuppressed reports whether a forget or hide marker covers the claim, set at or after the claim's
// newest evidence (an empty ObservedAt matches every marker): everything about or by anyone the claim
// names (subject, speaker, the people of its text), this claim, what it says (its text key) about the
// subject, the subject's hearsay topic, or a line of its evidence the subject corrected or forgot an item
// of (the line rule, lineScope). Someone it names who withdrew memory and agreed again covers everything
// up to that moment too (store.ReopenPerson).
func personSuppressed(tx *sql.Tx, c store.PersonClaim) (bool, error) {
	topic := ""
	if !c.Direct() && c.Topic != "" {
		topic = "topic:" + store.PersonTopicKey(c.Kind, c.Topic)
	}
	text := ""
	if c.Text != "" {
		text = "text:" + store.PersonTextKey(c.Text)
	}
	named, _ := json.Marshal(uniqueStrings(append([]string{c.SubjectRef, c.SpeakerRef}, episodes.TextRefs(c.Text)...)))
	lines := make([]string, 0, len(c.Evidence))
	for _, id := range uniqueStrings(c.Evidence) {
		lines = append(lines, lineScope(id))
	}
	scopes, _ := json.Marshal(lines)
	var hit bool
	err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM person_memory_suppress WHERE guild_id=?1 AND ?6<=before_ts AND (
		(scope='all' AND person_ref IN (SELECT value FROM json_each(?7)))
		OR (person_ref=?2 AND role='subject' AND (scope=?3 OR (?4<>'' AND scope=?4) OR (?5<>'' AND scope=?5)
			OR scope IN (SELECT value FROM json_each(?8))))))
		OR EXISTS(SELECT 1 FROM privacy_tombstones WHERE kind='agreed' AND source_id IN (SELECT value FROM json_each(?7)) AND ?6<=at)`,
		c.GuildID, c.SubjectRef, "claim:"+c.ID, topic, text, c.ObservedAt, string(named), string(scopes)).Scan(&hit)
	return hit, err
}

// correctedLines reports whether a member said an item about the subject on any of the lines is wrong:
// hidden, in an episode that is never made again from its lines (regen=3, explicit.go). v1.6 recorded
// corrections only this way, without person markers. The line rule: every statement about the subject
// from those lines is refused, whatever its words (a correction said in other words is the same fact).
// Known limit: a second fact of the same message is refused with it.
func correctedLines(tx *sql.Tx, subject string, evidence []string) (bool, error) {
	if len(evidence) == 0 || !tableExists(tx, "episode_item") {
		return false, nil
	}
	raw, _ := json.Marshal(evidence)
	var hit bool
	err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM evidence_refs r JOIN episode_item i ON i.id=r.holder_id JOIN channel_episode e ON e.id=i.episode_id
		WHERE r.holder_kind=? AND r.source_id IN (SELECT value FROM json_each(?)) AND i.state='hidden' AND e.regen=3 AND instr(i.text,?)>0)`,
		store.HolderEpisodeItem, string(raw), "{@"+subject+"}").Scan(&hit)
	return hit, err
}

// writePersonClaim inserts a claim that passed the gate, or hands a derived row with the same id to a
// richer source, and indexes its evidence. It returns 1 when a row was written.
//
// A derived row and a richer one saying the same words on the same lines (an explicit fact and the item
// it was saved as) are one statement: the richer one replaces the derived twin (a hidden twin stays
// hidden), and a derived write is skipped while a richer twin exists.
func writePersonClaim(tx *sql.Tx, c store.PersonClaim, now string) (int, error) {
	refs := uniqueStrings(append([]string{c.SubjectRef, c.SpeakerRef}, episodes.TextRefs(c.Text)...))
	keys, err := copySources(tx, c.Evidence, refs)
	if err != nil {
		return 0, err
	}
	if blocked, err := store.SourcesBlocked(tx, keys); err != nil || blocked {
		return 0, err
	}
	derived := strings.HasPrefix(c.Source, "episode_item:")
	ev, _ := json.Marshal(c.Evidence)
	var source, state string
	err = tx.QueryRow(`SELECT source,state FROM person_claim WHERE id=?`, c.ID).Scan(&source, &state)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		twins, err := claimTwins(tx, c, string(ev))
		if err != nil {
			return 0, err
		}
		for _, t := range twins {
			if derived && !t.derived {
				return 0, nil // a richer source already holds the statement
			}
		}
		for _, t := range twins {
			if derived || !t.derived {
				continue
			}
			if t.state == store.PersonHidden {
				c.State = store.PersonHidden
			}
			if err := deletePersonClaimTx(tx, t.id); err != nil {
				return 0, err
			}
		}
		if _, err := tx.Exec(`INSERT INTO person_claim(id,guild_id,subject_ref,speaker_ref,kind,topic,text,evidence,observed_at,room_id,source,link,state,created_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, c.ID, c.GuildID, c.SubjectRef, c.SpeakerRef, c.Kind, c.Topic, c.Text, string(ev), c.ObservedAt, c.RoomID,
			c.Source, c.Link, c.State, now); err != nil {
			return 0, err
		}
	case err != nil:
		return 0, err
	case strings.HasPrefix(source, "episode_item:") && !derived:
		// the same statement, now from a richer source: no longer derived. A row still waiting for the
		// classifier takes the new source's state (an explicit fact was classified when it was asked for);
		// a hidden row stays hidden.
		if state == store.PersonPending {
			state = c.State
		}
		if _, err := tx.Exec(`UPDATE person_claim SET source=?,link=?,state=? WHERE id=?`, c.Source, c.Link, state, c.ID); err != nil {
			return 0, err
		}
	case strings.HasPrefix(source, "episode_item:") && strings.HasPrefix(c.Source, "episode_item:") && source != c.Source:
		// an item made again (a regenerated episode): the statement now rests on the new item once the
		// old one is gone; the row keeps its state
		var active bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM episode_item WHERE id=? AND state='active')`, strings.TrimPrefix(source, "episode_item:")).Scan(&active); err != nil || active {
			return 0, err
		}
		if _, err := tx.Exec(`UPDATE person_claim SET text=?,source=? WHERE id=?`, c.Text, c.Source, c.ID); err != nil {
			return 0, err
		}
	default:
		return 0, nil // already written: idempotent
	}
	if err := indexCopy(tx, store.HolderPersonClaim, c.ID, keys, true); err != nil {
		return 0, err
	}
	return 1, nil
}

type claimTwin struct {
	id, state string
	derived   bool
}

// claimTwins are the other rows of the same speaker about the same subject with the same words on the
// same lines.
func claimTwins(tx *sql.Tx, c store.PersonClaim, evidence string) ([]claimTwin, error) {
	rows, err := tx.Query(`SELECT id,state,source FROM person_claim WHERE guild_id=? AND subject_ref=? AND speaker_ref=? AND text=? AND evidence=? AND id<>?`,
		c.GuildID, c.SubjectRef, c.SpeakerRef, c.Text, evidence, c.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []claimTwin
	for rows.Next() {
		var t claimTwin
		var source string
		if err := rows.Scan(&t.id, &t.state, &source); err != nil {
			return nil, err
		}
		t.derived = strings.HasPrefix(source, "episode_item:")
		out = append(out, t)
	}
	return out, rows.Err()
}

// deletePersonClaimTx removes one claim and its evidence index.
func deletePersonClaimTx(tx *sql.Tx, id string) error {
	if _, err := tx.Exec(`DELETE FROM evidence_refs WHERE holder_kind=? AND holder_id=?`, store.HolderPersonClaim, id); err != nil {
		return err
	}
	_, err := tx.Exec(`DELETE FROM person_claim WHERE id=?`, id)
	return err
}

// deleteClaimsCiting deletes the claims whose evidence index holds any of keys (observation ids, native
// message ids or person references) and returns how many went.
func deleteClaimsCiting(tx *sql.Tx, keys []string) (int, error) {
	if len(keys) == 0 {
		return 0, nil
	}
	raw, _ := json.Marshal(uniqueStrings(keys))
	return deleteClaimsWhere(tx, `SELECT DISTINCT holder_id FROM evidence_refs WHERE holder_kind=? AND source_id IN (SELECT value FROM json_each(?))`,
		store.HolderPersonClaim, string(raw))
}

// deleteClaimsOf deletes a person's claims in one server (every server when guild is ""): the ones
// about them, and with speaker also the ones they said about others and the ones naming them in the text.
func deleteClaimsOf(tx *sql.Tx, guild, ref string, speaker bool) (int, error) {
	if ref == "" || !tableExists(tx, "person_claim") {
		return 0, nil
	}
	q := `SELECT id FROM person_claim WHERE (subject_ref=?1 OR (?2 AND (speaker_ref=?1 OR instr(text,'{@'||?1||'}')>0)))`
	args := []any{ref, speaker}
	if guild != "" {
		q += ` AND guild_id=?3`
		args = append(args, guild)
	}
	return deleteClaimsWhere(tx, q, args...)
}

// deleteClaimsWhere deletes the claims whose ids the query returns.
func deleteClaimsWhere(tx *sql.Tx, query string, args ...any) (int, error) {
	rows, err := tx.Query(query, args...)
	if err != nil {
		return 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return 0, err
	}
	for _, id := range ids {
		if err := deletePersonClaimTx(tx, id); err != nil {
			return 0, err
		}
	}
	return len(ids), nil
}

// knownNames are the names people of servers were seen under, read from person_alias once per server and
// write call (every label of every room, a renamed account's old labels included): the write gate refuses
// a claim whose text writes out, outside its {@ref} tokens, the name of anyone but its subject. A name is
// matched as a chat turn matches it (search.NameMatcher: a whole word, or the word plus a particle or an
// honorific), case-folded.
type knownNames struct {
	matches func(string, string) bool
	guilds  map[string]*guildNames
}

type guildNames struct {
	refs map[string]map[string]bool // folded label → the people seen under it
}

// knownNames starts the per-call cache of known names.
func (s *Service) knownNames() *knownNames {
	doc := s.Doc()
	return &knownNames{matches: search.NameMatcher(lang.MergeSearch(append(slices.Clone(doc.Memory.Languages), "ko", "ja"), doc.BotNames())),
		guilds: map[string]*guildNames{}}
}

// load reads the server's labels once.
func (k *knownNames) load(tx *sql.Tx, guild string) (*guildNames, error) {
	if g, ok := k.guilds[guild]; ok {
		return g, nil
	}
	g := &guildNames{refs: map[string]map[string]bool{}}
	if tableExists(tx, "person_alias") {
		rows, err := tx.Query(`SELECT DISTINCT person_ref,folded FROM person_alias WHERE guild_id=?`, guild)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var ref, label string
			if err := rows.Scan(&ref, &label); err != nil {
				rows.Close()
				return nil, err
			}
			if label = strings.TrimSpace(label); label == "" || utf8.RuneCountInString(label) > maxNameRunes {
				continue // never matched by a chat turn either
			}
			if g.refs[label] == nil {
				g.refs[label] = map[string]bool{}
			}
			g.refs[label][ref] = true
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	k.guilds[guild] = g
	return g, nil
}

// namesOther reports whether text writes out, outside its {@ref} tokens, a known name of a person other
// than subject (a name the subject shares with someone else counts: whose it is cannot be told). A nil
// cache checks nothing.
func (k *knownNames) namesOther(tx *sql.Tx, guild, subject, text string) (bool, error) {
	if k == nil || text == "" {
		return false, nil
	}
	g, err := k.load(tx, guild)
	if err != nil || len(g.refs) == 0 {
		return false, err
	}
	lower := strings.ToLower(text)
	runes := []rune(lower)
	offsets := make([]int, 0, len(runes)+1) // byte offset of each rune, and the end
	for i := range lower {
		offsets = append(offsets, i)
	}
	offsets = append(offsets, len(lower))
	for i := range runes {
		if i > 0 && (unicode.IsLetter(runes[i-1]) || unicode.IsDigit(runes[i-1])) {
			continue // a name starts a word
		}
		for j := i + 2; j <= min(len(runes), i+maxNameRunes); j++ {
			label := lower[offsets[i]:offsets[j]]
			who := g.refs[label]
			if len(who) == 0 || (len(who) == 1 && who[subject]) {
				continue
			}
			if literalName(lower, label, offsets[i], k.matches) == offsets[i] {
				return true, nil
			}
		}
	}
	return false, nil
}
