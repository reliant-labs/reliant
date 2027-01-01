package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/codegen"
)

// A fresh project's first composition runs before any tidy could (no
// compose.go yet), against a go.mod that does not record what internal/app
// imports: on a published forge, `forge project new`'s first graph could not
// import github.com/jackc/pgx/v5/stdlib or connect, and matched those nodes
// by name. composeGraphTyped tidies once internal/app exists and composes
// again, so the first run is typed and the warning is not left for a
// problem the same run fixes.
func TestComposeGraphTyped_TidiesAndRecomposesAFirstCompositionThatCouldNotImport(t *testing.T) {
	if testing.Short() {
		t.Skip("loads Go packages and runs go mod tidy; runs in task test")
	}
	forgeDir, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	goVersion := ""
	forgeMod, err := os.ReadFile(filepath.Join(forgeDir, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(forgeMod), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "go "); ok {
			goVersion = strings.TrimSpace(v)
			break
		}
	}
	dir := t.TempDir()
	write := func(name, src string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// The template's shape: direct requires only, no go.sum.
	write("go.mod", fmt.Sprintf("module example.com/test\n\ngo %s\n\nrequire (\n\tgithub.com/jackc/pgx/v5 v5.13.0\n\tgithub.com/reliant-labs/forge v1.7.0\n)\n\nreplace github.com/reliant-labs/forge => %s\n", goVersion, filepath.ToSlash(forgeDir)))
	write("pkg/config/config.go", "package config\ntype Config struct{}\n")
	write("internal/app/providers.go", `package app

import (
	"context"

	_ "github.com/jackc/pgx/v5/stdlib"
)

type Pinger struct{}
type PingerDeps struct{}

func NewPinger(PingerDeps) (*Pinger, error) { return &Pinger{}, nil }
func (*Pinger) Run(context.Context) error  { return nil }
`)
	write("internal/app/roots.go", "package app\n\n//forge:root ping\ntype PingRoot struct{ Pinger *Pinger }\n")
	// Resolve everything from the module cache the test binary was built from.
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOFLAGS", "-modcacherw")

	gin := codegen.GraphGenInput{GenContext: codegen.GenContext{ProjectDir: dir, ModulePath: "example.com/test"}}
	var before []string
	probe := gin
	probe.UntypedImports, probe.Warnings = &before, &strings.Builder{}
	if err := codegen.GenerateGraph(probe); err != nil {
		t.Fatalf("GenerateGraph: %v", err)
	}
	if len(before) == 0 {
		t.Fatal("the fixture's internal/app imported cleanly before any tidy; it no longer reproduces a first composition")
	}
	// Back to a first composition: no compose.go.
	for _, f := range []string{"compose.go", "graph_gen.go", "routes_gen.go"} {
		if err := os.Remove(filepath.Join(dir, "internal", "app", f)); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}

	if err := composeGraphTyped(dir, gin); err != nil {
		t.Fatalf("composeGraphTyped: %v", err)
	}
	var after []string
	probe.UntypedImports = &after
	if err := codegen.GenerateGraph(probe); err != nil {
		t.Fatalf("GenerateGraph after composeGraphTyped: %v", err)
	}
	if len(after) > 0 {
		t.Errorf("internal/app still cannot import after composeGraphTyped tidied: %v", after)
	}
	if sum, err := os.ReadFile(filepath.Join(dir, "go.sum")); err != nil || !strings.Contains(string(sum), "github.com/jackc/pgx/v5") {
		t.Errorf("composeGraphTyped did not tidy the module (go.sum: %v)", err)
	}
}
