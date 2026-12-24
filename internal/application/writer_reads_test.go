package application_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"masamong/internal/action"
	"masamong/internal/catalog"
)

// One connection writes, and every capture, answer and command waits for it. A read on it waits as well, and holds up
// all of them while it lasts, so reads go beside it (storage.Store.Reader). These are the ones that do not, by
// "file func", with the reason.
var readsOnTheWriter = map[string]string{
	"application/privacy.go read":                             "once, before the first message: who takes part must be complete",
	"application/store_config.go loadCASState":                "the settings are compared and written in steps that must see each other",
	"memory/store/aliases.go migrateAliases":                  "at the start, before the migration it decides on",
	"memory/store/message_vectors.go cleanMessageCacheCopies": "at the start, before the clean-up it decides on",
	"memory/store/privacy.go migrateSummaryCache":             "at the start, before the migration it decides on",
	"memory/store/observations.go DeleteAccountMessages":      "between the tombstone and the deletions of the same person",
}

func TestReadsGoBesideTheWriter(t *testing.T) {
	t.Parallel()
	left := maps.Clone(readsOnTheWriter)
	root := filepath.Join("..", "..", "internal")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		name, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if name = filepath.ToSlash(name); strings.HasPrefix(name, "storage/") {
			return nil // it opens, moves and dumps databases
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			ast.Inspect(fn, func(n ast.Node) bool {
				call, ok := n.(*ast.SelectorExpr)
				if !ok || !strings.HasPrefix(call.Sel.Name, "Query") {
					return true
				}
				if on, ok := call.X.(*ast.SelectorExpr); !ok || on.Sel.Name != "DB" {
					return true
				}
				site := name + " " + fn.Name.Name
				if readsOnTheWriter[site] == "" {
					t.Errorf("%s: %s reads on the connection that writes; use Reader()", fset.Position(call.Pos()), fn.Name.Name)
				}
				delete(left, site)
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, site := range slices.Sorted(maps.Keys(left)) {
		t.Errorf("%s no longer reads on the writer: take it off the list", site)
	}
}

// The commands and console pages that only show something answer while a write goes on, however long it takes.
func TestReadingActionsDoNotWaitForAWrite(t *testing.T) {
	t.Parallel()
	writes := map[string]string{
		"activity.ranking": "its uses are counted", "help.version": "its uses are counted", "memory.search": "its uses are counted",
		"notices.status": "its uses are counted", "polls.result": "its uses are counted", "transfer.recent": "its uses are counted",
		"agent.simulate": "it keeps a trace", "stats.export": "it makes the number of this installation",
		"updates.check": "it keeps what it found",
	}
	svc := setupSvc(t)
	serveAnyServer(t, svc)
	if _, err := svc.MemoryEngine(); err != nil { // made once, with its tables
		t.Fatal(err)
	}
	in, err := json.Marshal(map[string]any{"id": "x", "guild_id": "1", "channel_id": "2", "room": "discord:1:2", "query": "lunch", "user_id": "3", "days": 7})
	if err != nil {
		t.Fatal(err)
	}
	ask := func(act string) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		svc.Execute(ctx, action.Request{Action: act, Input: in, Locale: "en"})
	}
	ask("channels.view.show") // the first look at a channel loads the threads
	n := 0
	if err := svc.Store.WithWriter(func(*sql.Tx) error {
		for _, a := range catalog.All() {
			if a.Effects != "read" || a.Availability != catalog.Executable || writes[a.ID] != "" {
				continue
			}
			done := make(chan struct{})
			go func() { defer close(done); ask(a.ID) }()
			select {
			case <-done:
				n++
			case <-time.After(10 * time.Second):
				t.Errorf("%s waits for the write", a.ID)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if n < 60 {
		t.Errorf("only %d commands were asked", n)
	}
}
