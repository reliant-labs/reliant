package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/codegen"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// `forge lint` over a dev env whose fixture frontend keeps a prod API_URL in
// config.k, which only the config.k projection sees: reported as a warning
// with the exit code unchanged, then quiet once blanked in runtime_config.
func TestLintFixturesLiveOriginReadsConfigK(t *testing.T) {
	testkit.Slow(t, "evaluates KCL")
	projectDir := identityProject(t)
	kclDir := filepath.Join(projectDir, "deploy", "kcl")

	fc := identityFrontendConfig()
	descriptor, err := json.Marshal(codegen.ForgeDescriptor{Configs: []codegen.ConfigMessage{{
		Name: fc.MessageName, Frontend: fc.Frontend, Fields: fc.Fields,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(projectDir, "gen", "forge_descriptor", "fixture.json"), string(descriptor))
	writeTestFile(t, filepath.Join(projectDir, "go.mod"), "module example.com/acme\n\ngo 1.25\n")
	// No forge_version would gate on arrival; a pinned project warns first.
	writeTestFile(t, filepath.Join(projectDir, "forge.yaml"),
		"name: acme\nmodule_path: example.com/acme\nforge_version: v1.0.0\n")
	// The scaffold pins api_url to this machine; a prod value copied over it
	// is what the rule is for.
	replaceFixtureText(t, filepath.Join(kclDir, "dev", "config.k"),
		`api_url = "http://localhost:" + str(plugin.resolve_port("acme-dev-api", 8085))`,
		`api_url = "https://api.prod.example.com"`)

	mainK := filepath.Join(kclDir, "dev", "main.k")
	writeTestFile(t, mainK, `import forge

output = forge.render(forge.Bundle {
    project = "acme"
    env = "dev"
    frontends = [forge.Frontend {
        name = "`+fc.Frontend+`", path = "web", type = "vite", port = 5173
        runtime = forge.OnHost {}
        fixtures = forge.Fixtures {scenario = "shop"}
    }]
})
`)

	t.Chdir(projectDir)
	lint := func() (out string, err error) {
		out = captureStdout(t, func() {
			cmd := newTestRootCmd(t)
			cmd.SetArgs([]string{"lint", "--lane", "fixtures-live-origin"})
			err = cmd.Execute()
		})
		return out, err
	}
	out, err := lint()
	if err != nil {
		t.Fatalf("a new rule warns, it does not fail lint: %v\n%s", err, out)
	}
	for _, want := range []string{"[fixtures-live-origin]", "env dev", `"` + fc.Frontend + `"`, "API_URL reaches live host api.prod.example.com", "gates from"} {
		if !strings.Contains(out, want) {
			t.Errorf("output is missing %q:\n%s", want, out)
		}
	}

	replaceFixtureText(t, mainK, `scenario = "shop"}`, "scenario = \"shop\"}\n        runtime_config = {API_URL = \"\"}")
	out, err = lint()
	if err != nil || strings.Contains(out, "[fixtures-live-origin]") {
		t.Errorf("blanked in runtime_config, still reported (err %v):\n%s", err, out)
	}
}

// replaceFixtureText swaps old, which the file must hold, for repl.
func replaceFixtureText(t *testing.T, path, old, repl string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), old) {
		t.Fatalf("%s holds no %q:\n%s", path, old, raw)
	}
	writeTestFile(t, path, strings.Replace(string(raw), old, repl, 1))
}
