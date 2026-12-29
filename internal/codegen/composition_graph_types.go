// File: internal/codegen/composition_graph_types.go
//
// The go/types half of the composition graph: what each node's value IS. One
// packages.Load over internal/app and every component package (a single type
// universe — go/types identity is pointer identity) gives
//
//   - the type each node produces, so a Deps field resolves to the node whose
//     value is assignable to it (identity is the Go type, never a name);
//   - each Deps field's declared type;
//   - the lifecycle methods each node's value has — Run, Drain, Close, Ready
//     with the lifecyclekit signature, or a serverkit.Worker's Start/Stop —
//     which the generated accessor binds in a lifecyclekit.Node literal. The
//     detection is here, at generate time; nothing switches on a type at run
//     time.
//
// Every lookup degrades instead of failing: a project mid-edit loads with
// type errors, and a field or node whose type did not check is simply not
// matched by type (resolution falls back to the string-keyed paths).
//
// The exceptions leave a graph that is not a degraded version of the
// project's but a wrong one, and assembleGraph refuses them: a module
// download that failed in transport (fetchErr) and a dependency whose export
// data go list named but that could not be read back (exportErr), both
// about the machine the load ran on (see loadGraphPackages); and go list
// failing outright (loadErr), which leaves no package typed at all — most
// often a go.mod or go.sum behind the tree, which forge's go commands never
// repair themselves (goexec.Env scrubs -mod=mod). A named package that loaded
// but could not import a module outside the project (untypedImports) is
// degraded, not wrong, and generate says so.

package codegen

import (
	"fmt"
	"go/types"
	"maps"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/tools/go/packages"

	"github.com/reliant-labs/forge/internal/goexec"
)

// graphUniverse is the loaded type universe for one generate.
type graphUniverse struct {
	app      *packages.Package
	lookup   func(dir string) *packages.Package
	compDir  func(c BuildComponent) string
	produced map[string]types.Type // node Name → produced type
	deps     map[string]map[string]types.Type

	// dir is the project's absolute directory and byPath the loaded
	// packages by import path; loaded caches the packages loaded on demand
	// beyond them (pkgByPath), nil for one that failed to load.
	dir    string
	byPath map[string]*packages.Package
	loaded map[string]*packages.Package

	// fetchErr is a module download that still failed in transport after
	// every attempt: the universe is missing packages because the network
	// failed, not because the tree is mid-edit. assembleGraph refuses it.
	fetchErr error
	// exportErr is a dependency whose export data could not be read on
	// every attempt: the universe is missing its types because the build
	// cache lost or garbled a file, not because the tree is mid-edit.
	// assembleGraph refuses it.
	exportErr error
	// loadErr is go list failing outright: no package loaded at all, most
	// often because go.mod or go.sum is behind the tree ("updates to go.mod
	// needed"). go/packages reports that as zero packages and no error in
	// export mode, so without it the graph was assembled from names alone,
	// silently. assembleGraph refuses it.
	loadErr *graphLoadError
	// untypedImports are, per named package, the modules outside the
	// project it could not import: it loaded, but every type it reads off
	// them is invalid. GenerateGraph warns, naming them.
	untypedImports []string
}

// graphLoadError is go list's own failure to load the graph's packages,
// with the fix it calls for.
type graphLoadError struct {
	// Patterns are the packages the load named.
	Patterns []string
	// GoErr is go's own report, verbatim.
	GoErr string
}

func (e *graphLoadError) Error() string {
	return fmt.Sprintf("go list %s failed: %s", strings.Join(e.Patterns, " "), e.GoErr)
}

// Fix is the step that clears the failure. forge's go commands never edit
// go.mod or go.sum (goexec.Env scrubs GOFLAGS=-mod=mod), so a module file
// behind the tree is the user's to bring up to date.
func (e *graphLoadError) Fix() string {
	if moduleFilesBehind(e.GoErr) {
		return "run `go mod tidy` in the project (forge's own go commands never rewrite go.mod or go.sum, even under GOFLAGS=-mod=mod), then `forge generate` again"
	}
	return "run `go list " + strings.Join(e.Patterns, " ") + "` in the project to see go's error on its own, fix it, then `forge generate` again"
}

// moduleFilesBehind reports a go error that `go mod tidy` clears: go.mod or
// go.sum not recording what the tree imports.
func moduleFilesBehind(goErr string) bool {
	for _, s := range []string{"go mod tidy", "go.sum", "no required module provides package", "go mod download", "go get "} {
		if strings.Contains(goErr, s) {
			return true
		}
	}
	return false
}

// graphLoadAttempts bounds the loads loadGraphPackages makes while a module
// download keeps failing in transport or export data keeps failing to read, and graphLoadBackoff is the wait
// before the second (doubling after). Variables so a test can shrink them.
var (
	graphLoadAttempts = 3
	graphLoadBackoff  = 2 * time.Second
)

// loadGraphPackages is packages.Load, retried while a module download fails
// in transport.
//
// On a cold module cache — a new machine, a clean HOME, the very first
// `forge project new` — this load is the first thing in the pipeline that
// needs the project's dependencies, so go list downloads them here. cmd/go
// does not retry a failed fetch, and a single "TLS handshake timeout" left
// the packages that import that module untyped. The graph did not degrade
// gracefully from that: no node was typed, so the server root held no
// listener and no database, graph_gen.go served nothing, and config_gen.k's
// ROOTS refused the scaffold's own `config_secrets = ["DATABASE_URL"]`
// ("which root \"server\" does not reach (it reaches [])"). A second
// generate found the modules cached and was right — output that depended on
// the network at the moment of the first run, not on the tree.
//
// Each attempt keeps what earlier ones downloaded, so a flaky network
// converges. The last attempt's transport failure is returned; the caller
// must not project a graph from it.
//
// Export data fails the same way. go/packages types every package this load
// does not name from the export data `go list -export` reports, a file in
// the build cache it opens afterwards. A file gone by then (a cache trim, or
// another process's `go clean -cache`, on a machine many builds share) or
// unreadable leaves that package empty, and internal/app's every use of it
// untyped: on reliant, four providers lost their type in
// gen/forge_service_catalog.json and the webhook relay lost the Run its
// graph_gen.go accessor supervised, so the worker would have stopped
// relaying. A second generate was a no-op. The next go list rebuilds a
// missing entry, so the load is retried, and the last attempt's failure is
// returned for the caller to refuse.
func loadGraphPackages(cfg *packages.Config, patterns ...string) ([]*packages.Package, graphLoadFailure, error) {
	wait := graphLoadBackoff
	for attempt := 1; ; attempt++ {
		pkgs, err := packages.Load(cfg, patterns...)
		failed := graphLoadFailure{fetch: moduleFetchError(pkgs), export: exportDataError(pkgs)}
		if failed.none() || attempt >= graphLoadAttempts {
			return pkgs, failed, err
		}
		time.Sleep(wait)
		wait *= 2
	}
}

// graphLoadFailure is what made a load's universe wrong rather than
// degraded: a module download that failed in transport, or export data that
// could not be read.
type graphLoadFailure struct{ fetch, export error }

func (f graphLoadFailure) none() bool { return f.fetch == nil && f.export == nil }

// transportFailure matches cmd/go's report of a module fetch that failed
// below HTTP — `<mod>@<v>: Get "<url>": <net error>` (net/http's url.Error) —
// or that a proxy answered 5xx. A 404/410 (no such module or version) is a
// fact about the tree, not the network, and is not matched.
var transportFailure = regexp.MustCompile(`Get "[^"]+": |reading https?://\S+: 5\d\d `)

// moduleFetchError is the first go list error, anywhere in pkgs' import
// closure, that is a module download failing in transport; nil when none is.
func moduleFetchError(pkgs []*packages.Package) error {
	var found error
	packages.Visit(pkgs, nil, func(p *packages.Package) {
		if found != nil {
			return
		}
		for _, e := range p.Errors {
			if e.Kind == packages.ListError && transportFailure.MatchString(e.Msg) {
				found = fmt.Errorf("%s", e.Msg)
				return
			}
		}
	})
	return found
}

// exportDataError is the first package in pkgs' import closure that the
// load typed from export data it could not read; nil when none was. Only a
// package the load did not name is typed from export data (it has no
// syntax), and go/packages reports that read failing as an UnknownError at
// no position on it. A dependency that does not compile is not one: go list
// reports no export data for it, and go/packages types it from source
// instead, with its errors (a tree mid-edit, which the graph tolerates).
func exportDataError(pkgs []*packages.Package) error {
	named := map[*packages.Package]bool{}
	for _, p := range pkgs {
		named[p] = true
	}
	var found error
	packages.Visit(pkgs, nil, func(p *packages.Package) {
		if found != nil || named[p] {
			return
		}
		for _, e := range p.Errors {
			if e.Kind == packages.UnknownError && e.Pos == "-" && len(p.Syntax) == 0 {
				found = fmt.Errorf("%s: %s", p.PkgPath, e.Msg)
				return
			}
		}
	})
	return found
}

// goListFailure is why a load that returned no packages did: go list run on
// its own over the same patterns, so its stderr — which go/packages drops in
// export mode — names the cause. loadErr is the load's own error, if any.
func goListFailure(dir string, patterns []string, loadErr error) *graphLoadError {
	cmd := exec.Command("go", append([]string{"list", "-e", "-f", "{{.ImportPath}}"}, patterns...)...)
	cmd.Dir, cmd.Env = dir, goexec.Env()
	var stderr strings.Builder
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	goErr := strings.TrimSpace(stderr.String())
	switch {
	case goErr != "":
	case loadErr != nil:
		goErr = loadErr.Error()
	case runErr != nil:
		goErr = runErr.Error()
	default:
		goErr = "it returned no packages"
	}
	return &graphLoadError{Patterns: patterns, GoErr: goErr}
}

// couldNotImport is go/types' report of an import the load could not
// supply, e.g. `could not import example.org/x (invalid package name: "")`.
var couldNotImport = regexp.MustCompile(`could not import (\S+)`)

// foreignImportFailures are the imports from outside module that p's type
// check could not supply: a module go.mod does not require or go.sum does
// not record, which leaves every type p reads off it invalid. An import of
// the project's own packages failing is a tree mid-edit (a component just
// removed), which the graph tolerates, and is not one.
func foreignImportFailures(p *packages.Package, module string) []string {
	seen := map[string]bool{}
	for _, e := range p.Errors {
		m := couldNotImport.FindStringSubmatch(e.Msg)
		if m == nil {
			continue
		}
		if imp := m[1]; module == "" || (imp != module && !strings.HasPrefix(imp, module+"/")) {
			seen[imp] = true
		}
	}
	return slices.Sorted(maps.Keys(seen))
}

// loadGraphUniverse loads internal/app plus every component package. It
// returns an empty universe (every lookup misses) when the load fails, with
// loadErr saying why.
func loadGraphUniverse(projectDir string, comps []BuildComponent) *graphUniverse {
	u := &graphUniverse{
		lookup:   func(string) *packages.Package { return nil },
		compDir:  func(BuildComponent) string { return "" },
		produced: map[string]types.Type{},
		deps:     map[string]map[string]types.Type{},
	}
	absProject, err := filepath.Abs(projectDir)
	if err != nil {
		return u
	}
	patterns := []string{"./" + path.Join("internal", "app")}
	for _, c := range comps {
		patterns = append(patterns, "./"+path.Join(filepath.ToSlash(c.compRoleRoot), filepath.ToSlash(c.compImportLeaf)))
	}
	// No NeedDeps: the graph reads syntax and types of the packages it names,
	// and go/types reads their dependencies from export data. With NeedDeps,
	// go/packages type-checked the whole transitive closure from source — on
	// reliant 24.7s of a 115s generate, against 6.1s without it, with
	// byte-identical output. The fetch-retry below still sees every module
	// download: go list -export -deps runs the same downloads.
	cfg := &packages.Config{
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedTypes |
			packages.NeedImports | packages.NeedSyntax | packages.NeedTypesInfo,
		Dir: absProject,
		Env: goexec.Env(),
	}
	pkgs, failed, err := loadGraphPackages(cfg, patterns...)
	u.fetchErr, u.exportErr = failed.fetch, failed.export
	if err != nil || len(pkgs) == 0 {
		u.loadErr = goListFailure(absProject, patterns, err)
		return u
	}
	module, _ := GetModulePath(absProject)
	byDir := map[string]*packages.Package{}
	u.dir, u.byPath = absProject, map[string]*packages.Package{}
	for _, p := range pkgs {
		if p.Types != nil {
			byDir[filepath.Clean(packageDir(p))] = p
			u.byPath[p.PkgPath] = p
		}
		if missing := foreignImportFailures(p, module); len(missing) > 0 {
			u.untypedImports = append(u.untypedImports, fmt.Sprintf("%s could not import %s", p.PkgPath, strings.Join(missing, ", ")))
		}
	}
	u.lookup = func(dir string) *packages.Package {
		if p, ok := byDir[filepath.Clean(dir)]; ok {
			return p
		}
		for d, p := range byDir {
			if sameDir(d, dir) {
				return p
			}
		}
		return nil
	}
	u.compDir = func(c BuildComponent) string {
		return filepath.Join(absProject, filepath.FromSlash(c.compRoleRoot), filepath.FromSlash(c.compImportLeaf))
	}
	u.app = u.lookup(filepath.Join(absProject, "internal", "app"))
	return u
}

// pkgByPath is the package at an import path with its syntax and types:
// one the universe holds, or else one loaded now (and kept) from the
// project's module, which resolves it as the build would. nil when it does
// not load or type.
func (u *graphUniverse) pkgByPath(path string) *packages.Package {
	if p := u.byPath[path]; p != nil {
		return p
	}
	if p, done := u.loaded[path]; done {
		return p
	}
	if u.loaded == nil {
		u.loaded = map[string]*packages.Package{}
	}
	u.loaded[path] = nil
	if u.dir == "" {
		return nil
	}
	cfg := &packages.Config{
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedTypes |
			packages.NeedImports | packages.NeedSyntax | packages.NeedTypesInfo,
		Dir: u.dir,
		Env: goexec.Env(),
	}
	pkgs, err := packages.Load(cfg, path)
	if err != nil || len(pkgs) != 1 || pkgs[0].Types == nil || pkgs[0].TypesInfo == nil {
		return nil
	}
	u.loaded[path] = pkgs[0]
	return pkgs[0]
}

// typeNodes fills the produced type, Deps field types and lifecycle of every
// component and provider node it can see.
func (u *graphUniverse) typeNodes(nodes []*graphNode) {
	for _, n := range nodes {
		switch n.Kind {
		case nodeComponent:
			p := u.lookup(u.compDir(*n.Comp))
			if p == nil {
				continue
			}
			if t := constructedType(p.Types, n.Comp.compConstructor); t != nil {
				u.produced[n.Name] = t
			}
			if fields, _ := collectValidStructFieldTypes(p, "Deps"); len(fields) > 0 {
				u.deps[n.Name] = fields
			}
		case nodeProvider:
			if u.app == nil {
				continue
			}
			if t := constructedType(u.app.Types, "New"+n.Name); t != nil {
				u.produced[n.Name] = t
			}
			if fields, _ := collectValidStructFieldTypes(u.app, n.Name+"Deps"); len(fields) > 0 {
				u.deps[n.Name] = fields
			}
		}
		if t, ok := u.produced[n.Name]; ok {
			n.Lifecycle = lifecycleOf(t)
			n.NilGuard = nilable(t)
		}
	}
}

// rootFieldType is the declared type of a root struct's field, when it checked.
func (u *graphUniverse) rootFieldType(root, field string) types.Type {
	if u.app == nil {
		return nil
	}
	fields, _ := collectValidStructFieldTypes(u.app, root)
	return fields[field]
}

// lifecycleOf reads the lifecycle methods off t's method set: Run, Drain,
// Close and Ready shaped func(context.Context) error, and — for a value that
// implements serverkit.Worker (Name() string, Start and Stop) — RunContext or
// Start as its Run (even when it also has a Run method) and Stop as its
// Close, which is what the worker contract already promises: Start blocks
// until its context ends, Stop runs after.
func lifecycleOf(t types.Type) lifecycle {
	ms := types.NewMethodSet(t)
	has := func(name string) bool {
		sel := ms.Lookup(nil, name)
		if sel == nil {
			// Unexported-package lookups need the method's package; the four
			// names are exported, so a nil-package lookup is exact.
			return false
		}
		sig, ok := sel.Type().(*types.Signature)
		return ok && isCtxErrSignature(sig)
	}
	var l lifecycle
	worker := hasNameString(ms) && has("Start") && has("Stop")
	// A worker's Start (or RunContext) is its lifetime, and it wins over a
	// Run of the same shape: a --kind cron worker's Run(ctx) error is ONE
	// tick, which cronkit calls from inside Start. Supervising Run instead
	// fired one tick at boot and never scheduled another.
	switch {
	case worker && has("RunContext"):
		l.Run = "RunContext"
	case worker:
		l.Run = "Start"
	case has("Run"):
		l.Run = "Run"
	}
	if has("Drain") {
		l.Drain = "Drain"
	}
	switch {
	case has("Close"):
		l.Close = "Close"
	case worker:
		l.Close = "Stop"
	}
	if has("Ready") {
		l.Ready = "Ready"
	}
	return l
}

// isCtxErrSignature reports func(context.Context) error, ignoring the
// receiver.
func isCtxErrSignature(sig *types.Signature) bool {
	if sig.Params().Len() != 1 || sig.Results().Len() != 1 || sig.Variadic() {
		return false
	}
	return types.TypeString(sig.Params().At(0).Type(), nil) == "context.Context" &&
		types.TypeString(sig.Results().At(0).Type(), nil) == "error"
}

func hasNameString(ms *types.MethodSet) bool {
	sel := ms.Lookup(nil, "Name")
	if sel == nil {
		return false
	}
	sig, ok := sel.Type().(*types.Signature)
	return ok && sig.Params().Len() == 0 && sig.Results().Len() == 1 &&
		types.TypeString(sig.Results().At(0).Type(), nil) == "string"
}

// nilable reports whether a value of t can be nil and is compared with nil
// in Go source: a pointer or an interface.
func nilable(t types.Type) bool {
	switch t.Underlying().(type) {
	case *types.Pointer, *types.Interface:
		return true
	}
	return false
}

// producersOf returns the nodes (other than self) whose value is assignable
// to want — the identical ones alone when any is identical. An empty
// interface proves nothing and matches no producer.
func (u *graphUniverse) producersOf(want types.Type, self string, nodes []*graphNode) []*graphNode {
	if want == nil || want == types.Typ[types.Invalid] {
		return nil
	}
	if iface, ok := want.Underlying().(*types.Interface); ok && iface.Empty() {
		return nil
	}
	var identical, assignable []*graphNode
	for _, n := range nodes {
		if n.Name == self {
			continue
		}
		t, ok := u.produced[n.Name]
		if !ok {
			continue
		}
		switch {
		case types.Identical(t, want):
			identical = append(identical, n)
		case types.AssignableTo(t, want) && len(n.RootOnly) == 0:
			// A //forge:root-only node fills only a field of its very
			// type: an interface it happens to satisfy is no request
			// for that root's variant, and could hand it to a node
			// another root reaches.
			assignable = append(assignable, n)
		}
	}
	if len(identical) > 0 {
		return identical
	}
	return assignable
}
