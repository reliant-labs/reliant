package codegen

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/tools/imports"

	"github.com/reliant-labs/forge/internal/checksums"
)

const legacyProviders = "package app\n\ntype Infra struct{}\n\nfunc OpenInfra() (*Infra, error) { return &Infra{}, nil }\n"

// forge#2285: a legacy project is mixed only when a root is marked adopt —
// an explicit, per-root opt-in. A root without it stays inert beside the
// legacy composition, as it was.
func TestProjectComposition_AdoptIsThePerRootOptIn(t *testing.T) {
	dir := t.TempDir()
	if ProjectComposition(dir) != CompositionGraph || !GraphComposition(dir) {
		t.Fatal("no internal/app is graph mode")
	}
	writeAppFile(t, dir, "providers.go", legacyProviders)
	writeAppFile(t, dir, "roots.go", "package app\n\n//forge:root tick\ntype TickRoot struct{ Clock *Clock }\n")
	if ProjectComposition(dir) != CompositionLegacy || GraphComposition(dir) {
		t.Fatal("a root that is not adopted leaves a legacy project legacy")
	}
	writeAppFile(t, dir, "roots.go", "package app\n\n//forge:root tick command=tick adopt\ntype TickRoot struct{ Clock *Clock }\n")
	if ProjectComposition(dir) != CompositionMixed {
		t.Fatal("an adopted root makes a legacy project mixed")
	}
	if GraphComposition(dir) {
		t.Fatal("a mixed project is not in graph mode: everything else keeps the legacy behaviour")
	}
	_, roots, err := discoverAppDecls(dir)
	if err != nil || len(roots) != 1 || !roots[0].Adopt || strings.Join(roots[0].Command, " ") != "tick" {
		t.Fatalf("roots = %+v, %v", roots, err)
	}
	// Beside the legacy composition, graph_compose.go is the adopted roots'
	// compose.go: never read for declarations.
	writeAppFile(t, dir, MixedComposeFile, "package app\n\ntype ShadowDeps struct{}\n\nfunc NewShadow(ShadowDeps) (*int, error) { return nil, nil }\n")
	if providers, _, _ := discoverAppDecls(dir); len(providers) != 0 {
		t.Fatalf("%s was read for providers: %+v", MixedComposeFile, providers)
	}
}

func TestNamesLegacyComposition(t *testing.T) {
	for src, want := range map[string]string{
		"func (g *Graph) newA() (*A, error) { i, _ := OpenInfra(); _ = i; return nil, nil }": "OpenInfra",
		"func NewA(d ADeps) (*A, error) { var c *Components; _ = c; return nil, nil }":       "Components",
		"func NewA(d ADeps) (*A, error) { return &A{Infra: d.Infra.Name}, nil }":             "", // fields named Infra are not the composition
		"func (g *Graph) newA() (*A, error) { return a.New(a.Deps{Logger: g.Log}), nil }":    "",
	} {
		f, err := parser.ParseFile(token.NewFileSet(), "x.go", "package app\n"+src, 0)
		if err != nil {
			t.Fatal(err)
		}
		got := namesLegacyComposition(f.Decls[0].(*ast.FuncDecl))
		if got != want {
			t.Errorf("%s: %q, want %q", src, got, want)
		}
	}
}

// forge#2285 review: the legacy check follows the construction's whole call
// closure inside internal/app — a helper, a package-level alias, a type
// alias, another Graph method — not only the one body.
func TestLegacyReach_FollowsIndirectConstruction(t *testing.T) {
	const legacy = `package app

type Infra struct{}
type Components struct{}
type Graph struct{}

func OpenInfra() (*Infra, error) { return &Infra{}, nil }
func NewComponents(*Infra) (*Components, error) { return &Components{}, nil }
`
	const providers = `package app

type A struct{}
type ADeps struct{}

func openShared() error { _, err := OpenInfra(); return err }
func viaHelper() error { return openShared() }
func NewHelper(ADeps) (*A, error) { return &A{}, viaHelper() }

var mk = NewComponents
func NewAliased(ADeps) (*A, error) { _, err := mk(nil); return &A{}, err }

type C = Components
func NewTypeAlias(ADeps) (*A, error) { var c *C; _ = c; return &A{}, nil }

func ping() error { return pong() }
func pong() error { return ping() }
func NewClean(ADeps) (*A, error) { return &A{}, ping() }

func (g *Graph) buildOnInfra() error { return openShared() }
`
	const draft = `package app

func (g *Graph) newDirect() (*A, error) { return NewHelper(ADeps{}) }
func (g *Graph) newViaMethod() (*A, error) { return &A{}, g.buildOnInfra() }
func (g *Graph) newViaDraft() (*A, error) { return g.newDirect() }
func (g *Graph) newClean() (*A, error) { return NewClean(ADeps{}) }
`
	fset := token.NewFileSet()
	var files []*ast.File
	for name, src := range map[string]string{"legacy.go": legacy, "providers.go": providers} {
		f, err := parser.ParseFile(fset, filepath.Join("internal", "app", name), src, 0)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	info := &types.Info{Defs: map[*ast.Ident]types.Object{}, Uses: map[*ast.Ident]types.Object{}}
	pkg, err := (&types.Config{}).Check("example.com/test/internal/app", fset, files, info)
	if err != nil {
		t.Fatal(err)
	}
	df, err := parser.ParseFile(token.NewFileSet(), MixedComposeFile, draft, 0)
	if err != nil {
		t.Fatal(err)
	}
	r := newLegacyReach(fset, files, pkg, info, graphComposeMethods(df))
	for name, want := range map[string]string{
		"NewHelper":    "viaHelper → openShared → OpenInfra",
		"NewAliased":   "mk → NewComponents",
		"NewTypeAlias": "C → Components",
		"NewClean":     "",
	} {
		if got := r.provider(name); got != want {
			t.Errorf("provider %s: %q, want %q", name, got, want)
		}
	}
	for name, want := range map[string]string{
		"newDirect":    "NewHelper → viaHelper → openShared → OpenInfra",
		"newViaMethod": "g.buildOnInfra → openShared → OpenInfra",
		"newViaDraft":  "g.newDirect → NewHelper → viaHelper → openShared → OpenInfra",
		"newClean":     "",
	} {
		if got := r.method(name); got != want {
			t.Errorf("method %s: %q, want %q", name, got, want)
		}
	}
}

// An adopted root's graph holds exactly what it reaches: the rest of the
// project is the legacy composition's.
func TestOutOfMixedReach_LeavesOutEverythingUnreached(t *testing.T) {
	nodes, r := graphFixture()
	m := &graphModel{nodes: nodes, byName: map[string]*graphNode{}, u: r.u}
	for _, n := range nodes {
		m.byName[n.Name] = n
	}
	root := graphRoot{Name: "store", TypeName: "StoreRoot", Adopt: true, Fields: []graphRootField{{Name: "Store", Type: "*Store"}}}
	unbuilt, err := m.outOfMixedReach([]graphRoot{root}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, out := unbuilt["Alpha"]; !out {
		t.Errorf("Alpha, which the root does not reach, was kept: %v", unbuilt)
	}
	if _, out := unbuilt["Store"]; out {
		t.Errorf("Store, the root's own field, was left out: %v", unbuilt)
	}
	if root.Fields[0].Node != nil {
		t.Error("the draft resolved the declared root's fields in place")
	}
	// A problem on a reached node fails, as it does in graph mode.
	if _, err := m.outOfMixedReach([]graphRoot{root}, "", []graphProblem{{Node: "Store", Field: "Ctx", Type: "context.Context"}}); err == nil {
		t.Error("a reached node's missing provider passed")
	}
}

// End to end: a legacy project with one adopted root gets that root's graph
// beside the legacy composition — its constructor in graph_compose.go, a
// graph of only what it reaches, compiling — and the legacy files stay
// untouched. A root whose closure builds the legacy composition is refused.
func TestGenerateGraph_MixedBuildsOnlyTheAdoptedRoot(t *testing.T) {
	if testing.Short() {
		t.Skip("graph assembly loads Go packages and the test builds the emitted graph; runs in task test")
	}
	for _, mode := range []string{"clean", "reaches-legacy", "reaches-legacy-indirectly"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			write := func(name, src string) {
				t.Helper()
				p := filepath.Join(dir, name)
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			forgeDir, err := filepath.Abs("../..")
			if err != nil {
				t.Fatal(err)
			}
			write("go.mod", fmt.Sprintf("module example.com/test\n\ngo 1.27.3\n\nrequire github.com/reliant-labs/forge v1.7.0\nreplace github.com/reliant-labs/forge => %s\n", filepath.ToSlash(forgeDir)))
			write("pkg/config/config.go", "package config\ntype Config struct{}\n")
			write("internal/workers/ticker/worker.go", `package ticker
import "context"
type Deps struct{}
type Worker struct{}
func New(Deps) *Worker { return &Worker{} }
func (*Worker) Run(context.Context) error { return nil }
`)
			write("internal/workers/other/worker.go", `package other
import "context"
type Deps struct{}
type Worker struct{}
func New(Deps) *Worker { return &Worker{} }
func (*Worker) Run(context.Context) error { return nil }
`)
			legacy := "package app\n\nimport \"example.com/test/internal/workers/ticker\"\n\ntype Infra struct{}\n\ntype Components struct{ Ticker *ticker.Worker }\n\nfunc NewComponents(infra *Infra) (*Components, error) { return &Components{Ticker: ticker.New(ticker.Deps{})}, nil }\n"
			write("internal/app/compose.go", legacy)
			clock := "package app\n\ntype Clock struct{}\ntype ClockDeps struct{}\n\nfunc NewClock(ClockDeps) (*Clock, error) { return &Clock{}, nil }\n"
			if mode == "reaches-legacy" {
				clock = "package app\n\ntype Clock struct{}\ntype ClockDeps struct{}\n\nfunc NewClock(ClockDeps) (*Clock, error) { _, err := NewComponents(&Infra{}); return &Clock{}, err }\n"
			}
			if mode == "reaches-legacy-indirectly" {
				// Through a helper and a package-level alias: no legacy name in NewClock itself.
				clock = "package app\n\ntype Clock struct{}\ntype ClockDeps struct{}\n\nvar build = NewComponents\n\nfunc shared() error { _, err := build(&Infra{}); return err }\n\nfunc NewClock(ClockDeps) (*Clock, error) { return &Clock{}, shared() }\n"
			}
			write("internal/app/clock.go", clock)
			write("internal/app/roots.go", `package app

import "example.com/test/internal/workers/ticker"

// TickRoot runs the ticker on the graph.
//
//forge:root tick command=tick adopt
type TickRoot struct {
	Clock  *Clock
	Ticker *ticker.Worker
}
`)
			if ProjectComposition(dir) != CompositionMixed {
				t.Fatal("fixture is not mixed")
			}
			workers, err := WorkerDataFromSpecs(DiscoverWorkerSpecs(dir), dir)
			if err != nil {
				t.Fatal(err)
			}
			in := GraphGenInput{GenContext: GenContext{ProjectDir: dir, ModulePath: "example.com/test", Checksums: &checksums.FileChecksums{}}, Workers: workers, Warnings: &strings.Builder{}, Mixed: true}
			err = GenerateGraph(in)
			if mode != "clean" {
				if err == nil || !strings.Contains(err.Error(), "root tick reaches Clock") || !strings.Contains(err.Error(), "NewComponents") {
					t.Fatalf("a root that builds the legacy composition must be refused, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			read := func(name string) string {
				t.Helper()
				b, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil {
					t.Fatal(err)
				}
				return string(b)
			}
			if read("internal/app/compose.go") != legacy {
				t.Fatal("the legacy compose.go was rewritten")
			}
			mixed := read("internal/app/" + MixedComposeFile)
			for _, want := range []string{"func (g *Graph) newTicker() (*ticker.Worker, error)", "func (g *Graph) newClock() (*Clock, error)"} {
				if !strings.Contains(mixed, want) {
					t.Errorf("%s lacks %q:\n%s", MixedComposeFile, want, mixed)
				}
			}
			graph := read("internal/app/graph_gen.go")
			if !strings.Contains(graph, "RunTickRoot") {
				t.Errorf("graph_gen.go does not run the adopted root:\n%s", graph)
			}
			if strings.Contains(graph, "other.") || strings.Contains(mixed, "other.") || strings.Contains(graph, "type Server struct") {
				t.Errorf("the graph holds what the adopted root does not reach (or a default root):\n%s\n%s", graph, mixed)
			}
			// Typecheck the whole package: legacy and graph side by side.
			for _, name := range []string{"graph_gen.go", "routes_gen.go"} {
				clean, err := imports.Process(filepath.Join(dir, "internal/app", name), []byte(read("internal/app/"+name)), nil)
				if err != nil {
					t.Fatal(err)
				}
				write("internal/app/"+name, string(clean))
			}
			cmd := exec.Command("go", "build", "-mod=mod", "./internal/app/")
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("build the mixed package: %v\n%s", err, out)
			}
			// A second run converges.
			if err := GenerateGraph(in); err != nil {
				t.Fatal(err)
			}
			if read("internal/app/"+MixedComposeFile) != mixed {
				t.Error("a second generate changed graph_compose.go")
			}
		})
	}
}

// mixedConfigProject is a legacy project whose binary, rbc, binds a config to
// its `tick` command beside AppConfig, with roots as internal/app/roots.go
// ("" writes none). The gen/ messages are stand-ins: enough to compile.
func mixedConfigProject(t *testing.T, roots string) (string, []ConfigMessage) {
	t.Helper()
	forgeDir, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	messages := []ConfigMessage{
		{Name: "AppConfig", Fields: []ConfigField{{Name: "secret", GoName: "Secret", GoType: "string", ProtoType: "string", EnvVar: "SECRET", Required: true}}},
		{Name: "TickConfig", Binary: "rbc", Command: []string{"tick"}, Fields: []ConfigField{{Name: "every", GoName: "Every", GoType: "string", ProtoType: "string", Flag: "every", Required: true}}},
	}
	descriptor, err := json.Marshal(ForgeDescriptor{Configs: messages})
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"go.mod":                       fmt.Sprintf("module example.com/rbc\n\ngo 1.27.3\n\nrequire github.com/reliant-labs/forge v1.7.0\nreplace github.com/reliant-labs/forge => %s\n", filepath.ToSlash(forgeDir)),
		DescriptorDir + "/config.json": string(descriptor),
		"gen/rbc/config/v1/config.pb.go": `package configv1

import "google.golang.org/protobuf/types/known/emptypb"

type AppConfig struct{ emptypb.Empty }

type TickConfig struct {
	emptypb.Empty
	Every string
}
`,
		"internal/app/compose.go": `package app

type Infra struct{}

type Components struct{}

func NewComponents(*Infra) (*Components, error) { return &Components{}, nil }
`,
		"cmd/rbc/cmd/root.go": `package cmd

import "github.com/spf13/cobra"

type Deps struct{ Cmd *cobra.Command }

func newRootCmd(deps Deps) *cobra.Command {
	root := &cobra.Command{Use: "rbc"}
	root.AddCommand(rootCommands(deps)...)
	return root
}
`,
		"cmd/rbc/cmd/serve.go": `package cmd

import (
	"context"

	"github.com/reliant-labs/forge/pkg/lifecyclekit"

	"example.com/rbc/internal/app"
)

func runRoot(ctx context.Context, _ Deps, root rootSpec) error {
	return root.Run(&app.Graph{Ctx: ctx}, ctx, lifecyclekit.Policy{})
}
`,
	}
	if roots != "" {
		files["internal/app/roots.go"] = roots
	}
	return writeAppFiles(t, files), messages
}

func generatedConfig(t *testing.T, dir string, messages []ConfigMessage) string {
	t.Helper()
	if err := GenerateConfigLoader(messages, dir, nil); err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(filepath.Join(dir, "internal/config/config_gen.go"))
	if err != nil {
		t.Fatal(err)
	}
	return string(src)
}

// An adopted root's command loads its config by reach, so the config package
// has the loaders roots_gen.go calls: the two are generated apart, and only
// compiling them together shows one naming what the other lacks.
func TestGenerateConfigLoader_MixedHasTheLoadersAnAdoptedRootCalls(t *testing.T) {
	if testing.Short() {
		t.Skip("graph assembly loads Go packages and the test builds the emitted command tree; runs in task test")
	}
	dir, messages := mixedConfigProject(t, `package app

import (
	"context"

	"example.com/rbc/internal/config"
)

type ClockDeps struct{ Config *config.TickConfig }

type Clock struct{ every string }

func NewClock(d ClockDeps) (*Clock, error) { return &Clock{every: d.Config.Every}, nil }

func (*Clock) Run(context.Context) error { return nil }

// Tick runs the clock on the graph.
//
//forge:root tick command=tick adopt
type Tick struct{ Clock *Clock }
`)
	src := generatedConfig(t, dir, messages)
	for _, want := range []string{"func LoadReach(", "func LoadTickConfigReach("} {
		if !strings.Contains(src, want) {
			t.Errorf("config_gen.go lacks %q", want)
		}
	}
	in := GraphGenInput{GenContext: GenContext{ProjectDir: dir, ModulePath: "example.com/rbc", Checksums: &checksums.FileChecksums{}}, Warnings: &strings.Builder{}, Mixed: true}
	if err := GenerateGraph(in); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"internal/app/graph_gen.go", "internal/app/routes_gen.go", "cmd/rbc/cmd/roots_gen.go"} {
		p := filepath.Join(dir, name)
		clean, err := imports.Process(p, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, clean, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("go", "build", "-mod=mod", "./...")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build the mixed project: %v\n%s", err, out)
	}
}

// Only an adopted root adds the reach loaders: a legacy project's config is
// the same with no roots and with an inert one.
func TestGenerateConfigLoader_LegacyGainsNoReachLoaders(t *testing.T) {
	dir, messages := mixedConfigProject(t, "")
	legacy := generatedConfig(t, dir, messages)
	if strings.Contains(legacy, "Reach(cmd *cobra.Command") {
		t.Error("a legacy project's config gained a reach loader")
	}
	dir, messages = mixedConfigProject(t, "package app\n\n//forge:root tick command=tick\ntype Tick struct{}\n")
	if inert := generatedConfig(t, dir, messages); inert != legacy {
		t.Error("a root without adopt changed the generated config")
	}
}

// routes_gen.go sits beside the legacy mount surface, which declares its own
// Inventory, MountOptions and Mount<Svc> methods. The legacy file is the one
// forge generates, never a copy: what it declares is what must not collide.
func TestGenerateGraph_MixedRoutesCompileBesideTheLegacyMounts(t *testing.T) {
	if testing.Short() {
		t.Skip("graph assembly loads Go packages and the test builds the emitted package; runs in task test")
	}
	forgeDir, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, require, imports, register string }{
		{"connect v1", "connectrpc.com/connect v1.21.1", `"connectrpc.com/connect"`, "Register(*http.ServeMux, ...connect.HandlerOption)"},
		{"connect v2", "connectrpc.com/connect/v2 v2.2.0", `connect "connectrpc.com/connect/v2"`, "RegisterV2(*connect.Server)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeAppFiles(t, map[string]string{
				"go.mod":                    fmt.Sprintf("module example.com/test\n\ngo 1.27.3\n\nrequire (\n\tgithub.com/reliant-labs/forge v1.7.0\n\t%s\n)\n\nreplace github.com/reliant-labs/forge => %s\n", tc.require, filepath.ToSlash(forgeDir)),
				"internal/config/config.go": "package config\n\ntype Config struct{}\n",
				"internal/middleware/mw.go": "package middleware\n\nimport \"github.com/reliant-labs/forge/pkg/authn\"\n\nvar ClaimsFromContext = authn.ClaimsFromContext\n",
				"gen/services/items/v1/itemsv1connect/items.go": "package itemsv1connect\n\nconst ItemsServiceName = \"items.v1.ItemsService\"\n",
				"internal/handlers/items/service.go":            "package items\n\nimport (\n\t\"net/http\"\n\n\t" + tc.imports + "\n)\n\ntype Deps struct{}\n\ntype Service struct{}\n\nfunc New(Deps) (*Service, error) { return &Service{}, nil }\n\nfunc (*Service) " + tc.register + " {}\n\nfunc (*Service) RegisterHTTP(*http.ServeMux, func(http.Handler) http.Handler) {}\n",
				"internal/app/compose.go":                       "package app\n\nimport \"example.com/test/internal/handlers/items\"\n\ntype Infra struct{}\n\ntype Components struct{ Items *items.Service }\n\nfunc NewComponents(*Infra) (*Components, error) { return &Components{}, nil }\n",
				"internal/app/roots.go":                         "package app\n\nimport \"context\"\n\ntype ClockDeps struct{ Routes *UserRoutes }\n\ntype Clock struct{}\n\nfunc NewClock(ClockDeps) (*Clock, error) { return &Clock{}, nil }\n\nfunc (*Clock) Run(context.Context) error { return nil }\n\n// Tick runs the clock on the graph.\n//\n//forge:root tick command=tick adopt\ntype Tick struct{ Clock *Clock }\n",
			})
			gen := GenContext{ProjectDir: dir, ModulePath: "example.com/test", Checksums: &checksums.FileChecksums{}}
			services := []ServiceDef{{Name: "ItemsService", Package: "items.v1", ModulePath: "example.com/test"}}
			if err := GenerateInventory(InventoryGenInput{GenContext: gen, Services: services}); err != nil {
				t.Fatal(err)
			}
			if err := GenerateGraph(GraphGenInput{GenContext: gen, Services: services, Warnings: &strings.Builder{}, Mixed: true}); err != nil {
				t.Fatal(err)
			}
			mixed, err := os.ReadFile(filepath.Join(dir, "internal/app", MixedComposeFile))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(mixed), "RouteOptions{}") {
				t.Errorf("the root does not reach the route set, so its options type is untested:\n%s", mixed)
			}
			for _, name := range []string{"mounts_services_gen.go", "graph_gen.go", "routes_gen.go"} {
				p := filepath.Join(dir, "internal/app", name)
				clean, err := imports.Process(p, nil, nil)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, clean, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command("go", "build", "-mod=mod", "./internal/app/")
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("build the mixed package: %v\n%s", err, out)
			}
		})
	}
}
