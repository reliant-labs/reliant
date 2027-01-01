package templates_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/codegen"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/generator"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// TestScaffoldRenderSmoke renders the production config writers' output with
// the actual scaffold, rather than the config stubs used by the focused render
// tests. scripts/ci-render-tests.sh runs it when those inputs change.
func TestScaffoldRenderSmoke(t *testing.T) {
	testkit.Slow(t, "scaffolds and renders production config through native KCL")
	root := t.TempDir()
	const name = "smoke"
	g := generator.NewProjectGenerator(name, root, "example.com/"+name)
	g.Kind = config.ProjectKindService
	g.ApplyKindFeatureDefaults(config.ProjectKindService)
	g.ServiceName = "orders"
	g.GoVersionOverride = "1.27.0"
	if err := g.Generate(); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if !codegen.GraphComposition(root) {
		t.Fatal("a fresh scaffold is not a composition-graph project; config_gen.k would carry no ROOTS block to render")
	}

	// Mirror the scaffolded config.proto before a descriptor has been built.
	fields := codegen.DefaultConfigMessages()[0].Fields
	kclDir := filepath.Join(root, "deploy", "kcl")
	if err := codegen.GenerateConfigNativeSharedRoots(fields, nil, name, root, kclDir, nil); err != nil {
		t.Fatalf("write config_gen.k: %v", err)
	}
	for _, env := range []string{"dev", "prod"} {
		if _, err := codegen.GenerateConfigKScaffold(fields, name, kclDir, env); err != nil {
			t.Fatalf("write %s/config.k: %v", env, err)
		}
	}
	if gen, err := os.ReadFile(filepath.Join(kclDir, "config_gen.k")); err != nil {
		t.Fatal(err)
	} else if !containsAll(string(gen), "ROOTS", "root_of", "workloadEnvMap") {
		t.Fatalf("config_gen.k carries no ROOTS block:\n%s", gen)
	}

	// The default server root's workload is bound through root_of, with env
	// built by workloadEnvMap from what that root reaches.
	for _, env := range []string{"dev", "prod"} {
		api := findWorkload(t, renderEnvOutput(t, root, env), "api", env)
		spec, _ := api["spec"].(map[string]any)
		if args, _ := spec["args"].([]any); len(args) != 1 || args[0] != "server" {
			t.Errorf("%s: workload api runs %#v, want the server root's args [server]", env, spec["args"])
		}
		names := map[string]bool{}
		envList, _ := spec["env"].([]any)
		for _, e := range envList {
			if m, ok := e.(map[string]any); ok {
				n, _ := m["name"].(string)
				names[n] = true
			}
		}
		for _, want := range []string{"PORT", "DATABASE_URL"} {
			if !names[want] {
				t.Errorf("%s: workload api's env has no %s: %#v", env, want, spec["env"])
			}
		}
	}
}

// findWorkload returns the rendered workload called name, failing when the
// env rendered none.
func findWorkload(t *testing.T, out map[string]any, name, env string) map[string]any {
	t.Helper()
	ws, _ := out["workloads"].([]any)
	for _, w := range ws {
		if m, ok := w.(map[string]any); ok && m["name"] == name {
			return m
		}
	}
	t.Fatalf("%s rendered no %s workload: %#v", env, name, out["workloads"])
	return nil
}

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		if !strings.Contains(s, sub) {
			return false
		}
	}
	return true
}
