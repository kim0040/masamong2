package application

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"masamong/internal/action"
	"masamong/internal/errcode"
	"masamong/internal/features/privacy"
	"masamong/internal/memory/store"
	"masamong/internal/storage"
)

// Purpose-scoped consent (internal/features/privacy explains the scopes). privacy.consent is the one
// Action: a person changes their own consent from Discord (the invoker's ID is the subject, nobody can
// decide for someone else there); the operator can look everything up in the console and record a
// withdrawal a person asked for in person. Every change is kept in consent_audit, which feature data
// deletion does not touch.

// featureDDL are tables added after the TiDB backend was disabled (storage.TiDBEnabled): SQLite only.
// If TiDB comes back they need TiDB DDL next to them.
var featureDDL = []string{
	`CREATE TABLE IF NOT EXISTS consent_state (
		user_id TEXT NOT NULL,
		scope TEXT NOT NULL,
		status TEXT NOT NULL,
		policy_version TEXT NOT NULL DEFAULT '',
		granted_at TEXT NOT NULL DEFAULT '',
		withdrawn_at TEXT NOT NULL DEFAULT '',
		updated_at TEXT NOT NULL,
		PRIMARY KEY(user_id, scope)
	)`,
	`CREATE TABLE IF NOT EXISTS consent_audit (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id TEXT NOT NULL,
		scope TEXT NOT NULL,
		status TEXT NOT NULL,
		policy_version TEXT NOT NULL,
		via TEXT NOT NULL,
		at TEXT NOT NULL
	)`,
	`CREATE INDEX IF NOT EXISTS idx_consent_audit_user ON consent_audit(user_id, id)`,
}

func migrateFeatures(st *storage.Store) error {
	if !st.IsSQLite() {
		return nil
	}
	for _, q := range featureDDL {
		if _, err := st.DB.Exec(q); err != nil {
			return fmt.Errorf("feature tables: %w", err)
		}
	}
	return migrateUpdateNews(st)
}

// scopeWords are the words for each consent scope in every loaded language
// (privacy.scope.<scope>.aliases in the message catalogs).
func (s *Service) scopeWords() map[string]string {
	out := map[string]string{}
	for _, p := range privacy.Policies() {
		for _, loc := range s.I18n.Locales() {
			// the name the cards show is a word for it as well
			label, _ := s.I18n.Lookup(loc, "privacy.scope."+p.Scope)
			words, _ := s.I18n.Lookup(loc, "privacy.scope."+p.Scope+".aliases")
			for _, w := range append(strings.Split(words, ","), label) {
				if w = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(w), " ", "")); w != "" {
					out[w] = p.Scope
				}
			}
		}
	}
	return out
}

// optOutCache caches who withdrew consent to being remembered, and up to when what an account wrote stays out
// (read on every captured message; Service.optOutIDs).
type optOutCache struct {
	mu     sync.RWMutex
	loaded bool
	ids    map[string]bool
	until  map[string]time.Time // the times of the accounts' tombstones (store.AccountBlocked)
}

func (s *Service) optOuts() *optOutCache { return &s.optOutIDs }

// reread makes the next check read the consents again: one of them has changed.
func (c *optOutCache) reread() {
	c.mu.Lock()
	c.loaded = false
	c.mu.Unlock()
}

// MemoryAllowed reports whether a Discord account's messages may be stored and searched (the account
// has not withdrawn consent to being remembered).
func (s *Service) MemoryAllowed(accountID string) bool {
	withdrawn, _ := s.memoryConsent(accountID)
	return !withdrawn
}

// remembersMessage is MemoryAllowed for one message: after a person agreed again, what they wrote before that stays out,
// as it does in the store (store.AccountBlocked).
func (s *Service) remembersMessage(accountID, messageID string) bool {
	withdrawn, until := s.memoryConsent(accountID)
	return !withdrawn && (until.IsZero() || store.WrittenAfter(messageID, until))
}

// memoryConsent is whether the account has withdrawn consent to being remembered now, and up to when what it wrote stays
// out all the same (zero: no such time).
func (s *Service) memoryConsent(accountID string) (withdrawn bool, until time.Time) {
	if accountID == "" || s.Store == nil {
		return false, until
	}
	c := s.optOuts()
	c.mu.RLock()
	if c.loaded {
		defer c.mu.RUnlock()
		return c.ids[accountID], c.until[accountID]
	}
	c.mu.RUnlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.loaded {
		c.ids, c.until = map[string]bool{}, map[string]time.Time{}
		if db, err := s.adminDB(); err == nil {
			c.loaded = c.read(db) == nil
		}
	}
	return c.ids[accountID], c.until[accountID]
}

func (c *optOutCache) read(db *storage.Store) error {
	each := func(add func(id, at string), query string, args ...any) error {
		rows, err := db.DB.Query(query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, at string
			if rows.Scan(&id, &at) == nil {
				add(id, at)
			}
		}
		return rows.Err()
	}
	err := each(func(id, _ string) { c.ids[id] = true },
		`SELECT user_id,'' FROM consent_state WHERE scope=? AND status=?`, privacy.Memory, privacy.Withdrawn)
	if err != nil || !db.IsSQLite() {
		return err
	}
	return each(func(id, at string) {
		until, err := time.Parse(time.RFC3339Nano, at)
		if c.until[id] = until; err != nil {
			c.ids[id] = true // which of their messages it refuses cannot be told: all of them
		}
	}, `SELECT source_id,at FROM privacy_tombstones WHERE kind='account'`)
}

// ConsentAllows reports whether a feature may use a person's data under the current policy.
func (s *Service) ConsentAllows(userID, scope string) bool {
	p, ok := privacy.Get(scope)
	if !ok {
		return false
	}
	st, err := s.consentState(userID, scope)
	if err != nil {
		return false
	}
	return p.Allows(st)
}

func (s *Service) consentState(userID, scope string) (privacy.State, error) {
	db, err := s.adminDB()
	if err != nil {
		return privacy.State{}, err
	}
	st := privacy.State{Scope: scope}
	err = db.Reader().QueryRow(`SELECT status, policy_version, granted_at, withdrawn_at, updated_at FROM consent_state WHERE user_id=? AND scope=?`,
		userID, scope).Scan(&st.Status, &st.Version, &st.GrantedAt, &st.WithdrawnAt, &st.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return st, nil
	}
	return st, err
}

// setConsent records a decision (and its audit row) and applies what it means right away.
func (s *Service) setConsent(userID, scope, status, via string) (privacy.State, error) {
	return s.setConsentAsked(userID, scope, status, via, s.Clock.Now())
}

// setConsentAsked is setConsent for a decision the person made at asked. A person who withdrew their consent to being
// remembered and agrees again is remembered from that moment on: the account's tombstone moves there. Agreeing when they
// have agreed already moves nothing.
func (s *Service) setConsentAsked(userID, scope, status, via string, asked time.Time) (privacy.State, error) {
	p, _ := privacy.Get(scope)
	db, err := s.adminDB()
	if err != nil {
		return privacy.State{}, err
	}
	if scope == privacy.Memory && status == privacy.Withdrawn {
		if _, err := store.Open(db); err != nil {
			return privacy.State{}, err
		}
	}
	now := store.ConsentTime(s.Clock.Now())
	err = db.WithWriter(func(tx *sql.Tx) error {
		if scope == privacy.Memory && status == privacy.Withdrawn {
			if err := s.withdrawalIntent(tx, userID); err != nil {
				return err
			}
		}
		if status == privacy.Granted {
			// a pilot purge a withdrawal could not run goes first, while the person is still withdrawn: the
			// grant must not bring the stored copy back (a failure refuses the grant, to be asked again)
			if err := s.pbPurgePendingTx(tx, ""); err != nil {
				return err
			}
		}
		granted, withdrawn := "", ""
		if status == privacy.Granted {
			granted = store.ConsentTime(asked)
		} else {
			withdrawn = now
		}
		if scope == privacy.Memory && status == privacy.Granted {
			var before string
			if err := tx.QueryRow(`SELECT status FROM consent_state WHERE user_id=? AND scope=?`, userID, scope).Scan(&before); err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			switch before {
			case privacy.Withdrawn:
				if err := store.AgreeAgain(tx, userID, asked); err != nil {
					return err
				}
			case privacy.Granted:
				granted = "" // the time they agreed at stays
			}
		}
		if _, err := tx.Exec(`INSERT INTO consent_state(user_id, scope, status, policy_version, granted_at, withdrawn_at, updated_at) VALUES(?,?,?,?,?,?,?)
			ON CONFLICT(user_id, scope) DO UPDATE SET status=excluded.status, policy_version=excluded.policy_version,
			granted_at=CASE WHEN excluded.granted_at<>'' THEN excluded.granted_at ELSE consent_state.granted_at END,
			withdrawn_at=CASE WHEN excluded.withdrawn_at<>'' THEN excluded.withdrawn_at ELSE consent_state.withdrawn_at END,
			updated_at=excluded.updated_at`, userID, scope, status, p.Version, granted, withdrawn, now); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO consent_audit(user_id, scope, status, policy_version, via, at) VALUES(?,?,?,?,?,?)`,
			userID, scope, status, p.Version, via, now); err != nil {
			return err
		}
		// a withdrawn person's words leave the paid backfill's stored pilot answers in every server: only the
		// facts that name them, and a failure there never holds back the withdrawal
		if status == privacy.Withdrawn && (scope == privacy.Memory || scope == privacy.Profile) {
			return s.pbRecheckSoftTx(tx, "", "withdrawal", 1, func() error { return s.pbRecheckPersonTx(tx, personRef(userID)) })
		}
		return nil
	})
	if err != nil {
		return privacy.State{}, err
	}
	if scope == privacy.Memory {
		s.optOuts().reread()
	}
	s.emit("privacy", scope, map[string]any{"status": status})
	return s.consentState(userID, scope)
}

// decideConsent records a decision. Consent and its tombstone commit while late turn writes are
// serialized with the decision; existing records are cleared in resumable batches outside the lock.
func (s *Service) decideConsent(userID, scope, status, via string) (privacy.State, error) {
	st, _, err := s.decideConsentAsked(userID, scope, status, via, time.Time{})
	return st, err
}

// decideConsentAsked is decideConsent for a decision Discord gave a time (zero: it did not). Requests are handled side by
// side, so an agreement can come here after a withdrawal the person made later: it is out of date and changes nothing
// (applied is false). An older withdrawal that comes after an agreement still counts, which keeps nothing they may not
// want kept: they are told so, and can agree again.
func (s *Service) decideConsentAsked(userID, scope, status, via string, asked time.Time) (st privacy.State, applied bool, err error) {
	s.privacyMu.Lock()
	defer s.privacyMu.Unlock()
	key := scope + ":" + userID
	if asked.IsZero() {
		st, err = s.setConsent(userID, scope, status, via)
		return st, true, err
	}
	if status == privacy.Granted && asked.Before(s.withdrawnAsked[key]) {
		st, err = s.consentState(userID, scope)
		return st, false, err
	}
	st, err = s.setConsentAsked(userID, scope, status, via, asked)
	if err == nil && status == privacy.Withdrawn && asked.After(s.withdrawnAsked[key]) {
		if s.withdrawnAsked == nil {
			s.withdrawnAsked = map[string]time.Time{}
		}
		s.withdrawnAsked[key] = asked
	}
	return st, true, err
}

// askedAt is when a person asked for something: Discord's time of the command, the message or the button press the
// request came from. Zero for a request from elsewhere.
func askedAt(req action.Request) time.Time {
	if req.Invoker == nil {
		return time.Time{}
	}
	at, _ := store.MessageTime(req.RequestID)
	return at
}

// afterWithdraw deletes what a feature kept about a person who just withdrew its scope (memory has its
// own durable withdrawal job).
func (s *Service) afterWithdraw(ctx context.Context, userID, scope string) error {
	switch scope {
	case privacy.Participation:
		// what collect mode recorded about them goes now: it was kept only with their agreement
		s.dropCollected(ctx, userID)
	case privacy.Profile:
		return s.dropProfile(ctx, userID)
	}
	return nil
}

// privacyConsent is the privacy.consent Action.
//
//	{}                                  the invoker's states (Discord) / every recorded state (console)
//	{user_id}                           one person's states (console)
//	{scope, decision: grant|withdraw}   change a decision (Discord: always the invoker's own)
func (s *Service) privacyConsent(req action.Request) action.Result {
	return s.privacyConsentContext(context.Background(), req)
}

func (s *Service) privacyConsentContext(ctx context.Context, req action.Request) action.Result {
	in := inputMap(req)
	userID := strVal(in, "user_id", "")
	via := "console"
	if req.Invoker != nil && req.Invoker.UserID != "" {
		// from Discord a person only ever sees and changes their own consent
		userID, via = req.Invoker.UserID, "discord"
	}
	decision := strVal(in, "decision", "")
	scope := ""
	if raw := strVal(in, "scope", ""); raw != "" {
		sc, ok := privacy.Normalize(raw, s.scopeWords())
		if !ok {
			var names []string
			for _, p := range privacy.Policies() {
				names = append(names, s.msg(req, "privacy.scope."+p.Scope))
			}
			return s.refuse(req, errcode.InvalidInput, "privacy.scope_unknown", "list", strings.Join(names, ", "))
		}
		scope = sc
	}
	if decision == "" {
		if userID == "" {
			return s.consentList(req)
		}
		return s.consentOf(req, userID, scope)
	}
	if userID == "" || scope == "" {
		return action.Fail(req, errcode.InvalidInput, "generic.error", s.msg(req, "generic.error"), nil)
	}
	var status string
	switch decision {
	case "grant":
		status = privacy.Granted
		if via == "console" {
			// agreeing is the person's own act: the operator can record a withdrawal, never a grant
			return action.Fail(req, errcode.PermissionDenied, "privacy.grant_self_only", s.msg(req, "privacy.grant_self_only"), nil)
		}
		if !boolVal(in, "confirmed") {
			// the person reads the policy first and agrees with its button (privacy:grant:<scope>)
			return s.consentNotice(req, userID, scope)
		}
	case "withdraw":
		status = privacy.Withdrawn
	default:
		return action.Fail(req, errcode.InvalidInput, "generic.error", s.msg(req, "generic.error"), nil)
	}
	st, applied, err := s.decideConsentAsked(userID, scope, status, via, askedAt(req))
	if err != nil {
		s.Log.Error("privacy: consent save failed", "err", err)
		return action.Fail(req, errcode.IO, "generic.error", s.msg(req, "generic.error"), nil)
	}
	if !applied {
		return s.consentNotice(req, userID, scope) // what holds now, and the button to change it
	}
	out := map[string]any{"user_id": userID, "scope": scope, "state": st, "changed": true}
	name := s.msg(req, "privacy.scope."+scope)
	card := action.Card{Title: s.msg(req, "privacy.card.granted", "scope", name), Ephemeral: true}
	if status == privacy.Withdrawn {
		card.Title, card.Tone = s.msg(req, "privacy.card.withdrawn", "scope", name), "neutral"
		switch scope {
		case privacy.Participation, privacy.Profile: // nothing of theirs waits to be used again
			card.Text = s.msg(req, "privacy.card.withdrawn_"+scope)
		default:
			card.Text = s.msg(req, "privacy.card.withdrawn_kept")
		}
	}
	if scope == privacy.Memory && status == privacy.Withdrawn {
		// copies of their messages in turns, reviews and eval runs: queued before the messages go,
		// because copies that kept only text are found by it
		db, err := s.adminDB()
		if err != nil {
			return s.failErr(req, errcode.IO, "error.storage", err, out)
		}
		n, err := s.processWithdrawal(ctx, db, redactionJob{User: userID, Ref: personRef(userID), At: s.Clock.Now().UTC().Format(time.RFC3339Nano)})
		if err != nil {
			return s.failErr(req, errcode.IO, "error.storage", err, out)
		}
		out["removed_messages"] = n
		card.Text = s.msg(req, "privacy.card.memory_off")
		if n > 0 {
			card.Text = s.msg(req, "privacy.card.memory_removed", "n", n)
		}
		s.kickRedaction()
		if s.practice {
			s.drainRedactions(context.Background())
		}
		if err := s.applyPracticePrivacy(func(p *Service) error {
			raw, _ := json.Marshal(map[string]any{"user_id": userID, "scope": "memory", "decision": "withdraw"})
			res := p.privacyConsent(action.Request{Action: "privacy.consent", Input: raw, Locale: req.Locale})
			if !res.OK {
				return res.Error
			}
			return nil
		}); err != nil {
			return s.failErr(req, errcode.IO, "error.storage", err, out)
		}
	}
	if scope == privacy.Memory && status == privacy.Granted {
		s.kickRedaction() // what is about them may be kept again once their withdrawal has erased the rest (reopenAgreed)
		if s.practice {
			s.drainRedactions(ctx)
		}
	}
	if status == privacy.Withdrawn {
		if err := s.afterWithdraw(ctx, userID, scope); err != nil { // asking again deletes it again
			return s.failErr(req, errcode.IO, "error.storage", err, out)
		}
	}
	if status == privacy.Withdrawn && scope != privacy.Memory && scope != privacy.Participation && scope != privacy.Profile {
		out["kept_data"] = true // the feature's data stays until its delete command; agreeing again resumes
	}
	return action.WithCard(action.OK(req, out), card)
}

// Practice is a second DB under this instance's root. Redact imported copies there too, reusing an
// active service so its index/cache is invalidated, or opening only the existing DB when it is idle.
// Unrelated instance roots and the operator's original import files are outside this ownership.
func (s *Service) applyPracticePrivacy(fn func(*Service) error) error {
	if s.practice {
		return nil
	}
	root := PracticeRoot(s.DataRoot)
	if ok, err := applyToOpenPractice(root, fn); ok {
		return err
	}
	path := filepath.Join(root, "masamong.db")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	st, err := storage.Open(path)
	if err != nil {
		return err
	}
	p := &Service{DataRoot: root, Store: st, Clock: s.Clock, I18n: s.I18n, Log: s.Log, practice: true, watchers: map[chan Event]struct{}{}}
	defer p.Close()
	// Known limit: a practice instance that finishes opening while this change goes to its database
	// directly keeps what it read before the change (its consent cache, its live lines) until it is
	// reopened. Replaying the change on it would write a withdrawal or deletion twice (review round 2).
	return fn(p)
}

// applyToOpenPractice runs fn on an open practice service of root, newest first, skipping one that is
// closing or refuses new work. ok is false when none took it.
func applyToOpenPractice(root string, fn func(*Service) error) (ok bool, err error) {
	for _, target := range openPractices.open(root) {
		if _, done, admitted := target.beginWork(context.Background()); admitted {
			defer done()
			return true, fn(target)
		}
	}
	return false, nil
}

// consentNotice shows a policy and the button that records agreement to it.
func (s *Service) consentNotice(req action.Request, userID, scope string) action.Result {
	p, _ := privacy.Get(scope)
	st, _ := s.consentState(userID, scope)
	name := s.msg(req, "privacy.scope."+scope)
	out := map[string]any{"user_id": userID, "scope": scope, "needs_confirmation": !p.Allows(st) || p.OptOut, "state": st}
	card := action.Card{Title: s.msg(req, "privacy.card.notice_title", "scope", name, "version", p.Version), Text: s.msg(req, "privacy."+scope+".notice"),
		Tone: "neutral", Ephemeral: true}
	switch {
	case p.OptOut && st.Status == privacy.Withdrawn:
		// a withdrawn opt-out scope can be turned back on (LIVE-06)
		card.Buttons = []action.CardButton{{ID: "privacy:grant:" + scope, Label: s.msg(req, "privacy.card.agree"), Style: "success"}}
		card.Footer = s.msg(req, "privacy.card.regrant")
	case p.OptOut:
		// opt-out scopes need no agreement: they apply until withdrawn
		card.Footer = s.msg(req, "privacy.card."+scope+"_default")
	case p.Allows(st):
		card.Footer = s.msg(req, "privacy.card.already")
	default:
		card.Buttons = []action.CardButton{{ID: "privacy:grant:" + scope, Label: s.msg(req, "privacy.card.agree"), Style: "success"}}
		if p.Stale(st) {
			card.Footer = s.msg(req, "privacy.card.stale")
		}
	}
	return action.WithCard(action.OK(req, out), card)
}

func (s *Service) consentOf(req action.Request, userID, only string) action.Result {
	if only != "" && req.Invoker != nil {
		return s.consentNotice(req, userID, only)
	}
	var states []map[string]any
	card := action.Card{Title: s.msg(req, "privacy.card.status_title"), Tone: "neutral", Ephemeral: true, Footer: s.msg(req, "privacy.card.status_help")}
	for _, p := range privacy.Policies() {
		if only != "" && p.Scope != only {
			continue
		}
		st, err := s.consentState(userID, p.Scope)
		if err != nil {
			s.Log.Error("privacy: consent state read failed", "err", err)
			return action.Fail(req, errcode.IO, "generic.error", s.msg(req, "generic.error"), nil)
		}
		states = append(states, map[string]any{"scope": p.Scope, "opt_out": p.OptOut, "current_version": p.Version,
			"state": st, "allows": p.Allows(st), "stale": p.Stale(st), "notice": s.msg(req, "privacy."+p.Scope+".notice")})
		label := "privacy.state.none"
		switch {
		case p.OptOut && st.Status != privacy.Withdrawn:
			label = "privacy.state.on_default"
		case p.Stale(st):
			label = "privacy.state.stale"
		case st.Status == privacy.Granted:
			label = "privacy.state.granted"
		case st.Status == privacy.Withdrawn:
			label = "privacy.state.withdrawn"
		}
		card.Fields = append(card.Fields, action.CardField{Name: s.msg(req, "privacy.scope."+p.Scope), Value: s.msg(req, label), Inline: true})
	}
	return action.WithCard(action.OK(req, map[string]any{"user_id": userID, "scopes": states}), card)
}

// consentList is every recorded decision (console), newest first, with recent audit rows.
func (s *Service) consentList(req action.Request) action.Result {
	db, err := s.adminDB()
	if err != nil {
		s.Log.Error("privacy: database unavailable", "err", err)
		return action.Fail(req, errcode.IO, "generic.error", s.msg(req, "generic.error"), nil)
	}
	rows, err := db.Reader().Query(`SELECT user_id, scope, status, policy_version, granted_at, withdrawn_at, updated_at FROM consent_state ORDER BY updated_at DESC LIMIT 500`)
	if err != nil {
		s.Log.Error("privacy: consent list read failed", "err", err)
		return action.Fail(req, errcode.IO, "generic.error", s.msg(req, "generic.error"), nil)
	}
	defer rows.Close()
	records := []map[string]any{}
	for rows.Next() {
		var user string
		var st privacy.State
		if err := rows.Scan(&user, &st.Scope, &st.Status, &st.Version, &st.GrantedAt, &st.WithdrawnAt, &st.UpdatedAt); err != nil {
			s.Log.Error("privacy: consent list scan failed", "err", err)
			return action.Fail(req, errcode.IO, "generic.error", s.msg(req, "generic.error"), nil)
		}
		p, _ := privacy.Get(st.Scope)
		records = append(records, map[string]any{"user_id": user, "state": st, "allows": p.Allows(st), "stale": p.Stale(st)})
	}
	policies := []map[string]any{}
	for _, p := range privacy.Policies() {
		policies = append(policies, map[string]any{"scope": p.Scope, "version": p.Version, "opt_out": p.OptOut, "notice": s.msg(req, "privacy."+p.Scope+".notice")})
	}
	return action.OK(req, map[string]any{"records": records, "policies": policies})
}

// forgetPerson removes what the console's records kept of a person who withdrew memory consent: the
// text of their messages in the turn history and the participation log (collected rows hold no text but
// are about them, so they are deleted), their reply ratings, and their message counts for the activity
// ranking (activity_counts holds their account id and the name they used). The rest of each record (when, which channel, the outcome, the bot's reply) stays. Records written before
// speaker references were kept have none and go with retention.turn_detail. These are indexed updates;
// copies of their messages inside other people's turns are erased by the durable withdrawal job.
func (s *Service) forgetPerson(ctx context.Context, userID string) error {
	ref := personRef(userID)
	s.liveForget(userID)
	s.forgetThreadOwner(userID)
	db, err := s.adminDB()
	if err != nil || ref == "" {
		return err
	}
	if _, err := db.DB.Exec(`DELETE FROM reminder_context WHERE author_id=? AND `+withdrawnSQL("message_id", "author_id"), userID); err != nil {
		s.Log.Warn("privacy: reminder context lines not deleted", "err", err.Error())
	}
	for _, q := range []string{
		`UPDATE turn_log SET body=json_set(body, '$.message', '', '$.speaker', '', '$.message_deleted', json('true')) WHERE rowid IN (SELECT rowid FROM turn_log WHERE speaker_ref=? AND (COALESCE(json_extract(body,'$.message'),'')<>'' OR COALESCE(json_extract(body,'$.speaker'),'')<>'' OR COALESCE(json_extract(body,'$.message_deleted'),0)=0) LIMIT ?)`,
		`DELETE FROM participation_log WHERE rowid IN (SELECT rowid FROM participation_log WHERE author_ref=? AND mode='collect' LIMIT ?)`,
		`UPDATE participation_log SET message='',draft='' WHERE rowid IN (SELECT rowid FROM participation_log WHERE author_ref=? AND (message<>'' OR draft<>'') LIMIT ?)`,
		`DELETE FROM turn_feedback WHERE rowid IN (SELECT rowid FROM turn_feedback WHERE user_hash=? LIMIT ?)`,
		`DELETE FROM conversation_log WHERE rowid IN (SELECT rowid FROM conversation_log WHERE author_ref=? LIMIT ?)`,
	} {
		if _, err := s.batched(ctx, func() (int64, error) {
			result, err := db.DB.ExecContext(ctx, q, ref, pruneBatch)
			if err != nil {
				return 0, err
			}
			return result.RowsAffected()
		}); err != nil {
			s.Log.Warn("privacy: record not cleared", "err", err.Error())
			return err
		}
	}
	// the activity ranking's counts are keyed by the account id itself, not a reference; without this
	// they would leave only with retention.turn_days, or never with turn_days -1
	if _, err := s.batched(ctx, func() (int64, error) {
		result, err := db.DB.ExecContext(ctx, `DELETE FROM activity_counts WHERE rowid IN (SELECT rowid FROM activity_counts WHERE user_id=? LIMIT ?)`, userID, pruneBatch)
		if err != nil {
			return 0, err
		}
		return result.RowsAffected()
	}); err != nil {
		s.Log.Warn("privacy: activity counts not cleared", "err", err.Error())
		return err
	}
	return nil
}

// dropCollected deletes the rows collect mode recorded about a person (they hold no text, only IDs and
// features) when they withdraw participation consent.
func (s *Service) dropCollected(ctx context.Context, userID string) {
	db, err := s.adminDB()
	ref := personRef(userID)
	if err != nil || ref == "" {
		return
	}
	if _, err := s.batched(ctx, func() (int64, error) {
		result, err := db.DB.ExecContext(ctx, `DELETE FROM participation_log WHERE rowid IN (SELECT rowid FROM participation_log WHERE author_ref=? AND mode='collect' LIMIT ?)`, ref, pruneBatch)
		if err != nil {
			return 0, err
		}
		return result.RowsAffected()
	}); err != nil {
		s.Log.Warn("privacy: collected rows not deleted", "err", err.Error())
	}
}
