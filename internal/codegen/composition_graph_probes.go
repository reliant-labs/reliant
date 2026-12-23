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
// A Deps field is followed through the field selections of the package that
// declares the struct, so only while every value of it stays there: a literal
// handed to a call into another package, or a value that leaves the package
// (confined), may be read anywhere.
//
// What forge cannot follow — g.Probes stored, returned, handed to a method or
// to a package that does not load — is taken as served, as every hand-off was
// before, and generate names it (probesWarnings): taking it as read would
// start a second listener on the address the node may already serve.

package codegen

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"math"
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
	// memo is each sink's final use.
	memo map[probeSink]probesUse
	// active is each sink being traced, by its frame on the trace stack, and
	// provisional the use a cycle back to it reads meanwhile. lowest is the
	// outermost active frame the current trace read provisionally: a result
	// that read a frame outside its own is not final, and is not memoized.
	active      map[probeSink]int
	provisional map[probeSink]probesUse
	lowest      int
	// confinedTypes memoizes confined, per struct type.
	confinedTypes map[*types.TypeName]bool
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
	return &probesTracer{
		u: u, appPath: u.app.PkgPath,
		memo: map[probeSink]probesUse{}, active: map[probeSink]int{}, provisional: map[probeSink]probesUse{}, lowest: math.MaxInt,
		confinedTypes: map[*types.TypeName]bool{}, unfollowed: map[string][]string{},
	}
}

// composeHandoff is the use of g.Probes at e — a bare g.Probes in node x's
// construction, inside compose.go, whose imports are imports — recording
// what forge cannot follow against x.
func (t *probesTracer) composeHandoff(x string, e ast.Expr, parents []ast.Node, imports map[string]string) probesUse {
	if t == nil {
		return probesUnknown
	}
	sink, where, ok := t.composeSink(e, parents, imports)
	use := probesUnknown
	if ok {
		use = t.trace(sink, 0)
	}
	if use == probesUnknown {
		if where == "" {
			where = "a value forge cannot follow"
		}
		t.unfollowed[x] = append(t.unfollowed[x], where)
	}
	return use
}

// composeSink is where compose.go hands g.Probes at e: a Deps literal's
// field or a call's argument, with a phrase naming it. The reconciled
// compose.go is not typed, so syntax identifies the destination and the
// universe resolves its parameter type. A literal from another package is
// followed only into a concrete parameter of that package (literalStaysIn).
func (t *probesTracer) composeSink(e ast.Expr, parents []ast.Node, imports map[string]string) (probeSink, string, bool) {
	appPath := t.appPath
	_, parent, grand := useSite(e, parents)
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
			stays := pkg == appPath || literalStaysIn(lit, parents, func(call *ast.CallExpr, arg int) bool {
				callee, name, ok := qualified(call.Fun)
				p := t.u.pkgByPath(pkg)
				if !ok || callee != pkg || p == nil {
					return false
				}
				tn, ok := p.Types.Scope().Lookup(typ).(*types.TypeName)
				fn, isFunc := p.Types.Scope().Lookup(name).(*types.Func)
				return ok && isFunc && (confinement{p: p, tn: tn}).paramStays(fn, arg)
			})
			return probeSink{pkg: pkg, typ: typ, field: key.Name}, exprText(lit.Type) + "." + key.Name, stays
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
//
// Code that hands the surface back to a sink still being traced (helpers
// calling each other) reads that sink's provisional use. The sink a cycle
// returns to is traced again until its use stops changing (join only moves
// up, so in at most three passes), and a sink inside the cycle is memoized
// only once the cycle's outermost sink is final: what it read provisionally
// may still change. So the result does not depend on which sink is traced
// first.
func (t *probesTracer) trace(s probeSink, depth int) probesUse {
	if use, done := t.memo[s]; done {
		return use
	}
	if frame, active := t.active[s]; active {
		t.lowest = min(t.lowest, frame)
		return t.provisional[s]
	}
	if depth >= probesFollowDepth {
		return probesUnknown
	}
	frame, outer := len(t.active), t.lowest
	t.active[s] = frame
	defer func() { delete(t.active, s); delete(t.provisional, s) }()
	use := probesRead
	for pass := 0; ; pass++ {
		t.provisional[s], t.lowest = use, math.MaxInt
		next := t.traceSink(s, depth)
		read := t.lowest
		if read < frame {
			// It read a sink outside its own frame provisionally: right for
			// that sink's current pass, not final.
			t.lowest = min(outer, read)
			return next
		}
		if read > frame || next == use || pass == 2 {
			use = next.join(use)
			break
		}
		use = next
	}
	t.lowest = outer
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
	// Only p's field selections are scanned, so a value of the struct
	// that leaves p — and code elsewhere that may take Front off it — is
	// beyond what forge can follow.
	if !t.confined(p, tn) {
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
		decl := named.Obj().Pkg()
		if decl != p.Types && !literalStaysIn(lit, parents, func(call *ast.CallExpr, arg int) bool {
			fn, ok := typeutil.Callee(p.TypesInfo, call).(*types.Func)
			return ok && fn.Pkg() == decl && (confinement{tn: named.Obj()}).paramStays(fn, arg)
		}) {
			return probesUnknown
		}
		return t.trace(probeSink{pkg: decl.Path(), typ: named.Obj().Name(), field: key.Name}, depth+1)
	}
	return probesUnknown
}

// literalStaysIn reports whether lit — a composite literal among parents —
// is, as it is or by address, a direct argument of a call intoDecl accepts:
// a call into the package that declares its type, retaining that concrete
// type in the destination parameter so field selections (and confined) see
// where the value goes. Anywhere else the value is beyond them.
func literalStaysIn(lit *ast.CompositeLit, parents []ast.Node, intoDecl func(*ast.CallExpr, int) bool) bool {
	var e ast.Node = lit
	for i := len(parents) - 1; i >= 0; i-- {
		if parents[i] == lit {
			for j := i - 1; j >= 0; j-- {
				switch p := parents[j].(type) {
				case *ast.ParenExpr:
					e = p
					continue
				case *ast.UnaryExpr:
					if p.Op == token.AND {
						e = p
						continue
					}
				case *ast.CallExpr:
					for arg, a := range p.Args {
						if a == e {
							return intoDecl(p, arg)
						}
					}
					return false
				}
				return false
			}
			return false
		}
	}
	return false
}

// confined reports whether every value of tn — a struct type p declares —
// stays in p, so p's own field selections are every read of its fields. A
// value leaves p when it is handed to a func outside p (or to one in p as an
// interface), returned from an exported func or a func literal, stored in an
// exported field, an exported variable, an interface or a container, sent,
// or embedded: code anywhere may then reach its fields.
func (t *probesTracer) confined(p *packages.Package, tn *types.TypeName) bool {
	if c, done := t.confinedTypes[tn]; done {
		return c
	}
	c := confinement{p: p, tn: tn}
	ok := !c.carried()
	for _, file := range p.Syntax {
		if !ok {
			break
		}
		inspectWithParents(file, func(n ast.Node, parents []ast.Node) {
			if ok && c.escapes(n, parents) {
				ok = false
			}
		})
	}
	t.confinedTypes[tn] = ok
	return ok
}

// confinement is the escape check of tn's values in p (confined).
type confinement struct {
	p  *packages.Package
	tn *types.TypeName
}

// isT reports whether ty is tn or a pointer to it.
func (c confinement) isT(ty types.Type) bool {
	if ty == nil {
		return false
	}
	if ptr, ok := types.Unalias(ty).(*types.Pointer); ok {
		ty = ptr.Elem()
	}
	named, ok := types.Unalias(ty).(*types.Named)
	return ok && named.Origin().Obj() == c.tn
}

// inP reports whether only p can reach v: a local, or an unexported field
// or package-level variable of p's.
func (c confinement) inP(v *types.Var) bool {
	return v != nil && v.Pkg() == c.p.Types && (!v.Exported() || (!v.IsField() && v.Parent() != c.p.Types.Scope()))
}

// lhsInP reports whether e, assigned to, is a var of tn's type only p can
// reach (or the blank identifier).
func (c confinement) lhsInP(e ast.Expr) bool {
	var v *types.Var
	switch x := ast.Unparen(e).(type) {
	case *ast.Ident:
		if x.Name == "_" {
			return true
		}
		v, _ = c.p.TypesInfo.ObjectOf(x).(*types.Var)
	case *ast.SelectorExpr:
		if sel, ok := c.p.TypesInfo.Selections[x]; ok && sel.Kind() == types.FieldVal {
			v, _ = sel.Obj().(*types.Var)
		}
	}
	return c.inP(v) && c.isT(v.Type())
}

// carried reports whether a struct of p's embeds tn, or holds it in an
// exported field: it carries tn's fields out with it.
func (c confinement) carried() bool {
	scope := c.p.Types.Scope()
	for _, name := range scope.Names() {
		st, ok := scope.Lookup(name).Type().Underlying().(*types.Struct)
		if !ok {
			continue
		}
		for f := range st.Fields() {
			if c.isT(f.Type()) && (f.Embedded() || f.Exported()) {
				return true
			}
		}
	}
	return false
}

// escapes reports whether n is a value of tn's type that its parent may take
// out of p.
func (c confinement) escapes(n ast.Node, parents []ast.Node) bool {
	e, isExpr := n.(ast.Expr)
	if !isExpr || len(parents) == 0 {
		return false
	}
	if tv, typed := c.p.TypesInfo.Types[e]; !typed || tv.IsType() || !c.isT(tv.Type) {
		return false
	}
	e, parent, grand := useSite(e, parents)
	switch x := parent.(type) {
	case *ast.SelectorExpr, *ast.StarExpr, *ast.BinaryExpr, *ast.ExprStmt:
		return false // a field, a method of p's, a dereference, a comparison
	case *ast.UnaryExpr:
		return x.Op != token.AND // &v is checked where it goes
	case *ast.CallExpr:
		return !c.argStays(x, e)
	case *ast.AssignStmt:
		if slices.Contains(x.Lhs, e) {
			return false // written, and checked where it is read
		}
		i := slices.Index(x.Rhs, e)
		return i < 0 || len(x.Lhs) != len(x.Rhs) || !c.lhsInP(x.Lhs[i])
	case *ast.ValueSpec:
		i := slices.Index(x.Values, e)
		return i < 0 || len(x.Names) != len(x.Values) || !c.lhsInP(x.Names[i])
	case *ast.KeyValueExpr:
		lit, isLit := grand.(*ast.CompositeLit)
		return x.Value != e || !isLit || !c.fieldInP(lit, x.Key)
	case *ast.ReturnStmt:
		return c.returnsOut(x, e, parents)
	}
	return true
}

// argStays reports whether e, an argument of call, goes to a parameter of
// tn's type of a func p declares.
func (c confinement) argStays(call *ast.CallExpr, e ast.Expr) bool {
	i := slices.Index(call.Args, e)
	fn, ok := typeutil.Callee(c.p.TypesInfo, call).(*types.Func)
	if i < 0 || !ok || fn.Pkg() != c.p.Types {
		return false
	}
	return c.paramStays(fn, i)
}

// paramStays requires the destination to retain the concrete tracked type.
func (c confinement) paramStays(fn *types.Func, i int) bool {
	sig := fn.Type().(*types.Signature)
	n := sig.Params().Len()
	return i >= 0 && i < n && !(sig.Variadic() && i >= n-1) && c.isT(sig.Params().At(i).Type())
}

// fieldInP reports whether lit's field key is one only p can reach.
func (c confinement) fieldInP(lit *ast.CompositeLit, key ast.Expr) bool {
	st, ok := c.p.TypesInfo.TypeOf(lit).Underlying().(*types.Struct)
	if !ok {
		return false
	}
	for f := range st.Fields() {
		if f.Name() == exprText(key) && c.inP(f) {
			return true
		}
	}
	return false
}

// returnsOut reports whether a return leaves the package or erases the
// tracked type, hiding its subsequent uses from confinement.
func (c confinement) returnsOut(ret *ast.ReturnStmt, e ast.Expr, parents []ast.Node) bool {
	result := slices.Index(ret.Results, e)
	for i := len(parents) - 1; i >= 0; i-- {
		switch d := parents[i].(type) {
		case *ast.FuncLit:
			return true
		case *ast.FuncDecl:
			fn, ok := c.p.TypesInfo.Defs[d.Name].(*types.Func)
			if !ok || d.Name.IsExported() {
				return true
			}
			results := fn.Type().(*types.Signature).Results()
			return result < 0 || result >= results.Len() || !c.isT(results.At(result).Type())
		}
	}
	return true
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
