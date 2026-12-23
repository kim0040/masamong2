package application_test

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"masamong/locales"
)

// A Discord card fills a failure's sentence again, in the reader's language, from the error's args. A value that is
// only in the message leaves a hole there ("” was not found"), and a key without a text becomes the generic
// sentence, whatever the message says.
func TestEveryFailuresArgsFillItsSentence(t *testing.T) {
	t.Parallel()
	raw, err := locales.FS.ReadFile("en.json")
	if err != nil {
		t.Fatal(err)
	}
	texts := map[string]string{}
	if err := json.Unmarshal(raw, &texts); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob("*.go")
	fset, checked := token.NewFileSet(), 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				key, given := failureOf(call, fn.Body)
				if key == "" {
					return true
				}
				checked++
				text, known := texts[key]
				if !known {
					t.Errorf("%s: no text for %q", fset.Position(call.Pos()), key)
					return true
				}
				for _, m := range placeholder.FindAllStringSubmatch(text, -1) {
					if !given[m[1]] {
						t.Errorf("%s: %q says {%s}, which the error's args do not carry", fset.Position(call.Pos()), key, m[1])
					}
				}
				return true
			})
		}
	}
	if checked < 200 {
		t.Fatalf("only %d failures were looked at: does the test still find them?", checked)
	}
}

var placeholder = regexp.MustCompile(`\{([a-z_]+)\}`)

// failureOf is the message key of action.Fail, failErr or refuse with a key written in place, and the names its args
// carry.
func failureOf(call *ast.CallExpr, body *ast.BlockStmt) (string, map[string]bool) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || len(call.Args) < 3 {
		return "", nil
	}
	lit := func(e ast.Expr) string {
		if l, ok := e.(*ast.BasicLit); ok && l.Kind == token.STRING {
			v, _ := strconv.Unquote(l.Value)
			return v
		}
		return ""
	}
	key, given := lit(call.Args[2]), map[string]bool{}
	fromMap := func(e ast.Expr) {
		if m, ok := e.(*ast.CompositeLit); ok {
			for _, elt := range m.Elts {
				if kv, ok := elt.(*ast.KeyValueExpr); ok {
					given[lit(kv.Key)] = true
				}
			}
		}
	}
	switch sel.Sel.Name {
	case "refuse":
		for i := 3; i < len(call.Args); i += 2 {
			given[lit(call.Args[i])] = true
		}
	case "Fail", "failErr":
		if len(call.Args) < 5 {
			return "", nil
		}
		fromMap(call.Args[4])
		if id, ok := call.Args[4].(*ast.Ident); ok { // a map made earlier in the function
			ast.Inspect(body, func(n ast.Node) bool {
				as, ok := n.(*ast.AssignStmt)
				if !ok {
					return true
				}
				for i, l := range as.Lhs {
					if to, ok := l.(*ast.Ident); ok && to.Name == id.Name && i < len(as.Rhs) {
						fromMap(as.Rhs[i])
					}
					if at, ok := l.(*ast.IndexExpr); ok {
						if to, ok := at.X.(*ast.Ident); ok && to.Name == id.Name {
							given[lit(at.Index)] = true
						}
					}
				}
				return true
			})
		}
	default:
		return "", nil
	}
	return key, given
}
