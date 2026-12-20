package codegen

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/tools/go/packages"

	"github.com/reliant-labs/forge/internal/checksums"
)

// Type fixtures in memory so the recursive and cross-package regressions also
// run under -short, without loading the project's dependency graph.
type probesFixtureImporter map[string]*types.Package

func (i probesFixtureImporter) Import(path string) (*types.Package, error) { return i[path], nil }

func probesFixturePackage(t *testing.T, path, src string, imports probesFixtureImporter) *packages.Package {
	t.Helper()
	fs := token.NewFileSet()
	file, err := parser.ParseFile(fs, "fixture.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Defs: map[*ast.Ident]types.Object{}, Uses: map[*ast.Ident]types.Object{}, Selections: map[*ast.SelectorExpr]*types.Selection{}}
	cfg := types.Config{Importer: imports}
	pkg, err := cfg.Check(path, fs, []*ast.File{file}, info)
	if err != nil {
		t.Fatal(err)
	}
	return &packages.Package{PkgPath: path, Types: pkg, TypesInfo: info, Syntax: []*ast.File{file}}
}

func probesFixtureImports(t *testing.T) probesFixtureImporter {
	p := probesFixturePackage(t, "github.com/reliant-labs/forge/pkg/serverkit", `package serverkit
 type Probes struct{ Drainer int }
 func (*Probes) Front() int { return 0 }
`, nil)
	return probesFixtureImporter{p.PkgPath: p.Types}
}

// Helpers that hand the surface to each other are traced to a fixed point:
// each is judged by what the cycle as a whole does, whichever is traced first
// — served when one takes Front, read (the root keeps its listener) when
// none does, never unknown for the cycle alone.
func TestProbesTraceCycle(t *testing.T) {
	p := probesFixturePackage(t, "example/app", `package app
 import "github.com/reliant-labs/forge/pkg/serverkit"
 func A(p *serverkit.Probes) { B(p); _ = p.Front() }
 func B(p *serverkit.Probes) { if p != nil { A(p) } }
 func C(p *serverkit.Probes) { D(p); _ = p.Drainer }
 func D(p *serverkit.Probes) { if p != nil { C(p) } }
`, probesFixtureImports(t))
	for _, order := range [][]string{{"A", "B", "C", "D"}, {"B", "A", "D", "C"}} {
		tracer := newProbesTracer(&graphUniverse{app: p, byPath: map[string]*packages.Package{p.PkgPath: p}})
		for _, name := range order {
			want := probesServed
			if name == "C" || name == "D" {
				want = probesRead
			}
			if got := tracer.trace(probeSink{pkg: p.PkgPath, fn: name, isFuncArg: true}, 0); got != want {
				t.Errorf("order %v: %s = %v, want %v", order, name, got, want)
			}
		}
	}
}

func TestProbesTraceSharedDeps(t *testing.T) {
	for _, localRead := range []string{"", "func Read(d Deps) int { return d.Probes.Drainer }"} {
		imports := probesFixtureImports(t)
		shared := probesFixturePackage(t, "example/shared", `package shared
 import "github.com/reliant-labs/forge/pkg/serverkit"
 type Deps struct{ Probes *serverkit.Probes }
 `+localRead, imports)
		imports[shared.PkgPath] = shared.Types
		listener := probesFixturePackage(t, "example/listener", `package listener
 import "example/shared"
 func New(d shared.Deps) int { return d.Probes.Front() }
`, imports)
		imports[listener.PkgPath] = listener.Types
		app := probesFixturePackage(t, "example/app", `package app
 import (
 "example/shared"
 "example/listener"
 "github.com/reliant-labs/forge/pkg/serverkit"
 )
 func New(p *serverkit.Probes) int { return listener.New(shared.Deps{Probes: p}) }
`, imports)
		tracer := newProbesTracer(&graphUniverse{app: app, byPath: map[string]*packages.Package{app.PkgPath: app, shared.PkgPath: shared, listener.PkgPath: listener}})
		if got := tracer.trace(probeSink{pkg: app.PkgPath, fn: "New", isFuncArg: true}, 0); got == probesRead {
			t.Errorf("shared Deps with local use %q classified read-only", localRead)
		}
		compose, err := parser.ParseFile(token.NewFileSet(), "compose.go", `package app
 func (g *Graph) newListener() int { return listener.New(shared.Deps{Probes: g.Probes}) }
`, 0)
		if err != nil {
			t.Fatal(err)
		}
		inspectWithParents(compose, func(n ast.Node, parents []ast.Node) {
			if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "Probes" {
				if got := tracer.composeHandoff("Listener", sel, parents, map[string]string{"shared": shared.PkgPath, "listener": listener.PkgPath}); got == probesRead {
					t.Error("cross-package literal in compose classified read-only")
				}
			}
		})
	}
}

// Both reconciled compose syntax and typed hand-offs must reject aggregates
// whose destination erases their type, including private helpers' results.
func TestProbesTraceOpaqueAggregate(t *testing.T) {
	for _, tc := range []struct {
		name, body, arg, assertion string
		want                       probesUse
	}{
		{"interface parameter", `func Start(d any, serve func(any) int) int { return serve(d) }`, `shared.Deps{Probes: p}`, `v.(shared.Deps)`, probesUnknown},
		{"pointer interface parameter", `func Start(d any, serve func(any) int) int { return serve(d) }`, `&shared.Deps{Probes: p}`, `v.(*shared.Deps)`, probesUnknown},
		{"variadic interface parameter", `func Start(n int, ds ...any) int { return ds[1].(func(any) int)(ds[0]) }`, `0, shared.Deps{Probes: p}`, `v.(shared.Deps)`, probesUnknown},
		{"interface result", `func box(d Deps) any { return d }
func Start(d Deps, serve func(any) int) int { return serve(box(d)) }`, `shared.Deps{Probes: p}`, `v.(shared.Deps)`, probesUnknown},
		{"pointer interface result", `func box(d *Deps) any { return d }
func Start(d *Deps, serve func(any) int) int { return serve(box(d)) }`, `&shared.Deps{Probes: p}`, `v.(*shared.Deps)`, probesUnknown},
		{"second interface result", `func box(d Deps) (int, any) { return 0, (d) }
func Start(d Deps, serve func(any) int) int { _, v := box(d); return serve(v) }`, `shared.Deps{Probes: p}`, `v.(shared.Deps)`, probesUnknown},
		{"concrete result", `func box(d Deps) Deps { return d }
func Start(d Deps, serve func(any) int) int { return box(d).Probes.Drainer }`, `shared.Deps{Probes: p}`, `v.(shared.Deps)`, probesRead},
		{"pointer concrete result", `func box(d *Deps) *Deps { return d }
func Start(d *Deps, serve func(any) int) int { return box(d).Probes.Drainer }`, `&shared.Deps{Probes: p}`, `v.(*shared.Deps)`, probesRead},
	} {
		t.Run(tc.name, func(t *testing.T) {
			imports := probesFixtureImports(t)
			shared := probesFixturePackage(t, "example/shared", `package shared
import "github.com/reliant-labs/forge/pkg/serverkit"
type Deps struct{ Probes *serverkit.Probes }
`+tc.body, imports)
			imports[shared.PkgPath] = shared.Types
			listener := probesFixturePackage(t, "example/listener", `package listener
import "example/shared"
func Serve(v any) int { return `+tc.assertion+`.Probes.Front() }
`, imports)
			imports[listener.PkgPath] = listener.Types
			app := probesFixturePackage(t, "example/app", `package app
import (
"example/shared"
"example/listener"
"github.com/reliant-labs/forge/pkg/serverkit"
)
func New(p *serverkit.Probes) int { return shared.Start(`+tc.arg+`, listener.Serve) }
`, imports)
			tracer := newProbesTracer(&graphUniverse{app: app, byPath: map[string]*packages.Package{app.PkgPath: app, shared.PkgPath: shared, listener.PkgPath: listener}})
			if got := tracer.trace(probeSink{pkg: app.PkgPath, fn: "New", isFuncArg: true}, 0); got != tc.want {
				t.Errorf("typed hand-off = %v, want %v", got, tc.want)
			}
			compose, err := parser.ParseFile(token.NewFileSet(), "compose.go", `package app
func (g *Graph) newListener() int { return shared.Start(`+strings.ReplaceAll(tc.arg, "Probes: p", "Probes: g.Probes")+`, listener.Serve) }
`, 0)
			if err != nil {
				t.Fatal(err)
			}
			inspectWithParents(compose, func(n ast.Node, parents []ast.Node) {
				if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "Probes" {
					if got := tracer.composeHandoff("Listener", sel, parents, map[string]string{"shared": shared.PkgPath, "listener": listener.PkgPath}); got != tc.want {
						t.Errorf("compose hand-off = %v, want %v", got, tc.want)
					}
				}
			})
		})
	}
}

// A node handed g.Probes serves them only when the code it hands them to
// takes the probe routes (Front). One that only reads the surface — its
// Drainer and ready checks, here through a helper package — leaves its root
// a probe listener of its own; forge used to drop it (bug 3d1fe61f: reliant's
// daemon-gateway root lost the port its kubelet probes).
func TestGenerateGraph_ProbesHandedOnServeOnlyWhereFrontIsTaken(t *testing.T) {
	if testing.Short() {
		t.Skip("normal graph assembly loads Go packages; runs in task test")
	}
	dir := t.TempDir()
	writeGraphTestModule(t, dir)
	write := func(name, src string) {
		t.Helper()
		writeFixtureFile(t, dir, name, src)
	}
	write("pkg/config/config.go", "package config\ntype Config struct{}\n")
	// The process's readiness, read off the probe surface's parts.
	write("internal/publichealth/publichealth.go", `package publichealth

import (
	"context"

	"github.com/reliant-labs/forge/pkg/serverkit"
)

type Check func(context.Context) error

func ReadinessCheck(p *serverkit.Probes) Check {
	return func(context.Context) error {
		if p == nil || p.Drainer == nil {
			return nil
		}
		_ = p.ReadyChecks()
		return nil
	}
}
`)
	write("internal/app/providers.go", `package app

import (
	"context"

	"github.com/reliant-labs/forge/pkg/serverkit"

	"example.com/test/internal/publichealth"
)

// Gateway reads the probes (its readiness) without serving them.
type Gateway struct{ ready publichealth.Check }
type GatewayDeps struct{ Readiness publichealth.Check }

func NewGateway(d GatewayDeps) (*Gateway, error) { return &Gateway{ready: d.Readiness}, nil }
func (*Gateway) Run(context.Context) error      { return nil }

// Relay is handed the whole surface and reads only its drainer.
type Relay struct{ d *serverkit.Drainer }
type RelayDeps struct{ Probes *serverkit.Probes }

func NewRelay(d RelayDeps) (*Relay, error) {
	if d.Probes == nil {
		return &Relay{}, nil
	}
	return &Relay{d: d.Probes.Drainer}, nil
}
func (*Relay) Run(context.Context) error { return nil }

// APIListener serves the probes: it takes their routes.
type APIListener struct{ *serverkit.Listener }
type APIListenerDeps struct{ Probes *serverkit.Probes }

func NewAPIListener(d APIListenerDeps) (*APIListener, error) {
	l, err := serverkit.NewListener(serverkit.ListenerDeps{Front: d.Probes.Front()})
	return &APIListener{l}, err
}

// Opaque keeps the surface where forge cannot follow it.
type Opaque struct{ p *serverkit.Probes }
type OpaqueDeps struct{ Probes *serverkit.Probes }

func NewOpaque(d OpaqueDeps) (*Opaque, error) {
	o := &Opaque{}
	o.p = d.Probes
	return o, nil
}
func (*Opaque) Run(context.Context) error { return nil }
`)
	compose := `package app

import (
	"github.com/reliant-labs/forge/pkg/serverkit"

	"example.com/test/internal/publichealth"
)

func (g *Graph) newGateway() (*Gateway, error) {
	return NewGateway(GatewayDeps{Readiness: publichealth.ReadinessCheck(g.Probes)})
}

func (g *Graph) newRelay() (*Relay, error) { return NewRelay(RelayDeps{Probes: g.Probes}) }

func (g *Graph) newAPIListener() (*APIListener, error) {
	return NewAPIListener(APIListenerDeps{Probes: g.Probes})
}

func (g *Graph) newSideListener() (*SideListener, error) {
	l, err := serverkit.NewProbeListener(serverkit.ProbeListenerDeps{Probes: g.Probes})
	return &SideListener{l}, err
}

func (g *Graph) newOpaque() (*Opaque, error) { return NewOpaque(OpaqueDeps{Probes: g.Probes}) }
`
	write("internal/app/compose.go", compose)
	write("internal/app/roots.go", `package app

import "github.com/reliant-labs/forge/pkg/serverkit"

type SideListener struct{ *serverkit.Listener }
type SideListenerDeps struct{}

func NewSideListener(SideListenerDeps) (*SideListener, error) { return nil, nil }

//forge:root gateway
type GatewayRoot struct{ Gateway *Gateway }

//forge:root relay
type RelayRoot struct{ Relay *Relay }

//forge:root api
type APIRoot struct{ API *APIListener }

//forge:root side
type SideRoot struct{ Side *SideListener }

//forge:root opaque
type OpaqueRoot struct{ Opaque *Opaque }
`)
	// The graph is typed only when the module loads as it stands: complete
	// its requirements from the module cache (generate scrubs -mod=mod), and
	// fail here, naming go's error, if it still does not type.
	tidyGraphTestModule(t, dir)
	requireTypedGraph(t, dir)
	var warn strings.Builder
	in := GraphGenInput{GenContext: GenContext{ProjectDir: dir, ModulePath: "example.com/test", Checksums: &checksums.FileChecksums{Disowned: map[string]checksums.DisownedEntry{"internal/app/compose.go": {Reason: "owned composition"}}}}, Warnings: &warn}
	if err := GenerateGraph(in); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "internal/app/graph_gen.go"))
	if err != nil {
		t.Fatal(err)
	}
	graph := string(b)
	for root, wantListener := range map[string]bool{
		"GatewayRoot": true,  // reads the probes through a helper package
		"RelayRoot":   true,  // handed them, reads one field
		"APIRoot":     false, // its listener takes Front
		"SideRoot":    false, // serverkit.NewProbeListener takes Front
		"OpaqueRoot":  false, // forge cannot tell: assumed served, and said so
	} {
		run := funcBody(t, graph, "func (g *Graph) Run"+root+"(")
		if got := strings.Contains(run, "g.probeListener()"); got != wantListener {
			t.Errorf("Run%s starts a probe listener = %v, want %v:\n%s", root, got, wantListener, run)
		}
		plan := funcBody(t, graph, "func Plan"+root+"(")
		if got := strings.Contains(plan, `"probe_listener"`); got != wantListener {
			t.Errorf("Plan%s lists the probe listener = %v, want %v:\n%s", root, got, wantListener, plan)
		}
	}
	w := warn.String()
	if !strings.Contains(w, "newOpaque hands g.Probes to OpaqueDeps.Probes") || !strings.Contains(w, "root opaque gets no probe listener") || !strings.Contains(w, "g.Probes.Drainer") {
		t.Errorf("want a warning naming newOpaque, the root it costs a probe listener, and the fix; got:\n%s", w)
	}
	for _, quiet := range []string{"newGateway", "newRelay", "newAPIListener", "newSideListener"} {
		if strings.Contains(w, quiet) {
			t.Errorf("warning names %s, whose use of g.Probes forge followed:\n%s", quiet, w)
		}
	}
}

// A Deps struct declared in one package and read in another, or a value of
// one that leaves its package, is beyond the declaring package's field
// selections: taken as served, and named, never as read (a second listener on
// the address the consumer serves). Helpers handing the surface to each other
// are judged alike whichever is traced first.
func TestGenerateGraph_ProbesFollowedOnlyWhereForgeSeesEveryUse(t *testing.T) {
	if testing.Short() {
		t.Skip("normal graph assembly loads Go packages; runs in task test")
	}
	dir := t.TempDir()
	writeGraphTestModule(t, dir)
	writeFixtureFile(t, dir, "pkg/config/config.go", "package config\ntype Config struct{}\n")
	writeFixtureFile(t, dir, "internal/shared/shared.go", `package shared

import "github.com/reliant-labs/forge/pkg/serverkit"

// Deps only declares the surface; its consumer is another package.
type Deps struct{ Probes *serverkit.Probes }

// LeakDeps is read here and handed on whole to a func value.
type LeakDeps struct{ Probes *serverkit.Probes }

func Start(d LeakDeps, serve func(LeakDeps) error) error {
	_ = d.Probes.Drainer
	return serve(d)
}

// ReadDeps never leaves this package, which only reads it.
type ReadDeps struct{ Probes *serverkit.Probes }

func Ready(d ReadDeps) error {
	if d.Probes == nil {
		return nil
	}
	_ = d.Probes.Drainer
	return nil
}
`)
	writeFixtureFile(t, dir, "internal/listener/listener.go", `package listener

import (
	"github.com/reliant-labs/forge/pkg/serverkit"

	"example.com/test/internal/shared"
)

func New(d shared.Deps) (*serverkit.Listener, error) {
	return serverkit.NewListener(serverkit.ListenerDeps{Front: d.Probes.Front()})
}

func ServeLeak(d shared.LeakDeps) error {
	_ = d.Probes.Front()
	return nil
}
`)
	writeFixtureFile(t, dir, "internal/cyc/cyc.go", `package cyc

import "github.com/reliant-labs/forge/pkg/serverkit"

// A takes the routes; B reaches them only through A, which calls B back.
func A(p *serverkit.Probes, n int) error {
	if n > 0 {
		return B(p, n-1)
	}
	_ = p.Front()
	return nil
}

func B(p *serverkit.Probes, n int) error {
	if n > 0 {
		return A(p, n-1)
	}
	return nil
}
`)
	writeFixtureFile(t, dir, "internal/app/providers.go", `package app

import "context"

type Cross struct{ err error }
type Leak struct{ err error }
type ReadOnly struct{ err error }
type CycA struct{ err error }
type CycB struct{ err error }

// Each node's provider; compose.go builds it its own way.
type CrossDeps struct{}
type LeakDeps struct{}
type ReadOnlyDeps struct{}
type CycADeps struct{}
type CycBDeps struct{}

func NewCross(CrossDeps) (*Cross, error)       { return &Cross{}, nil }
func NewLeak(LeakDeps) (*Leak, error)          { return &Leak{}, nil }
func NewReadOnly(ReadOnlyDeps) (*ReadOnly, error) { return &ReadOnly{}, nil }
func NewCycA(CycADeps) (*CycA, error)          { return &CycA{}, nil }
func NewCycB(CycBDeps) (*CycB, error)          { return &CycB{}, nil }

func (*Cross) Run(context.Context) error    { return nil }
func (*Leak) Run(context.Context) error     { return nil }
func (*ReadOnly) Run(context.Context) error { return nil }
func (*CycA) Run(context.Context) error     { return nil }
func (*CycB) Run(context.Context) error     { return nil }

//forge:root cross
type CrossRoot struct{ Cross *Cross }

//forge:root leak
type LeakRoot struct{ Leak *Leak }

//forge:root readonly
type ReadOnlyRoot struct{ ReadOnly *ReadOnly }

//forge:root cyca
type CycARoot struct{ CycA *CycA }

//forge:root cycb
type CycBRoot struct{ CycB *CycB }
`)
	writeFixtureFile(t, dir, "internal/app/compose.go", `package app

import (
	"example.com/test/internal/cyc"
	"example.com/test/internal/listener"
	"example.com/test/internal/shared"
)

func (g *Graph) newCross() (*Cross, error) {
	_, err := listener.New(shared.Deps{Probes: g.Probes})
	return &Cross{err: err}, nil
}

func (g *Graph) newLeak() (*Leak, error) {
	return &Leak{err: shared.Start(shared.LeakDeps{Probes: g.Probes}, listener.ServeLeak)}, nil
}

func (g *Graph) newReadOnly() (*ReadOnly, error) {
	return &ReadOnly{err: shared.Ready(shared.ReadDeps{Probes: g.Probes})}, nil
}

func (g *Graph) newCycA() (*CycA, error) { return &CycA{err: cyc.A(g.Probes, 1)}, nil }

func (g *Graph) newCycB() (*CycB, error) { return &CycB{err: cyc.B(g.Probes, 1)}, nil }
`)
	tidyGraphTestModule(t, dir)
	requireTypedGraph(t, dir)

	// Either helper traced first, by a fresh tracer: both reach Front.
	for _, order := range [][]string{{"A", "B"}, {"B", "A"}} {
		tr := newProbesTracer(loadGraphUniverse(dir, nil))
		for _, fn := range order {
			if got := tr.trace(probeSink{pkg: "example.com/test/internal/cyc", fn: fn, arg: 0, isFuncArg: true}, 0); got != probesServed {
				t.Errorf("traced %v: cyc.%s = %v, want served", order, fn, got)
			}
		}
	}

	var warn strings.Builder
	in := GraphGenInput{GenContext: GenContext{ProjectDir: dir, ModulePath: "example.com/test", Checksums: &checksums.FileChecksums{Disowned: map[string]checksums.DisownedEntry{"internal/app/compose.go": {Reason: "owned composition"}}}}, Warnings: &warn}
	if err := GenerateGraph(in); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "internal/app/graph_gen.go"))
	if err != nil {
		t.Fatal(err)
	}
	graph := string(b)
	for root, wantListener := range map[string]bool{
		"CrossRoot":    false, // shared.Deps is served in package listener: unknown
		"LeakRoot":     false, // shared.LeakDeps leaves shared: unknown
		"ReadOnlyRoot": true,  // shared.ReadDeps stays in shared, which only reads it
		"CycARoot":     false, // A takes Front
		"CycBRoot":     false, // B reaches A's Front
	} {
		if got := strings.Contains(funcBody(t, graph, "func (g *Graph) Run"+root+"("), "g.probeListener()"); got != wantListener {
			t.Errorf("Run%s starts a probe listener = %v, want %v", root, got, wantListener)
		}
	}
	w := warn.String()
	for _, named := range []string{"newCross hands g.Probes to shared.Deps.Probes", "newLeak hands g.Probes to shared.LeakDeps.Probes"} {
		if !strings.Contains(w, named) {
			t.Errorf("want a warning %q; got:\n%s", named, w)
		}
	}
	for _, quiet := range []string{"newReadOnly", "newCycA", "newCycB"} {
		if strings.Contains(w, quiet) {
			t.Errorf("warning names %s, whose use of g.Probes forge followed:\n%s", quiet, w)
		}
	}
}

// funcBody is the source of the func declared at header, through its closing
// brace.
func funcBody(t *testing.T, src, header string) string {
	t.Helper()
	i := strings.Index(src, header)
	if i < 0 {
		t.Fatalf("no %q in:\n%s", header, src)
	}
	end := strings.Index(src[i:], "\n}\n")
	if end < 0 {
		t.Fatalf("%q has no closing brace", header)
	}
	return src[i : i+end+3]
}
