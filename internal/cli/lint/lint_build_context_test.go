package lint

import (
	"context"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
)

// A context path that leaves the project renders fine and is refused only by
// `forge env build`, so lint reports it from the render. A context inside the
// project and a GitSource context are not findings.
func TestBuildContextLint_ReportsAContextOutsideTheProject(t *testing.T) {
	testkit.Slow(t, "evaluates KCL")
	dir := t.TempDir()
	write(t, dir, "deploy/kcl/kcl.mod", "[package]\nname = \"ctx-deploy\"\nedition = \"v0.11.0\"\nversion = \"0.0.1\"\n")
	write(t, dir, "deploy/kcl/prod/main.k", `
import forge
import forge.workloads as fw

_target = forge.ClusterTarget {cluster = "k3d-ctx", namespace = "ctx-prod", platform = "amd64"}

_bundle = forge.Bundle {
    project = "ctx"
    cluster_target = _target
    workloads = [w | {runtime = forge.OnCluster {target = _target}} for w in [
        fw.Workload {name = "outside", image = "reg.example.com/outside", build = forge.DockerBuild {context = "../shared"}}
        fw.Workload {name = "inside", image = "reg.example.com/inside", build = forge.DockerBuild {context = "services/inside"}}
        fw.Workload {name = "pinned", image = "reg.example.com/pinned", build = forge.DockerBuild {context = forge.GitSource {repo = "github.com/acme/shared", ref = "v1.0.0"}}}
    ]]
}

output = forge.render(_bundle)
`)

	findings, gated, err := collectBuildContextJSON(&lintRunCtx{ctx: context.Background(), cwd: dir, cfg: testCfg()})
	if err != nil {
		t.Fatalf("collect: %v", err)
	}
	if len(findings) != 1 {
		t.Fatalf("findings = %+v, want one, for the workload %q", findings, "outside")
	}
	got := findings[0]
	if !gated || got.Severity != lintSevError || got.Rule != ruleBuildContextOutsideProject {
		t.Errorf("finding = %+v gated=%v, want a gating %s error", got, gated, ruleBuildContextOutsideProject)
	}
	if got.File != "deploy/kcl/prod/main.k" {
		t.Errorf("file = %q, want the env's main.k", got.File)
	}
	for _, want := range []string{`"outside"`, `"../shared"`, "forge.GitSource", "build_contexts"} {
		if !strings.Contains(got.Message, want) {
			t.Errorf("message = %q, want it to name %s", got.Message, want)
		}
	}
}

func TestBuildContextLintIsRegisteredAsAGate(t *testing.T) {
	for _, step := range lintPipeline() {
		if step.name == "docker-build-context lint" {
			if !step.gates {
				t.Error("docker-build-context lint does not gate")
			}
			return
		}
	}
	t.Error("docker-build-context lint is not in the sweep")
}
