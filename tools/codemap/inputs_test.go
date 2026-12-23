package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"masamong/internal/catalog"
)

// The walk below finds the inputs an Action reads: it starts at the Action's handler (dispatch.go) and follows
// the request and its input map through the package, taking only the branches this Action takes for the console
// and the command line (req.Action is the Action, req.Invoker is nil).

// inputWalk collects what one Action reads. reads maps an input's name to the functions that read it
// ("strVal", "boolVal", ...; "raw" for in["name"], "struct" for a decoded struct).
type inputWalk struct {
	idx    *pkgIndex
	consts map[string]string // package-level string constants
	types  map[string]*ast.StructType
	id     string
	reads  map[string]map[string]bool
	seen   map[string]bool
}

// inputEnv is what is known about the variables of one function while it is walked.
type inputEnv struct {
	file   *pkgFile
	fn     *funcDecl
	inputs map[string]bool     // hold the request's input
	reqs   map[string]bool     // hold the request
	keys   map[string][]string // strings whose values are known: a key parameter, a loop over a literal list
	nils   map[string]bool     // are nil without a chat caller: inv := req.Invoker
	known  map[string]bool     // booleans that are settled without a chat caller: _, _, fromDiscord := fortuneInvoker(req)
	locals map[string]ast.Expr // declared types, for a struct the input is decoded into
	funcs  map[string]*ast.FuncLit
	via    string // the package function that reads for its caller
}

// readers are the package's input readers: a read inside one of them counts for whoever called it.
var readers = map[string]bool{"strVal": true, "intVal": true, "boolVal": true, "strSlice": true, "formOn": true}

func newInputWalk(idx *pkgIndex, id string) *inputWalk {
	w := &inputWalk{idx: idx, consts: map[string]string{}, types: map[string]*ast.StructType{}, id: id,
		reads: map[string]map[string]bool{}, seen: map[string]bool{}}
	for _, pf := range idx.files {
		for _, d := range pf.file.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, sp := range gd.Specs {
				switch s := sp.(type) {
				case *ast.ValueSpec:
					for i, n := range s.Names {
						if gd.Tok == token.CONST && i < len(s.Values) {
							if v, ok := literal(s.Values[i]); ok {
								w.consts[n.Name] = v
							}
						}
					}
				case *ast.TypeSpec:
					if st, ok := s.Type.(*ast.StructType); ok {
						w.types[s.Name.Name] = st
					}
				}
			}
		}
	}
	return w
}

func literal(e ast.Expr) (string, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	v, err := strconv.Unquote(lit.Value)
	return v, err == nil
}

func (w *inputWalk) read(name, how string) {
	if w.reads[name] == nil {
		w.reads[name] = map[string]bool{}
	}
	w.reads[name][how] = true
}

// function walks f with the parameters named in env. Each distinct call is walked once.
func (w *inputWalk) function(f *funcDecl, env inputEnv) {
	key := fmt.Sprint(f.file.name, "·", f.recv, "·", f.name, env.inputs, env.reqs, env.keys, env.nils, env.via)
	if w.seen[key] || f.decl.Body == nil {
		return
	}
	w.seen[key] = true
	env.file, env.fn, env.locals, env.funcs, env.known = f.file, f, map[string]ast.Expr{}, map[string]*ast.FuncLit{}, map[string]bool{}
	w.block(f.decl.Body.List, &env)
}

// block walks statements in order and reports whether the end of the block is never reached.
func (w *inputWalk) block(list []ast.Stmt, env *inputEnv) bool {
	for _, st := range list {
		if w.stmt(st, env) {
			return true
		}
	}
	return false
}

func (w *inputWalk) stmt(st ast.Stmt, env *inputEnv) (ends bool) {
	switch s := st.(type) {
	case nil:
	case *ast.ReturnStmt:
		for _, e := range s.Results {
			w.expr(e, env)
		}
		return true
	case *ast.BranchStmt:
		return s.Tok != token.FALLTHROUGH
	case *ast.BlockStmt:
		return w.block(s.List, env)
	case *ast.LabeledStmt:
		return w.stmt(s.Stmt, env)
	case *ast.IfStmt:
		if s.Init != nil {
			w.stmt(s.Init, env)
		}
		w.expr(s.Cond, env)
		yes, known := w.cond(s.Cond, env)
		bodyEnds, elseEnds := false, false
		if !known || yes {
			bodyEnds = w.block(s.Body.List, env)
		}
		if (!known || !yes) && s.Else != nil {
			elseEnds = w.stmt(s.Else, env)
		}
		switch {
		case known && yes:
			return bodyEnds
		case known:
			return elseEnds
		}
		return bodyEnds && elseEnds
	case *ast.SwitchStmt:
		return w.switchStmt(s, env)
	case *ast.TypeSwitchStmt:
		if s.Init != nil {
			w.stmt(s.Init, env)
		}
		w.stmt(s.Assign, env)
		for _, c := range s.Body.List {
			w.block(c.(*ast.CaseClause).Body, env)
		}
	case *ast.SelectStmt:
		for _, c := range s.Body.List {
			cc := c.(*ast.CommClause)
			if cc.Comm != nil {
				w.stmt(cc.Comm, env)
			}
			w.block(cc.Body, env)
		}
	case *ast.ForStmt:
		if s.Init != nil {
			w.stmt(s.Init, env)
		}
		if s.Cond != nil {
			w.expr(s.Cond, env)
		}
		if s.Post != nil {
			w.stmt(s.Post, env)
		}
		w.block(s.Body.List, env)
	case *ast.RangeStmt:
		w.rangeStmt(s, env)
	case *ast.AssignStmt:
		w.assign(s.Lhs, s.Rhs, env)
	case *ast.DeclStmt:
		gd, _ := s.Decl.(*ast.GenDecl)
		for _, sp := range gd.Specs {
			switch d := sp.(type) {
			case *ast.TypeSpec:
				if st, ok := d.Type.(*ast.StructType); ok {
					env.locals["type "+d.Name.Name] = st
				}
			case *ast.ValueSpec:
				lhs := make([]ast.Expr, len(d.Names))
				for i, n := range d.Names {
					lhs[i] = n
					if d.Type != nil {
						env.locals[n.Name] = d.Type
					}
				}
				w.assign(lhs, d.Values, env)
			}
		}
	case *ast.ExprStmt:
		w.expr(s.X, env)
	case *ast.GoStmt:
		w.expr(s.Call, env)
	case *ast.DeferStmt:
		w.expr(s.Call, env)
	case *ast.SendStmt:
		w.expr(s.Chan, env)
		w.expr(s.Value, env)
	case *ast.IncDecStmt:
		w.expr(s.X, env)
	}
	return false
}

func (w *inputWalk) switchStmt(s *ast.SwitchStmt, env *inputEnv) bool {
	if s.Init != nil {
		w.stmt(s.Init, env)
	}
	if s.Tag != nil {
		w.expr(s.Tag, env)
	}
	onAction := s.Tag != nil && w.isAction(s.Tag, env)
	var walk []int // the clauses this Action can take
	fallback, certain := -1, false
	for i, c := range s.Body.List {
		cc := c.(*ast.CaseClause)
		if cc.List == nil {
			fallback = i
			continue
		}
		take, sure := false, true
		for _, e := range cc.List {
			switch {
			case onAction:
				v, ok := literal(e)
				take, sure = take || !ok || v == w.id, sure && ok
			case s.Tag == nil:
				w.expr(e, env)
				yes, known := w.cond(e, env)
				take, sure = take || !known || yes, sure && known
			default:
				w.expr(e, env)
				take, sure = true, false
			}
		}
		if !take {
			continue
		}
		walk = append(walk, i)
		if sure {
			certain = true
			break
		}
	}
	if !certain && fallback >= 0 {
		walk = append(walk, fallback)
	}
	ends := len(walk) > 0 && (certain || fallback >= 0)
	for _, i := range walk {
		for {
			body := s.Body.List[i].(*ast.CaseClause).Body
			e := w.block(body, env)
			if len(body) > 0 {
				if br, ok := body[len(body)-1].(*ast.BranchStmt); ok {
					if br.Tok == token.FALLTHROUGH {
						i++
						continue
					}
					e = false // break leaves only the switch
				}
			}
			ends = ends && e
			break
		}
	}
	return ends
}

func (w *inputWalk) rangeStmt(s *ast.RangeStmt, env *inputEnv) {
	w.expr(s.X, env)
	if id, ok := s.X.(*ast.Ident); ok && env.inputs[id.Name] {
		w.read("*", "range")
	}
	var known []string
	if cl, ok := s.X.(*ast.CompositeLit); ok {
		for _, e := range cl.Elts {
			if kv, ok := e.(*ast.KeyValueExpr); ok {
				e = kv.Key
			}
			if v, ok := w.constant(e); ok {
				known = append(known, v)
			}
		}
	}
	v, _ := s.Value.(*ast.Ident)
	if cl, ok := s.X.(*ast.CompositeLit); ok && v != nil {
		w.rowKeys(cl, v.Name, env)
	}
	if cl, ok := s.X.(*ast.CompositeLit); ok {
		if _, isMap := cl.Type.(*ast.MapType); isMap {
			v, _ = s.Key.(*ast.Ident)
		}
	}
	if v != nil && len(known) > 0 {
		env.keys[v.Name] = known
	}
	w.block(s.Body.List, env)
}

// rowKeys notes the strings each field of a loop over a literal table of structs can have
// (f.key in for _, f := range []struct{ key, col string }{{"guild_id", "guild_id"}, ...}).
func (w *inputWalk) rowKeys(cl *ast.CompositeLit, v string, env *inputEnv) {
	at, ok := cl.Type.(*ast.ArrayType)
	if !ok {
		return
	}
	st, ok := at.Elt.(*ast.StructType)
	if !ok {
		return
	}
	var fields []string
	for _, f := range st.Fields.List {
		for _, n := range f.Names {
			fields = append(fields, n.Name)
		}
	}
	for _, e := range cl.Elts {
		row, ok := e.(*ast.CompositeLit)
		if !ok {
			continue
		}
		for i, x := range row.Elts {
			if s, ok := w.constant(x); ok && i < len(fields) {
				env.keys[v+"."+fields[i]] = append(env.keys[v+"."+fields[i]], s)
			}
		}
	}
}

// assign follows the values that matter into new variables: the input map, a copy of the caller, a key.
func (w *inputWalk) assign(lhs, rhs []ast.Expr, env *inputEnv) {
	for _, e := range lhs {
		if ix, ok := e.(*ast.IndexExpr); ok { // in["x"] = v is no read
			w.expr(ix.Index, env)
			continue
		}
		if _, ok := e.(*ast.Ident); !ok {
			w.expr(e, env)
		}
	}
	if len(rhs) == 1 {
		if c, ok := rhs[0].(*ast.CallExpr); ok {
			w.settled(lhs, c, env)
		}
	}
	for i, e := range rhs {
		var id *ast.Ident
		if i < len(lhs) {
			id, _ = lhs[i].(*ast.Ident)
		}
		if fl, ok := e.(*ast.FuncLit); ok && id != nil {
			env.funcs[id.Name] = fl // walked where it is called
			continue
		}
		w.expr(e, env)
		if id == nil || id.Name == "_" {
			continue
		}
		delete(env.inputs, id.Name)
		delete(env.nils, id.Name)
		switch v := e.(type) {
		case *ast.CallExpr:
			if fn, ok := v.Fun.(*ast.Ident); ok && fn.Name == "inputMap" && len(v.Args) == 1 && w.isReq(v.Args[0], env) {
				env.inputs[id.Name] = true
			}
		case *ast.Ident:
			if env.inputs[v.Name] {
				env.inputs[id.Name] = true
			}
		case *ast.SelectorExpr:
			if v.Sel.Name == "Invoker" && w.isReq(v.X, env) {
				env.nils[id.Name] = true
			}
		case *ast.CompositeLit:
			env.locals[id.Name] = v.Type
		}
	}
}

// settled notes the booleans a call is certain to return without a chat caller: the callee opens with
// if req.Invoker == nil { return "", false, false }.
func (w *inputWalk) settled(lhs []ast.Expr, c *ast.CallExpr, env *inputEnv) {
	for _, e := range lhs {
		if id, ok := e.(*ast.Ident); ok {
			delete(env.known, id.Name)
		}
	}
	f := w.idx.callFunc(env.file, env.fn, c)
	if f == nil || f.decl.Body == nil || len(f.decl.Body.List) == 0 || !passesRequest(c, env.reqs) {
		return
	}
	first, ok := f.decl.Body.List[0].(*ast.IfStmt)
	if !ok || first.Init != nil || len(first.Body.List) != 1 {
		return
	}
	if v, ok := w.cond(first.Cond, &inputEnv{reqs: requestParams(f.decl)}); !ok || !v {
		return
	}
	ret, ok := first.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != len(lhs) {
		return
	}
	for i, r := range ret.Results {
		id, isVar := lhs[i].(*ast.Ident)
		if v, ok := r.(*ast.Ident); ok && isVar && (v.Name == "true" || v.Name == "false") {
			env.known[id.Name] = v.Name == "true"
		}
	}
}

func (w *inputWalk) isReq(e ast.Expr, env *inputEnv) bool {
	id, ok := e.(*ast.Ident)
	return ok && env.reqs[id.Name]
}

func (w *inputWalk) isAction(e ast.Expr, env *inputEnv) bool {
	sel, ok := e.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "Action" && w.isReq(sel.X, env)
}

func (w *inputWalk) isInput(e ast.Expr, env *inputEnv) bool {
	switch x := e.(type) {
	case *ast.Ident:
		return env.inputs[x.Name]
	case *ast.CallExpr:
		fn, ok := x.Fun.(*ast.Ident)
		return ok && fn.Name == "inputMap" && len(x.Args) == 1 && w.isReq(x.Args[0], env)
	}
	return false
}

// cond is the value of a condition that depends only on which Action runs and on there being no chat caller.
func (w *inputWalk) cond(e ast.Expr, env *inputEnv) (value, known bool) {
	switch x := e.(type) {
	case *ast.Ident:
		v, ok := env.known[x.Name]
		return v, ok
	case *ast.ParenExpr:
		return w.cond(x.X, env)
	case *ast.UnaryExpr:
		if x.Op == token.NOT {
			v, ok := w.cond(x.X, env)
			return !v, ok
		}
	case *ast.CallExpr:
		if sel, ok := x.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "HasPrefix" && len(x.Args) == 2 && w.isAction(x.Args[0], env) {
			if p, ok := literal(x.Args[1]); ok {
				return strings.HasPrefix(w.id, p), true
			}
		}
	case *ast.BinaryExpr:
		switch x.Op {
		case token.LAND, token.LOR:
			a, aok := w.cond(x.X, env)
			b, bok := w.cond(x.Y, env)
			stop := x.Op == token.LOR // true ends an "or", false ends an "and"
			if (aok && a == stop) || (bok && b == stop) {
				return stop, true
			}
			return !stop, aok && bok
		case token.EQL, token.NEQ:
			for _, p := range [][2]ast.Expr{{x.X, x.Y}, {x.Y, x.X}} {
				if v, ok := literal(p[1]); ok && w.isAction(p[0], env) {
					return (v == w.id) == (x.Op == token.EQL), true
				}
				if n, ok := p[1].(*ast.Ident); ok && n.Name == "nil" && w.isNil(p[0], env) {
					return x.Op == token.EQL, true
				}
			}
		}
	}
	return false, false
}

func (w *inputWalk) isNil(e ast.Expr, env *inputEnv) bool {
	switch x := e.(type) {
	case *ast.Ident:
		return env.nils[x.Name]
	case *ast.SelectorExpr:
		return x.Sel.Name == "Invoker" && w.isReq(x.X, env)
	}
	return false
}

func (w *inputWalk) constant(e ast.Expr) (string, bool) {
	if v, ok := literal(e); ok {
		return v, true
	}
	if id, ok := e.(*ast.Ident); ok {
		v, ok := w.consts[id.Name]
		return v, ok
	}
	return "", false
}

// names are the inputs a key expression can mean; an unknown part becomes "*".
func (w *inputWalk) names(e ast.Expr, env *inputEnv) []string {
	if n := types(e); n != "?" {
		if l := env.keys[n]; len(l) > 0 {
			return l
		}
	}
	if v, ok := w.constant(e); ok {
		return []string{v}
	}
	if b, ok := e.(*ast.BinaryExpr); ok && b.Op == token.ADD {
		var out []string
		for _, l := range w.names(b.X, env) {
			for _, r := range w.names(b.Y, env) {
				out = append(out, l+r)
			}
		}
		return out
	}
	return []string{"*"}
}

// expr finds the reads in an expression and follows its calls.
func (w *inputWalk) expr(e ast.Expr, env *inputEnv) {
	switch x := e.(type) {
	case nil:
		return
	case *ast.BinaryExpr:
		w.expr(x.X, env)
		// the right side of an "and" that is already false, or an "or" that is already true, never runs
		if v, ok := w.cond(x.X, env); ok && ((x.Op == token.LAND && !v) || (x.Op == token.LOR && v)) {
			return
		}
		w.expr(x.Y, env)
		return
	case *ast.IndexExpr:
		if w.isInput(x.X, env) {
			how := env.via
			if how == "" {
				how = "raw"
			}
			for _, n := range w.names(x.Index, env) {
				w.read(n, how)
			}
			return
		}
	case *ast.CallExpr:
		w.call(x, env)
		return
	case *ast.FuncLit:
		w.block(x.Body.List, env)
		return
	case *ast.Ident:
		if fl := env.funcs[x.Name]; fl != nil { // handed on as a value: whoever calls it, with whatever
			w.local(fl, nil, env)
		}
		return
	}
	ast.Inspect(e, func(n ast.Node) bool {
		if n == ast.Node(e) {
			return true
		}
		if sub, ok := n.(ast.Expr); ok {
			w.expr(sub, env)
			return false
		}
		return true
	})
}

// local walks a function literal kept in a variable, with the strings it is called with.
func (w *inputWalk) local(fl *ast.FuncLit, args []ast.Expr, env *inputEnv) {
	bound, i := map[string][]string{}, 0
	for _, p := range fl.Type.Params.List {
		for _, n := range p.Names {
			if i < len(args) {
				if l := w.names(args[i], env); len(l) != 1 || l[0] != "*" {
					bound[n.Name] = l
				}
			}
			i++
		}
	}
	key := fmt.Sprint(fl.Pos(), bound, env.inputs)
	if w.seen[key] {
		return
	}
	w.seen[key] = true
	keys := env.keys
	env.keys = map[string][]string{}
	for k, v := range keys {
		env.keys[k] = v
	}
	for k, v := range bound {
		env.keys[k] = v
	}
	w.block(fl.Body.List, env)
	env.keys = keys
}

func (w *inputWalk) call(c *ast.CallExpr, env *inputEnv) {
	if id, ok := c.Fun.(*ast.Ident); ok && env.funcs[id.Name] != nil {
		for _, a := range c.Args {
			w.expr(a, env)
		}
		w.local(env.funcs[id.Name], c.Args, env)
		return
	}
	if sel, ok := c.Fun.(*ast.SelectorExpr); ok {
		w.expr(sel.X, env)
	} else if lit, ok := c.Fun.(*ast.FuncLit); ok {
		w.block(lit.Body.List, env)
	}
	for _, a := range c.Args {
		w.expr(a, env)
	}
	// json.Unmarshal(req.Input, &x)
	if sel, ok := c.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Unmarshal" && len(c.Args) == 2 {
		if in, ok := c.Args[0].(*ast.SelectorExpr); ok && in.Sel.Name == "Input" && w.isReq(in.X, env) {
			w.decoded(c.Args[1], env)
			return
		}
	}
	f := w.idx.callFunc(env.file, env.fn, c)
	if f == nil {
		for _, a := range c.Args {
			if w.isInput(a, env) && !builtinCall(c) {
				w.read("*", "passed to "+types(c.Fun))
			}
		}
		return
	}
	next := inputEnv{inputs: map[string]bool{}, reqs: map[string]bool{}, keys: map[string][]string{}, nils: map[string]bool{}}
	if readers[f.name] {
		next.via = f.name
	} else if env.via != "" {
		next.via = env.via
	}
	i, follow := 0, false
	for _, p := range f.decl.Type.Params.List {
		n := max(len(p.Names), 1)
		for j := 0; j < n; j++ {
			if i >= len(c.Args) || len(p.Names) == 0 {
				i++
				continue
			}
			a, name := c.Args[i], p.Names[j].Name
			switch {
			case w.isInput(a, env):
				next.inputs[name], follow = true, true
			case w.isReq(a, env):
				next.reqs[name], follow = true, true
			case w.isNil(a, env):
				next.nils[name] = true
			default:
				if id, ok := p.Type.(*ast.Ident); ok && id.Name == "string" {
					if l := w.names(a, env); !(len(l) == 1 && l[0] == "*") {
						next.keys[name] = l
					}
				}
			}
			i++
		}
	}
	if follow {
		w.function(f, next)
	}
}

func builtinCall(c *ast.CallExpr) bool {
	id, ok := c.Fun.(*ast.Ident)
	return ok && (id.Name == "len" || id.Name == "delete")
}

func types(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return types(x.X) + "." + x.Sel.Name
	}
	return "?"
}

// decoded records the fields of the struct the input is decoded into.
func (w *inputWalk) decoded(dst ast.Expr, env *inputEnv) {
	if u, ok := dst.(*ast.UnaryExpr); ok {
		dst = u.X
	}
	id, ok := dst.(*ast.Ident)
	if !ok {
		w.read("*", "decoded")
		return
	}
	t := env.locals[id.Name]
	if n, ok := t.(*ast.Ident); ok {
		if st, ok := env.locals["type "+n.Name]; ok {
			t = st
		} else if st, ok := w.types[n.Name]; ok {
			t = st
		}
	}
	if _, ok := t.(*ast.MapType); ok {
		env.inputs[id.Name] = true
		return
	}
	st, ok := t.(*ast.StructType)
	if !ok {
		w.read("*", "decoded")
		return
	}
	for _, f := range st.Fields.List {
		name := ""
		if f.Tag != nil {
			tag, _ := strconv.Unquote(f.Tag.Value)
			name, _, _ = strings.Cut(reflect.StructTag(tag).Get("json"), ",")
		}
		if name == "" && len(f.Names) > 0 {
			name = f.Names[0].Name
		}
		if name != "-" {
			w.read(name, "struct")
		}
	}
}

// actionReads is what each registered Action reads from its input.
func actionReads(idx *pkgIndex) map[string]map[string]map[string]bool {
	out := map[string]map[string]map[string]bool{}
	for _, pf := range idx.files {
		ast.Inspect(pf.file, func(n ast.Node) bool {
			c, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			fn, ok := c.Fun.(*ast.Ident)
			if !ok || fn.Name != "register" || len(c.Args) < 2 {
				return true
			}
			h := c.Args[0]
			if wrap, ok := h.(*ast.CallExpr); ok {
				h = wrap.Args[0]
			}
			f := idx.exprFunc(pf, nil, h)
			if f == nil {
				return true
			}
			for _, a := range c.Args[1:] {
				id, ok := literal(a)
				if !ok {
					continue
				}
				w := newInputWalk(idx, id)
				w.function(f, inputEnv{inputs: map[string]bool{}, reqs: requestParams(f.decl), keys: map[string][]string{}, nils: map[string]bool{}})
				out[id] = w.reads
			}
			return true
		})
	}
	return out
}

// fits says which kinds of input a reader understands: strVal ignores a JSON boolean, intVal reads a text only up to
// its first strange character, boolVal knows no number. Everything else reads the raw value and decides itself.
var fits = map[string]func(in catalog.Input) bool{
	"boolVal":  func(in catalog.Input) bool { return in.Kind == catalog.YesNo && in.Yes == "" },
	"formOn":   func(in catalog.Input) bool { return in.Kind == catalog.YesNo && in.Yes == "" },
	"intVal":   func(in catalog.Input) bool { return in.Kind == catalog.Whole },
	"strSlice": func(in catalog.Input) bool { return in.Kind == catalog.List },
	"strVal": func(in catalog.Input) bool {
		return in.Kind == catalog.Text || in.Kind == catalog.USD || in.Kind == catalog.Whole || in.Kind == catalog.YesNo && in.Yes != ""
	},
}

// The command line refuses an option that the catalog does not declare, and takes one that it declares. So an
// Action must read exactly what is declared for it, in the form the declaration gives it.
func TestActionsReadWhatTheCatalogDeclares(t *testing.T) {
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	idx, err := loadPackage(filepath.Join(root, "internal", "application"), nil)
	if err != nil {
		t.Fatal(err)
	}
	reads := actionReads(idx)
	// a name the walk cannot know, and what stands for it
	computed := map[string]string{
		"config.apply": "feature_*", "config.diff": "feature_*", "config.validate": "feature_*", // one per feature of the configuration
		"tools.configure": "", // goes through all names to refuse the ones it does not know
		"agent.simulate":  "", // a whole plan can take the place of the input
	}
	refused := map[string]bool{"config.apply file": true, "config.diff file": true, "config.validate file": true} // the command line sends the content
	for _, d := range catalog.All() {
		got, registered := reads[d.ID]
		if !registered {
			t.Errorf("%s: no handler found, so nothing was compared", d.ID)
		}
		declared := catalog.Inputs(d.ID)
		find := func(name string) (catalog.Input, bool) {
			i := slices.IndexFunc(declared, func(in catalog.Input) bool { return in.Name == name })
			if i < 0 {
				return catalog.Input{}, false
			}
			return declared[i], true
		}
		for name, readers := range got {
			if name == "*" {
				family, ok := computed[d.ID]
				if !ok {
					t.Errorf("%s reads an input whose name is computed (%v): declare what it can be called", d.ID, readers)
				}
				if name = family; name == "" {
					continue
				}
			}
			in, ok := find(name)
			if !ok {
				if !refused[d.ID+" "+name] {
					t.Errorf("%s reads %q, which internal/catalog/inputs.go does not declare", d.ID, name)
				}
				continue
			}
			for reader := range readers {
				if fit := fits[reader]; fit != nil && !fit(in) {
					t.Errorf("%s reads %q with %s, which does not understand the declared kind %+v", d.ID, name, reader, in)
				}
			}
		}
		for _, in := range declared {
			if got[in.Name] == nil && (computed[d.ID] != in.Name || got["*"] == nil) {
				t.Errorf("%s does not read the declared input %q", d.ID, in.Name)
			}
		}
	}
}
