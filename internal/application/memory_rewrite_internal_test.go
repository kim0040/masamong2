package application

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"masamong/internal/action"
	"masamong/internal/config"
	"masamong/internal/errcode"
	"masamong/internal/jobs"
	"masamong/internal/memory/engine"
)

const cutSummary = "주말에 가평으로 캠핑을 가기로 하고 준비물을 나눴주말에 가평으로 캠핑을 가기로 하고 준비물을 나눴주말에 가평으로 캠핑을 가기로 하고 준비물을 나눴주말에 가평으로 캠핑을 가기로 하고 준비물을 나눴"

// rewriteService is a service with four leaves of one room, all with a summary that was cut off. gate, when set, holds
// every summary request until it is closed. calls counts the paid requests.
func rewriteService(t *testing.T) (s *Service, eng *engine.Engine, room string, calls *atomic.Int32, gate *atomic.Pointer[chan struct{}]) {
	t.Helper()
	calls, gate = new(atomic.Int32), new(atomic.Pointer[chan struct{}])
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Input []string }
		_ = json.NewDecoder(r.Body).Decode(&req)
		if r.Method == http.MethodPost { // the list of models is free, and read after each change of the settings
			calls.Add(1)
		}
		if r.URL.Path == "/embeddings" {
			var data []map[string]any
			for i := range req.Input {
				v := make([]float32, 8)
				v[(i+3)%8] = 1
				data = append(data, map[string]any{"index": i, "embedding": v})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data, "usage": map[string]any{"cost": 0.000001}})
			return
		}
		if g := gate.Load(); g != nil {
			select {
			case <-*g:
			case <-r.Context().Done():
				return
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]any{"content": "캠핑 약속을 잡았다."}, "finish_reason": "stop"}},
			"usage": map[string]any{"cost": 0.0001}})
	}))
	t.Cleanup(srv.Close)
	s = privacyServiceEnv(t, map[string]string{"FAKE_REWRITE_KEY": "synthetic"})
	if r := s.mutateConfig(action.Request{}, func(d *config.Document) error {
		d.Providers["rewritehost"] = config.Provider{Kind: config.KindOpenAI, BaseURL: srv.URL, CredentialRef: "env:FAKE_REWRITE_KEY"}
		d.Models["embed"] = config.Model{Provider: "rewritehost", Model: "fake/embed"}
		d.Models["summary"] = config.Model{Provider: "rewritehost", Model: "fake/summary"}
		d.Memory.Embed, d.Memory.Capture, d.Memory.Summaries = true, true, true
		return nil
	}); !r.OK {
		t.Fatal(r.Error)
	}
	eng, err := s.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	room = engine.RoomKey("1", "10")
	base := time.Now().Add(-100 * time.Hour)
	for i := range 32 { // eight messages make a leaf
		m := engine.LiveMessage{GuildID: "1", ChannelID: "10", MessageID: fmt.Sprintf("m-%d", i), AuthorID: "u", AuthorName: "철수",
			Content: fmt.Sprintf("캠핑 이야기 %d", i), At: base.Add(time.Duration(i/8)*3*time.Hour + time.Duration(i%8)*time.Minute)}
		if _, err := eng.Capture(m); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := eng.IndexRooms(t.Context(), engine.IndexOptions{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.DB.Exec(`UPDATE memory_leaves SET summary=? WHERE summary_vec IS NOT NULL`, cutSummary); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.DB.Exec(`DELETE FROM memory_embed_cache WHERE kind='summary_text'`); err != nil {
		t.Fatal(err)
	}
	if n := cutLeft(t, s); n != 4 {
		t.Fatalf("%d leaves with a summary, want 4", n)
	}
	calls.Store(0)
	return s, eng, room, calls, gate
}

func cutLeft(t *testing.T, s *Service) (n int) {
	t.Helper()
	if err := s.Store.DB.QueryRow(`SELECT COUNT(*) FROM memory_leaves WHERE summary=?`, cutSummary).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// waitForCall waits until a run has asked a model.
func waitForCall(t *testing.T, calls *atomic.Int32) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); calls.Load() == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the run did not begin")
		}
	}
}

func rewriteOutput(t *testing.T, r action.Result) map[string]any {
	t.Helper()
	if !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	raw, _ := json.Marshal(r.Output)
	out := map[string]any{}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "캠핑") {
		t.Errorf("the answer has text of the memory: %s", raw)
	}
	return out
}

const rewriteAction = "memory.summaries.rewrite"

func TestSummariesRewriteCountsUnlessTold(t *testing.T) {
	t.Parallel()
	s, _, room, calls, _ := rewriteService(t)
	for _, in := range []map[string]any{{}, {"dry_run": true}, {"dry_run": "yes"}, {"background": true}, {"rooms": []string{room}}} {
		out := rewriteOutput(t, runAction(t, s, rewriteAction, in))
		est, _ := out["estimate"].(map[string]any)
		if out["dry_run"] != true || out["found"] != 4.0 || est["total_usd"].(float64) <= 0 {
			t.Errorf("%v: %v", in, out)
		}
	}
	if n := cutLeft(t, s); n != 4 || calls.Load() != 0 {
		t.Fatalf("%d cut summaries left and %d calls after dry runs", n, calls.Load())
	}
	out := rewriteOutput(t, runAction(t, s, rewriteAction, map[string]any{"dry_run": false, "limit": 3}))
	if out["dry_run"] != false || out["found"] != 4.0 || out["rewritten"] != 3.0 || out["left"] != 1.0 || out["spent_usd"].(float64) <= 0 || out["stopped_by"] != "" {
		t.Errorf("%v", out)
	}
	if n := cutLeft(t, s); n != 1 {
		t.Errorf("%d cut summaries left, want 1", n)
	}
}

func TestSummariesRewriteRefusals(t *testing.T) {
	t.Parallel()
	s, _, _, calls, _ := rewriteService(t)
	run := func(in map[string]any, by *action.Invoker) string {
		raw, _ := json.Marshal(in)
		r := s.Execute(t.Context(), action.Request{Action: rewriteAction, Input: raw, Invoker: by, Locale: "en"})
		if r.OK {
			return ""
		}
		return r.Error.Code
	}
	for name, c := range map[string]struct {
		in   map[string]any
		by   *action.Invoker
		want string
	}{
		"a Discord manager":          {map[string]any{"dry_run": false}, &action.Invoker{Via: "command", GuildID: "1", UserID: "7", Manager: true}, errcode.PermissionDenied},
		"a Discord manager, dry run": {map[string]any{}, &action.Invoker{Via: "chat", GuildID: "1", UserID: "7", Manager: true}, errcode.PermissionDenied},
		"a room nobody has":          {map[string]any{"rooms": []string{"discord:1:99"}}, nil, errcode.InvalidInput},
		"a limit below zero":         {map[string]any{"limit": -1}, nil, errcode.InvalidInput},
		"a budget over the most":     {map[string]any{"budget_usd": 1001}, nil, errcode.InvalidInput},
	} {
		if got := run(c.in, c.by); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
	if r := s.mutateConfig(action.Request{}, func(d *config.Document) error { d.Memory.Summaries = false; return nil }); !r.OK {
		t.Fatal(r.Error)
	}
	if got := run(map[string]any{"dry_run": false}, nil); got != errcode.FeatureDisabled {
		t.Errorf("with summaries switched off: %q", got)
	}
	s.practice = true
	if got := run(map[string]any{}, nil); got != errcode.FeatureDisabled {
		t.Errorf("in the practice space: %q", got)
	}
	if n, left := calls.Load(), cutLeft(t, s); n != 0 || left != 4 {
		t.Errorf("%d calls and %d cut summaries left after refused calls", n, left)
	}
}

func TestSummariesRewriteRunsAsOneJob(t *testing.T) {
	t.Parallel()
	s, _, _, calls, gate := rewriteService(t)
	hold := make(chan struct{})
	gate.Store(&hold)
	job := map[string]any{"dry_run": false, "background": true}
	first := runAction(t, s, rewriteAction, job)
	if out := rewriteOutput(t, first); out["already_running"] != false || first.JobID == "" {
		t.Fatalf("%v", out)
	}
	for _, in := range []map[string]any{job, {"dry_run": false}} { // a second call gets the first run, in either form
		r := runAction(t, s, rewriteAction, in)
		if out := rewriteOutput(t, r); out["already_running"] != true || r.JobID != first.JobID {
			t.Fatalf("%v", out)
		}
	}
	waitForCall(t, calls)
	if r := runAction(t, s, "jobs.cancel", map[string]any{"id": first.JobID}); !r.OK {
		t.Fatal(r.Error)
	}
	if done := waitJobDone(t, s, first.JobID); done["status"] != string(jobs.Cancelled) {
		t.Fatalf("%v", done)
	}
	s.runs.rewrite.Lock() // the cancelled run has ended
	n := cutLeft(t, s)
	s.runs.rewrite.Unlock()
	if n != 4 {
		t.Fatalf("%d cut summaries left after a cancel", n)
	}
	gate.Store(nil)
	if r := runAction(t, s, "jobs.retry", map[string]any{"id": first.JobID}); !r.OK {
		t.Fatal(r.Error)
	}
	done := waitJobDone(t, s, first.JobID)
	j, err := getJob(s.Store, first.JobID)
	if err != nil || done["status"] != string(jobs.Succeeded) || !strings.Contains(j.Result, `"rewritten":4`) || strings.Contains(j.Result, "캠핑") {
		t.Fatalf("%v %s %v", done, j.Result, err)
	}
	if n := cutLeft(t, s); n != 0 {
		t.Fatalf("%d cut summaries left", n)
	}
}

func TestSummariesRewriteInARequestIsAlone(t *testing.T) {
	t.Parallel()
	s, _, _, calls, gate := rewriteService(t)
	hold := make(chan struct{})
	gate.Store(&hold)
	ended := make(chan action.Result, 1)
	go func() { ended <- runAction(t, s, rewriteAction, map[string]any{"dry_run": false}) }()
	waitForCall(t, calls)
	for _, background := range []bool{false, true} {
		if r := runAction(t, s, rewriteAction, map[string]any{"dry_run": false, "background": background}); r.OK || r.Error.Code != errcode.ConfigConflict {
			t.Errorf("a second run (background %v): %+v", background, r)
		}
	}
	close(hold)
	if out := rewriteOutput(t, <-ended); out["rewritten"] != 4.0 {
		t.Fatalf("%v", out)
	}
}

// A restart pays for nothing: a job that was waiting or running is over, and the next run takes up what is left.
func TestARestartDoesNotTakeUpARewrite(t *testing.T) {
	t.Parallel()
	s, _, _, calls, _ := rewriteService(t)
	waiting, err := s.Enqueue(jobRewrite, "", `{"budget_usd":1}`)
	if err != nil {
		t.Fatal(err)
	}
	running, err := s.Enqueue(jobRewrite, "", `{"budget_usd":1}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.TakeLease(running.ID, "lease_gone", jobLeaseTTL); err != nil {
		t.Fatal(err)
	}
	s.ResumeJobs(t.Context())
	for _, id := range []string{waiting.ID, running.ID} {
		j, err := getJob(s.Store, id)
		if err != nil || j.Status != jobs.Failed || j.ErrorCode != "INTERRUPTED" || !strings.Contains(j.Result, "start it again") {
			t.Errorf("%+v %v", j, err)
		}
	}
	s.jobsWG.Wait()
	if calls.Load() != 0 || cutLeft(t, s) != 4 {
		t.Error("a restart wrote summaries")
	}
	if out := rewriteOutput(t, runAction(t, s, rewriteAction, map[string]any{"dry_run": false})); out["rewritten"] != 4.0 {
		t.Errorf("the run after it: %v", out)
	}
}
