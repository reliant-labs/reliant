// File: internal/cli/lint/lint_optional_deps_guard_entry.go
//
// Guards that hold before a method's first statement, for
// optional-deps-guard.
//
// A package with several optional deps rarely checks each one in the
// function that uses it. Two shapes put the check elsewhere:
//
//	func New(deps Deps) (*Service, error) {
//		if deps.Now == nil {
//			deps.Now = time.Now            // (1) settled at construction
//		}
//		return &Service{deps: deps}, nil
//	}
//
//	func (s *Service) Get(ctx context.Context) error {
//		if err := s.gate(ctx); err != nil { // refuses a nil Store
//			return err
//		}
//		return s.load(ctx)
//	}
//
//	func (s *Service) load(ctx context.Context) error {
//		return s.deps.Store.Load(ctx, s.deps.Now()) // (2) checked by every caller
//	}
//
// Crediting either wrongly hides a nil panic, so each is taken only when the
// syntax alone proves it, and every doubt leaves the finding in place. This
// file only ever removes findings: the walk that reports them is the same
// one, started from a larger guard set.
//
// (1) CONSTRUCTION. A holder is a struct of the package with a field
// `deps Deps`. What holds of the constructor's Deps variable at a holder's
// literal (a default assigned, or a nil refused) holds on entry to every
// method of the holder. It is all or nothing per holder: a literal without
// the field or with anything but the function's one Deps variable, and any
// way a holder could exist without a literal (new(T), var x T, a T held by
// value, a conversion, a defined type), leaves the holder uncredited. A zero
// holder made by another package is out of scope: its required deps are nil
// too.
//
// (2) CALLERS. Only its own package can call an unexported method, so what
// holds at every one of its call sites holds on entry to it. It is taken
// only when every mention of the name in the package's non-test files is a
// call on the caller's own receiver: a method value, a call on another
// value, an interface declaring the name, or a second type declaring it all
// leave the method uncredited. A call in a `go` or `defer` counts with the
// guards at that statement, so a check written after it proves nothing.
//
// The meet over call sites is a greatest fixed point, so recursion and a
// chain of helpers under one gate resolve. A method no exported one (or
// func) reaches is treated as called with nothing checked, as is one more
// than maxEntryDepth calls from where the walk starts.
//
// NOTHING IS CREDITED for a field the package assigns a value the walker
// cannot prove non-nil, or takes the address of, anywhere, bar a field of
// the same name on a variable that is plainly some other struct; nor, in
// either direction, by a function that touches the deps of any value but its
// receiver, rebinds its receiver or Deps variable, or uses labels.

package lint

import (
	"go/ast"
	"go/token"
	"strings"
)

// maxEntryDepth is how many calls below an entry point a method is still
// credited with its callers' checks.
const maxEntryDepth = 8

// guardFunc is one function of the package, with what the entry pass needs
// to know of it.
type guardFunc struct {
	key     string // "Service.load", or "" for a func
	recv    string // the receiver's type name
	decl    *ast.FuncDecl
	imports map[string]string
	// clean: every deps it touches is its receiver's, and nothing in it
	// rebinds the receiver or jumps to a label.
	clean bool
}

// entryGuards computes, per method ("Service.load"), the optional fields
// known non-nil when it is entered.
func (p *optionalGuardPackage) entryGuards(files []*ast.File, types packageTypeDecls) map[string]map[string]bool {
	unsettled, all := p.unsettledFields(files, types)
	if all {
		return nil
	}
	var funcs []*guardFunc
	byKey := map[string]*guardFunc{}
	for _, f := range files {
		imports := fileImports(f)
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			fun := &guardFunc{decl: fn, imports: imports, recv: receiverTypeName(fn)}
			if fun.recv != "" {
				fun.key = fun.recv + "." + fn.Name.Name
				byKey[fun.key] = fun
				fun.clean = touchesOnlyReceiverDeps(fn)
			}
			funcs = append(funcs, fun)
		}
	}
	built := p.constructionGuards(files, types)
	for _, guards := range built {
		for k := range unsettled {
			delete(guards, k)
			delete(guards, mapAllocatedPrefix+k)
		}
	}

	callSites := receiverCalls(files)
	for {
		entry, unreached := p.meetCallers(funcs, byKey, callSites, built, unsettled)
		if len(unreached) == 0 {
			for _, fun := range funcs {
				if !fun.clean {
					delete(entry, fun.key)
				}
			}
			return entry
		}
		// Nothing walked calls these; walk them as entry points, so the
		// calls they make count.
		for _, key := range unreached {
			delete(callSites, key)
		}
	}
}

// meetCallers runs the fixed point over callSites, the methods that may be
// credited with their callers' guards. It returns the entry guards, and the
// methods of callSites no walked function calls.
func (p *optionalGuardPackage) meetCallers(funcs []*guardFunc, byKey map[string]*guardFunc, callSites map[string]map[*ast.CallExpr]bool, built map[string]map[string]bool, unsettled map[string]bool) (entry map[string]map[string]bool, unreached []string) {
	entry = map[string]map[string]bool{}
	depth := map[string]int{}
	observed := map[*ast.CallExpr]bool{}
	var queue []*guardFunc
	for _, fun := range funcs {
		if callSites[fun.key] != nil {
			continue
		}
		if fun.key != "" {
			entry[fun.key] = copyGuards(built[fun.recv], nil)
		}
		queue = append(queue, fun)
	}
	for len(queue) > 0 {
		fun := queue[0]
		queue = queue[1:]
		var discard []optionalDepsGuardFinding
		w := p.newWalker(fun.decl, fun.imports, &discard)
		w.onCall = func(call *ast.CallExpr, key string, guarded map[string]bool) {
			callee := byKey[key]
			if callSites[key] == nil || callee == nil {
				return
			}
			observed[call] = true
			at := map[string]bool{}
			if d, seen := depth[key]; fun.clean && (seen && d <= maxEntryDepth || !seen && depth[fun.key] < maxEntryDepth) {
				at = p.entryFieldGuards(guarded)
			}
			for k := range unsettled {
				delete(at, k)
				delete(at, mapAllocatedPrefix+k)
			}
			at = copyGuards(at, built[callee.recv])
			if _, seen := depth[key]; !seen {
				depth[key] = depth[fun.key] + 1
				entry[key] = at
				queue = append(queue, callee)
				return
			}
			shrunk := false
			for k := range entry[key] {
				if !at[k] {
					delete(entry[key], k)
					shrunk = true
				}
			}
			if shrunk {
				queue = append(queue, callee)
			}
		}
		start := entry[fun.key]
		if !fun.clean {
			start = nil
		}
		w.walkStmts(fun.decl.Body.List, copyGuards(start, nil))
	}
	for key, calls := range callSites {
		if _, reached := depth[key]; !reached {
			unreached = append(unreached, key)
			continue
		}
		for call := range calls {
			if !observed[call] {
				unreached = append(unreached, key)
				break
			}
		}
	}
	return entry, unreached
}

// mapAllocatedPrefix marks entry facts that prove only a map's allocation,
// not the presence of a non-nil element at any particular key.
const mapAllocatedPrefix = "\x00map-allocated:"

// fieldGuards drops pseudo-keys naming function-local facts.
func fieldGuards(guarded map[string]bool) map[string]bool {
	out := map[string]bool{}
	for k := range guarded {
		if !strings.HasPrefix(k, "\x00") {
			out[k] = true
		}
	}
	return out
}

// entryFieldGuards drops function-local facts and limits map guards to allocation.
func (p *optionalGuardPackage) entryFieldGuards(guarded map[string]bool) map[string]bool {
	out := map[string]bool{}
	for k := range guarded {
		switch {
		case strings.HasPrefix(k, mapAllocatedPrefix):
			out[k] = true
		case strings.HasPrefix(k, "\x00"):
		case p.optional[k].isMap:
			out[mapAllocatedPrefix+k] = true
		default:
			out[k] = true
		}
	}
	return out
}

// receiverCalls are the call sites of each unexported method whose every
// mention is a call on the calling method's own receiver, keyed
// "Type.method".
func receiverCalls(files []*ast.File) map[string]map[*ast.CallExpr]bool {
	declaredBy := map[string][]string{} // method name → declaring types
	for _, f := range files {
		for _, decl := range f.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && !fn.Name.IsExported() {
				if recv := receiverTypeName(fn); recv != "" {
					declaredBy[fn.Name.Name] = append(declaredBy[fn.Name.Name], recv)
				}
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if it, ok := n.(*ast.InterfaceType); ok {
				for _, m := range it.Methods.List {
					for _, name := range m.Names {
						declaredBy[name.Name] = append(declaredBy[name.Name], "interface")
					}
				}
			}
			return true
		})
	}
	out := map[string]map[*ast.CallExpr]bool{}
	for name, types := range declaredBy {
		if len(types) == 1 && types[0] != "interface" {
			out[types[0]+"."+name] = map[*ast.CallExpr]bool{}
		}
	}
	for _, f := range files {
		for _, decl := range f.Decls {
			recvName, recvType := "", ""
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv != nil && fn.Body != nil {
				// One that rebinds its receiver is not clean, so its
				// calls lend no guards whatever they resolve to.
				recvType, recvName = receiverTypeName(fn), receiverIdent(fn)
			}
			callOf := map[*ast.SelectorExpr]*ast.CallExpr{}
			ast.Inspect(decl, func(n ast.Node) bool {
				switch v := n.(type) {
				case *ast.CallExpr:
					// Visited before the selector that is its Fun.
					if sel, ok := unparen(v.Fun).(*ast.SelectorExpr); ok {
						if id, ok := unparen(sel.X).(*ast.Ident); ok && recvName != "" && id.Name == recvName {
							callOf[sel] = v
						}
					}
				case *ast.SelectorExpr:
					types := declaredBy[v.Sel.Name]
					if len(types) != 1 {
						return true
					}
					key := types[0] + "." + v.Sel.Name
					call := callOf[v]
					if call == nil || types[0] != recvType {
						delete(out, key)
					} else if out[key] != nil {
						out[key][call] = true
					}
				}
				return true
			})
		}
	}
	return out
}

// constructionGuards is what holds of the deps of every holder the package
// builds, by holder type name.
func (p *optionalGuardPackage) constructionGuards(files []*ast.File, types packageTypeDecls) map[string]map[string]bool {
	holders := map[string]bool{}
	for name, t := range types {
		if holdsDeps(t) {
			holders[name] = true
		}
	}
	if len(holders) == 0 {
		return nil
	}
	literals, opaque := holderLiterals(files, holders)

	common := map[string]map[string]bool{}
	for _, f := range files {
		imports := fileImports(f)
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			depsVar := soleDepsParam(fn)
			var discard []optionalDepsGuardFinding
			w := p.newWalker(fn, imports, &discard)
			w.creditAssigns = true
			w.onLiteral = func(lit *ast.CompositeLit, guarded map[string]bool) {
				name, ok := literals[lit]
				if !ok {
					return
				}
				delete(literals, lit)
				id, isID := holderDepsValue(lit).(*ast.Ident)
				if !isID || depsVar == "" || id.Name != depsVar {
					opaque[name] = true
					return
				}
				at := p.entryFieldGuards(guarded)
				if common[name] == nil {
					common[name] = at
					return
				}
				for k := range common[name] {
					if !at[k] {
						delete(common[name], k)
					}
				}
			}
			w.walkStmts(fn.Body.List, map[string]bool{})
		}
	}
	// A literal no walk reached (a package-level var) is one nothing is
	// known about.
	for _, name := range literals {
		opaque[name] = true
	}
	for name := range opaque {
		delete(common, name)
	}
	return common
}

// holderLiterals finds every literal of a holder, and the holders of which a
// value can exist without one.
func holderLiterals(files []*ast.File, holders map[string]bool) (literals map[*ast.CompositeLit]string, opaque map[string]bool) {
	literals, opaque = map[*ast.CompositeLit]string{}, map[string]bool{}
	nilShadowed := guardNilShadowed(files)
	holder := func(t ast.Expr) string {
		if id, ok := unparen(t).(*ast.Ident); ok && holders[id.Name] {
			return id.Name
		}
		return ""
	}
	mark := func(t ast.Expr) {
		if t == nil {
			return
		}
		if name := holder(t); name != "" {
			opaque[name] = true
		}
	}
	// markElem also catches `[]*T{{…}}`, whose elements are literals that
	// do not name T.
	markElem := func(t ast.Expr) {
		if star, ok := unparen(t).(*ast.StarExpr); ok {
			t = star.X
		}
		mark(t)
	}
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			switch v := n.(type) {
			case *ast.CompositeLit:
				switch t := v.Type.(type) {
				case *ast.Ident:
					if name := holder(t); name != "" {
						literals[v] = name
					}
				case *ast.ArrayType:
					markElem(t.Elt)
				case *ast.MapType:
					markElem(t.Value)
				}
			case *ast.CallExpr:
				// new(T), and the conversions T(x) and (*T)(x).
				if id, ok := v.Fun.(*ast.Ident); ok && id.Name == "new" && len(v.Args) == 1 {
					mark(v.Args[0])
				}
				// (*T)(nil), as in a generated `var _ Service = (*service)(nil)`,
				// makes no holder: there are no deps behind a nil pointer.
				if _, ptr := unparen(v.Fun).(*ast.StarExpr); !ptr || len(v.Args) != 1 || nilShadowed || !isNilIdent(v.Args[0]) {
					markElem(v.Fun)
				}
			case *ast.IndexExpr:
				mark(v.Index)
			case *ast.IndexListExpr:
				for _, t := range v.Indices {
					mark(t)
				}
			case *ast.ValueSpec:
				mark(v.Type)
			case *ast.TypeSpec:
				mark(v.Type)
			case *ast.FuncType:
				if v.Results != nil {
					for _, r := range v.Results.List {
						mark(r.Type)
					}
				}
			case *ast.StructType:
				for _, field := range v.Fields.List {
					mark(field.Type)
				}
			case *ast.ArrayType:
				mark(v.Elt)
			case *ast.MapType:
				mark(v.Value)
			case *ast.ChanType:
				mark(v.Value)
			}
			return true
		})
	}
	return literals, opaque
}

// guardNilShadowed conservatively disables nil-conversion credit if any
// declaration in the package can make nil mean something else. Parsing skips
// object resolution, so the spelling alone cannot establish a predeclared nil.
func guardNilShadowed(files []*ast.File) bool {
	shadowed := false
	check := func(ids ...*ast.Ident) {
		for _, id := range ids {
			if id != nil && id.Name == "nil" {
				shadowed = true
			}
		}
	}
	for _, f := range files {
		if _, ok := fileImports(f)["nil"]; ok {
			return true
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch v := n.(type) {
			case *ast.Field:
				check(v.Names...)
			case *ast.ValueSpec:
				check(v.Names...)
			case *ast.TypeSpec:
				check(v.Name)
			case *ast.FuncDecl:
				check(v.Name)
			case *ast.AssignStmt:
				for _, l := range v.Lhs {
					if id, ok := unparen(l).(*ast.Ident); ok {
						check(id)
					}
				}
			case *ast.RangeStmt:
				for _, e := range []ast.Expr{v.Key, v.Value} {
					if id, ok := e.(*ast.Ident); ok {
						check(id)
					}
				}
			}
			return !shadowed
		})
		if shadowed {
			return true
		}
	}
	return false
}

// holdsDeps reports whether t is a struct with a field `deps Deps`. The
// exported spelling does not count, since another package could set it, nor
// does a *Deps, which whoever passed it can still change.
func holdsDeps(t ast.Expr) bool {
	st, ok := t.(*ast.StructType)
	if !ok {
		return false
	}
	for _, f := range st.Fields.List {
		id, ok := f.Type.(*ast.Ident)
		if !ok || id.Name != "Deps" {
			continue
		}
		for _, n := range f.Names {
			if n.Name == "deps" {
				return true
			}
		}
	}
	return false
}

// holderDepsValue is the value a holder's literal gives its deps field, or
// nil when it names none.
func holderDepsValue(lit *ast.CompositeLit) ast.Expr {
	for _, e := range lit.Elts {
		kv, ok := e.(*ast.KeyValueExpr)
		if !ok {
			return nil
		}
		if id, ok := kv.Key.(*ast.Ident); ok && id.Name == "deps" {
			return unparen(kv.Value)
		}
	}
	return nil
}

// soleDepsParam names fn's one `Deps` param when nothing in fn can make that
// name, or a guard on some other Deps, mean something else; otherwise "".
func soleDepsParam(fn *ast.FuncDecl) string {
	name := ""
	for _, f := range fn.Type.Params.List {
		if !isDepsType(f.Type) {
			continue
		}
		if _, value := f.Type.(*ast.Ident); !value || len(f.Names) != 1 || name != "" {
			return ""
		}
		name = f.Names[0].Name
	}
	if name == "" || name == "_" || localNames(fn)[name] || usesLabels(fn.Body) {
		return ""
	}
	other := false
	ast.Inspect(fn, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.FuncLit:
			for _, f := range v.Type.Params.List {
				other = other || isDepsType(f.Type)
			}
		case *ast.SelectorExpr:
			other = other || v.Sel.Name == "deps" || v.Sel.Name == "Deps" && isIdent(v.X)
		case *ast.AssignStmt:
			// `d := deps` is a second Deps variable under the same keys.
			for _, r := range v.Rhs {
				if id, ok := unparen(r).(*ast.Ident); ok && id.Name == name {
					other = true
				}
			}
		case *ast.ValueSpec:
			// `var d = deps` copies the value just as `d := deps` does.
			for _, r := range v.Values {
				if id, ok := unparen(r).(*ast.Ident); ok && id.Name == name {
					other = true
				}
			}
		}
		return !other
	})
	if other {
		return ""
	}
	return name
}

// touchesOnlyReceiverDeps reports whether every deps a method mentions is its
// receiver's. Guards are keyed by field, not by whose field it is, so one
// that reads another value's deps can neither lend its guards to a call nor
// start from guards on its own receiver.
func touchesOnlyReceiverDeps(fn *ast.FuncDecl) bool {
	recv := receiverIdent(fn)
	if recv == "" || localNames(fn)[recv] || usesLabels(fn.Body) {
		return false
	}
	for _, f := range fn.Type.Params.List {
		if isDepsType(f.Type) {
			return false
		}
	}
	only := true
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.FuncLit:
			for _, f := range v.Type.Params.List {
				only = only && !isDepsType(f.Type)
			}
		case *ast.SelectorExpr:
			if v.Sel.Name == "deps" || v.Sel.Name == "Deps" {
				id, ok := unparen(v.X).(*ast.Ident)
				only = only && ok && id.Name == recv
			}
		}
		return only
	})
	return only
}

// unsettledFields are the optional fields whose value can change to one the
// walker cannot prove non-nil: assigned such a value, or their address
// taken, anywhere in the package and through whatever value (the field name
// alone decides), bar a variable that is plainly some other struct. all is
// true when a whole Deps, or a holder, is.
func (p *optionalGuardPackage) unsettledFields(files []*ast.File, types packageTypeDecls) (fields map[string]bool, all bool) {
	fields = map[string]bool{}
	// A name bound to another struct in a nested scope can still refer to a
	// package variable outside that scope (including in another file).
	packageVars := guardPackageVars(files)
	for _, f := range files {
		imports := fileImports(f)
		for _, decl := range f.Decls {
			var w *optionalGuardWalker
			recv := ""
			var others map[string]bool
			if fn, ok := decl.(*ast.FuncDecl); ok {
				others = otherStructVars(fn, types)
				w = p.newWalker(fn, imports, nil)
				w.locals = localNames(fn)
				recv = receiverIdent(fn)
			}
			assigned := func(l, value ast.Expr) {
				switch t := unparen(l).(type) {
				case *ast.SelectorExpr:
					if t.Sel.Name == "deps" || t.Sel.Name == "Deps" {
						all = true
					}
					if id, ok := unparen(t.X).(*ast.Ident); ok && others[id.Name] && !packageVars[id.Name] {
						return
					}
					if _, ok := p.optional[t.Sel.Name]; ok && (value == nil || w == nil || !w.valueNonNil(value)) {
						fields[t.Sel.Name] = true
					}
				case *ast.StarExpr:
					if id, ok := unparen(t.X).(*ast.Ident); ok && id.Name == recv {
						all = true
					}
				}
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				switch v := n.(type) {
				case *ast.AssignStmt:
					for i, l := range v.Lhs {
						if len(v.Lhs) == len(v.Rhs) {
							assigned(l, v.Rhs[i])
						} else {
							assigned(l, nil)
						}
					}
				case *ast.RangeStmt:
					if v.Tok == token.ASSIGN {
						assigned(v.Key, nil)
						if v.Value != nil {
							assigned(v.Value, nil)
						}
					}
				case *ast.UnaryExpr:
					if v.Op == token.AND {
						assigned(v.X, nil)
					}
				}
				return true
			})
		}
	}
	return fields, all
}

// guardPackageVars collects variable names from package-level declarations.
func guardPackageVars(files []*ast.File) map[string]bool {
	out := map[string]bool{}
	for _, f := range files {
		for _, decl := range f.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.VAR {
				continue
			}
			for _, spec := range gen.Specs {
				for _, id := range spec.(*ast.ValueSpec).Names {
					out[id.Name] = true
				}
			}
		}
	}
	return out
}

// otherStructVars are the names that, wherever fn binds them, hold a struct
// that is not a Deps: `out := &pb.ListResponse{}`, `var r recordedCall`, a
// param of such a type. Assigning `out.Runs` leaves the Runs dep alone. A
// name bound even once to a value whose type is not written there is not
// among them.
func otherStructVars(fn *ast.FuncDecl, types packageTypeDecls) map[string]bool {
	out := map[string]bool{}
	locals := localNames(fn)
	bind := func(name string, t ast.Expr) {
		other := t != nil && isOtherStruct(t, types, locals)
		if known, bound := out[name]; bound {
			other = other && known
		}
		out[name] = other
	}
	bindExpr := func(e ast.Expr, t ast.Expr) {
		if id, ok := e.(*ast.Ident); ok {
			bind(id.Name, t)
		}
	}
	bindFields := func(list *ast.FieldList) {
		if list == nil {
			return
		}
		for _, f := range list.List {
			for _, id := range f.Names {
				bind(id.Name, f.Type)
			}
		}
	}
	bindFields(fn.Recv)
	ast.Inspect(fn, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.FuncType:
			bindFields(v.Params)
			bindFields(v.Results)
		case *ast.AssignStmt:
			for i, l := range v.Lhs {
				var t ast.Expr
				if len(v.Lhs) == len(v.Rhs) {
					t = literalType(v.Rhs[i])
				}
				bindExpr(unparen(l), t)
			}
		case *ast.ValueSpec:
			for i, id := range v.Names {
				t := v.Type
				if t == nil && len(v.Names) == len(v.Values) {
					t = literalType(v.Values[i])
				}
				bind(id.Name, t)
			}
		case *ast.RangeStmt:
			bindExpr(v.Key, nil)
			bindExpr(v.Value, nil)
		}
		return true
	})
	return out
}

// literalType is the type `T{…}` or `&T{…}` spells, or nil.
func literalType(e ast.Expr) ast.Expr {
	e = unparen(e)
	if u, ok := e.(*ast.UnaryExpr); ok && u.Op == token.AND {
		e = unparen(u.X)
	}
	if lit, ok := e.(*ast.CompositeLit); ok {
		return lit.Type
	}
	return nil
}

// isOtherStruct reports whether t, or what it points to, cannot be this
// package's Deps nor promote its fields: a type of another package, which
// cannot import this one, or a struct of this one that embeds nothing and
// that no local type shadows.
func isOtherStruct(t ast.Expr, types packageTypeDecls, locals map[string]bool) bool {
	t = unparen(t)
	if star, ok := t.(*ast.StarExpr); ok {
		t = unparen(star.X)
	}
	switch v := t.(type) {
	case *ast.SelectorExpr:
		return true
	case *ast.Ident:
		st, ok := types[v.Name].(*ast.StructType)
		if !ok || v.Name == "Deps" || locals[v.Name] {
			return false
		}
		for _, f := range st.Fields.List {
			if len(f.Names) == 0 {
				return false
			}
		}
		return true
	}
	return false
}

// receiverIdent is the name a method calls its receiver, or "".
func receiverIdent(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) != 1 || len(fn.Recv.List[0].Names) != 1 {
		return ""
	}
	if name := fn.Recv.List[0].Names[0].Name; name != "_" {
		return name
	}
	return ""
}

// localNames are the names fn's body declares or assigns as a whole: a name
// among them does not reliably mean what it means outside the body.
func localNames(fn *ast.FuncDecl) map[string]bool {
	out := map[string]bool{}
	add := func(e ast.Expr) {
		if id, ok := e.(*ast.Ident); ok {
			out[id.Name] = true
		}
	}
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.AssignStmt:
			for _, l := range v.Lhs {
				add(unparen(l))
			}
		case *ast.ValueSpec:
			for _, id := range v.Names {
				out[id.Name] = true
			}
		case *ast.TypeSpec:
			out[v.Name.Name] = true
		case *ast.RangeStmt:
			add(v.Key)
			add(v.Value)
		case *ast.UnaryExpr:
			if v.Op == token.AND {
				add(unparen(v.X))
			}
		case *ast.FuncType:
			for _, list := range []*ast.FieldList{v.Params, v.Results} {
				if list == nil {
					continue
				}
				for _, f := range list.List {
					for _, id := range f.Names {
						out[id.Name] = true
					}
				}
			}
		}
		return true
	})
	return out
}

// usesLabels reports whether body has a label: a labelled break or a goto can
// leave a block past an assignment the walker takes as made.
func usesLabels(body *ast.BlockStmt) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		if _, ok := n.(*ast.LabeledStmt); ok {
			found = true
		}
		return !found
	})
	return found
}

// recordFieldAssign credits `deps.X = value` for a value that cannot be nil.
// An assignment of anything else needs no handling here: it makes X
// unsettled for the whole package.
func (w *optionalGuardWalker) recordFieldAssign(lhs, rhs []ast.Expr, guarded map[string]bool) {
	if !w.creditAssigns || len(lhs) != len(rhs) {
		return
	}
	for i, l := range lhs {
		if sel, ok := unparen(l).(*ast.SelectorExpr); ok {
			if k, ok := w.selectorField(sel); ok && w.valueNonNil(rhs[i]) {
				guarded[k] = true
			}
		}
	}
}

// valueNonNil reports whether an expression cannot be nil: a literal, a
// function of the package, or one of the standard library's own defaults. A
// call is not, bar the few of nonNilStdCalls, since it may return nil.
func (w *optionalGuardWalker) valueNonNil(e ast.Expr) bool {
	switch v := unparen(e).(type) {
	case *ast.FuncLit, *ast.BasicLit, *ast.CompositeLit:
		return true
	case *ast.UnaryExpr:
		_, lit := unparen(v.X).(*ast.CompositeLit)
		return v.Op == token.AND && lit
	case *ast.Ident:
		return !w.isLocal(v.Name) && w.helpers.packageFuncs[v.Name].decl != nil
	case *ast.SelectorExpr:
		return nonNilStdValues[w.qualifiedName(v)]
	case *ast.CallExpr:
		sel, ok := unparen(v.Fun).(*ast.SelectorExpr)
		return ok && nonNilStdCalls[w.qualifiedName(sel)]
	}
	return false
}

// isLocal reports whether name is one of the function's params or locals.
func (w *optionalGuardWalker) isLocal(name string) bool {
	return w.locals[name] || w.params[name]
}

// qualifiedName is `<import path>.<Name>` for a selector on an import that no
// local shadows, or "".
func (w *optionalGuardWalker) qualifiedName(sel *ast.SelectorExpr) string {
	id, ok := unparen(sel.X).(*ast.Ident)
	if !ok || w.isLocal(id.Name) {
		return ""
	}
	path, ok := w.importPath(id)
	if !ok {
		return ""
	}
	return path + "." + sel.Sel.Name
}

// nonNilStdValues and nonNilStdCalls are the standard library values
// constructors default a dep to.
var (
	nonNilStdValues = map[string]bool{
		"time.Now": true, "time.Sleep": true, "time.After": true, "time.Since": true,
		"net/http.DefaultClient": true, "net/http.DefaultTransport": true,
		"crypto/rand.Reader": true, "crypto/rand.Read": true, "io.Discard": true,
		"os.Getenv": true, "os.LookupEnv": true, "net.DefaultResolver": true,
	}
	nonNilStdCalls = map[string]bool{
		"log/slog.Default": true, "log/slog.New": true,
	}
)

// alwaysNonNilErr reports whether a function of the package returns a
// non-nil error whatever it is given: the `notConfigured("...")` a package
// words all its refusals with.
func (p *optionalGuardPackage) alwaysNonNilErr(fn helperFunc) bool {
	if fn.decl == nil || fn.decl.Body == nil {
		return false
	}
	if known, ok := p.nonNilErr[fn.decl]; ok {
		return known
	}
	p.nonNilErr[fn.decl] = false // a recursive one proves nothing
	res := fn.decl.Type.Results
	if res == nil || len(res.List) != 1 || len(res.List[0].Names) != 0 {
		return false
	}
	if id, ok := res.List[0].Type.(*ast.Ident); !ok || id.Name != "error" {
		return false
	}
	var discard []optionalDepsGuardFinding
	w := p.newWalker(fn.decl, fn.imports, &discard)
	returns, all := 0, true
	ast.Inspect(fn.decl.Body, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.ReturnStmt:
			returns++
			// A local proves nothing here: which branch the return is
			// in is not tracked.
			_, local := unparen(v.Results[0]).(*ast.Ident)
			all = all && !local && w.errNonNil(v.Results[0], map[string]bool{})
		}
		return true
	})
	p.nonNilErr[fn.decl] = returns > 0 && all
	return p.nonNilErr[fn.decl]
}
