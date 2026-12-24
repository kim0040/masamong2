package application_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"masamong/internal/application"
	"masamong/internal/config"
	"masamong/internal/memory/retrieval"
)

// checkedHost answers a turn that searches the web and the memory. The tool loop's second round is not
// answered before the rerank model has been asked: the memory search has to start, and to know what it
// may spend, while the loop is still at work.
type checkedHost struct {
	callUSD float64 // what one call of a chat model costs
	reranks atomic.Int32
	asked   chan struct{}
}

func (h *checkedHost) start(t *testing.T) string {
	h.asked = make(chan struct{}, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var in struct {
			Input []string        `json:"input"`
			TopN  int             `json:"top_n"`
			Tools json.RawMessage `json:"tools"`
		}
		_ = json.Unmarshal(raw, &in)
		usage := map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "cost": 0.0004}
		switch {
		case r.URL.Path == "/embeddings":
			data := make([]map[string]any, len(in.Input))
			for i := range data {
				v := make([]float32, 8)
				v[i%len(v)] = 1
				data[i] = map[string]any{"index": i, "embedding": v}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data, "usage": usage})
		case r.URL.Path == "/rerank":
			h.reranks.Add(1)
			h.asked <- struct{}{}
			results := make([]map[string]any, in.TopN)
			for i := range results {
				results[i] = map[string]any{"index": i, "relevance_score": 0.9}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"results": results, "usage": usage})
		default:
			usage["cost"] = h.callUSD
			msg := map[string]any{"role": "assistant", "content": "응"}
			switch {
			case len(in.Tools) > 0 && strings.Contains(string(raw), `"role":"tool"`):
				select {
				case <-h.asked:
				case <-time.After(5 * time.Second):
				}
				msg["content"] = "-"
			case len(in.Tools) > 0:
				msg = toolCallMsg([2]string{"search__web", `{"query":"캠핑장 소식"}`})
			case strings.Contains(string(raw), "tool_plan"):
				msg["content"] = `{"memory_requirement":"required","question_kind":"event","person_targets":[],"semantic_query":"가평 캠핑","tool_plan":[]}`
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": msg, "finish_reason": "stop"}}, "usage": usage})
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// A question that also uses a tool gets its memories checked against it by the rerank model, as one without a
// tool does, with the budget for a turn a new installation has and whatever the model costs that chooses the
// tools. What the loop might still pay used to be set aside first, which left less than the check asks for: such a
// question was always answered from unchecked pieces.
func TestAQuestionThatUsesAToolHasItsMemoriesChecked(t *testing.T) {
	t.Parallel()
	for name, callUSD := range map[string]float64{"a small model": 0.0004, "a dear model": 0.01} {
		t.Run(name, func(t *testing.T) { t.Parallel(); checkedBesideATool(t, callUSD) })
	}
}

func checkedBesideATool(t *testing.T, callUSD float64) {
	h := &checkedHost{callUSD: callUSD}
	svc := embedSvc(t, t.TempDir(), h.start(t))
	pointAt(t, svc, "exa", exaServer(t, 0.007).URL, "FAKE_EXA_KEY", "key-k1")
	applyDoc(t, svc, func(d *config.Document) {
		for role, model := range map[string]string{"planner": "fake/planner", "response": "fake/response", "rerank": "fake/rerank"} {
			d.Models[role] = config.Model{Provider: "openrouter", Model: model}
		}
		d.Chat.ToolMode = "loop"
		d.WebSearch.Order = []string{"exa"}
	})
	if got := svc.Doc().Memory.TurnBudgetUSD; got != "0.05" {
		t.Fatalf("the budget for a turn is %q: this test is about the usual one", got)
	}
	capture(t, svc, "c", 9)
	svc.MemoryPassForTest(context.Background())
	res, err := svc.ChatTurn(context.Background(), application.ChatInput{GuildID: "g", ChannelID: "c", Message: "우리 가평 캠핑 얘기 했던 거랑 캠핑장 소식 알려줘", Speaker: "철수", SpeakerID: "u", DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if st := toolStates(res)["search.web"]; st != "ok" {
		t.Fatalf("the web search did not run: %+v", res.Tools)
	}
	if n := h.reranks.Load(); n != 1 || res.Retrieve["applied"] != string(retrieval.Rerank) || len(res.Hits) == 0 {
		t.Fatalf("rerank model asked %d times, ranking %v (%v), %d hits", n, res.Retrieve["applied"], res.Retrieve["ranking_auto_reason"], len(res.Hits))
	}
}
