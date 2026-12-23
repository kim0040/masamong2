package application_test

import (
	"context"
	"testing"
	"time"

	"masamong/internal/application"
	"masamong/internal/config"
	"masamong/internal/memory/engine"
	"masamong/internal/testutil"
)

// Another model for a role that search does not index with, or another name for a block, leaves the loaded index alone: a
// rebuild takes seconds and a second copy of it. A setting that the index is built from replaces it in the background.
func TestMostChangesKeepTheLoadedIndex(t *testing.T) {
	t.Parallel()
	f := &flakyEmbedder{}
	svc := embedSvc(t, t.TempDir(), f.server(t).URL)
	capture(t, svc, "kept", 8)
	svc.MemoryPassForTest(context.Background())
	first := engineOf(t, svc)
	loaded := first.Index()
	if loaded == nil || len(loaded.Leaves) != 1 {
		t.Fatal("no index to begin with")
	}

	applyDoc(t, svc, func(d *config.Document) {
		d.Models["rerank"] = config.Model{Provider: "openrouter", Model: "fake/rerank"}
	})
	if res := exec(svc, "memory.blocks.update", map[string]any{"source_room": "discord:g:kept", "label": "캠핑 방"}); !res.OK {
		t.Fatalf("%+v", res.Error)
	}
	eng := engineOf(t, svc)
	time.Sleep(100 * time.Millisecond) // a rebuild of one leaf would have ended
	if eng == first || eng.Models.Rerank != "fake/rerank" || eng.Index() != loaded {
		t.Fatalf("a new engine: %v, with the model %q and the same index: %v", eng != first, eng.Models.Rerank, eng.Index() == loaded)
	}
	block := out(t, svc, "memory.blocks.list", nil)["blocks"].([]any)[0].(map[string]any)
	if block["label"] != "캠핑 방" {
		t.Fatalf("the block is called %v", block["label"])
	}

	applyDoc(t, svc, func(d *config.Document) { d.Memory.PersonAliases = map[string][]string{"철수": {"철이"}} })
	eng = engineOf(t, svc)
	testutil.WaitFor(t, 5*time.Second, "an index with the new names", func() bool {
		return eng.Index() != loaded && len(eng.Index().Cfg.PersonAliases) == 1
	})
}

func engineOf(t *testing.T, svc *application.Service) *engine.Engine {
	t.Helper()
	eng, err := svc.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	return eng
}
