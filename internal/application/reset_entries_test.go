package application

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"masamong/internal/fsutil"
	"masamong/internal/memory/engine"
	"masamong/internal/storage"
)

// Every top-level folder or file the product creates under a data root must be classified in
// dataRootEntries (erased by a reset, or kept on purpose). The sources are scanned for
// filepath.Join(<data root>, <name>, ...) and the like, so a new folder that nobody thought about fails here
// instead of silently surviving "erase everything" (rag/ held the attached documents of channels). The name may be a
// constant, and the data root may be written as the folder of the database.
func TestEveryDataRootEntryIsClassified(t *testing.T) {
	t.Parallel()
	fset := token.NewFileSet()
	files, dirOf := []*ast.File{}, map[*ast.File]string{}
	names := map[string]string{} // constants by folder and by package: "<folder or package>.<name>"
	for _, top := range []string{"../../internal", "../../cmd"} {
		_ = filepath.WalkDir(top, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			f, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			files, dirOf[f] = append(files, f), filepath.Dir(path)
			for _, decl := range f.Decls {
				gen, ok := decl.(*ast.GenDecl)
				if !ok || gen.Tok != token.CONST {
					continue
				}
				for _, spec := range gen.Specs {
					v := spec.(*ast.ValueSpec)
					for i, id := range v.Names {
						if i < len(v.Values) {
							if lit, ok := v.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
								value, _ := strconv.Unquote(lit.Value)
								names[dirOf[f]+"."+id.Name], names[f.Name.Name+"."+id.Name] = value, value
							}
						}
					}
				}
			}
			return nil
		})
	}
	last := func(e ast.Expr) string { // root, s.DataRoot, st.Path()
		if call, ok := e.(*ast.CallExpr); ok && len(call.Args) == 0 {
			e = call.Fun
		}
		switch x := e.(type) {
		case *ast.Ident:
			return x.Name
		case *ast.SelectorExpr:
			return "." + x.Sel.Name
		}
		return ""
	}
	dataRoot := func(e ast.Expr) bool {
		if call, ok := e.(*ast.CallExpr); ok && len(call.Args) == 1 && last(call.Fun) == ".Dir" {
			switch last(call.Args[0]) {
			case ".path", ".Path", "dbPath", ".DBPath", ".SQLitePath":
				return true
			}
			return false
		}
		switch strings.TrimPrefix(last(e), ".") {
		case "root", "dataRoot", "DataRoot":
			return true
		}
		return false
	}
	found := map[string][]string{}
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) < 2 || !dataRoot(call.Args[0]) {
				return true
			}
			switch strings.TrimPrefix(last(call.Fun), ".") {
			case "Join", "CreateTemp", "MkdirTemp", "AcquireNamedLock":
			default:
				return true
			}
			name := ""
			switch x := call.Args[1].(type) {
			case *ast.BasicLit:
				name, _ = strconv.Unquote(x.Value)
			case *ast.Ident:
				name = names[dirOf[f]+"."+x.Name]
			case *ast.SelectorExpr:
				if pkg, ok := x.X.(*ast.Ident); ok {
					name = names[pkg.Name+"."+x.Sel.Name]
				}
			}
			if name = strings.Split(filepath.ToSlash(name), "/")[0]; name != "" {
				found[name] = append(found[name], fset.Position(call.Pos()).String())
			}
			return true
		})
	}
	// one name of each way to write it, and the file that makes it
	for name, file := range map[string]string{"rag": "channels.go", storage.SettingsName: "settings.go", "discord-message-reconciliation": "reconciliation.go",
		"pending-events": "events.go", "maintenance.lock": "backup.go", "maintenance-refused-*.json": "reset.go"} {
		if !strings.Contains(strings.Join(found[name], " "), file) {
			t.Errorf("the scan does not see %q in %s: the test is broken", name, file)
		}
	}
	var all []string
	for name := range found {
		all = append(all, name)
	}
	sort.Strings(all)
	for _, name := range all {
		if _, ok := dataRootEntries[name]; !ok {
			t.Errorf("%q is created under the data root (%s) but is not classified in dataRootEntries: decide whether instance.reset erases it", name, found[name][0])
		}
	}
	// what the table says is erased must really be in the reset plan
	targets := map[string]bool{}
	for _, p := range resetTargets("/r", "/r/masamong.db", true) {
		targets[filepath.Base(p)] = true
	}
	for name, kind := range dataRootEntries {
		if strings.HasPrefix(kind, "erase") && !targets[name] {
			t.Errorf("%q is classified %q but resetTargets does not erase it", name, kind)
		}
		if kind == "keep" && targets[name] {
			t.Errorf("%q is classified keep but resetTargets erases it", name)
		}
	}
}

// A reset journal of an earlier release, whose plan is shorter, resumes and still erases what joined it since.
func TestResetJournalOfAnEarlierReleaseFinishesTheWholePlan(t *testing.T) {
	t.Parallel()
	for release, missing := range map[string]int{"before rag and notices": 5, "before the waiting changes": 3} {
		t.Run(release, func(t *testing.T) {
			t.Parallel()
			s := maintenanceService(t, true)
			root := s.DataRoot
			folders := []string{"rag/channels/g/c", "notices", "imports", "pending-events/capture", "discord-message-reconciliation"}
			for _, name := range folders {
				_ = os.MkdirAll(filepath.Join(root, name), 0o700)
				_ = os.WriteFile(filepath.Join(root, name, "owned"), []byte("owned"), 0o600)
			}
			maintenanceAction(t, s, "instance.reset", map[string]any{"confirm": "reset", "backup": false})
			_ = s.Close()
			path := filepath.Join(root, maintenancePending)
			j, err := readMaintenance(path, root)
			if err != nil {
				t.Fatal(err)
			}
			j.Targets = j.Targets[:len(j.Targets)-missing] // what that release planned
			if err := saveMaintenance(path, j, "requested"); err != nil {
				t.Fatal(err)
			}
			if err := RecoverMaintenance(root, slog.Default()); err != nil {
				t.Fatal(err)
			}
			for _, name := range folders {
				if _, err := os.Lstat(filepath.Join(root, strings.Split(name, "/")[0])); !os.IsNotExist(err) {
					t.Errorf("%s survived the reset", name)
				}
			}
		})
	}
}

// Messages, edits and deletions the database did not take yet go with it. Applied to the next database, they would
// bring the old instance's messages into it.
func TestAResetErasesWhatWaitedForTheDatabase(t *testing.T) {
	t.Parallel()
	for _, file := range []string{"masamong.db", "sub/custom.db"} { // the events lie beside the database
		t.Run(file, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			if err := storage.SaveSettings(root, storage.Settings{Backend: "sqlite", SQLiteFile: file}); err != nil {
				t.Fatal(err)
			}
			open := func(name string) *Service {
				t.Helper()
				s, err := Open(root, nil, false)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = s.Close() })
				maintenanceAction(t, s, "setup.resume", map[string]any{"instance": name})
				return s
			}
			s := open("before")
			s.Daemon = true
			maintenanceAction(t, s, "instance.reset", map[string]any{"confirm": "reset", "backup": false})
			_ = s.Close()

			const words = "words of the old instance"
			message := engine.LiveMessage{GuildID: "100100000000000001", ChannelID: "100100000000000002", MessageID: "100100000000000101", AuthorID: "100100000000000201", Content: words, At: time.Now()}
			if _, err := s.Store.EnqueueEvent("capture", message); err != nil {
				t.Fatal(err)
			}
			id, err := s.Store.EnqueueEvent("source-change", redactionJob{Guild: message.GuildID, Channel: message.ChannelID, Messages: []string{message.MessageID}, Operation: "edit", Content: words, At: time.Now().UTC().Format(time.RFC3339Nano)})
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Store.SuspendEvent("source-change", id); err != nil {
				t.Fatal(err)
			}
			queue := filepath.Join(root, "discord-message-reconciliation")
			for _, path := range []string{filepath.Join(queue, "e-1.json"), filepath.Join(queue, "d-2.json.corrupt"), queue + ".json", queue + ".json.unresolved.corrupt", queue + ".json.1.corrupt"} {
				if err := fsutil.WriteAtomic(path, []byte(words), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := RecoverMaintenance(root, slog.Default()); err != nil {
				t.Fatal(err)
			}
			_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return err
				}
				if raw, err := os.ReadFile(path); err != nil || strings.Contains(string(raw), words) {
					t.Errorf("%s survived the reset (%v)", path, err)
				}
				return nil
			})
			again := open("after")
			if _, err := again.MemoryEngine(); err != nil { // makes the tables
				t.Fatal(err)
			}
			if _, err := again.retryEvents(context.Background()); err != nil {
				t.Fatal(err)
			}
			if n := countRows(t, again, "memory_observations"); n != 0 {
				t.Errorf("%d old messages came into the new database", n)
			}
		})
	}
}
