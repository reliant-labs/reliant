// File: internal/codegen/composition_graph_probes.go
//
// Which nodes serve g.Probes. A node serves the probe surface when its
// construction takes the probe routes — (*serverkit.Probes).Front — and a
// root none of whose nodes does gets a probe listener of its own
// (graph_gen.go's Run<Root>), so every process answers its kubelet.
//
// compose.go says it directly with g.Probes.Front(), and by registering on the
// surface (g.Probes.Handle, AddReadyCheck), reading a part of it
// (g.Probes.Drainer) or comparing it with nil that it does not serve it. The
// rest is a hand-off: g.Probes passed to a func or set as a Deps field, the
// scaffolded API listener's `NewAPIListener(APIListenerDeps{Probes: g.Probes})`
// among them. A hand-off is followed into the code it reaches, typed: the
// field's or parameter's every use there is classified the same way, through
// further hand-offs, until each one takes Front (served) or only reads the
// surface. So a node that hands g.Probes to a helper to read its readiness
// keeps its root's probe listener (forge bug 3d1fe61f: reliant's
// daemon-gateway root lost the port its kubelet probes that way).
//
// What forge cannot follow — g.Probes stored, returned, handed to a method or
// to a package that does not load — is taken as served, as every hand-off was
// before, and generate names it (probesWarnings): taking it as read would
// start a second listener on the address the node may already serve.

package codegen

import (
	"fmt"
	"go/ast"
	"go/types"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/types/typeutil"
)

// probesType is g.Probes' type, as types.TypeString writes it.
const probesType = "*github.com/reliant-labs/forge/pkg/serverkit.Probes"

// probesFollowDepth bounds how many hand-offs a trace follows.
const probesFollowDepth = 6

// probesUse is what code does with the probe surface it is handed.
type probesUse int

const (
	// probesRead: it registers on the surface or reads its parts, and hands
	// it only to code that does the same.
	probesRead probesUse = iota
	// probesServed: it, or code it hands the surface to, takes Front.
	probesServed
	// probesUnknown: forge cannot follow it.
	probesUnknown
)

// join is the use of code doing both: served wins, then unknown.
func (a probesUse) join(b probesUse) probesUse {
	if a == probesServed || b == probesServed {
		return probesServed
	}
	if a == probesUnknown || b == probesUnknown {
		return probesUnknown
	}
	return probesRead
}

// probeSink is where a hand-off puts the surface: a struct field (typ.field)
// or a package-level func's parameter (fn, arg), in the package at pkg.
type probeSink struct {
	pkg       string
	typ       string
	field     string
	fn        string
	arg       int
	isFuncArg bool
}

// probesTracer follows hand-offs of g.Probes through the typed universe.
type probesTracer struct {
	u       *graphUniverse
	appPath string
	memo    map[probeSink]probesUse
	active  map[probeSink]bool
	// unfollowed is, per node, each hand-off in its construction forge
	// could not follow.
	unfollowed map[string][]string
}

// newProbesTracer is the tracer over u; nil when internal/app did not load,
// and then every hand-off counts as served, unremarked (the whole graph is
// untyped then).
func newProbesTracer(u *graphUniverse) *probesTracer {
	if u == nil || u.app == nil {
		return nil
	}
	return &probesTracer{u: u, appPath: u.app.PkgPath, memo: map[probeSink]probesUse{}, unfollowed: map[string][]string{}}
}

// composeHandoff is the use of g.Probes at e — a bare g.Probes in node x's
// construction, inside compose.go, whose imports are imports — recording
// what forge cannot follow against x.
func (t *probesTracer) composeHandoff(x string, e ast.Expr, parents []ast.Node, imports map[string]string) probesUse {
	if t == nil {
		return probesUnknown
	}
	_, parent, grand := useSite(e, parents)
	sink, where, ok := composeSink(e, parent, grand, t.appPath, imports)
	use := probesUnknown
	if ok {
		use = t.trace(sink, 0)
		if !sink.isFuncArg && !t.composeAggregateStaysLocal(sink, parents, imports) {
			use = use.join(probesUnknown)
		}
	}
	if use == probesUnknown {
		if where == "" {
			where = "a value forge cannot follow"
		}
		t.unfollowed[x] = append(t.unfollowed[x], where)
	}
	return use
}

// composeAggregateStaysLocal checks whether the literal is consumed in its
// declaring package. Its field scan cannot account for a literal consumed by
// another package, or stored/returned instead of passed directly to a function.
func (t *probesTracer) composeAggregateStaysLocal(sink probeSink, parents []ast.Node, imports map[string]string) bool {
	if len(parents) < 3 {
		return false
	}
	lit, isLit := parents[len(parents)-2].(*ast.CompositeLit)
	call, isCall := parents[len(parents)-3].(*ast.CallExpr)
	if !isLit || !isCall {
		return false
	}
	dest, _, followed := composeSink(lit, call, nil, t.appPath, imports)
	return followed && dest.pkg == sink.pkg
}

// composeSink is where compose.go hands g.Probes at e, read off the syntax
// alone (compose.go is the reconciled source, which the universe has not
// typed): a Deps literal's field or a call's argument, with a phrase naming
// it.
func composeSink(e ast.Expr, parent, grand ast.Node, appPath string, imports map[string]string) (probeSink, string, bool) {
	// qualified resolves a name compose.go writes, T or alias.T, to its
	// package path.
	qualified := func(x ast.Expr) (pkg, name string, ok bool) {
		switch v := x.(type) {
		case *ast.Ident:
			return appPath, v.Name, true
		case *ast.SelectorExpr:
			if id, isIdent := v.X.(*ast.Ident); isIdent {
				if p, imported := imports[id.Name]; imported {
					return p, v.Sel.Name, true
				}
			}
		}
		return "", "", false
	}
	switch p := parent.(type) {
	case *ast.KeyValueExpr:
		lit, isLit := grand.(*ast.CompositeLit)
		key, isKey := p.Key.(*ast.Ident)
		if !isLit || !isKey || p.Value != e || lit.Type == nil {
			break
		}
		if pkg, typ, ok := qualified(lit.Type); ok {
			return probeSink{pkg: pkg, typ: typ, field: key.Name}, exprText(lit.Type) + "." + key.Name, true
		}
		return probeSink{}, exprText(lit.Type) + "." + key.Name, false
	case *ast.CallExpr:
		for i, a := range p.Args {
			if a != e {
				continue
			}
			if pkg, fn, ok := qualified(p.Fun); ok {
				return probeSink{pkg: pkg, fn: fn, arg: i, isFuncArg: true}, exprText(p.Fun), true
			}
			return probeSink{}, exprText(p.Fun), false
		}
	}
	return probeSink{}, "", false
}

// trace is what the code at sink does with the surface it is handed.
func (t *probesTracer) trace(s probeSink, depth int) probesUse {
	if use, done := t.memo[s]; done {
		return use
	}
	if depth >= probesFollowDepth {
		return probesUnknown
	}
	// A recursive dependency has not reached its final classification yet.
	// Do not let a dependent sink cache a provisional read-only result.
	if t.active[s] {
		return probesUnknown
	}
	if t.active == nil {
		t.active = map[probeSink]bool{}
	}
	t.active[s] = true
	use := t.traceSink(s, depth)
	delete(t.active, s)
	t.memo[s] = use
	return use
}

func (t *probesTracer) traceSink(s probeSink, depth int) probesUse {
	p := t.u.pkgByPath(s.pkg)
	if p == nil {
		return probesUnknown
	}
	use := probesRead
	visit := func(match func(ast.Node) bool, roots ...ast.Node) {
		for _, root := range roots {
			inspectWithParents(root, func(n ast.Node, parents []ast.Node) {
				if e, ok := n.(ast.Expr); ok && match(n) {
					use = use.join(t.classify(p, e, parents, depth))
				}
			})
		}
	}
	if s.isFuncArg {
		fn, ok := p.Types.Scope().Lookup(s.fn).(*types.Func)
		if !ok {
			return probesUnknown
		}
		sig := fn.Type().(*types.Signature)
		if s.arg >= sig.Params().Len() || (sig.Variadic() && s.arg >= sig.Params().Len()-1) {
			return probesUnknown
		}
		param := sig.Params().At(s.arg)
		if types.TypeString(param.Type(), nil) != probesType {
			return probesUnknown
		}
		decl := funcDecl(p, fn)
		if decl == nil || decl.Body == nil {
			return probesUnknown
		}
		visit(func(n ast.Node) bool {
			id, ok := n.(*ast.Ident)
			return ok && p.TypesInfo.Uses[id] == param
		}, decl.Body)
		return use
	}
	tn, ok := p.Types.Scope().Lookup(s.typ).(*types.TypeName)
	if !ok {
		return probesUnknown
	}
	st, ok := tn.Type().Underlying().(*types.Struct)
	if !ok {
		return probesUnknown
	}
	var field *types.Var
	for i := range st.NumFields() {
		if f := st.Field(i); f.Name() == s.field {
			field = f
		}
	}
	if field == nil || types.TypeString(field.Type(), nil) != probesType {
		return probesUnknown
	}
	roots := make([]ast.Node, len(p.Syntax))
	for i, f := range p.Syntax {
		roots[i] = f
	}
	visit(func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return false
		}
		got, ok := p.TypesInfo.Selections[sel]
		if !ok {
			return false
		}
		v, ok := got.Obj().(*types.Var)
		return ok && v.Origin() == field
	}, roots...)
	// A field selection scan alone misses uses of the containing value.
	// Outside app, callers (including compose.go) may hand an exported
	// aggregate to consumers we have not loaded. Keep that uncertainty even
	// when the declaring package has some read-only selections.
	if s.pkg != t.appPath && tn.Exported() && field.Exported() {
		use = use.join(probesUnknown)
	}
	for _, root := range roots {
		inspectWithParents(root, func(n ast.Node, parents []ast.Node) {
			id, ok := n.(*ast.Ident)
			if !ok {
				return
			}
			v, ok := p.TypesInfo.Uses[id].(*types.Var)
			if !ok {
				return
			}
			typ := v.Type()
			if ptr, ok := typ.(*types.Pointer); ok {
				typ = ptr.Elem()
			}
			if !types.Identical(typ, tn.Type()) {
				return
			}
			e, parent, _ := useSite(id, parents)
			if sel, ok := parent.(*ast.SelectorExpr); ok && sel.X == e {
				if selection := p.TypesInfo.Selections[sel]; selection != nil && selection.Kind() == types.FieldVal {
					return // the field scan accounts for direct selections
				}
			}
			if call, ok := parent.(*ast.CallExpr); ok {
				if fn, ok := typeutil.Callee(p.TypesInfo, call).(*types.Func); ok && fn.Pkg() == p.Types && fn.Type().(*types.Signature).Recv() == nil {
					return // its aggregate parameter is scanned in this package
				}
			}
			use = use.join(probesUnknown)
		})
	}
	return use
}

// classify is what the code around e — an expression of the surface's type
// in package p — does with it.
func (t *probesTracer) classify(p *packages.Package, e ast.Expr, parents []ast.Node, depth int) probesUse {
	e, parent, grand := useSite(e, parents)
	switch x := parent.(type) {
	case *ast.SelectorExpr:
		// e.Front takes the routes; any other selector reads a part of the
		// surface or registers on it.
		if x.Sel.Name == "Front" {
			return probesServed
		}
		return probesRead
	case *ast.BinaryExpr:
		return probesRead // compared, with nil
	case *ast.AssignStmt:
		for _, lhs := range x.Lhs {
			if lhs == e {
				return probesRead // written, not read
			}
		}
	case *ast.CallExpr:
		for i, a := range x.Args {
			if a != e {
				continue
			}
			fn, ok := typeutil.Callee(p.TypesInfo, x).(*types.Func)
			if !ok || fn.Pkg() == nil || fn.Type().(*types.Signature).Recv() != nil {
				return probesUnknown
			}
			return t.trace(probeSink{pkg: fn.Pkg().Path(), fn: fn.Name(), arg: i, isFuncArg: true}, depth+1)
		}
	case *ast.KeyValueExpr:
		lit, isLit := grand.(*ast.CompositeLit)
		key, isKey := x.Key.(*ast.Ident)
		if !isLit || !isKey || x.Value != e {
			break
		}
		named, ok := types.Unalias(p.TypesInfo.TypeOf(lit)).(*types.Named)
		if !ok || named.Obj().Pkg() == nil {
			return probesUnknown
		}
		use := t.trace(probeSink{pkg: named.Obj().Pkg().Path(), typ: named.Obj().Name(), field: key.Name}, depth+1)
		_, outer, _ := useSite(lit, parents[:len(parents)-2])
		if call, ok := outer.(*ast.CallExpr); ok {
			if fn, ok := typeutil.Callee(p.TypesInfo, call).(*types.Func); ok && fn.Pkg() == p.Types && fn.Pkg().Path() == named.Obj().Pkg().Path() && fn.Type().(*types.Signature).Recv() == nil {
				return use
			}
		}
		return use.join(probesUnknown)
	}
	return probesUnknown
}

// useSite is e past any parentheses around it, with its parent and
// grandparent there.
func useSite(e ast.Expr, parents []ast.Node) (ast.Expr, ast.Node, ast.Node) {
	i := len(parents) - 1
	for i >= 0 {
		pe, ok := parents[i].(*ast.ParenExpr)
		if !ok {
			break
		}
		e = pe
		i--
	}
	var parent, grand ast.Node
	if i >= 0 {
		parent = parents[i]
	}
	if i >= 1 {
		grand = parents[i-1]
	}
	return e, parent, grand
}

// inspectWithParents is ast.Inspect handing f each node's ancestors,
// outermost first.
func inspectWithParents(root ast.Node, f func(n ast.Node, parents []ast.Node)) {
	var stack []ast.Node
	ast.Inspect(root, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		f(n, stack)
		stack = append(stack, n)
		return true
	})
}

// funcDecl is fn's declaration in p's syntax; nil when p does not declare it.
func funcDecl(p *packages.Package, fn *types.Func) *ast.FuncDecl {
	for _, f := range p.Syntax {
		for _, d := range f.Decls {
			if fd, ok := d.(*ast.FuncDecl); ok && p.TypesInfo.Defs[fd.Name] == fn {
				return fd
			}
		}
	}
	return nil
}

// majorSuffix is a module path's /vN element, which is not the package name.
var majorSuffix = regexp.MustCompile(`^v[0-9]+$`)

// fileImports maps each name a file imports a package as to its path: its
// alias, or the last element of its path (the package's name by convention).
func fileImports(file *ast.File) map[string]string {
	out := map[string]string{}
	for _, spec := range file.Imports {
		p, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			continue
		}
		name := path.Base(p)
		if majorSuffix.MatchString(name) && path.Dir(p) != "." {
			name = path.Base(path.Dir(p))
		}
		if spec.Name != nil {
			name = spec.Name.Name
		}
		if name != "_" && name != "." {
			out[name] = p
		}
	}
	return out
}

// probesWarnings names each node that hands g.Probes where forge cannot
// follow it, and the roots that therefore get no probe listener of their own.
func probesWarnings(rel string, t *probesTracer, views []graphRootView) []string {
	if t == nil {
		return nil
	}
	var out []string
	for x, where := range t.unfollowed {
		var roots []string
		for _, v := range views {
			if slices.Contains(v.Reach, x) {
				roots = append(roots, v.Name)
			}
		}
		if len(roots) == 0 {
			continue
		}
		sort.Strings(where)
		subject := "root " + roots[0] + " gets"
		if len(roots) > 1 {
			subject = "roots " + strings.Join(roots, ", ") + " get"
		}
		out = append(out, fmt.Sprintf("%s: new%s hands g.Probes to %s, which forge cannot follow to a Front call, so it takes %s as serving the probes and %s no probe listener: if %s only reads the probes, hand it their parts (g.Probes.Drainer, g.Probes.ReadyChecks); if it serves them, take the routes with g.Probes.Front() in new%s",
			filepath.ToSlash(rel), x, strings.Join(slices.Compact(where), "; "), x, subject, x, x))
	}
	sort.Strings(out)
	return out
}
