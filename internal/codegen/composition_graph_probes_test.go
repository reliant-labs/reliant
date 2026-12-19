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

func TestProbesTraceCycle(t *testing.T) {
	p := probesFixturePackage(t, "example/app", `package app
 import "github.com/reliant-labs/forge/pkg/serverkit"
 func A(p *serverkit.Probes) { B(p); _ = p.Front() }
 func B(p *serverkit.Probes) { if p != nil { A(p) } }
`, probesFixtureImports(t))
	for _, order := range [][]string{{"A", "B"}, {"B", "A"}} {
		tracer := newProbesTracer(&graphUniverse{app: p, byPath: map[string]*packages.Package{p.PkgPath: p}})
		for _, name := range order {
			if got := tracer.trace(probeSink{pkg: p.PkgPath, fn: name, isFuncArg: true}, 0); got == probesRead {
				t.Errorf("order %v: %s classified read-only", order, name)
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
