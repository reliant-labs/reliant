package codegen

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/tools/go/packages"

	"github.com/reliant-labs/forge/internal/goexec"
)

// writeGraphTestModule makes dir a module requiring this forge checkout, with
// forge's go.sum beside it — the shape of a fixture before `go mod tidy`:
// go.mod names forge alone, not the modules forge's packages import.
func writeGraphTestModule(t *testing.T, dir string) {
	t.Helper()
	forgeDir, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	sum, err := os.ReadFile(filepath.Join(forgeDir, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	writeFixtureFile(t, dir, "go.mod", fmt.Sprintf("module example.com/test\n\ngo %s\n\nrequire github.com/reliant-labs/forge v1.7.0\nreplace github.com/reliant-labs/forge => %s\n", pkgGoVersion(t, forgeDir), filepath.ToSlash(forgeDir)))
	writeFixtureFile(t, dir, "go.sum", string(sum))
}

// tidyGraphTestModule completes dir's requirements from the module cache, as
// a project generate has run on stands: forge's own go commands never do it
// (goexec.Env scrubs -mod=mod).
func tidyGraphTestModule(t *testing.T, dir string) {
	t.Helper()
	tidy := exec.Command("go", "mod", "tidy")
	tidy.Dir, tidy.Env = dir, goexec.WithTrimpath(append(os.Environ(), "GOFLAGS=-mod=mod", "GOPROXY=off"))
	if out, err := tidy.CombinedOutput(); err != nil {
		t.Fatalf("go mod tidy: %v\n%s", err, out)
	}
}

// requireTypedGraph fails the test unless the composition graph's type load
// of dir (internal/app plus comps) is complete. A fixture whose assertions
// depend on what a node IS — its lifecycle, what it hands g.Probes to, which
// producer fills a Deps field — calls it first, so a fixture that does not
// type-check fails here, naming go's error, instead of exercising the untyped
// path and passing vacuously.
func requireTypedGraph(t *testing.T, dir string, comps ...BuildComponent) {
	t.Helper()
	u := loadGraphUniverse(dir, comps)
	switch {
	case u.loadErr != nil:
		t.Fatalf("the fixture's packages do not load, so the graph would be untyped: %v\nFix: %s", u.loadErr, u.loadErr.Fix())
	case u.fetchErr != nil:
		t.Fatalf("the fixture's modules did not download: %v", u.fetchErr)
	case u.exportErr != nil:
		t.Fatalf("the fixture's export data did not read: %v", u.exportErr)
	case u.app == nil:
		t.Fatal("the fixture's internal/app did not type-check")
	case len(u.untypedImports) > 0:
		t.Fatalf("the fixture loads with untyped imports: %s", strings.Join(u.untypedImports, "; "))
	}
}

func writeFixtureFile(t *testing.T, dir, name, src string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
}

// writeTypedGraphProject is the smallest graph whose output depends on
// types: one provider, a Pinger whose Run the root supervises only when
// forge can see the method.
func writeTypedGraphProject(t *testing.T, dir string) {
	t.Helper()
	writeFixtureFile(t, dir, "pkg/config/config.go", "package config\ntype Config struct{}\n")
	writeFixtureFile(t, dir, "internal/app/providers.go", `package app

import (
	"context"

	"github.com/reliant-labs/forge/pkg/serverkit"
)

// Pinger reads the probe surface's type off forge, so it types only when
// forge's packages load.
type Pinger struct{ probes *serverkit.Probes }
type PingerDeps struct{}

func NewPinger(PingerDeps) (*Pinger, error) { return &Pinger{}, nil }
func (*Pinger) Run(context.Context) error  { return nil }
`)
	writeFixtureFile(t, dir, "internal/app/compose.go", "package app\n\nfunc (g *Graph) newPinger() (*Pinger, error) { return NewPinger(PingerDeps{}) }\n")
	writeFixtureFile(t, dir, "internal/app/roots.go", "package app\n\n//forge:root ping\ntype PingRoot struct{ Pinger *Pinger }\n")
}

// A module whose go.mod is behind its tree fails go list outright ("updates
// to go.mod needed"), and go/packages, in the export mode the graph loads
// with, reports that as no packages and no error. The graph was then
// assembled from names alone, silently — a root that supervised nothing —
// and a regression test over such a fixture passed vacuously (forge bug
// 505fe467). Generate now refuses, naming go's error and `go mod tidy`; once
// tidied the same project types, and its root supervises the Run it sees.
func TestGenerateGraph_RefusesAModuleThatDoesNotLoad(t *testing.T) {
	if testing.Short() {
		t.Skip("loads Go packages and runs go mod tidy; runs in task test")
	}
	dir := t.TempDir()
	writeGraphTestModule(t, dir)
	writeTypedGraphProject(t, dir)

	u := loadGraphUniverse(dir, nil)
	if u.loadErr == nil {
		t.Fatalf("loadErr = nil for a module behind its tree (app typed: %v)", u.app != nil)
	}
	if !strings.Contains(u.loadErr.GoErr, "go mod tidy") || !strings.Contains(u.loadErr.Fix(), "run `go mod tidy`") {
		t.Errorf("loadErr does not carry go's error and the tidy fix: %v / %s", u.loadErr, u.loadErr.Fix())
	}

	var warn strings.Builder
	in := GraphGenInput{GenContext: GenContext{ProjectDir: dir, ModulePath: "example.com/test"}, Warnings: &warn}
	err := GenerateGraph(in)
	if err == nil {
		t.Fatal("GenerateGraph wrote a graph from a module whose packages do not load")
	}
	for _, want := range []string{"cannot be typed", "./internal/app", "updates to go.mod needed", "run `go mod tidy`", "nothing in internal/app was written"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q:\n%v", want, err)
		}
	}
	if _, statErr := os.Stat(filepath.Join(dir, "internal/app/graph_gen.go")); !os.IsNotExist(statErr) {
		t.Errorf("graph_gen.go was written beside the refusal: %v", statErr)
	}

	tidyGraphTestModule(t, dir)
	requireTypedGraph(t, dir)
	if err := GenerateGraph(in); err != nil {
		t.Fatalf("GenerateGraph on the tidied module: %v", err)
	}
	graph, err := os.ReadFile(filepath.Join(dir, "internal/app/graph_gen.go"))
	if err != nil {
		t.Fatal(err)
	}
	if acc := funcBodyOf(t, string(graph), "func (g *Graph) Pinger("); !strings.Contains(acc, "c.Run") {
		t.Errorf("the tidied graph does not supervise Pinger's Run, so it is still untyped:\n%s", acc)
	}
}

// A named package that loads but cannot import a module from outside the
// project is degraded, not wrong — the nodes built from it fall back to
// names — and generate says so instead of degrading silently.
func TestGenerateGraph_WarnsOnAModuleAPackageCannotImport(t *testing.T) {
	if testing.Short() {
		t.Skip("loads Go packages and runs go mod tidy; runs in task test")
	}
	dir := t.TempDir()
	writeGraphTestModule(t, dir)
	writeTypedGraphProject(t, dir)
	tidyGraphTestModule(t, dir)
	writeFixtureFile(t, dir, "internal/app/absent.go", "package app\n\nimport _ \"example.org/absent/client\"\n")

	var warn strings.Builder
	if err := GenerateGraph(GraphGenInput{GenContext: GenContext{ProjectDir: dir, ModulePath: "example.com/test"}, Warnings: &warn}); err != nil {
		t.Fatalf("GenerateGraph refused a package with one unresolvable import, which the graph tolerates: %v", err)
	}
	if w := warn.String(); !strings.Contains(w, "example.com/test/internal/app could not import example.org/absent/client") || !strings.Contains(w, "go mod tidy") {
		t.Errorf("no warning naming the package, the import and the fix; got:\n%s", w)
	}
}

func TestForeignImportFailures(t *testing.T) {
	p := &packages.Package{PkgPath: "example.com/test/internal/app", Errors: []packages.Error{
		{Kind: packages.TypeError, Msg: `could not import example.org/absent (invalid package name: "")`},
		{Kind: packages.TypeError, Msg: `could not import example.org/absent (invalid package name: "")`},
		// The project's own package, gone mid-edit: tolerated, not news.
		{Kind: packages.TypeError, Msg: `could not import example.com/test/internal/removed (no metadata)`},
		{Kind: packages.TypeError, Msg: `undefined: NewThing`},
		{Kind: packages.TypeError, Msg: `could not import github.com/acme/sdk (missing go.sum entry)`},
	}}
	got := foreignImportFailures(p, "example.com/test")
	if want := []string{"example.org/absent", "github.com/acme/sdk"}; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("foreignImportFailures = %v, want %v", got, want)
	}
}

func TestGraphLoadErrorFix(t *testing.T) {
	for goErr, tidy := range map[string]bool{
		"go: updates to go.mod needed; to update it:\n\tgo mod tidy":                                                true,
		"missing go.sum entry for module providing package example.org/x; to add:\n\tgo mod download example.org/x": true,
		"no required module provides package example.org/x; to add it:\n\tgo get example.org/x":                     true,
		"go: go.mod file not found in current directory or any parent directory":                                    false,
		"pattern ./internal/app: directory prefix internal/app does not contain main module":                        false,
	} {
		fix := (&graphLoadError{Patterns: []string{"./internal/app"}, GoErr: goErr}).Fix()
		if got := strings.Contains(fix, "go mod tidy"); got != tidy {
			t.Errorf("Fix(%q) = %q; names go mod tidy = %v, want %v", goErr, fix, got, tidy)
		}
		if !tidy && !strings.Contains(fix, "go list ./internal/app") {
			t.Errorf("Fix(%q) = %q; want the go list command that shows the error", goErr, fix)
		}
	}
}

// funcBodyOf is the source of the func declared at header, through its
// closing brace.
func funcBodyOf(t *testing.T, src, header string) string {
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
