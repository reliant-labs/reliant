package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/kclplugin"
)

// `forge env build` refuses a context path that leaves the project and its git
// repository (this fixture is in none); a render still succeeds, so it has to
// say so. The warning goes to stderr: stdout is the manifest stream.
func TestEnvRender_WarnsOfABuildContextOutsideTheProject(t *testing.T) {
	if testing.Short() {
		t.Skip("evaluates KCL; runs in task test")
	}
	kclplugin.Register()
	dir := writeRenderStdoutProject(t)
	mainK := filepath.Join(dir, "deploy/kcl/prod/main.k")
	body, err := os.ReadFile(mainK)
	if err != nil {
		t.Fatal(err)
	}
	const declared = `fw.Workload {name = "api", image = "reg.example.com/rendertest"}`
	edited := strings.Replace(string(body), declared,
		`fw.Workload {name = "api", image = "reg.example.com/rendertest", build = forge.DockerBuild {context = "../shared"}}`, 1)
	if edited == string(body) {
		t.Fatalf("the fixture no longer declares %s", declared)
	}
	// An image build for a registry that is not local needs a platform.
	edited = strings.Replace(edited, `namespace = "rendertest-prod"`, "namespace = \"rendertest-prod\"\n    platform = \"amd64\"", 1)
	if err := os.WriteFile(mainK, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, err := runRenderCapturingProcessStdout(t, dir, "prod")
	if err != nil {
		t.Fatalf("forge env render prod: %v\nstderr:\n%s", err, stderr)
	}
	for _, want := range []string{`warning: service "api"`, `"../shared"`, "forge.GitSource", "build_contexts"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr is missing %s:\n%s", want, stderr)
		}
	}
	if strings.Contains(stdout, "../shared") {
		t.Errorf("the warning reached the manifest stream:\n%s", stdout)
	}
}
