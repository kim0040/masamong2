package application

import (
	"testing"

	"masamong/internal/chat"
	"masamong/internal/memory/search"
)

// The turn's record says why memory gave nothing or a rougher order, in closed values, also in a room
// whose words are not kept. A reranker that had nothing to rank did not fail.
func TestTurnRecordSaysWhyMemoryFellShort(t *testing.T) {
	t.Parallel()
	var s *Service // withLoggingLevel reads nothing of it
	hit := []search.Hit{{Rank: 1, DocID: "l1"}}
	for _, tc := range []struct {
		name, key, want string
		res             chat.Result
	}{
		{"service too slow", "memory_error", "timeout", chat.Result{Retrieve: map[string]any{"error": "timeout"}}},
		{"index loading", "memory_error", "index_not_ready", chat.Result{Retrieve: map[string]any{"error": "index_not_ready"}}},
		{"reranker too slow", "rerank_error", "timeout", chat.Result{Hits: hit, Retrieve: map[string]any{"applied": "hybrid_fallback", "rerank_error": "timeout"}}},
		{"nothing to rank", "rerank_error", "", chat.Result{Retrieve: map[string]any{"rerank_error": "rerank_error"}}},
		{"all well", "memory_error", "", chat.Result{Hits: hit, Retrieve: map[string]any{"applied": "rerank"}}},
	} {
		body := chatTurnBody(ChatInput{Message: "질문", sourceRefs: &[]string{}}, tc.res, nil, "answered")
		for _, level := range []string{"", "none"} {
			got, _ := s.withLoggingLevel(level, "answered", nil, body)[tc.key].(string)
			if got != tc.want {
				t.Errorf("%s (logging %q): %s = %q, want %q", tc.name, level, tc.key, got, tc.want)
			}
		}
	}
}
