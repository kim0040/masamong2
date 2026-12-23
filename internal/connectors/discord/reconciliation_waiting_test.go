package discord

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"masamong/internal/action"
	"masamong/internal/testutil"
)

// An edit that waits in the connector's queue is not known to the application, so nothing holds back the old words of its
// message meanwhile. It waits behind the deletion of the same message, and behind no other.

// refuseDeletions makes the database refuse every deletion of a message; the returned function ends that.
func refuseDeletions(t *testing.T, g *Gateway) (allow func()) {
	t.Helper()
	exec := func(q string) {
		t.Helper()
		if _, err := g.svc.Store.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TRIGGER refuse_deletion BEFORE INSERT ON redaction_jobs WHEN json_extract(NEW.payload,'$.operation')='delete' BEGIN SELECT RAISE(ABORT,'refused by the test'); END`)
	return func() { t.Helper(); exec(`DROP TRIGGER refuse_deletion`) }
}

func deletionOf(channel string, ids ...string) messageReconciliation {
	return messageReconciliation{Operation: "delete", GuildID: "g", ChannelID: channel, MessageIDs: ids, At: time.Now()}
}

func editOf(channel, id, words string) messageReconciliation {
	return messageReconciliation{Operation: "edit", GuildID: "g", ChannelID: channel, MessageIDs: []string{id}, Content: words, At: time.Now()}
}

func queueChanges(t *testing.T, g *Gateway, changes ...messageReconciliation) {
	t.Helper()
	for _, c := range changes {
		if err := g.reconciler().queueMessageReconciliation(c); err != nil {
			t.Fatal(err)
		}
	}
}

// findsWords reports whether a search of channel c finds the words.
func findsWords(t *testing.T, g *Gateway, words string) bool {
	t.Helper()
	input, err := json.Marshal(map[string]any{"guild_id": "g", "channel_id": "c", "query": words})
	if err != nil {
		t.Fatal(err)
	}
	r := g.svc.Execute(context.Background(), action.Request{Action: "messages.search", Input: input})
	out, err := json.Marshal(r.Output["hits"])
	if err != nil {
		t.Fatal(err)
	}
	return r.OK && strings.Contains(string(out), words)
}

func TestAnEditIsAppliedWhileTheDeletionOfAnotherMessageWaits(t *testing.T) {
	t.Parallel()
	for _, way := range []string{"live", "through the drain"} {
		t.Run(way, func(t *testing.T) {
			t.Parallel()
			g, dir := reconciliationTestGateway(t)
			edit := reconciliationCapturedEdit(t, g)
			if !findsWords(t, g, "original") {
				t.Fatal("the message is not found before its edit: this proves nothing")
			}
			if way != "live" {
				queueChanges(t, g, edit) // put aside earlier, first in the queue
			}
			allow := refuseDeletions(t, g)
			g.applyMessageChange(deletionOf("other", "other-message"))
			if way == "live" {
				g.applyMessageChange(edit)
			} else if err := g.reconciler().drainMessageReconciliation(); err == nil || errors.Is(err, errReconciliationBlocked) {
				t.Fatalf("the pass in which the deletion failed says %v", err)
			}
			if findsWords(t, g, "original") {
				t.Error("the words before the edit are still found, for as long as the deletion of another message fails")
			}
			assertReconciliationRevision(t, g, "removed secret")
			if names := reconciliationNames(t, dir); len(names) != 1 || !strings.HasPrefix(names[0], "d-") {
				t.Fatalf("waiting: %v, want the deletion alone", names)
			}
			allow()
			if err := g.reconciler().drainMessageReconciliation(); err != nil || len(reconciliationNames(t, dir)) != 0 {
				t.Fatalf("the queue once the cause is gone: %v", err)
			}
		})
	}
}

func TestAnEditGoesAfterTheWaitingDeletionOfItsMessage(t *testing.T) {
	t.Parallel()
	g, dir := reconciliationTestGateway(t)
	edit := reconciliationCapturedEdit(t, g)
	allow := refuseDeletions(t, g)
	g.applyMessageChange(deletionOf("c", "another", "m1"))
	g.applyMessageChange(edit) // delivered late
	state := func() (words, deleted string) {
		t.Helper()
		if err := g.svc.Store.Reader().QueryRow(`SELECT content,deleted_at FROM memory_observations WHERE native_message_id='m1'`).Scan(&words, &deleted); err != nil {
			t.Fatal(err)
		}
		return words, deleted
	}
	for range 2 {
		if words, deleted := state(); words != "original" || deleted != "" {
			t.Fatalf("the message says %q (deleted %q) while its deletion waits", words, deleted)
		}
		if names := reconciliationNames(t, dir); len(names) != 2 {
			t.Fatalf("waiting: %v, want the deletion and the edit behind it", names)
		}
		if err := g.reconciler().drainMessageReconciliation(); err == nil {
			t.Fatal("a pass in which the deletion failed says that nothing is left to do")
		}
	}
	allow()
	if err := g.reconciler().drainMessageReconciliation(); err != nil || len(reconciliationNames(t, dir)) != 0 {
		t.Fatalf("the queue once the cause is gone: %v", err)
	}
	if words, deleted := state(); words != "" || deleted == "" {
		t.Fatalf("the deleted message says %q", words)
	}
}

// One deletion fails for good. The edits of three rooms are applied all the same, those that waited and those that come.
func TestADeletionThatAlwaysFailsHoldsBackNoOtherRoom(t *testing.T) {
	t.Parallel()
	g, dir := reconciliationTestGateway(t)
	var applied []string
	deletions := 0
	g.messageEventApply = func(e messageReconciliation) error {
		if e.Operation == "delete" {
			deletions++
			return errors.New("refused for good")
		}
		applied = append(applied, e.ChannelID+" "+e.Content)
		return nil
	}
	rooms := []string{"a", "b", "c"}
	for _, room := range rooms {
		queueChanges(t, g, editOf(room, "waited-"+room, "waited"))
	}
	queueChanges(t, g, deletionOf("d", "gone"), editOf("d", "gone", "too late"))
	for range 3 {
		if err := g.reconciler().drainMessageReconciliation(); err == nil {
			t.Fatal("a pass in which the deletion failed says that nothing is left to do")
		}
	}
	for _, room := range rooms {
		g.applyMessageChange(editOf(room, "came-"+room, "came"))
	}
	slices.Sort(applied)
	if want := []string{"a came", "a waited", "b came", "b waited", "c came", "c waited"}; !slices.Equal(applied, want) {
		t.Errorf("applied %q, want %q", applied, want)
	}
	if deletions != 3 {
		t.Errorf("the deletion was tried %d times in 3 passes", deletions)
	}
	if names := reconciliationNames(t, dir); len(names) != 2 {
		t.Errorf("waiting: %v, want the deletion and the edit of its message", names)
	}
}

// Deletions that are refused for good keep nothing behind them waiting, however many they are.
func TestRefusedDeletionsHoldBackNoOtherDeletion(t *testing.T) {
	t.Parallel()
	g, dir := reconciliationTestGateway(t)
	const refused = 200
	var applied []string
	g.messageEventApply = func(e messageReconciliation) error {
		if strings.HasPrefix(e.MessageIDs[0], "refused-") {
			return errors.New("refused for good")
		}
		applied = append(applied, e.MessageIDs[0])
		return nil
	}
	queueChanges(t, g, deletionOf("c", "gone-1")) // one before and one after them, in whatever order the folder is listed
	for i := range refused {
		queueChanges(t, g, deletionOf("c", fmt.Sprint("refused-", i)))
	}
	for range refused/reconciliationPassFailures + 1 { // each of them has failed then
		if err := g.reconciler().drainMessageReconciliation(); err == nil {
			t.Fatal("a pass in which deletions failed says that nothing is left to do")
		}
	}
	queueChanges(t, g, deletionOf("c", "gone-2"), editOf("c", "changed", "new words"))
	if err := g.reconciler().drainMessageReconciliation(); err == nil {
		t.Fatal("a pass in which deletions failed says that nothing is left to do")
	}
	slices.Sort(applied)
	if want := []string{"changed", "gone-1", "gone-2"}; !slices.Equal(applied, want) {
		t.Errorf("applied %q, want %q", applied, want)
	}
	if n := len(reconciliationNames(t, dir)); n != refused {
		t.Errorf("%d changes wait, want the %d refused ones", n, refused)
	}
}

// Each change that failed has a next try of its own, which comes later each time. One that always fails does not slow
// down another, and is not tried more often for it either.
func TestEachFailedChangeHasItsOwnNextTry(t *testing.T) {
	t.Parallel()
	g, dir := reconciliationTestGateway(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	g.recon.ctx = ctx
	g.recon.wake = make(chan struct{}, 1)
	g.recon.jitter = func(d time.Duration) time.Duration { return d }
	tries := map[string]int{}
	g.messageEventApply = func(e messageReconciliation) error {
		id := e.MessageIDs[0]
		if tries[id]++; id == "refused" || tries[id] < 3 {
			return errors.New("not now")
		}
		return nil
	}
	queueChanges(t, g, deletionOf("c", "refused"))
	var waits []time.Duration
	g.recon.wait = func(_ context.Context, d time.Duration) bool { // the time passes at once
		if waits = append(waits, d); len(waits) == 4 {
			queueChanges(t, g, deletionOf("c", "gone"))
		}
		return len(waits) < 7
	}
	g.reconciler().runReconciliationDrain(ctx)
	var seconds []int
	for _, w := range waits {
		seconds = append(seconds, int(w/time.Second))
	}
	if want := []int{5, 10, 20, 40, 5, 10, 65}; !slices.Equal(seconds, want) {
		t.Errorf("the drain waits %v seconds, want %v", seconds, want)
	}
	if want := map[string]int{"refused": 5, "gone": 3}; !maps.Equal(tries, want) {
		t.Errorf("tried %v, want %v", tries, want)
	}
	if names := reconciliationNames(t, dir); len(names) != 1 {
		t.Errorf("waiting: %v, want the refused deletion", names)
	}
}

// While the drain waits for the next try of a deletion, an edit that is put aside goes on after a few seconds, unless it is
// one of the deleted message.
func TestAnEditGoesOnWhileADeletionWaitsForItsNextTry(t *testing.T) {
	t.Parallel()
	g, dir := reconciliationTestGateway(t)
	var mu sync.Mutex
	var applied []string
	refused := 0
	g.messageEventApply = func(e messageReconciliation) error {
		mu.Lock()
		defer mu.Unlock()
		if e.Operation == "delete" {
			refused++
			return errors.New("refused for good")
		}
		applied = append(applied, e.MessageIDs[0])
		return nil
	}
	g.recon.wake, g.recon.edits = make(chan struct{}, 1), make(chan struct{}, 1)
	g.recon.wait = nil // the real one
	waiting := make(chan struct{})
	passes := 0
	g.recon.jitter = func(time.Duration) time.Duration {
		if passes++; passes < 5 {
			return 0
		}
		if passes == 5 {
			close(waiting)
		}
		return time.Hour
	}
	queueChanges(t, g, deletionOf("c", "gone"))
	g.startReconciliationDrain(context.Background())
	t.Cleanup(func() { g.Wait(10 * time.Second) })
	<-waiting
	queueChanges(t, g, editOf("c", "gone", "too late"), editOf("c", "changed", "new words"))
	testutil.WaitFor(t, 3*reconciliationDrainInitial, "the edit", func() bool { mu.Lock(); defer mu.Unlock(); return len(applied) > 0 })
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(applied, []string{"changed"}) || refused != 5 {
		t.Errorf("applied %q, and the deletion was tried %d times, want only the edit of the other message and 5 tries", applied, refused)
	}
	if names := reconciliationNames(t, dir); len(names) != 2 {
		t.Errorf("waiting: %v, want the deletion and the edit of its message", names)
	}
}

// A store that is down costs a few attempts of each kind, and not one per waiting change.
func TestAStoreThatIsDownCostsAFewAttempts(t *testing.T) {
	t.Parallel()
	g, dir := reconciliationTestGateway(t)
	for i := range 20 {
		queueChanges(t, g, deletionOf("c", fmt.Sprint("gone-", i)), editOf("c", fmt.Sprint("changed-", i), "new words"))
	}
	tried := map[string]int{}
	g.messageEventApply = func(e messageReconciliation) error { tried[e.Operation]++; return errors.New("down") }
	if err := g.reconciler().drainMessageReconciliation(); err == nil {
		t.Fatal("the pass says that nothing is left to do")
	}
	if tried["delete"] != reconciliationPassFailures || tried["edit"] > reconciliationPassFailures {
		t.Errorf("tried %v, want at most %d of each", tried, reconciliationPassFailures)
	}
	if names := reconciliationNames(t, dir); len(names) != 40 {
		t.Errorf("%d changes wait, want all 40", len(names))
	}
}

// While deletions wait, an edit is decided from what is known of them: no file is read again for it, however many wait.
func TestAnEditIsDecidedWithoutReadingTheQueue(t *testing.T) {
	t.Parallel()
	g, dir := reconciliationTestGateway(t)
	for i := range 300 { // of an earlier run
		if err := writeQueued(dir, fmt.Sprintf("d-%020d-000001.json", i), deletionOf("c", fmt.Sprint("gone-", i), "gone-too-"+strconv.Itoa(i))); err != nil {
			t.Fatal(err)
		}
	}
	g.recon.pending.Store(true)
	var applied []string
	g.messageEventApply = func(e messageReconciliation) error { applied = append(applied, e.MessageIDs[0]); return nil }
	waits := func(id string) bool {
		t.Helper()
		applied = nil
		g.applyMessageChange(editOf("c", id, "new words"))
		return len(applied) == 0
	}
	if waits("first") || !waits("gone-7") {
		t.Fatal("the deletions of an earlier run are not told apart")
	}
	if err := os.Rename(dir, dir+".moved"); err != nil { // nothing is left to read
		t.Fatal(err)
	}
	for _, id := range []string{"gone-0", "gone-299", "gone-too-42"} {
		if !waits(id) {
			t.Errorf("the edit of %q went before the deletion of its message", id)
		}
	}
	if waits("second") {
		t.Error("an edit waits for deletions of other messages")
	}
	if err := os.RemoveAll(dir); err != nil { // the edits that were put aside meanwhile
		t.Fatal(err)
	}
	if err := os.Rename(dir+".moved", dir); err != nil {
		t.Fatal(err)
	}
	if err := g.reconciler().drainMessageReconciliation(); err != nil {
		t.Fatal(err)
	}
	if waits("gone-7") {
		t.Error("an edit waits for a deletion that has been applied")
	}
}

func writeQueued(dir, name string, change messageReconciliation) error {
	body, err := json.Marshal(change)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, name), body, 0o600)
}

// A deletion that cannot be read may name any message. Every edit waits for it, from the moment it is there until an
// operator settled it: before the drain sets it aside, while it does, and after.
func TestEveryEditWaitsForADeletionThatCannotBeRead(t *testing.T) {
	t.Parallel()
	g, dir := reconciliationTestGateway(t)
	applied := 0
	g.messageEventApply = func(messageReconciliation) error { applied++; return nil }
	path := filepath.Join(dir, "d-00000000000000000001-000001.json")
	held := func(when string) {
		t.Helper()
		g.applyMessageChange(editOf("c", "any", "new words"))
		if applied != 0 {
			t.Fatalf("an edit was applied %s", when)
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	g.recon.pending.Store(true)
	held("beside a deletion that cannot be read")
	if err := g.reconciler().renameReconciliationQuarantine(path); err != nil {
		t.Fatal(err)
	}
	held("just after the deletion was set aside")
	if err := g.reconciler().drainMessageReconciliation(); !errors.Is(err, errReconciliationBlocked) {
		t.Fatalf("the pass says %v", err)
	}
	held("while the deletion waits for an operator")
	if err := os.Remove(path + ".corrupt"); err != nil {
		t.Fatal(err)
	}
	if err := g.reconciler().drainMessageReconciliation(); err != nil || applied != 1 {
		t.Fatalf("after the operator: %v, %d edits applied", err, applied)
	}
}

// Edits come in while the drain runs and deletions fail for a while. No edit goes before a deletion of its message that
// was there first, no older edit after a newer one, and nothing is left behind.
func TestLiveEditsBesideTheDrain(t *testing.T) {
	t.Parallel()
	g, dir := reconciliationTestGateway(t)
	var mu sync.Mutex
	tries, gone, words := map[string]int{}, map[string]bool{}, map[string]int{}
	g.messageEventApply = func(e messageReconciliation) error {
		mu.Lock()
		defer mu.Unlock()
		id := e.MessageIDs[0]
		if tries[e.Operation+id]++; tries[e.Operation+id] < 6 && (e.Operation == "delete" || tries[e.Operation+id]%2 == 1) {
			return errors.New("not now")
		}
		if e.Operation == "delete" {
			gone[id] = true
			return nil
		}
		if strings.HasPrefix(id, "gone-") && !gone[id] {
			t.Errorf("the edit of %s went before its deletion", id)
		}
		n, _ := strconv.Atoi(e.Content)
		if n < words[id] {
			t.Errorf("%s: edit %d after edit %d", id, n, words[id])
		}
		words[id] = n
		return nil
	}
	stop, drained := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(drained)
		for {
			_ = g.reconciler().drainMessageReconciliation()
			select {
			case <-stop:
				return
			default:
			}
		}
	}()
	start := time.Now()
	var people sync.WaitGroup
	for p := range 8 {
		people.Go(func() {
			for i := range 6 {
				id := fmt.Sprintf("gone-%d-%d", p, i)
				g.applyMessageChange(deletionOf("c", id))
				g.applyMessageChange(editOf("c", id, "1"))
				edit := editOf("c", fmt.Sprintf("changed-%d", p), strconv.Itoa(i+1))
				edit.At = start.Add(time.Duration(i) * time.Second)
				g.applyMessageChange(edit)
			}
		})
	}
	people.Wait()
	close(stop)
	<-drained
	testutil.WaitFor(t, 20*time.Second, "the queue to be empty", func() bool {
		return g.reconciler().drainMessageReconciliation() == nil && len(reconciliationNames(t, dir)) == 0
	})
	for p := range 8 {
		if got := words[fmt.Sprintf("changed-%d", p)]; got != 6 {
			t.Errorf("message %d ends with edit %d, want 6", p, got)
		}
		for i := range 6 {
			if id := fmt.Sprintf("gone-%d-%d", p, i); !gone[id] {
				t.Errorf("the deletion of %s was lost", id)
			}
		}
	}
}

// What was put aside while the bot was closing reaches the application before anybody can ask the bot, unless the database
// takes too long for that.
func TestTheConnectionWaitsForTheFirstPass(t *testing.T) {
	t.Parallel()
	for _, hangs := range []bool{false, true} {
		t.Run(fmt.Sprintf("the pass hangs: %v", hangs), func(t *testing.T) {
			t.Parallel()
			g, _ := reconciliationTestGateway(t)
			queueChanges(t, g, deletionOf("c", "gone"))
			applying, release, opened := make(chan struct{}), make(chan struct{}), make(chan struct{})
			g.messageEventApply = func(messageReconciliation) error { close(applying); <-release; return nil }
			g.open = func() error { close(opened); return nil }
			finish := sync.OnceFunc(func() { close(release) })
			t.Cleanup(func() { finish(); g.Wait(10 * time.Second) })
			g.startReconciliationDrain(context.Background())
			g.startConnect()
			<-applying
			select {
			case <-opened:
				t.Fatal("the connection opened while a deletion of the last run was not known yet")
			case <-time.After(300 * time.Millisecond):
			}
			if !hangs {
				finish()
			}
			select {
			case <-opened:
			case <-time.After(20 * time.Second):
				t.Fatal("the connection never opened")
			}
		})
	}
}
