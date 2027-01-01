package codemod

import (
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"maps"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/tools/go/ast/astutil"

	"github.com/reliant-labs/forge/internal/codegen"
	"github.com/reliant-labs/forge/internal/naming"
)

// compositiongraph_roots.go — which roots the converted project runs.
//
// forge generates a `server` root running everything while a project declares
// no root, and none once it declares one. So a conversion can go wrong both
// ways: a project with adopted roots would lose `<bin> server`, and one whose
// `server` ran a subset — or that has no `server` at all — would gain a process
// running a worker a second time, or serving an rpc on the wrong listener. The
// roots are therefore read off what each legacy command hands Serve, and a
// spec that cannot be read is blocked, never guessed.

// cgComp is one Components field.
type cgComp struct {
	name, typ, alias, path string
}

// role is the role subtree the component's package is in.
func (c cgComp) role(module string) string {
	rest := strings.TrimPrefix(c.path, module+"/internal/")
	if i := strings.IndexByte(rest, '/'); i > 0 && rest != c.path {
		return rest[:i]
	}
	return ""
}

// cgProc is one legacy process: a command that hands Serve a spec.
type cgProc struct {
	use    string // the command's name
	file   *cgFile
	pos    token.Pos
	mounts map[string]bool // services by Components field; nil mounts none
	// workers and operators are Components fields, in the spec's order.
	workers, operators []string
	// problems is what could not be read, as block messages.
	problems []cgProblem
}

type cgProblem struct {
	f   *cgFile
	pos token.Pos
	msg string
}

func (pr *cgProc) problem(f *cgFile, pos token.Pos, format string, a ...any) {
	pr.problems = append(pr.problems, cgProblem{f, pos, fmt.Sprintf(format, a...)})
}

// readProc reads the spec fd's command hands Serve. aliases maps the
// generated vars of the command's package (mountTasks, workerTicker) to the
// Components method each names.
func (p *cgPlan) readProc(f *cgFile, fd *ast.FuncDecl, use string, aliases map[string]string) *cgProc {
	pr := &cgProc{use: use, file: f, pos: fd.Pos()}
	specs := serveSpecs(fd)
	if len(specs) > 1 {
		pr.problem(f, fd.Pos(), "`%s %s` calls Serve %d times, so the codemod cannot tell which spec its process runs with", p.bin, use, len(specs))
		return pr
	}
	var lit *ast.CompositeLit
	if len(specs) == 1 {
		lit, _ = specs[0].(*ast.CompositeLit)
	}
	if lit == nil {
		pr.problem(f, fd.Pos(), "the ServeSpec `%s %s` runs with is not a literal the codemod can read, so it cannot tell what that process serves and supervises", p.bin, use)
		return pr
	}
	for _, el := range lit.Elts {
		kv, ok := el.(*ast.KeyValueExpr)
		if !ok {
			pr.problem(f, el.Pos(), "`%s %s` sets a ServeSpec field without naming it", p.bin, use)
			continue
		}
		switch key := exprString(f, kv.Key); key {
		case "Mount":
			p.readMount(pr, f, kv.Value, aliases)
		case "Workers", "Operators":
			fields, ok := p.supervised(kv.Value, aliases)
			if !ok {
				pr.problem(f, kv.Pos(), "`%s %s` sets ServeSpec.%s: %s, which is not a plain list of (*Components) accessors, so the codemod cannot tell what that process supervises", p.bin, use, key, firstLine(exprString(f, kv.Value)))
			} else if key == "Workers" {
				pr.workers = fields
			} else {
				pr.operators = fields
			}
		}
	}
	return pr
}

// funcIn finds the top-level func name in an owned, non-test file of dir.
func (p *cgPlan) funcIn(dir, name string) (*cgFile, *ast.FuncDecl) {
	for rel, f := range p.files {
		if path.Dir(rel) != dir || strings.HasSuffix(rel, "_test.go") {
			continue
		}
		for _, d := range f.ast.Decls {
			if fd, ok := d.(*ast.FuncDecl); ok && fd.Recv == nil && fd.Name.Name == name {
				return f, fd
			}
		}
	}
	return nil, nil
}

// soleReturn is what body returns when returning one value is all it does
// (`_ = c` aside).
func soleReturn(body *ast.BlockStmt) ast.Expr {
	if body == nil {
		return nil
	}
	for i, st := range body.List {
		switch s := st.(type) {
		case *ast.AssignStmt:
			if len(s.Lhs) != 1 || !isIdent(s.Lhs[0], "_") {
				return nil
			}
			if _, name := s.Rhs[0].(*ast.Ident); !name {
				return nil // it runs code
			}
		case *ast.ReturnStmt:
			if i == len(body.List)-1 && len(s.Results) == 1 {
				return s.Results[0]
			}
			return nil
		default:
			return nil
		}
	}
	return nil
}

// componentsMethod is the method a `(*app.Components).M` expression names, or
// the one a generated var of aliases holds.
func componentsMethod(e ast.Expr, aliases map[string]string) string {
	if id, ok := e.(*ast.Ident); ok {
		return aliases[id.Name]
	}
	sel, ok := e.(*ast.SelectorExpr)
	if !ok {
		return ""
	}
	pe, ok := sel.X.(*ast.ParenExpr)
	if !ok {
		return ""
	}
	if star, ok := pe.X.(*ast.StarExpr); ok && isSelector(star.X, "Components") {
		return sel.Sel.Name
	}
	return ""
}

// methodAliases reads the vars a command group's generated files declare for
// Components methods (`var mountTasks app.MountFunc = (*app.Components).MountTasks`).
func (p *cgPlan) methodAliases(dir string) map[string]string {
	out := map[string]string{}
	paths, _ := filepath.Glob(filepath.Join(p.dir, filepath.FromSlash(dir), "*_gen.go"))
	for _, pth := range paths {
		file, err := parser.ParseFile(token.NewFileSet(), pth, nil, parser.SkipObjectResolution)
		if err != nil {
			continue
		}
		for _, d := range file.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || gd.Tok != token.VAR {
				continue
			}
			for _, s := range gd.Specs {
				vs := s.(*ast.ValueSpec)
				if len(vs.Names) != 1 || len(vs.Values) != 1 {
					continue
				}
				if m := componentsMethod(vs.Values[0], nil); m != "" {
					out[vs.Names[0].Name] = m
				}
			}
		}
	}
	return out
}

func (p *cgPlan) readMount(pr *cgProc, f *cgFile, e ast.Expr, aliases map[string]string) {
	if isSelector(e, "MountNone") || isIdent(e, "nil") {
		return
	}
	m := componentsMethod(e, aliases)
	mounted, declared := p.mountSurface()
	switch {
	case m == "MountAll" && mounted == nil:
		pr.problem(f, e.Pos(), "`%s %s` mounts MountAll, and the codemod cannot read which services that is (internal/app/mounts_services_gen.go)", p.bin, pr.use)
	case m == "MountAll":
		pr.mounts = mounted
	case strings.HasPrefix(m, "Mount") && declared[strings.TrimPrefix(m, "Mount")]:
		pr.mounts = map[string]bool{strings.TrimPrefix(m, "Mount"): true}
	default:
		pr.problem(f, e.Pos(), "`%s %s` mounts %s, and the codemod cannot read which services that is", p.bin, pr.use, firstLine(exprString(f, e)))
	}
}

// mountSurface reads the legacy mount surface: the services MountAll mounts
// (nil when it cannot be read), and every service with a Mount<Svc> method.
func (p *cgPlan) mountSurface() (mounted, declared map[string]bool) {
	files := make([]*ast.File, 0, 1)
	for _, f := range p.appFiles() {
		files = append(files, f.ast)
	}
	if file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(p.dir, "internal", "app", "mounts_services_gen.go"), nil, parser.SkipObjectResolution); err == nil {
		files = append(files, file)
	}
	declared = map[string]bool{}
	for _, file := range files {
		for _, d := range file.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil || !strings.HasPrefix(fd.Name.Name, "Mount") {
				continue
			}
			switch recvType(fd) {
			case "Components":
				if fd.Name.Name != "MountAll" {
					declared[strings.TrimPrefix(fd.Name.Name, "Mount")] = true
					continue
				}
			case "MountOptions":
				if fd.Name.Name != "MountAll" {
					continue
				}
			default:
				continue
			}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				c, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				if sel, ok := c.Fun.(*ast.SelectorExpr); ok && strings.HasPrefix(sel.Sel.Name, "Mount") && sel.Sel.Name != "MountAll" {
					if mounted == nil {
						mounted = map[string]bool{}
					}
					mounted[strings.TrimPrefix(sel.Sel.Name, "Mount")] = true
				}
				return true
			})
			if mounted == nil && fd.Name.Name == "MountAll" {
				if _, stub := soleReturn(fd.Body).(*ast.Ident); stub {
					mounted = map[string]bool{} // a project with no services
				}
			}
		}
	}
	return mounted, declared
}

// supervised reads a ServeSpec Workers / Operators value as the Components
// fields it names: a (*Components) method or a func literal that only returns a
// list of accessor calls.
func (p *cgPlan) supervised(e ast.Expr, aliases map[string]string) ([]string, bool) {
	if isIdent(e, "nil") {
		return nil, true
	}
	var body *ast.BlockStmt
	bag := "" // the *Components the list's accessors are called on
	if fl, ok := e.(*ast.FuncLit); ok {
		body = fl.Body
		if ps := fl.Type.Params.List; len(ps) == 1 && len(ps[0].Names) == 1 {
			bag = ps[0].Names[0].Name
		}
	} else if m := componentsMethod(e, aliases); m != "" {
		if _, fd := p.findFunc(m, true); fd != nil && recvType(fd) == "Components" {
			body = fd.Body
			if names := fd.Recv.List[0].Names; len(names) == 1 {
				bag = names[0].Name
			}
		}
	}
	ret := soleReturn(body)
	if ret == nil {
		return nil, false
	}
	if isIdent(ret, "nil") {
		return nil, true
	}
	list, ok := ret.(*ast.CompositeLit)
	if !ok {
		return nil, false
	}
	var fields []string
	for _, el := range list.Elts {
		c, ok := el.(*ast.CallExpr)
		if !ok {
			return nil, false
		}
		method := ""
		if sel, ok := c.Fun.(*ast.SelectorExpr); ok && len(c.Args) == 0 && isIdent(sel.X, bag) {
			method = sel.Sel.Name
		} else if id, ok := c.Fun.(*ast.Ident); ok {
			method = aliases[id.Name]
		}
		field := p.accessorField(method)
		if field == "" {
			return nil, false
		}
		fields = append(fields, field)
	}
	return fields, true
}

// accessorField is the Components field a stock Worker<X>() / Operator<X>()
// accessor hands on.
func (p *cgPlan) accessorField(method string) string {
	if method == "" {
		return ""
	}
	f, fd := p.findFunc(method, true)
	if fd == nil || !stockLifecycle(f, fd) {
		return ""
	}
	for _, prefix := range []string{"Worker", "Operator"} {
		// The stock accessor's body reads the field of its own name.
		if field, ok := strings.CutPrefix(method, prefix); ok {
			return field
		}
	}
	return ""
}

// cgRoot is one root the codemod writes.
type cgRoot struct {
	name, typ, doc string
	fields         [][2]string // name, type
}

// planRoots decides the converted project's roots: the declared ones, plus
// one per legacy process none of them runs. It leaves the default `server` to
// forge only when that is exactly what the legacy `server` ran.
func (p *cgPlan) planRoots() {
	if p.tree == "" {
		return
	}
	declared, err := codegen.DeclaredRoots(p.dir)
	if err != nil {
		p.blocked = append(p.blocked, fmt.Sprintf("internal/app: the roots it declares cannot be read: %v", err))
		return
	}
	byCommand := map[string]codegen.DeclaredRoot{}
	for _, r := range declared {
		if len(r.Command) == 1 {
			byCommand[r.Command[0]] = r
		}
		p.declared = append(p.declared, r.Name)
	}

	serverRoot, serverDeclared := byCommand["server"]
	if p.server != nil && !serverDeclared && !p.readable(p.server) {
		return
	}
	runs := func(pr *cgProc) bool {
		// No API listener serves another audience's service.
		if len(p.userServices(pr.mounts)) != len(pr.mounts) {
			return false
		}
		if serverDeclared {
			return p.rootHolds(serverRoot, pr)
		}
		return p.server != nil && covers(p.server, pr)
	}
	unread := false

	var needed []*cgProc
	for _, pr := range p.procs {
		if _, ok := byCommand[pr.use]; ok {
			continue // a declared root keeps the command
		}
		if !p.readable(pr) {
			unread = true
			continue
		}
		if runs(pr) {
			p.retired = append(p.retired, pr.use)
			continue
		}
		needed = append(needed, pr)
	}
	if p.server != nil && !serverDeclared {
		if len(declared) == 0 && len(needed) == 0 && p.isDefaultRoot(p.server) {
			return
		}
		needed = append([]*cgProc{p.server}, needed...)
	}
	if len(needed) == 0 && len(declared) == 0 {
		if !unread {
			p.blocked = append(p.blocked, fmt.Sprintf("%s/root.go: the project has no `server` command and declares no root, and forge generates a `server` root running every service, worker and operator for a graph project that declares none: declare one `//forge:root <name>` struct in internal/app per process it runs, with exactly the nodes that process needs, before converting", p.tree))
		}
		return
	}

	var roots []cgRoot
	for _, pr := range needed {
		if r, ok := p.rootOf(pr); ok {
			roots = append(roots, r)
		}
	}
	if len(roots) == len(needed) && len(roots) > 0 {
		p.writeRoots(roots)
	}
}

// readable blocks on what readProc could not read.
func (p *cgPlan) readable(pr *cgProc) bool {
	for _, pb := range pr.problems {
		p.block(pb.f, pb.pos, "%s: declare `//forge:root %s` in internal/app with exactly the nodes it runs, then convert", pb.msg, pr.use)
	}
	return len(pr.problems) == 0
}

// covers reports whether server runs everything pr does.
func covers(server, pr *cgProc) bool {
	for s := range pr.mounts {
		if !server.mounts[s] {
			return false
		}
	}
	return subset(pr.workers, server.workers) && subset(pr.operators, server.operators)
}

func subset(a, b []string) bool {
	for _, x := range a {
		if !contains(b, x) {
			return false
		}
	}
	return true
}

// rootHolds reports whether the root r, which the author declared, holds a
// field for everything pr runs.
func (p *cgPlan) rootHolds(r codegen.DeclaredRoot, pr *cgProc) bool {
	types := map[string]bool{}
	if f, ts := p.findType(r.TypeName); f != nil {
		if st, ok := ts.Type.(*ast.StructType); ok {
			for _, fld := range st.Fields.List {
				types[exprString(f, fld.Type)] = true
			}
		}
	}
	if len(pr.mounts) > 0 && !types["*APIListener"] || len(pr.operators) > 0 && !types["*Operators"] {
		return false
	}
	for _, w := range pr.workers {
		if !types[p.component(w).typ] {
			return false
		}
	}
	return true
}

func (p *cgPlan) component(field string) cgComp {
	for _, c := range p.comps {
		if c.name == field {
			return c
		}
	}
	return cgComp{}
}

// componentsIn are the Components fields built from a role subtree.
func (p *cgPlan) componentsIn(role string) []string {
	var out []string
	for _, c := range p.comps {
		if c.role(p.module) == role {
			out = append(out, c.name)
		}
	}
	return out
}

// isDefaultRoot reports whether the root forge generates when none is declared
// runs what the legacy server did: every service, worker and operator, and no
// provider of the project's own, which that root would also run.
func (p *cgPlan) isDefaultRoot(server *cgProc) bool {
	if server.mounts == nil || !p.servesEveryUserService(server) || !subset(p.componentsIn("workers"), server.workers) || !subset(p.componentsIn("operators"), server.operators) {
		return false
	}
	for _, f := range p.appFiles() {
		if p.deleted(f.rel) {
			continue
		}
		for _, d := range f.ast.Decls {
			if fd, ok := d.(*ast.FuncDecl); ok && isProviderFunc(fd) {
				return false
			}
		}
	}
	// The generated root runs any component with a Run method; the legacy
	// server ran workers and operators only.
	for _, c := range p.comps {
		if role := c.role(p.module); role == "workers" || role == "operators" {
			continue
		}
		dir := strings.TrimPrefix(c.path, p.module+"/")
		for rel, f := range p.files {
			if path.Dir(rel) != dir || strings.HasSuffix(rel, "_test.go") {
				continue
			}
			for _, d := range f.ast.Decls {
				if fd, ok := d.(*ast.FuncDecl); ok && fd.Recv != nil && fd.Name.Name == "Run" {
					return false
				}
			}
		}
	}
	return true
}

// deleted reports whether the plan leaves no file at rel.
func (p *cgPlan) deleted(rel string) bool {
	_, written := p.writes[rel]
	return p.gone[rel] && !written
}

// servesEveryUserService reports whether pr mounts every user-audience service,
// which is what the generated API listener serves.
func (p *cgPlan) servesEveryUserService(pr *cgProc) bool {
	_, declared := p.mountSurface()
	return len(p.userServices(pr.mounts)) == len(p.userServices(declared))
}

// isProviderFunc reports whether fd is a provider's shape, `New<X>(<X>Deps)`.
func isProviderFunc(fd *ast.FuncDecl) bool {
	x, ok := strings.CutPrefix(fd.Name.Name, "New")
	return ok && fd.Recv == nil && fd.Type.Params.NumFields() == 1 && isIdent(fd.Type.Params.List[0].Type, x+"Deps")
}

// rootOf is the root that runs what pr ran.
func (p *cgPlan) rootOf(pr *cgProc) (cgRoot, bool) {
	r := cgRoot{name: pr.use, typ: "Server", doc: "the API"}
	if pr.use != "server" {
		r.typ = naming.ToPascalCase(pr.use) + "Root"
	}
	if p.appDeclares(r.typ) {
		p.block(pr.file, pr.pos, "`%s %s` becomes a root, and internal/app already declares %s: declare `//forge:root %s` yourself, under another type name, with exactly the nodes it runs", p.bin, pr.use, r.typ, pr.use)
		return r, false
	}
	var doc []string
	if pr.mounts != nil {
		for _, s := range sortedKeys(pr.mounts) {
			if a := p.audienceOf(s); a != "" && pr != p.server {
				p.block(pr.file, pr.pos, "`%s %s` serves %s, whose proto declares audience %q, and the generated API listener serves the user audience only: declare `//forge:root %s` in internal/app over a listener whose Routes is *%sRoutes and whose chain authenticates that audience", p.bin, pr.use, s, a, pr.use, naming.ToPascalCase(a))
				return r, false
			}
		}
		if !p.servesEveryUserService(pr) {
			p.block(pr.file, pr.pos, "`%s %s` serves only %s, and the generated API listener serves every user-audience service: declare `//forge:root %s` in internal/app over a listener with a route set of your own (or give the services it must not serve another `audience` in their protos)", p.bin, pr.use, strings.Join(sortedKeys(pr.mounts), ", "), pr.use)
			return r, false
		}
		doc = append(doc, "the API")
		r.fields = append(r.fields, [2]string{"APIListener", "*APIListener"})
	}
	// Every legacy process served pprof on its loopback listener.
	r.fields = append(r.fields, [2]string{"Pprof", "*serverkit.Pprof"})
	for _, w := range pr.workers {
		c := p.component(w)
		if c.typ == "" {
			p.block(pr.file, pr.pos, "`%s %s` runs c.%s, which Components does not declare", p.bin, pr.use, w)
			return r, false
		}
		doc = append(doc, "the "+naming.ToKebabCase(w)+" worker")
		r.fields = append(r.fields, [2]string{w, c.typ})
	}
	if len(pr.operators) > 0 {
		if !subset(p.componentsIn("operators"), pr.operators) {
			p.block(pr.file, pr.pos, "`%s %s` runs only the operators %s, and the graph's one controller manager runs all of them: declare `//forge:root %s` with a manager node of your own (`forge skill load operators`)", p.bin, pr.use, strings.Join(pr.operators, ", "), pr.use)
			return r, false
		}
		doc = append(doc, "the operators")
		r.fields = append(r.fields, [2]string{"Operators", "*Operators"})
	}
	if len(doc) == 0 {
		doc = []string{"no service, worker or operator"}
	}
	r.doc = strings.Join(doc, ", ")
	return r, true
}

// appDeclares reports whether a file internal/app keeps declares name.
func (p *cgPlan) appDeclares(name string) bool {
	for _, f := range p.appFiles() {
		if !p.deleted(f.rel) && f.ast.Scope != nil && f.ast.Scope.Lookup(name) != nil {
			return true
		}
	}
	return false
}

// writeRoots appends the roots to internal/app/roots.go, creating it.
func (p *cgPlan) writeRoots(roots []cgRoot) {
	const rel = "internal/app/roots.go"
	src := []byte("package app\n")
	if _, ok := p.files[rel]; ok {
		src = p.current(rel)
	}
	var b strings.Builder
	b.Write(src)
	need := map[string]string{} // path → alias
	for _, r := range roots {
		fmt.Fprintf(&b, "\n// %s is what `%s %s` runs: %s.\n//\n//forge:root %s\ntype %s struct {\n", r.typ, p.bin, r.name, r.doc, r.name, r.typ)
		for _, fld := range r.fields {
			fmt.Fprintf(&b, "\t%s %s\n", fld[0], fld[1])
			if c := p.component(fld[0]); c.typ == fld[1] && c.path != "" {
				need[c.path] = c.alias
			}
		}
		b.WriteString("}\n")
		p.rootNames = append(p.rootNames, r.name)
	}
	need["github.com/reliant-labs/forge/pkg/serverkit"] = "serverkit"

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, rel, b.String(), parser.ParseComments)
	if err != nil {
		p.blocked = append(p.blocked, fmt.Sprintf("%s: the roots of the converted project do not parse there (%v): declare them by hand", rel, err))
		return
	}
	have := importNames(file)
	paths := make([]string, 0, len(need))
	for ipath := range need {
		paths = append(paths, ipath)
	}
	sort.Strings(paths)
	for _, ipath := range paths {
		alias := need[ipath]
		if have[alias] == ipath {
			continue
		}
		if have[alias] != "" {
			p.blocked = append(p.blocked, fmt.Sprintf("%s: it imports %s as %s, and the converted project's roots need %s under that name: rename the import", rel, have[alias], alias, ipath))
			return
		}
		name := alias
		if path.Base(ipath) == alias {
			name = ""
		}
		astutil.AddNamedImport(fset, file, name, ipath)
	}
	var out strings.Builder
	if err := format.Node(&out, fset, file); err != nil {
		p.blocked = append(p.blocked, fmt.Sprintf("%s: the roots of the converted project do not format (%v): declare them by hand", rel, err))
		return
	}
	p.writes[rel] = []byte(out.String())
}

// importNames maps each name file imports a package under to its path.
func importNames(file *ast.File) map[string]string {
	out := map[string]string{}
	for _, im := range file.Imports {
		ipath, _ := strconv.Unquote(im.Path.Value)
		name := path.Base(ipath)
		if im.Name != nil {
			name = im.Name.Name
		}
		out[name] = ipath
	}
	return out
}

func sortedKeys(m map[string]bool) []string { return slices.Sorted(maps.Keys(m)) }

// audienceOf is the audience the proto of a service (by Components field)
// declares, "" for the user audience: the one the generated API listener
// serves. The service is the one whose name constant its Mount<Svc> returns.
func (p *cgPlan) audienceOf(field string) string {
	if p.audiences == nil {
		p.audiences = map[string]string{}
		services, err := codegen.ParseServicesFromProtos("", p.dir)
		if err != nil {
			p.blocked = append(p.blocked, fmt.Sprintf("proto/: the services' audiences cannot be read, so the codemod cannot tell which services an API listener may serve: %v", err))
			return ""
		}
		consts := p.mountConstants()
		for _, svc := range services {
			if svc.Audience == "" || svc.Audience == "user" {
				continue
			}
			pkg := naming.ConnectPackage(svc.PkgName) + "."
			for f, c := range consts {
				if c == pkg+naming.ConnectServiceNameConst(svc.Name) || c == pkg+naming.ConnectServiceNameConstV2(svc.Name) {
					p.audiences[f] = svc.Audience
				}
			}
		}
	}
	return p.audiences[field]
}

// mountConstants maps each service's Components field to the connect name
// constant (`tasksv1connect.TasksServiceName`) its mount returns.
func (p *cgPlan) mountConstants() map[string]string {
	out := map[string]string{}
	file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(p.dir, "internal", "app", "mounts_services_gen.go"), nil, parser.SkipObjectResolution)
	if err != nil {
		return out
	}
	for _, d := range file.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Body == nil || len(fd.Body.List) == 0 || !strings.HasPrefix(fd.Name.Name, "Mount") {
			continue
		}
		ret, ok := fd.Body.List[len(fd.Body.List)-1].(*ast.ReturnStmt)
		if !ok || len(ret.Results) != 1 {
			continue
		}
		list, ok := ret.Results[0].(*ast.CompositeLit)
		if !ok || len(list.Elts) != 1 {
			continue
		}
		if sel, ok := list.Elts[0].(*ast.SelectorExpr); ok {
			if pkg, ok := sel.X.(*ast.Ident); ok {
				out[strings.TrimPrefix(fd.Name.Name, "Mount")] = pkg.Name + "." + sel.Sel.Name
			}
		}
	}
	return out
}

// userServices are the services of set whose proto declares the user audience.
func (p *cgPlan) userServices(set map[string]bool) []string {
	var out []string
	for _, s := range sortedKeys(set) {
		if p.audienceOf(s) == "" {
			out = append(out, s)
		}
	}
	return out
}

// planAudiences names each service the legacy server served beside the user
// services although its proto declares another audience: the `server` root
// does not serve it.
func (p *cgPlan) planAudiences() {
	if p.server == nil {
		return
	}
	for _, s := range sortedKeys(p.server.mounts) {
		if a := p.audienceOf(s); a != "" {
			p.notes = append(p.notes, fmt.Sprintf("`%s server` served %s, whose proto declares audience %q; the `server` root does not, because its API listener serves the user audience only. A root whose listener serves %sRoutes, behind a chain that authenticates %s, has to (`forge skill load architecture`)", p.bin, s, a, naming.ToPascalCase(a), a))
		}
	}
}

var rootDirectiveLine = regexp.MustCompile(`^(//\s*forge:root\s+[A-Za-z][\w-]*)((?:\s+\S+)*)\s*$`)

// planAdopted takes out of the owned code what only a project beside a legacy
// composition has: a root's adopt option, and the name RouteOptions, which
// routes_gen.go declares as MountOptions once the legacy mount surface is gone.
func (p *cgPlan) planAdopted() {
	appPath := p.module + "/internal/app"
	ownType, _ := p.findType("RouteOptions")
	rels := map[string]bool{}
	for rel := range p.files {
		rels[rel] = true
	}
	for rel := range p.writes {
		rels[rel] = true
	}
	for _, rel := range sortedKeys(rels) {
		src, written := p.writes[rel]
		if !written {
			if p.gone[rel] {
				continue
			}
			src = p.files[rel].src
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, rel, src, parser.ParseComments)
		if err != nil {
			continue
		}
		off := func(pos token.Pos) int { return fset.Position(pos).Offset }
		inApp := path.Dir(rel) == "internal/app"
		var edits []splice
		if inApp && !strings.HasSuffix(rel, "_test.go") {
			for _, cg := range file.Comments {
				for _, c := range cg.List {
					m := rootDirectiveLine.FindStringSubmatch(c.Text)
					if m == nil {
						continue
					}
					opts := strings.Fields(m[2])
					if kept := slices.DeleteFunc(slices.Clone(opts), func(o string) bool { return o == "adopt" }); len(kept) != len(opts) {
						edits = append(edits, splice{off(c.Pos()), off(c.End()), strings.Join(append([]string{m[1]}, kept...), " ")})
					}
				}
			}
		}
		if ownType == nil {
			alias := ""
			for name, ipath := range importNames(file) {
				if ipath == appPath {
					alias = name
				}
			}
			selected := map[*ast.Ident]bool{}
			ast.Inspect(file, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.SelectorExpr:
					selected[x.Sel] = true
					if alias != "" && isIdent(x.X, alias) && x.Sel.Name == "RouteOptions" {
						edits = append(edits, splice{off(x.Sel.Pos()), off(x.Sel.End()), "MountOptions"})
					}
				case *ast.Ident:
					if inApp && x.Name == "RouteOptions" && !selected[x] {
						edits = append(edits, splice{off(x.Pos()), off(x.End()), "MountOptions"})
					}
				}
				return true
			})
		}
		if len(edits) == 0 {
			continue
		}
		out, err := format.Source(applySplices(src, edits))
		if err != nil {
			p.blocked = append(p.blocked, fmt.Sprintf("%s: it does not format once `adopt` and RouteOptions are taken out: %v", rel, err))
			continue
		}
		p.writes[rel] = out
	}
}

// planOwnRunRoot rewrites serve.go for a tree that already declares runRoot,
// the policy its adopted roots run through: that one is the author's, so
// serve.go keeps what is not the legacy Serve instead of being re-scaffolded
// with a second runRoot. It reports whether the tree has one.
func (p *cgPlan) planOwnRunRoot(serve *cgFile, retiring map[string]bool) bool {
	own, _ := p.funcIn(p.tree, "runRoot")
	if own == nil {
		return false
	}
	// The project's serverkit.Config projection stays while kept code calls it.
	projection := false
	for rel, f := range p.files {
		if path.Dir(rel) != p.tree {
			continue
		}
		for _, d := range f.ast.Decls {
			if f == serve && retiring[declName(d)] {
				continue
			}
			projection = projection || namesLegacy(d, map[string]bool{"serverkitConfig": true})
		}
	}
	var edits []splice
	off := func(pos token.Pos) int { return serve.fset.Position(pos).Offset }
	for _, d := range serve.ast.Decls {
		if !retiring[declName(d)] || declName(d) == "serverkitConfig" && projection {
			continue
		}
		start := d.Pos()
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Doc != nil {
			start = fd.Doc.Pos()
		}
		if gd, ok := d.(*ast.GenDecl); ok && gd.Doc != nil {
			start = gd.Doc.Pos()
		}
		edits = append(edits, splice{off(start), off(d.End()), ""})
	}
	header := "// The process policy of every root is runRoot (" + path.Base(own.rel) + "), which roots_gen.go hands\n// the root a command names.\n"
	edits = append(edits, splice{0, off(serve.ast.Package), header})
	out, err := processImports(serve.rel, applySplices(serve.src, edits))
	if err != nil {
		p.block(serve, token.NoPos, "serve.go does not format once Serve is taken out (%v): keep in it only what runRoot (%s) uses, by hand", err, own.rel)
		return true
	}
	p.writes[serve.rel] = out
	p.ownRunRoot = true
	p.notes = append(p.notes, fmt.Sprintf("%s: your runRoot is kept, and every root now runs through it. Serve loaded and validated the whole config, applied migrations and set up telemetry; check that runRoot does what each process needs (`forge skill load architecture`, \"Roots and commands\")", own.rel))
	return true
}

// moveMixedCompose makes graph_compose.go the compose.go of a project that has
// no NewComponents to translate.
func (p *cgPlan) moveMixedCompose() {
	const compose = "internal/app/compose.go"
	rel := "internal/app/" + codegen.MixedComposeFile
	f := p.files[rel]
	switch {
	case f == nil:
	case p.files[compose] != nil:
		p.block(f, token.NoPos, "%s has no NewComponents to convert: move its declarations into another file, so graph_compose.go can become compose.go", compose)
	default:
		p.writes[compose] = f.src
		p.remove(rel, false)
	}
}

// mixedMethods are graph_compose.go's declarations, for compose.go: the
// constructor methods of the roots adopted beside the legacy composition, and
// whatever the author added. A node both files construct is one node from now
// on: nodes loses it when the two agree, and the conversion is blocked when
// they do not.
func (p *cgPlan) mixedMethods(legacy *cgFile, nodes []*cgNode) (kept []*cgNode, mixed *cgFile, decls []string) {
	rel := "internal/app/" + codegen.MixedComposeFile
	mixed = p.files[rel]
	if mixed == nil {
		return nodes, nil, nil
	}
	p.blockSideEffects(mixed)
	same := map[*cgNode]bool{}
	for _, d := range mixed.ast.Decls {
		if isImports(d) || blankVar(d) {
			continue
		}
		if namesLegacy(d, legacyAppNames) {
			p.block(mixed, d.Pos(), "%s names the legacy composition (Infra / Components): rewrite it over the graph's nodes before converting", declName(d))
			continue
		}
		if fd, ok := d.(*ast.FuncDecl); ok && recvType(fd) == "Graph" {
			for _, n := range nodes {
				if fd.Name.Name != "new"+n.field {
					continue
				}
				if why := differs(n, mixed, fd); why != "" {
					p.block(mixed, fd.Pos(), "new%s and NewComponents (%s:%d) construct %s differently (%s), and a converted project has one %s: make the two agree — or, if two processes need two, make one a type of its own — before converting", n.field, legacy.rel, legacy.fset.Position(n.pos).Line, n.field, why, n.field)
				}
				same[n] = true
			}
		}
		decls = append(decls, exprString0(mixed, d))
	}
	for _, n := range nodes {
		if !same[n] {
			kept = append(kept, n)
		}
	}
	p.remove(rel, false)
	return kept, mixed, decls
}

// differs says how the graph method fd constructs n otherwise than
// NewComponents does, "" when it does not. A key either side holds only a
// placeholder for (`nil, // optional — no provider`) is unset, not a value.
func differs(n *cgNode, f *cgFile, fd *ast.FuncDecl) string {
	var lit *ast.CompositeLit
	var ctor ast.Expr
	ast.Inspect(fd.Body, func(x ast.Node) bool {
		if c, ok := x.(*ast.CallExpr); ok && len(c.Args) == 1 && lit == nil {
			if cl, ok := c.Args[0].(*ast.CompositeLit); ok {
				lit, ctor = cl, c.Fun
			}
		}
		return lit == nil
	})
	if lit == nil || exprString(f, ctor) != n.alias+"."+n.ctor {
		return "the method does not call " + n.alias + "." + n.ctor + " with a Deps literal"
	}
	if why := returnsOtherwise(n, f, fd, lit); why != "" {
		return why
	}
	have := map[string]string{}
	for _, el := range lit.Elts {
		kv, ok := el.(*ast.KeyValueExpr)
		if !ok {
			return "an unkeyed Deps value"
		}
		if v := exprString(f, kv.Value); !codegen.LegacyComposePlaceholder(v, trailingComment(f, kv)) {
			have[exprString(f, kv.Key)] = v
		}
	}
	for _, k := range n.keys {
		v := strings.Join(strings.Fields(n.values[k]), " ")
		if have[k] == "" {
			return fmt.Sprintf("NewComponents sets %s: %s", k, v)
		}
		if have[k] != v {
			return fmt.Sprintf("%s: %s, against %s in NewComponents", k, have[k], v)
		}
		delete(have, k)
	}
	for _, k := range slices.Sorted(maps.Keys(have)) {
		if !n.unset[k] {
			return fmt.Sprintf("only the method sets %s", k)
		}
	}
	return ""
}

// returnsOtherwise says how the graph method fd, whose Deps literal is lit,
// returns anything but the construction NewComponents stores for n, "" when it
// returns just that. Only the bodies that do are accepted, token by token: a
// decorator, a guard or a result of the method's own decides something
// NewComponents did not. What generate writes is one of them, the nil it
// returns for an absent //forge:optional-component package included.
func returnsOtherwise(n *cgNode, f *cgFile, fd *ast.FuncDecl, lit *ast.CompositeLit) string {
	off := func(pos token.Pos) int { return f.fset.Position(pos).Offset }
	// The literal's values are compared by differs.
	body := string(f.src[off(fd.Body.Pos()):off(lit.Lbrace)+1]) + string(f.src[off(lit.Rbrace):off(fd.Body.End())])
	want := n.constructor(n.alias + ".Deps{}")
	if isForm(body, "{"+want.Body()+"}") {
		return ""
	}
	// The same construction spelled out, as NewComponents does it.
	want.Optional = false
	forms := []string{"{" + want.Body() + "}"}
	if as, ok := fd.Body.List[0].(*ast.AssignStmt); ok && n.fallible {
		if local, ok := as.Lhs[0].(*ast.Ident); ok {
			result := local.Name
			if n.wrap != "" {
				result = n.wrap + "(" + result + ")"
			}
			for _, err := range []string{"err", "fmt.Errorf(" + anyString + ", err)"} {
				forms = append(forms, "{ "+local.Name+", err := "+want.Call+"; if err != nil { return nil, "+err+" }; return "+result+", nil }")
			}
		}
	}
	if isForm(body, forms...) {
		if n.optional && n.wrap != "" {
			return "it wraps the nil of an absent " + n.alias + ", which is //forge:optional-component: if you never edited new" + n.field + ", delete it and run `forge generate`, which writes it again returning that nil; otherwise return nil there yourself"
		}
		return ""
	}
	wrap := ""
	if ret, ok := fd.Body.List[len(fd.Body.List)-1].(*ast.ReturnStmt); ok && len(ret.Results) > 0 {
		_, wrap = unwrap(f, ret.Results[0])
	}
	switch {
	case wrap == n.wrap:
		return "the method has statements of its own, or returns something else"
	case wrap == "":
		return "only NewComponents wraps it in " + n.wrap
	case n.wrap == "":
		return "only the method wraps it in " + wrap
	}
	return "the method wraps it in " + wrap + ", NewComponents in " + n.wrap
}

// rootsNext says which roots the converted project has.
func (p *cgPlan) rootsNext() string {
	if len(p.rootNames)+len(p.declared) == 0 {
		return "the one root is `server`, the generated default: every service, worker and operator, as `" + p.bin + " server` ran. Split a process by declaring a `//forge:root <name>` struct in internal/app (`forge skill load architecture`, \"Roots and commands\")"
	}
	var parts []string
	if len(p.rootNames) > 0 {
		parts = append(parts, "internal/app/roots.go declares `"+strings.Join(p.rootNames, "`, `")+"`: each holds what the command of that name handed Serve")
	}
	if len(p.declared) > 0 {
		parts = append(parts, "the roots you declared (`"+strings.Join(p.declared, "`, `")+"`) are as they were")
	}
	return strings.Join(parts, "; ") + ". forge generates no default `server` root once a project declares one, so a new service, worker or operator runs only on the roots you add it to"
}
