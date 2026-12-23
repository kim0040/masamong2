package application_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"masamong/internal/application"
	"masamong/internal/clock"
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

// How much a model thinks is no part of what is stored. Another level, for the short notes or for the whole summary
// role, writes no sentence and makes no vector again: on a live bot that would be its whole history.
func TestAnotherEffortWritesNothingAgain(t *testing.T) {
	t.Parallel()
	f := &flakyEmbedder{}
	f.writes.Store(true)
	svc := embedSvc(t, t.TempDir(), f.server(t).URL)
	applyDoc(t, svc, func(d *config.Document) {
		d.Models["summary"] = config.Model{Provider: "openrouter", Model: "fake/summary"}
		d.Memory.Summaries, d.Memory.DerivedBudgetUSD = true, "0" // room memory would ask the same model
	})
	capture(t, svc, "kept", 24)
	svc.MemoryPassForTest(context.Background())
	embeds, summaries, loaded := f.calls.Load(), f.wrote.Load(), engineOf(t, svc).Index()
	if embeds == 0 || summaries != 3 || loaded == nil || len(loaded.Leaves) != 3 {
		t.Fatalf("nothing to keep: %d embedding calls, %d summaries", embeds, summaries)
	}
	left := func() engine.Estimate {
		t.Helper()
		rep, err := engineOf(t, svc).IndexRooms(context.Background(), engine.IndexOptions{DryRun: true}, nil)
		if err != nil || rep.Estimate == nil {
			t.Fatalf("%+v %v", rep, err)
		}
		return *rep.Estimate
	}
	summaryLevel := func(level string) func(d *config.Document) {
		return func(d *config.Document) {
			m := d.Models["summary"]
			m.Effort = level
			d.Models["summary"] = m
		}
	}
	for name, change := range map[string]func(d *config.Document){
		"short notes at low":      func(d *config.Document) { d.Memory.ShortNotesEffort = "low" },
		"short notes at high":     func(d *config.Document) { d.Memory.ShortNotesEffort = "high" },
		"summary model at medium": summaryLevel("medium"),
		"summary model at none":   summaryLevel("none"),
	} {
		applyDoc(t, svc, change)
		if w := left(); w.LeafEmbeds != 0 || w.Summaries != 0 || w.SummaryVectors != 0 || w.MessageEmbeds != 0 {
			t.Errorf("%s: %+v would be made again", name, w)
		}
		svc.MemoryPassForTest(context.Background())
		if f.calls.Load() != embeds || f.wrote.Load() != summaries || engineOf(t, svc).Index() != loaded {
			t.Errorf("%s: %d embedding calls and %d summaries more, the same index: %v", name, f.calls.Load()-embeds, f.wrote.Load()-summaries, engineOf(t, svc).Index() == loaded)
		}
	}
	// the same questions do notice a change that costs
	applyDoc(t, svc, func(d *config.Document) {
		d.Models["embed"] = config.Model{Provider: "openrouter", Model: "fake/other"}
	})
	if w := left(); w.LeafEmbeds != 3 {
		t.Fatalf("another embedding model: %+v", w)
	}
}

func engineOf(t *testing.T, svc *application.Service) *engine.Engine {
	t.Helper()
	eng, err := svc.MemoryEngine()
	if err != nil {
		t.Fatal(err)
	}
	return eng
}

// takeLeaves takes the table of the leaves away, so that every read of it fails, and gives it back.
func takeLeaves(t *testing.T, svc *application.Service, away bool) {
	t.Helper()
	from, to := "memory_leaves", "memory_leaves_away"
	if !away {
		from, to = to, from
	}
	if _, err := svc.Store.DB.Exec(`ALTER TABLE ` + from + ` RENAME TO ` + to); err != nil {
		t.Fatal(err)
	}
}

// The build after a settings change failed, and nobody speaks. The next pass builds the index anyway, once, and also when
// nothing is embedded any more: what is there is still searched.
func TestAPassWithNothingNewMakesUpForAFailedBuild(t *testing.T) {
	t.Parallel()
	for _, embed := range []bool{true, false} {
		t.Run(fmt.Sprintf("embed %v", embed), func(t *testing.T) {
			t.Parallel()
			f := &flakyEmbedder{}
			svc := embedSvc(t, t.TempDir(), f.server(t).URL)
			capture(t, svc, "kept", 8)
			svc.MemoryPassForTest(context.Background())
			loaded := engineOf(t, svc).Index()

			size := func(n any) { // a piece whose size is no number cannot be read into an index
				t.Helper()
				if _, err := svc.Store.DB.Exec(`UPDATE memory_leaves SET n=?`, n); err != nil {
					t.Fatal(err)
				}
			}
			size("x")
			applyDoc(t, svc, func(d *config.Document) {
				d.Memory.PersonAliases, d.Memory.Embed = map[string][]string{"철수": {"철이"}}, embed
			})
			eng := engineOf(t, svc)
			testutil.WaitFor(t, 5*time.Second, "the failed build", func() bool {
				m, ok := eng.ResidencyMeasurement()
				return ok && m.Outcome == engine.ReloadFailed
			})
			size(8)
			if eng.Index() != loaded {
				t.Fatal("the old index does not serve meanwhile")
			}
			calls := f.calls.Load()
			svc.MemoryPassForTest(context.Background())
			built := eng.Index()
			if built == loaded || len(built.Cfg.PersonAliases) != 1 || f.calls.Load() != calls {
				t.Fatalf("built again: %v, with %d calls", built != loaded, f.calls.Load()-calls)
			}
			if svc.MemoryPassForTest(context.Background()); eng.Index() != built {
				t.Fatal("every pass builds the index")
			}
		})
	}
}

// A pass can fail before it looks at the first room. That counts like any other failure, and a pass that finds nothing
// left to do ends it.
func TestAPassThatFailsBeforeTheFirstRoomIsNoticed(t *testing.T) {
	t.Parallel()
	// the rooms with vectors of another width are looked for first, for a model whose vectors cannot be cut; for one that
	// can, the ended conversations are the first thing to fail
	for _, model := range []string{"fake/embed", "qwen/qwen3-embedding-0.6b"} {
		t.Run(model, func(t *testing.T) {
			t.Parallel()
			f := &flakyEmbedder{}
			svc := embedSvc(t, t.TempDir(), f.server(t).URL)
			applyDoc(t, svc, func(d *config.Document) { d.Models["embed"] = config.Model{Provider: "openrouter", Model: model} })
			capture(t, svc, "kept", 8)
			svc.MemoryPassForTest(context.Background())
			told := func() bool {
				t.Helper()
				for _, a := range out(t, svc, "dashboard.overview", nil)["attention"].([]any) {
					if a.(map[string]any)["key"] == "memory_index_failing" {
						return true
					}
				}
				return false
			}
			now := time.Now()
			takeLeaves(t, svc, true)
			for _, after := range []time.Duration{0, 2 * time.Hour} {
				svc.Clock = clock.Fixed{T: now.Add(after)}
				svc.MemoryPassForTest(context.Background())
			}
			takeLeaves(t, svc, false)
			if !told() {
				t.Fatal("nobody hears that memory is not indexed for two hours")
			}
			svc.MemoryPassForTest(context.Background())
			if told() {
				t.Fatal("the failure is still shown after a pass that worked")
			}
		})
	}
}
