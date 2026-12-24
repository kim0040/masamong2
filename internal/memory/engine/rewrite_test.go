package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"masamong/internal/memory/corpus"
	"masamong/internal/memory/retrieval"
	"masamong/internal/memory/search"
	"masamong/internal/memory/store"
	"masamong/internal/providers"
	"masamong/internal/providers/openai"
)

func TestSummaryCutOff(t *testing.T) {
	korean := strings.Repeat("주말에 가평으로 캠핑을 가기로 하고 준비물을 나눴", 4)
	for _, c := range []struct {
		name, text string
		cut        bool
	}{
		{"Korean, inside a word", korean, true},
		{"the same with a line break behind it", korean + " \n", true},
		{"whole", korean + "다.", false},
		{"short without a full stop", "주말 캠핑 준비물을 나누는 대화", false},
		{"no text", "", false},
		{"ends with a quotation", korean + `다고 "좋아"`, false},
		{"ends with a typographic quotation", korean + "다고 “좋아”", false},
		{"ends with a bracket", korean + "다 (토요일)", false},
		{"ends with an ellipsis", korean + "다…", false},
		{"Japanese, cut", strings.Repeat("週末のキャンプの準備について相談し", 8), true},
		{"Japanese, whole", strings.Repeat("週末のキャンプの準備について相談し", 8) + "た。", false},
		{"Japanese, ends with a quotation", strings.Repeat("週末のキャンプの準備について相談し", 8) + "た「了解」", false},
		{"Chinese, cut", strings.Repeat("大家商量周末去露营并且分配要带的东", 8), true},
		{"Chinese, whole", strings.Repeat("大家商量周末去露营并且分配要带的东", 8) + "西！", false},
		{"English, cut", strings.Repeat("They plan a camping trip for the weekend and ", 8) + "sha", true},
		{"English, whole", strings.Repeat("They plan a camping trip for the weekend and ", 8) + "share the work.", false},
		{"English, short", "They plan a camping trip for the weekend", false},
	} {
		if got := summaryCutOff(c.text); got != c.cut {
			t.Errorf("%s (%d tokens): cut off = %v", c.name, approxTokens(c.text), got)
		}
	}
}

// rewriteHost answers summary and embedding requests as a test tells it to, and keeps what it was asked.
type rewriteHost struct {
	mu     sync.Mutex
	chats  []string // the prompts
	embeds []string
	answer func(prompt string) (text, finish string) // "" and "error" = the host fails
	embed  func(text string) bool                    // false = the host fails
}

const wholeAnswer = "가평 캠핑을 토요일에 떠나기로 하고 고기와 텐트를 누가 가져올지 정했다."

func (h *rewriteHost) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Input    []string
		Messages []struct{ Content string }
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	h.mu.Lock()
	defer h.mu.Unlock()
	fail := func() { http.Error(w, `{"error":{"message":"synthetic failure"}}`, http.StatusBadRequest) }
	if r.URL.Path == "/embeddings" {
		var data []map[string]any
		for i, text := range req.Input {
			h.embeds = append(h.embeds, text)
			if h.embed != nil && !h.embed(text) {
				fail()
				return
			}
			data = append(data, map[string]any{"index": i, "embedding": vecFor(text)})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data, "usage": map[string]any{"cost": 0.000001}})
		return
	}
	prompt := req.Messages[0].Content
	h.chats = append(h.chats, prompt)
	text, finish := wholeAnswer, "stop"
	if h.answer != nil {
		text, finish = h.answer(prompt)
	}
	if finish == "error" {
		fail()
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]any{"content": text}, "finish_reason": finish}},
		"usage": map[string]any{"prompt_tokens": 20, "completion_tokens": 20, "cost": 0.0001}})
}

func (h *rewriteHost) asked() (chats, embeds int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.chats), len(h.embeds)
}

func (h *rewriteHost) set(answer func(string) (string, string), embed func(string) bool) {
	h.mu.Lock()
	h.answer, h.embed = answer, embed
	h.mu.Unlock()
}

const rewriteRoom = "discord:1:10"

// cutText is a summary that ends inside a word, another one for each n.
func cutText(n int) string {
	return fmt.Sprintf("%d번째 대화에서 ", n) + strings.Repeat("주말에 가평으로 캠핑을 가기로 하고 준비물을 나눴", 4)
}

// rewriteEngine is an indexed history of n leaves with whole summaries.
func rewriteEngine(t *testing.T, n int) (*Engine, *rewriteHost, []string) {
	t.Helper()
	e, _ := newEngine(t, true)
	h := &rewriteHost{}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	cred, _ := providers.Resolve("env:FAKE_KEY")
	e.LLM = openai.New(providers.NewClient(5*time.Second, nil), srv.URL, cred)
	base := time.Now().Add(-2000 * time.Hour)
	var batch []corpus.Observation
	for i := range n * 8 { // eight messages make a leaf
		at := base.Add(time.Duration(i/8)*3*time.Hour + time.Duration(i%8)*time.Minute)
		batch = append(batch, obs(rewriteRoom, i, "철수", fmt.Sprintf("leaf%03d 캠핑 이야기 %d", i/8, i%8), at))
	}
	if _, err := e.Store.InsertObservations(batch, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := e.IndexRooms(context.Background(), IndexOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	rows, err := e.Store.DB.DB.Query(`SELECT leaf_id FROM memory_leaves WHERE summary_vec IS NOT NULL ORDER BY end_time`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if len(ids) != n {
		t.Fatalf("%d leaves with a summary, want %d", len(ids), n)
	}
	h.mu.Lock()
	h.chats, h.embeds = nil, nil
	h.mu.Unlock()
	return e, h, ids
}

// cutSummaries stores a cut summary with its vector on each leaf, and in the text cache, as an older release left them.
func cutSummaries(t *testing.T, e *Engine, ids ...string) {
	t.Helper()
	for i, id := range ids {
		text, body := cutText(i), leafColumn(t, e, id, "body")
		if err := e.Store.SaveSummary(nil, id, text, search.EncodeFloat16(vecFor(text)), body); err != nil {
			t.Fatal(err)
		}
		if err := e.Store.PutSummaryText(summaryKey(e, body), id, body, text); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.Store.DB.DB.Exec(`UPDATE memory_leaves SET updated_at='then'`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Reload(); err != nil {
		t.Fatal(err)
	}
}

func summaryKey(e *Engine, body string) string {
	return store.CacheKey(e.Models.Summary, "summary-text", body)
}

func leafColumn(t *testing.T, e *Engine, id, column string) string {
	t.Helper()
	var v string
	if err := e.Store.DB.DB.QueryRow(`SELECT `+column+` FROM memory_leaves WHERE leaf_id=?`, id).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// leafRow is everything stored of one leaf.
func leafRow(t *testing.T, e *Engine, id string) string {
	t.Helper()
	return strings.Join(tableRows(t, e.Store.DB, "memory_leaves", `WHERE leaf_id='`+id+`'`), "")
}

func rewriteAll(t *testing.T, e *Engine, opts RewriteOptions) RewriteReport {
	t.Helper()
	rep, err := e.RewriteSummaries(context.Background(), opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if sum := rep.Rewritten + rep.KeptUnfinished + rep.KeptEmpty + rep.Failed + rep.Changed + rep.Left; !opts.DryRun && sum != rep.Found {
		t.Fatalf("the counts give %d of %d: %+v", sum, rep.Found, rep)
	}
	return rep
}

func TestADryRunOfTheRewriteChangesNothing(t *testing.T) {
	e, h, ids := rewriteEngine(t, 5)
	cutSummaries(t, e, ids[:3]...)
	// a message that waits to be cut into a leaf: a dry run must not do that either
	if _, err := e.Store.InsertObservations([]corpus.Observation{obs(rewriteRoom, 900, "영희", "새로 온 말", time.Now().Add(-time.Hour))}, nil); err != nil {
		t.Fatal(err)
	}
	before, loaded := snapshotHistory(t, e.Store.DB), e.Index()
	rep := rewriteAll(t, e, RewriteOptions{DryRun: true})
	if rep.Found != 3 || len(rep.Rooms) != 1 || rep.Rooms[0] != (RewriteRoom{rewriteRoom, 3}) || rep.Rewritten != 0 || rep.SpentUSD != 0 {
		t.Fatalf("%+v", rep)
	}
	if est := rep.Estimate; est == nil || est.Summaries != 3 || est.TotalUSD <= 0 || est.LeafEmbeds != 0 || est.MessageEmbeds != 0 {
		t.Fatalf("%+v", rep.Estimate)
	}
	wantSameHistory(t, "a dry run", before, snapshotHistory(t, e.Store.DB))
	if chats, embeds := h.asked(); chats+embeds != 0 || e.Index() != loaded {
		t.Fatalf("a dry run asked for %d summaries and %d vectors, or built the index again", chats, embeds)
	}
	if rep := rewriteAll(t, e, RewriteOptions{DryRun: true, Limit: 2}); rep.Found != 3 || rep.Estimate.Summaries != 2 {
		t.Fatalf("with a limit: %+v %+v", rep, rep.Estimate)
	}
	if rep := rewriteAll(t, e, RewriteOptions{DryRun: true, Rooms: []string{"discord:1:11"}}); rep.Found != 0 {
		t.Fatalf("in another room: %+v", rep)
	}
}

func TestOnlyCutSummariesAreWrittenAgain(t *testing.T) {
	e, h, ids := rewriteEngine(t, 7)
	cutSummaries(t, e, ids[0], ids[1], ids[2], ids[3])
	cut, others := ids[:2], ids[2:]
	db := e.Store.DB.DB
	for id, q := range map[string]string{
		ids[2]: `UPDATE memory_leaves SET recipe='older' WHERE leaf_id=?`,
		ids[3]: `UPDATE memory_leaves SET embed_space='another:0:l2' WHERE leaf_id=?`,
		ids[4]: `UPDATE memory_leaves SET summary='` + cutText(4) + `다.' WHERE leaf_id=?`,
		ids[5]: `UPDATE memory_leaves SET summary='짧은 한 문장이지만 온점이 없음' WHERE leaf_id=?`,
	} {
		if _, err := db.Exec(q, id); err != nil {
			t.Fatal(err)
		}
	}
	was := map[string]string{}
	for _, id := range ids {
		was[id] = leafRow(t, e, id)
	}
	messages := tableRows(t, e.Store.DB, "memory_observations", "")
	leafVec := leafColumn(t, e, ids[0], "hex(leaf_vec)")
	h.set(func(prompt string) (string, string) { return wholeAnswer, "stop" }, nil)
	rep := rewriteAll(t, e, RewriteOptions{BudgetUSD: 1})
	if rep.Found != 2 || rep.Rewritten != 2 || rep.Left != 0 || rep.StoppedBy != "" || rep.SpentUSD <= 0 {
		t.Fatalf("%+v", rep)
	}
	for _, id := range cut {
		if got := leafColumn(t, e, id, "summary"); got != wholeAnswer {
			t.Errorf("summary %q", got)
		}
		if got, want := leafColumn(t, e, id, "hex(summary_vec)"), fmt.Sprintf("%X", encoded(wholeAnswer)); got != want {
			t.Errorf("the vector is not the new summary's")
		}
	}
	if leafColumn(t, e, ids[0], "hex(leaf_vec)") != leafVec {
		t.Error("the leaf's own vector changed")
	}
	for _, id := range others {
		if leafRow(t, e, id) != was[id] {
			t.Errorf("leaf %d changed", slices.Index(ids, id))
		}
	}
	if !slices.Equal(tableRows(t, e.Store.DB, "memory_observations", ""), messages) {
		t.Error("messages changed")
	}
	if chats, _ := h.asked(); chats != 2 {
		t.Errorf("%d summaries asked for, want 2", chats)
	}
	if text, _ := e.Store.CachedVector(summaryKey(e, leafColumn(t, e, ids[0], "body"))); string(text) != wholeAnswer {
		t.Errorf("the text cache still has %q", text)
	}
}

func encoded(text string) []byte {
	v := vecFor(text)
	search.Normalize(v)
	return search.EncodeFloat16(v)
}

func TestTheOldSummaryStaysWithoutAWholeNewOne(t *testing.T) {
	for _, c := range []struct {
		name   string
		answer func(string) (string, string)
		want   func(RewriteReport) int
	}{
		{"no text", func(string) (string, string) { return " ", "stop" }, func(r RewriteReport) int { return r.KeptEmpty }},
		{"cut by its limit", func(string) (string, string) { return wholeAnswer, "length" }, func(r RewriteReport) int { return r.KeptUnfinished }},
		{"cut by a host that does not say so", func(string) (string, string) { return cutText(9), "" }, func(r RewriteReport) int { return r.KeptUnfinished }},
		{"cut by a filter", func(string) (string, string) { return "가평 캠핑을", "content_filter" }, func(r RewriteReport) int { return r.KeptUnfinished }},
		{"longer than a summary is stored", func(string) (string, string) { return strings.Repeat("캠핑 준비물을 나눴다. ", 40), "stop" }, func(r RewriteReport) int { return r.KeptUnfinished }},
		{"the host fails", func(string) (string, string) { return "", "error" }, func(r RewriteReport) int { return r.Failed }},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, h, ids := rewriteEngine(t, 2)
			cutSummaries(t, e, ids[0])
			before, loaded := leafRow(t, e, ids[0]), e.Index()
			h.set(c.answer, nil)
			rep := rewriteAll(t, e, RewriteOptions{})
			if c.want(rep) != 1 || rep.Rewritten != 0 {
				t.Errorf("%+v", rep)
			}
			if leafRow(t, e, ids[0]) != before {
				t.Error("the old summary or its vector did not stay")
			}
			if e.Index() != loaded {
				t.Error("the index was built again for nothing")
			}
		})
	}
}

// The new text is kept when only its vector failed: the next run does not pay for it again.
func TestARewriteTakesUpATextThatOnlyMissesItsVector(t *testing.T) {
	e, h, ids := rewriteEngine(t, 1)
	cutSummaries(t, e, ids[0])
	before := leafRow(t, e, ids[0])
	h.set(nil, func(string) bool { return false })
	if rep := rewriteAll(t, e, RewriteOptions{}); rep.Failed != 1 || rep.StoppedBy != "provider_error" {
		t.Fatalf("%+v", rep)
	}
	if leafRow(t, e, ids[0]) != before {
		t.Error("the old summary or its vector did not stay")
	}
	h.set(nil, nil)
	if rep := rewriteAll(t, e, RewriteOptions{DryRun: true}); rep.Estimate.Summaries != 0 || rep.Estimate.SummaryVectors != 1 {
		t.Errorf("the estimate counts a text that is there: %+v", rep.Estimate)
	}
	if rep := rewriteAll(t, e, RewriteOptions{}); rep.Rewritten != 1 {
		t.Fatalf("%+v", rep)
	}
	if chats, _ := h.asked(); chats != 1 {
		t.Errorf("%d summaries paid for, want 1", chats)
	}
}

// The text may take the last of the budget. Its vector is another paid call: it waits for the next run, which finds the
// text already paid for.
func TestARewriteStopsBetweenTheTextAndItsVector(t *testing.T) {
	e, h, ids := rewriteEngine(t, 1)
	cutSummaries(t, e, ids[0])
	before := leafRow(t, e, ids[0])
	if rep := rewriteAll(t, e, RewriteOptions{BudgetUSD: 0.0001}); rep.StoppedBy != "budget" || rep.Left != 1 || rep.Failed != 0 {
		t.Fatalf("%+v", rep)
	}
	if chats, embeds := h.asked(); chats != 1 || embeds != 0 {
		t.Errorf("%d summaries and %d vectors asked for on a budget of one summary", chats, embeds)
	}
	if leafRow(t, e, ids[0]) != before {
		t.Error("the old summary or its vector did not stay")
	}
	if rep := rewriteAll(t, e, RewriteOptions{}); rep.Rewritten != 1 {
		t.Fatalf("%+v", rep)
	}
	if chats, embeds := h.asked(); chats != 1 || embeds != 1 {
		t.Errorf("%d summaries and %d vectors asked for in all, want one of each", chats, embeds)
	}
}

// An answer without a text is billed all the same: it counts against the budget and is on the books. One that ran out
// of room is asked for twice.
func TestARewritePaysForAnswersWithoutText(t *testing.T) {
	e, h, ids := rewriteEngine(t, 6)
	e.Settings.Workers = 1
	cutSummaries(t, e, ids...)
	if _, err := e.Store.DB.DB.Exec(`DELETE FROM memory_spend`); err != nil {
		t.Fatal(err)
	}
	h.set(func(string) (string, string) { return "", "length" }, nil)
	rep := rewriteAll(t, e, RewriteOptions{BudgetUSD: 0.00025})
	if chats, _ := h.asked(); chats != 4 || rep.StoppedBy != "budget" || rep.KeptEmpty != 2 || rep.Left != 4 || math.Abs(rep.SpentUSD-0.0004) > 1e-9 {
		t.Fatalf("asked %d times: %+v", chats, rep)
	}
	var usd float64
	if err := e.Store.DB.DB.QueryRow(`SELECT usd FROM memory_spend WHERE kind='summary'`).Scan(&usd); err != nil || math.Abs(usd-rep.SpentUSD) > 1e-9 {
		t.Errorf("the books have %v of %v (%v)", usd, rep.SpentUSD, err)
	}
}

func TestARewriteLeavesALeafThatChangedMeanwhile(t *testing.T) {
	e, h, ids := rewriteEngine(t, 2)
	cutSummaries(t, e, ids[0])
	h.set(func(string) (string, string) {
		if _, err := e.Store.DB.DB.Exec(`UPDATE memory_leaves SET body=body||' edited' WHERE leaf_id=?`, ids[0]); err != nil {
			t.Error(err)
		}
		return wholeAnswer, "stop"
	}, nil)
	rep := rewriteAll(t, e, RewriteOptions{})
	if rep.Changed != 1 || rep.Rewritten != 0 {
		t.Fatalf("%+v", rep)
	}
	if got := leafColumn(t, e, ids[0], "summary"); got != cutText(0) {
		t.Errorf("a summary of the old text was stored: %q", got)
	}
}

func TestARewriteTakesOnlyAWholeTextFromTheCache(t *testing.T) {
	e, h, ids := rewriteEngine(t, 2)
	cutSummaries(t, e, ids...) // both cut in the cache as well
	body, kept := leafColumn(t, e, ids[1], "body"), "이미 써 둔 온전한 요약이다."
	if err := e.Store.PutSummaryText(summaryKey(e, body), ids[1], body, kept); err != nil {
		t.Fatal(err)
	}
	if rep := rewriteAll(t, e, RewriteOptions{}); rep.Rewritten != 2 {
		t.Fatalf("%+v", rep)
	}
	if a, b := leafColumn(t, e, ids[0], "summary"), leafColumn(t, e, ids[1], "summary"); a != wholeAnswer || b != kept {
		t.Errorf("summaries %q and %q", a, b)
	}
	if chats, _ := h.asked(); chats != 1 {
		t.Errorf("%d summaries asked for, want 1", chats)
	}
}

// A finished answer without a full stop is whole. Stored as it came, every later run would find and pay for it again.
func TestAFinishedSummaryIsNotFoundAgain(t *testing.T) {
	e, h, ids := rewriteEngine(t, 1)
	cutSummaries(t, e, ids[0])
	h.set(func(string) (string, string) { return cutText(3) + "음", "stop" }, nil)
	if rep := rewriteAll(t, e, RewriteOptions{}); rep.Rewritten != 1 {
		t.Fatalf("%+v", rep)
	}
	if got := leafColumn(t, e, ids[0], "summary"); got != cutText(3)+"음." {
		t.Errorf("summary %q", got)
	}
	if rep := rewriteAll(t, e, RewriteOptions{}); rep.Found != 0 {
		t.Errorf("found again: %+v", rep)
	}
}

func TestARewriteStopsAndGoesOn(t *testing.T) {
	e, h, ids := rewriteEngine(t, 60)
	e.Settings.Workers = 2
	cutSummaries(t, e, ids...)
	// the fifth text spends it: that one gets no vector, and neither does the other worker's when it is at the same point
	first := rewriteAll(t, e, RewriteOptions{BudgetUSD: 0.0005})
	if first.StoppedBy != "budget" || first.Rewritten < 3 || first.Rewritten > 4 || first.SpentUSD < 0.0005 {
		t.Fatalf("budget: %+v", first)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	second, err := e.RewriteSummaries(ctx, RewriteOptions{}, func(_ string, done, total int) {
		if done == 5 {
			cancel()
		}
	})
	if err != nil || second.StoppedBy != "cancelled" || second.Rewritten < 5 || second.Failed != 0 || second.Left != second.Found-second.Rewritten || second.Left == 0 {
		t.Fatalf("cancel: %+v %v", second, err)
	}
	if got := e.Index().SummaryOf(doneLeaf(t, e)); got != wholeAnswer {
		t.Errorf("after a cancel the index has %q", got)
	}
	limited := rewriteAll(t, e, RewriteOptions{Limit: 3})
	if limited.Rewritten != 3 || limited.StoppedBy != "" || limited.Left != second.Left-3 {
		t.Fatalf("limit: %+v", limited)
	}
	if rep := rewriteAll(t, e, RewriteOptions{}); rep.Found != limited.Left || rep.Rewritten != rep.Found || rep.StoppedBy != "" {
		t.Fatalf("the rest: %+v", rep)
	}
	chats, embeds := h.asked()
	if rep := rewriteAll(t, e, RewriteOptions{}); rep.Found != 0 {
		t.Fatalf("a last run found %+v", rep)
	}
	if c, m := h.asked(); c != chats || m != embeds {
		t.Error("a run with nothing to do asked a model")
	}
}

func doneLeaf(t *testing.T, e *Engine) string {
	t.Helper()
	var id string
	if err := e.Store.DB.DB.QueryRow(`SELECT leaf_id FROM memory_leaves WHERE summary=? LIMIT 1`, wholeAnswer).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// A host that is down is not asked for every summary of a history.
func TestARewriteGivesUpWhenAWholeChunkFails(t *testing.T) {
	e, h, ids := rewriteEngine(t, rewriteChunk+5)
	cutSummaries(t, e, ids...)
	h.set(func(string) (string, string) { return "", "error" }, nil)
	rep := rewriteAll(t, e, RewriteOptions{})
	if rep.StoppedBy != "provider_error" || rep.Failed != rewriteChunk || rep.Left != 5 {
		t.Fatalf("%+v", rep)
	}
}

func TestARewriteStopsWhenTheSettingsChange(t *testing.T) {
	e, h, ids := rewriteEngine(t, 30)
	e.Settings.Workers = 1
	cutSummaries(t, e, ids...)
	var n *Engine
	h.set(func(string) (string, string) {
		if n == nil {
			n = successor(e, e.Models)
		}
		return wholeAnswer, "stop"
	}, nil)
	rep := rewriteAll(t, e, RewriteOptions{})
	if rep.StoppedBy != "settings_changed" || rep.Rewritten == 0 || rep.Left == 0 {
		t.Fatalf("%+v", rep)
	}
	if got := n.Index().SummaryOf(doneLeaf(t, e)); got != wholeAnswer {
		t.Errorf("the engine in use now has %q", got)
	}
	if _, err := e.RewriteSummaries(context.Background(), RewriteOptions{}, nil); err != ErrRetired {
		t.Errorf("a replaced engine began a run: %v", err)
	}
}

func TestARewriteLeavesRoomsThatWaitForTheirBatch(t *testing.T) {
	e, _, ids := rewriteEngine(t, 2)
	cutSummaries(t, e, ids...)
	if _, err := e.Store.DB.DB.Exec(`INSERT INTO memory_batch_plans(room, generation, state, plan, created_at, updated_at) VALUES(?,'g','submitted','{}','','')`, rewriteRoom); err != nil {
		t.Fatal(err)
	}
	rep := rewriteAll(t, e, RewriteOptions{})
	if rep.Found != 0 || rep.Rewritten != 0 || !slices.Equal(rep.BatchWaiting, []string{rewriteRoom}) {
		t.Fatalf("%+v", rep)
	}
}

func TestARewriteNeedsSummariesSwitchedOn(t *testing.T) {
	e, h, ids := rewriteEngine(t, 1)
	cutSummaries(t, e, ids...)
	e.Settings.Summaries = false
	if _, err := e.RewriteSummaries(context.Background(), RewriteOptions{}, nil); err != ErrSummariesOff {
		t.Fatalf("%v", err)
	}
	if chats, embeds := h.asked(); chats+embeds != 0 {
		t.Error("a model was asked")
	}
}

// What a person paid to have written again is paid once: neither a pass nor a restart after it makes anything anew.
func TestAPassAfterARewriteReprocessesNothing(t *testing.T) {
	e, h, ids := rewriteEngine(t, 6)
	e.Settings.MessageVectors = true
	if _, err := e.IndexRooms(context.Background(), IndexOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	cutSummaries(t, e, ids[:4]...)
	if rep := rewriteAll(t, e, RewriteOptions{}); rep.Rewritten != 4 {
		t.Fatalf("%+v", rep)
	}
	before := snapshotHistory(t, e.Store.DB)
	chats, embeds := h.asked()
	for _, step := range []string{"a pass after a rewrite", "a restart after a rewrite"} {
		loaded := e.Index()
		rep, err := e.IndexRooms(context.Background(), IndexOptions{}, nil)
		if err != nil || rep.Pending != 0 || rep.SpentUSD != 0 {
			t.Fatalf("%s: %+v %v", step, rep, err)
		}
		if e.Index() != loaded {
			t.Errorf("%s built the index again", step)
		}
		wantSameHistory(t, step, before, snapshotHistory(t, e.Store.DB))
		e = successor(e, e.Models)
		if _, err := e.Reload(); err != nil {
			t.Fatal(err)
		}
	}
	if c, m := h.asked(); c != chats || m != embeds {
		t.Errorf("%d summaries and %d vectors were paid for again", c-chats, m-embeds)
	}
}

func TestTheIndexFindsALeafByItsNewSummary(t *testing.T) {
	e, h, ids := rewriteEngine(t, 12)
	cutSummaries(t, e, ids[4])
	const fresh = "Zanzibar 여행 경비를 정산했다."
	h.set(func(string) (string, string) { return fresh, "stop" }, nil)
	built := e.LoadedAt()
	if rep := rewriteAll(t, e, RewriteOptions{}); rep.Rewritten != 1 {
		t.Fatalf("%+v", rep)
	}
	if !e.LoadedAt().After(built) || e.LastReused() != len(ids)-1 {
		t.Errorf("the index was not built from the rows that are loaded: %d reused", e.LastReused())
	}
	res, err := e.Search(context.Background(), SearchRequest{Query: fresh, Rooms: []string{rewriteRoom}, Ranking: retrieval.Hybrid,
		Intent: search.Intent{Kind: "other", Source: "none"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, hit := range res.Hits {
		if hit.DocID == ids[4] && hit.Summary == fresh && hit.Sources["summary_dense"] == 1 && hit.Sources["summary_lexical"] == 1 {
			return
		}
	}
	t.Errorf("the leaf is not the first by its summary's meaning and words among %d hits", len(res.Hits))
}
