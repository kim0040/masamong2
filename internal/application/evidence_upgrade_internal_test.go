package application

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"masamong/internal/action"
	"masamong/internal/memory/corpus"
	"masamong/internal/memory/engine"
	"masamong/internal/memory/store"
	"masamong/internal/testutil"
)

// oldCopies is what a release from before the evidence index left of the message m<n> of one person: turns that read it,
// that read the leaf with it, that kept its text or answered it, the conversation, and what operators made of it.
func oldCopies(t *testing.T, s *Service, n int, author, text string) {
	t.Helper()
	e, err := s.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	message := fmt.Sprintf("m%d", n)
	if _, err := e.Capture(engine.LiveMessage{GuildID: "g", ChannelID: "c", MessageID: message, AuthorID: author, AuthorName: "Name", Content: text, At: time.Now().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	obs := corpus.DiscordLiveObservationID("discord:g:c", message)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := s.Store.DB.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO memory_leaves(leaf_id,room,recipe,first_observation_id,observation_ids,n,body,body_hash,speakers,updated_at) VALUES(?,'discord:g:c','old',?,?,1,?,'x','[]','x')`,
		fmt.Sprintf("leaf-%d", n), obs, `["`+obs+`"]`, text)
	for id, body := range map[string]map[string]any{
		"read":  {"message_id": "q1", "hits": []any{map[string]any{"doc_id": "x", "observation_ids": []string{obs}}}, "plan": map[string]any{"query": "about it"}, "answer": "built on it"},
		"leaf":  {"message_id": "q2", "hits": []any{map[string]any{"doc_id": fmt.Sprintf("leaf-%d", n)}}, "answer": "built on it"},
		"text":  {"message_id": "q3", "hits": []any{map[string]any{"excerpt": "Name: " + text}}, "answer": "built on it"},
		"asked": {"message_id": message, "message": text, "answer": "fine"},
	} {
		exec(`INSERT INTO turn_log(id,at,day,hour,guild_id,channel_id,outcome,body) VALUES(?,'2026-10-01T00:00:00Z','2026-10-01',0,'g','c','answered',?)`, fmt.Sprintf("%s-%d", id, n), string(testutil.MustJSON(t, body)))
	}
	for role, words := range map[string]string{"user": text, "assistant": "built on it"} { // nobody wrote down whose they are
		exec(`INSERT INTO chat_turns(channel_key,role,content,created_at,native_id) VALUES('discord:g:c',?,?,?,?)`, role, words, time.Now().UTC().Format(time.RFC3339Nano), message)
	}
	seen := `INSERT INTO participation_log(id,guild_id,channel_id,message_id,created_at,mode,state,message,author_ref) VALUES(?,'g','c',?,'2026-10-01T00:00:00Z',?,'unanswered',?,?)`
	exec(seen, fmt.Sprintf("collected-%d", n), message, "collect", "", "")
	exec(seen, fmt.Sprintf("heard-%d", n), message, "on", text, "")
	exec(seen, fmt.Sprintf("elsewhere-%d", n), fmt.Sprintf("not-stored-%d", n), "on", "other words of theirs", personRef(author))
	exec(`INSERT INTO lab_reviews(id,at,channel_key,question,answer,verdict,meta) VALUES(?,'x','g:c','a question','built on it','good',?)`, fmt.Sprintf("review-%d", n), `{"observation_ids":["`+obs+`"]}`)
	exec(`INSERT INTO memory_reviews(leaf_id,room,kind,excerpt,at) VALUES(?,'discord:g:c','correct','','x')`, fmt.Sprintf("leaf-%d", n))
	exec(`INSERT INTO eval_runs(id,at,params,summary,items) VALUES(?,'x','{}','{}',?)`, fmt.Sprintf("run-%d", n), fmt.Sprintf(`[{"review_id":"review-%d"}]`, n))
}

// copiesOf lists the rows with copies of the message m<n>, as they are.
func copiesOf(t *testing.T, db *sql.DB, n int) string {
	t.Helper()
	rows, err := db.Query(strings.ReplaceAll(`
		SELECT 'turn '||id||' '||evidence_state||' '||body FROM turn_log WHERE id LIKE '%-<n>'
		UNION ALL SELECT 'chat '||role||' '||evidence_state||' '||content FROM chat_turns WHERE native_id='m<n>'
		UNION ALL SELECT 'participation '||id||' '||evidence_state||' '||message FROM participation_log WHERE id LIKE '%-<n>'
		UNION ALL SELECT 'lab '||id||' '||evidence_state||' '||answer||meta FROM lab_reviews WHERE id LIKE '%-<n>'
		UNION ALL SELECT 'review '||leaf_id||' '||evidence_state FROM memory_reviews WHERE leaf_id LIKE '%-<n>'
		UNION ALL SELECT 'run '||id||' '||evidence_state||' '||items FROM eval_runs WHERE id LIKE '%-<n>'
		ORDER BY 1`, "<n>", fmt.Sprint(n)))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		out = append(out, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(out, "\n")
}

// What people erase waits neither for the copy of a new version's backup nor for the index of old turns, which is made
// after it. Nothing old hides from it because it is not indexed yet, and what it does not concern is left as it was.
func TestErasingBeforeTheUpgradeCopyReachesOldTurnsAndRewritesNoOther(t *testing.T) {
	// sequential: it sets the package's maintenance hook
	const text, other = "the first message, a private canary", "the second message, which stays"
	for change, left := range map[string]string{
		"delete": `participation elsewhere-1 0 other words of theirs
participation heard-1 0 
run run-1 0 []
turn asked-1 0 {"answer":"fine","message":"","message_deleted":true,"message_id":"m1"}
turn leaf-1 0 {"answer":"","answer_preview":"","context":[],"evidence_redacted":true,"hits":[],"message_id":"q2","plan":[],"tools":[]}
turn read-1 0 {"answer":"","answer_preview":"","context":[],"evidence_redacted":true,"hits":[],"message_id":"q1","plan":[],"tools":[]}
turn text-1 0 {"answer":"","answer_preview":"","context":[],"evidence_redacted":true,"hits":[],"message_id":"q3","plan":[],"tools":[]}`,
		"edit": `chat user 0 new words
participation collected-1 0 
participation elsewhere-1 0 other words of theirs
participation heard-1 0 
run run-1 0 []
turn asked-1 0 {"answer":"fine","message":"","message_deleted":true,"message_id":"m1"}
turn leaf-1 0 {"answer":"","answer_preview":"","context":[],"evidence_redacted":true,"hits":[],"message_id":"q2","plan":[],"tools":[]}
turn read-1 0 {"answer":"","answer_preview":"","context":[],"evidence_redacted":true,"hits":[],"message_id":"q1","plan":[],"tools":[]}
turn text-1 0 {"answer":"","answer_preview":"","context":[],"evidence_redacted":true,"hits":[],"message_id":"q3","plan":[],"tools":[]}`,
		"withdraw": `participation elsewhere-1 0 
participation heard-1 0 
run run-1 0 []
turn asked-1 0 {"answer":"fine","message":"","message_deleted":true,"message_id":"m1"}
turn leaf-1 0 {"answer":"","answer_preview":"","context":[],"evidence_redacted":true,"hits":[],"message_id":"q2","plan":[],"tools":[]}
turn read-1 0 {"answer":"","answer_preview":"","context":[],"evidence_redacted":true,"hits":[],"message_id":"q1","plan":[],"tools":[]}
turn text-1 0 {"answer":"","answer_preview":"","context":[],"evidence_redacted":true,"hits":[],"message_id":"q3","plan":[],"tools":[]}`,
	} {
		t.Run(change, func(t *testing.T) {
			dir := instanceOf(t, "0.2.0")
			before, err := Open(dir, nil, false)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := before.adminDB(); err != nil {
				t.Fatal(err)
			}
			oldCopies(t, before, 1, "alice", text)
			oldCopies(t, before, 2, "bob", other)
			for _, q := range []string{ // whose words these hold nobody can tell
				`INSERT INTO traces(id,body,created_at) VALUES('trace','{"queries_used":["a private canary"]}','x')`,
				`INSERT INTO channel_summary(guild_id,channel_id,anchor_observation,anchor_time,summary,updated_at) VALUES('g','c','x','x','a private canary','x')`,
			} {
				if _, err := before.Store.DB.Exec(q); err != nil {
					t.Fatal(err)
				}
			}
			if err := before.Close(); err != nil {
				t.Fatal(err)
			}

			s := openVersion(t, dir, nil, "0.3.0")
			stop := stopBackupsAt(t, s, "backup:snapshot")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go s.RunScheduler(ctx)
			stop.wait(t, "backup:snapshot")
			untouched := copiesOf(t, s.Store.DB, 2)
			// the new version answers already, and this reply read the old one that was built on the message
			e, err := s.MemoryEngine()
			if err != nil {
				t.Fatal(err)
			}
			var old int64
			if err := s.Store.DB.QueryRow(`SELECT id FROM chat_turns WHERE role='assistant' AND native_id='m1'`).Scan(&old); err != nil {
				t.Fatal(err)
			}
			if err := e.Store.AppendChatTurns("discord:g:c", []store.ChatTurn{{Role: "assistant", Content: "on top of it", NativeID: "q9", SpeakerID: "bob", SourceIDs: []string{store.ChatLink(old)}}}, 40); err != nil {
				t.Fatal(err)
			}

			switch change {
			case "delete":
				err = s.MessagesDeleted("g", "c", []string{"m1"})
			case "edit":
				err = s.MessageEdited("g", "c", "m1", "new words", time.Now())
			case "withdraw":
				if r := s.Execute(ctx, action.Request{Action: "privacy.consent", Input: []byte(`{"scope":"memory","user_id":"alice","decision":"withdraw"}`)}); !r.OK {
					err = r.Error
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			testutil.WaitFor(t, 20*time.Second, "the queue to be done", func() bool {
				pending, err := s.redactionPending()
				return err == nil && !pending && !s.redaction.running.Load()
			})
			if !s.upgradeCopyPending() {
				t.Fatal("the copy did not wait: nothing is tested")
			}
			if got := copiesOf(t, s.Store.DB, 1); got != left {
				t.Errorf("of the message is left\n%s\nwant\n%s", got, left)
			}
			if got := copiesOf(t, s.Store.DB, 2); got != untouched {
				t.Errorf("the copies of another message were\n%s\nand are\n%s", untouched, got)
			}
			var hidden, onTop int
			if err := s.Store.DB.QueryRow(`SELECT (SELECT COUNT(*) FROM traces WHERE body<>'{}')+(SELECT COUNT(*) FROM channel_summary),(SELECT COUNT(*) FROM chat_turns WHERE native_id='q9')`).Scan(&hidden, &onTop); err != nil || hidden != 0 {
				t.Errorf("%d traces and summaries of anybody's words are left: %v", hidden, err)
			}
			if want := map[bool]int{true: 0, false: 1}[change == "withdraw"]; onTop != want { // a deletion leaves what only read such a reply
				t.Errorf("the reply on top of the old one: %d, want %d", onTop, want)
			}

			stop.goOn(t, nil)
			indexed := strings.NewReplacer(" 0 ", " 1 ", "review leaf-2 0", "review leaf-2 1", "turn text-2 0", "turn text-2 2").Replace(untouched)
			testutil.WaitFor(t, 20*time.Second, "the index of the old turns", func() bool {
				return copiesOf(t, s.Store.DB, 2) == indexed && len(upgradeBackups(t, s)) == 1
			})
			db, err := sql.Open("sqlite", filepath.Join(s.backupDir(), upgradeBackups(t, s)[0], "masamong.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if got := copiesOf(t, db, 2); got != untouched {
				t.Errorf("the backup holds\n%s\nwant what the version before left\n%s", got, untouched)
			}
		})
	}
}

// In a channel without capture nothing but the old turn itself says whose words it holds, and a withdrawal removes it. A
// reply that only links to that turn is found all the same, also when the turn went before, with its message.
func TestWithdrawingBeforeTheUpgradeCopyReachesRepliesOnOldTurnsOfAChannelWithoutCapture(t *testing.T) {
	// sequential: it sets the package's maintenance hook
	const channel = "discord:g:quiet"
	for name, before := range map[string]func(*Service) error{
		"the turn is there": func(*Service) error { return nil },
		"deleted before":    func(s *Service) error { return s.MessagesDeleted("g", "quiet", []string{"m-alice"}) },
		"edited before":     func(s *Service) error { return s.MessageEdited("g", "quiet", "m-alice", "new words", time.Now()) },
	} {
		t.Run(name, func(t *testing.T) {
			dir := instanceOf(t, "0.2.0")
			old, err := Open(dir, nil, false)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := old.MemoryEngine(); err != nil {
				t.Fatal(err)
			}
			for _, person := range []string{"alice", "carol"} {
				for _, role := range []string{"user", "assistant"} {
					if _, err := old.Store.DB.Exec(`INSERT INTO chat_turns(channel_key,role,content,created_at,native_id,speaker_id) VALUES(?,?,'old words',?,?,?)`,
						channel, role, time.Now().UTC().Format(time.RFC3339Nano), "m-"+person, person); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := old.Close(); err != nil {
				t.Fatal(err)
			}

			s := openVersion(t, dir, nil, "0.3.0")
			stop := stopBackupsAt(t, s, "backup:snapshot")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go s.RunScheduler(ctx)
			stop.wait(t, "backup:snapshot")
			e, err := s.MemoryEngine()
			if err != nil {
				t.Fatal(err)
			}
			// the new version answers already: bob gets a reply on what each of them had been told
			for _, person := range []string{"alice", "carol"} {
				var id int64
				if err := s.Store.DB.QueryRow(`SELECT id FROM chat_turns WHERE role='assistant' AND native_id=?`, "m-"+person).Scan(&id); err != nil {
					t.Fatal(err)
				}
				if err := e.Store.AppendChatTurns(channel, []store.ChatTurn{{Role: "assistant", Content: "on top of it", NativeID: "on-" + person, SpeakerID: "bob", SourceIDs: []string{store.ChatLink(id)}}}, 40); err != nil {
					t.Fatal(err)
				}
			}
			done := func() {
				t.Helper()
				testutil.WaitFor(t, 20*time.Second, "the queue to be done", func() bool {
					pending, err := s.redactionPending()
					return err == nil && !pending && !s.redaction.running.Load()
				})
			}
			turns := func() string {
				t.Helper()
				var out sql.NullString
				if err := s.Store.DB.QueryRow(`SELECT group_concat(native_id||' '||role||' '||evidence_state,', ') FROM (SELECT * FROM chat_turns ORDER BY id)`).Scan(&out); err != nil {
					t.Fatal(err)
				}
				return out.String
			}

			if err := before(s); err != nil {
				t.Fatal(err)
			}
			done()
			if r := s.Execute(ctx, action.Request{Action: "privacy.consent", Input: []byte(`{"scope":"memory","user_id":"alice","decision":"withdraw"}`)}); !r.OK {
				t.Fatal(r.Error)
			}
			done()
			if !s.upgradeCopyPending() {
				t.Fatal("the copy did not wait: nothing is tested")
			}
			if got, want := turns(), "m-carol user 0, m-carol assistant 0, on-carol assistant 1"; got != want {
				t.Errorf("while the copy runs the turns are\n%s\nwant\n%s", got, want)
			}
			stop.goOn(t, nil)
			testutil.WaitFor(t, 20*time.Second, "the index of the old turns", func() bool {
				return turns() == "m-carol user 1, m-carol assistant 1, on-carol assistant 1"
			})
		})
	}
}

// The table of the conversation gets its newer columns when the memory is opened. A deletion that comes before that is
// recorded all the same.
func TestADeletionIsRecordedWhileTheConversationHasItsOldColumns(t *testing.T) {
	t.Parallel()
	s := privacyService(t)
	if _, err := s.adminDB(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MemoryEngine(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.DB.Exec(`ALTER TABLE chat_turns DROP COLUMN evidence_state`); err != nil {
		t.Fatal(err)
	}
	s.redaction.classified.Store(false)
	if err := s.Store.WithWriter(func(tx *sql.Tx) error {
		return s.enqueueRedactionTx(tx, redactionJob{Messages: []string{"m1"}, Operation: "delete"})
	}); err != nil {
		t.Fatal(err)
	}
}

// A summary from before the index does not say what it was made of. It is no ground for a new one, also while it has
// not been removed yet.
func TestAnOldChannelSummaryIsNotBuiltOn(t *testing.T) {
	t.Parallel()
	s := privacyService(t)
	if _, err := s.adminDB(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.DB.Exec(`INSERT INTO channel_summary(guild_id,channel_id,anchor_observation,anchor_time,summary,updated_at) VALUES('g','c','x','x','old words','x')`); err != nil {
		t.Fatal(err)
	}
	if prev, ok := s.loadChannelSummary("g", "c"); ok {
		t.Fatalf("%+v", prev)
	}
	if _, err := s.Store.DB.Exec(`UPDATE channel_summary SET evidence_state=1`); err != nil {
		t.Fatal(err)
	}
	if prev, ok := s.loadChannelSummary("g", "c"); !ok || prev.Summary != "old words" {
		t.Fatalf("%+v %v", prev, ok)
	}
}
