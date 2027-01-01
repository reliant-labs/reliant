package cli

// generate_validate_screen.go — the validate step compiles what the build
// cache already holds, and type-checks the project's packages it does not.
//
// The compile check asks whether the tree compiles. `go list -export -deps
// ./...` answers by compiling every package the build cache does not hold
// yet, and writes each one there: archive and object code, not only the
// export data the check reads. On a tree that matches one built before,
// that is nothing. On the tree an agent's branch has — an export of
// internal/db changed, say — it is that package and every package of the
// project importing it, once per distinct tree: measured on reliant, 555 MiB
// of build cache for one generate after one exported function was added to
// internal/db (157 packages import it), more than half of everything that
// generate wrote. On a shared build host running hundreds of worktrees,
// forge generate was the largest writer of the Go build cache (21.9 GiB/h),
// and those entries are read again only if something compiles that exact
// tree.
//
// So the check is split by what the cache holds, which `go list` reports
// without compiling (Stale):
//
//   - Every package the cache holds, and every dependency outside the
//     project (the standard library, required modules: entries every tree
//     shares), is compiled as before, with the same flags. A held package's
//     compile is a cache hit, writing nothing.
//   - Every other package of the main module (or a go.work module) is
//     type-checked in process with go/types — the compiler's own front end
//     shares its checker — in dependency order, each importing its
//     dependencies' export data: go list's for the compiled ones, the bytes
//     gcexportdata wrote for the checked ones. It writes nothing on disk.
//
// The screen only ever PASSES a tree. Anything it does not vouch for — a
// load error, a type error, a compiled package that failed — returns nil,
// and the caller compiles the whole tree as before, so every failure is
// still the compiler's report, with the shapes the attribution and the
// failure report read (generate_validate_scope.go). A failing run therefore
// writes what it wrote before; a passing one writes only what the cache
// already shared.
//
// The compiler checks a few things the type checker does not, so a package
// using them is compiled instead (screenable): cgo, assembly and other
// non-Go sources; a function declared without a body; a //go: directive
// other than go:build, go:generate and a go:embed in the one shape whose
// rules are checked here (embedDirectivesOK).

import (
	"bytes"
	"go/ast"
	"go/token"
	"go/types"
	goversion "go/version"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"golang.org/x/tools/go/gcexportdata"
)

// screenFields are the go list fields screenTree reads beside its caller's.
const screenFields = "Export,Stale,Standard,Module,Imports,ImportMap,SFiles,CFiles,CXXFiles,MFiles,FFiles,SwigFiles,SwigCXXFiles"

// maxListArgBytes bounds the import paths one go list invocation names:
// Windows caps a whole command line at 32767 characters.
const maxListArgBytes = 24 << 10

// screenTree lists every package under projectDir with fields, compiling
// only what the build cache holds and the dependencies outside the project,
// and type-checking the rest. It returns the packages as listCompiled over
// ./... would — the checked ones carrying exportData where the compiled ones
// carry Export — or nil when it cannot pass the tree: the caller then
// compiles it. err is go list failing to run at all.
func screenTree(projectDir, fields string, flags, env []string) ([]*listedPackage, error) {
	graph, err := listPackages(projectDir, false, joinListFields(fields, screenFields), flags, env, "./...")
	if err != nil {
		return nil, err
	}
	absDir, err := filepath.Abs(projectDir)
	if err != nil {
		return nil, nil
	}
	byPath := make(map[string]*listedPackage, len(graph))
	check := map[string]bool{}
	for _, p := range graph {
		if p.Error != nil || len(p.DepsErrors) > 0 {
			return nil, nil // a load error: the compiler's report says it
		}
		byPath[p.ImportPath] = p
		if screenable(p) {
			check[p.ImportPath] = true
		}
	}
	// A compiled package needs its dependencies' export data from the
	// compiler: none of them is type-checked instead. Deps is transitive, so
	// one pass closes the set.
	for _, p := range graph {
		if !check[p.ImportPath] {
			for _, dep := range p.Deps {
				delete(check, dep)
			}
		}
	}

	patterns := []string{"./..."}
	if len(check) > 0 {
		patterns = compileRoots(graph, byPath, check)
	}
	compiled := map[string]bool{}
	for _, chunk := range chunkListArgs(patterns, maxListArgBytes) {
		listed, err := listCompiled(projectDir, joinListFields(fields, "Export"), flags, env, chunk...)
		if err != nil {
			return nil, nil
		}
		for _, c := range listed {
			if c.Error != nil || len(c.DepsErrors) > 0 {
				return nil, nil
			}
			if g := byPath[c.ImportPath]; g != nil && !check[c.ImportPath] {
				g.Export = c.Export
				compiled[c.ImportPath] = true
			}
		}
	}
	// Every package is compiled or checked: one neither is a hole in the
	// verdict, so the whole tree is compiled instead.
	for _, p := range graph {
		if !check[p.ImportPath] && !compiled[p.ImportPath] {
			return nil, nil
		}
	}
	if len(check) == 0 {
		return graph, nil
	}

	sizes, err := goSizes(projectDir, env)
	if err != nil {
		return nil, nil
	}
	if !typeCheckScreened(absDir, byPath, check, newExportIndex(graph), sizes) {
		return nil, nil
	}
	return graph, nil
}

// screenable reports whether p may be type-checked instead of compiled: a
// package of the project the build cache does not hold, all of whose
// sources the type checker reads and whose every compiler-only rule is
// checked here.
func screenable(p *listedPackage) bool {
	if p.Standard || p.Module == nil || !p.Module.Main || !p.Stale || p.Name == "" || p.testBuild() ||
		len(p.GoFiles) == 0 || len(p.CgoFiles) > 0 || len(p.SFiles) > 0 || len(p.CFiles) > 0 ||
		len(p.CXXFiles) > 0 || len(p.MFiles) > 0 || len(p.FFiles) > 0 ||
		len(p.SwigFiles) > 0 || len(p.SwigCXXFiles) > 0 {
		return false
	}
	fset := token.NewFileSet()
	for _, f := range parseFiles(fset, p.Dir, p.GoFiles) {
		if f.err != nil {
			return true // a syntax error fails the check, and the compiler then reports it
		}
		if !compilerRulesChecked(p.Dir, f.file) {
			return false
		}
	}
	return true
}

// compilerRulesChecked reports whether every rule the compiler enforces
// beyond the type checker's is one the screen checks for f: a function
// declared without a body is resolved by the compiler (assembly, a
// //go:linkname pull), and a //go: directive is placed and validated by it,
// so either is the compiler's to judge — but go:build and go:generate,
// which it ignores, and a go:embed in the shape embedDirectivesOK checks.
func compilerRulesChecked(dir string, f *ast.File) bool {
	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Body == nil {
			return false
		}
	}
	embeds := 0
	for _, g := range f.Comments {
		for _, c := range g.List {
			if !strings.HasPrefix(c.Text, "//go:") {
				continue
			}
			switch {
			case strings.HasPrefix(c.Text, "//go:build"), strings.HasPrefix(c.Text, "//go:generate"):
			case strings.HasPrefix(c.Text, "//go:embed"):
				embeds++
			default:
				return false
			}
		}
	}
	return embeds == 0 || embedDirectivesOK(dir, f, embeds)
}

// embedDirectivesOK reports whether f's n //go:embed directives are all in
// the one shape the compiler accepts and the screen can check without it:
// in a file importing "embed", each directive in the doc comment of a
// package-level var declaring one name of a stated type with no value, and
// — the type being checked after the type check (embedTypesOK) — a pattern
// naming one regular file unless that type is embed.FS.
func embedDirectivesOK(dir string, f *ast.File, n int) bool {
	if !slices.ContainsFunc(f.Imports, func(s *ast.ImportSpec) bool { return s.Path != nil && s.Path.Value == `"embed"` }) {
		return false
	}
	found := 0
	for _, d := range f.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Doc == nil {
			continue
		}
		var patterns []string
		for _, c := range g.Doc.List {
			if rest, ok := strings.CutPrefix(c.Text, "//go:embed"); ok {
				found++
				patterns = append(patterns, strings.Fields(rest)...)
			}
		}
		if len(patterns) == 0 {
			continue
		}
		if g.Tok != token.VAR || len(g.Specs) != 1 {
			return false
		}
		spec := g.Specs[0].(*ast.ValueSpec)
		if len(spec.Names) != 1 || spec.Type == nil || len(spec.Values) > 0 {
			return false
		}
		if isEmbedFSType(spec.Type) {
			continue // cmd/go resolved the patterns when it loaded the package
		}
		// string or []byte take exactly one file.
		if len(patterns) != 1 || strings.ContainsAny(patterns[0], "*?[\"`") {
			return false
		}
		if info, err := os.Stat(filepath.Join(dir, filepath.FromSlash(patterns[0]))); err != nil || !info.Mode().IsRegular() {
			return false
		}
	}
	return found == n // a directive anywhere else is misplaced
}

// isEmbedFSType reports whether expr is spelled embed.FS.
func isEmbedFSType(expr ast.Expr) bool {
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	x, ok := sel.X.(*ast.Ident)
	return ok && x.Name == "embed" && sel.Sel.Name == "FS"
}

// embedTypesOK reports whether every package-level var of pkg that f
// embeds into has a type the compiler embeds: string, []byte, or embed.FS.
func embedTypesOK(f *ast.File, info *types.Info) bool {
	for _, d := range f.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Doc == nil || g.Tok != token.VAR {
			continue
		}
		if !slices.ContainsFunc(g.Doc.List, func(c *ast.Comment) bool { return strings.HasPrefix(c.Text, "//go:embed") }) {
			continue
		}
		obj := info.Defs[g.Specs[0].(*ast.ValueSpec).Names[0]]
		if obj == nil {
			return false
		}
		switch t := obj.Type().(type) {
		case *types.Basic:
			if t.Kind() != types.String {
				return false
			}
		case *types.Slice:
			if b, ok := t.Elem().(*types.Basic); !ok || b.Kind() != types.Byte {
				return false
			}
		case *types.Named:
			if o := t.Obj(); o.Pkg() == nil || o.Pkg().Path() != "embed" || o.Name() != "FS" {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// compileRoots is what to name to go list so that every package not in
// check is compiled: the project's own, and the outside packages the
// checked ones import, less any a named package already depends on.
func compileRoots(graph []*listedPackage, byPath map[string]*listedPackage, check map[string]bool) []string {
	roots := map[string]bool{}
	for _, p := range graph {
		switch {
		case check[p.ImportPath]:
			for _, imp := range p.Imports {
				if imp = p.resolveImport(imp); !check[imp] && imp != "C" {
					roots[imp] = true
				}
			}
		case p.Module != nil && p.Module.Main:
			roots[p.ImportPath] = true
		}
	}
	covered := map[string]bool{}
	for r := range roots {
		if p := byPath[r]; p != nil {
			for _, dep := range p.Deps {
				covered[dep] = true
			}
		}
	}
	var out []string
	for r := range roots {
		if !covered[r] {
			out = append(out, r)
		}
	}
	sort.Strings(out)
	return out
}

// chunkListArgs splits args into runs of at most limit bytes (one byte per
// separator), each holding at least one.
func chunkListArgs(args []string, limit int) [][]string {
	var (
		out  [][]string
		cur  []string
		size int
	)
	for _, a := range args {
		if len(cur) > 0 && size+len(a)+1 > limit {
			out = append(out, cur)
			cur, size = nil, 0
		}
		cur = append(cur, a)
		size += len(a) + 1
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}

// joinListFields is a go list -json field list holding both lists' names
// once, in order.
func joinListFields(a, b string) string {
	var out []string
	for _, f := range strings.Split(a+","+b, ",") {
		if f != "" && !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	return strings.Join(out, ",")
}

// typeCheckScreened type-checks the packages in check in dependency order,
// at most GOMAXPROCS at once, recording each one's export data in exports
// and on the package for the checks that follow (the test type check). It
// stops at the first package with a diagnostic and reports false.
func typeCheckScreened(absDir string, byPath map[string]*listedPackage, check map[string]bool, exports *exportIndex, sizes types.Sizes) bool {
	done := make(map[string]chan struct{}, len(check))
	for path := range check {
		done[path] = make(chan struct{})
	}
	var (
		failed atomic.Bool
		wg     sync.WaitGroup
		sem    = make(chan struct{}, runtime.GOMAXPROCS(0))
	)
	for path := range check {
		p := byPath[path]
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer close(done[path])
			for _, dep := range p.Deps {
				if ch, ok := done[dep]; ok {
					<-ch
				}
			}
			if failed.Load() {
				return
			}
			sem <- struct{}{}
			defer func() { <-sem }()
			data, ok := screenPackage(absDir, p, exports, sizes)
			if !ok {
				failed.Store(true)
				return
			}
			p.exportData = data
			exports.setData(path, data)
		}()
	}
	wg.Wait()
	return !failed.Load()
}

// screenPackage type-checks p as the compiler would compile it and returns
// its export data, or false when anything is reported.
func screenPackage(absDir string, p *listedPackage, exports *exportIndex, sizes types.Sizes) ([]byte, bool) {
	fset := token.NewFileSet()
	files := parseFiles(fset, p.Dir, p.GoFiles)
	goVersion := ""
	if p.Module != nil && p.Module.GoVersion != "" {
		goVersion = goversion.Lang("go" + p.Module.GoVersion)
	}
	imp := &exportImporter{fset: fset, exports: exports, owner: p, imports: map[string]*types.Package{}, loaded: map[string]bool{}}
	info := &types.Info{Defs: map[*ast.Ident]types.Object{}}
	pkg, diags, err := typeCheckFilesInto(absDir, fset, p.ImportPath, goVersion, sizes, imp, files, info)
	if err != nil || len(diags) > 0 || pkg == nil {
		return nil, false
	}
	for _, f := range files {
		if !embedTypesOK(f.file, info) {
			return nil, false
		}
	}
	var buf bytes.Buffer
	if err := gcexportdata.Write(&buf, fset, pkg); err != nil {
		return nil, false
	}
	return buf.Bytes(), true
}
