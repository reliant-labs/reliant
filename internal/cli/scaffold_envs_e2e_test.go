//go:build e2e

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestE2ENightlyScaffoldDevOnlyProject: `forge project new --envs dev` is a project
// that deploys nowhere yet. It is born with the local loop alone, and stays
// a complete project through the commands that read the env set: `forge
// generate` writes CI with no deploy pipeline (no deploy.yml with nothing to
// deploy, no release.yml, no image build with no registry), `forge lint`
// passes, and `forge env new --shape deployed` adds a deployed env later —
// rendered in the shape `project new` gives prod rather than copied from the
// local dev env — after which generate births the release workflow, lint
// passes and the env renders deployable.
func TestE2ENightlyScaffoldDevOnlyProject(t *testing.T) {
	t.Parallel() // independent project in its own t.TempDir; binary shared via sync.Once
	requireTool(t, "golangci-lint")
	forgeBin := buildforgeBinary(t)
	dir := t.TempDir()

	runCmd(t, dir, forgeBin, "project", "new", "devonly", "--mod", "example.com/devonly", "--service", "api", "--envs", "dev")
	projectDir := filepath.Join(dir, "devonly")
	addCorpusForgePkgReplace(t, projectDir)

	exists := func(rel string) bool {
		_, err := os.Stat(filepath.Join(projectDir, filepath.FromSlash(rel)))
		return err == nil
	}
	if !exists("deploy/kcl/dev/main.k") {
		t.Fatal("deploy/kcl/dev/main.k missing: --envs dev keeps the local loop")
	}
	for _, rel := range []string{"deploy/kcl/staging", "deploy/kcl/prod", "deploy/kcl/base/env.k"} {
		if exists(rel) {
			t.Errorf("%s was scaffolded for --envs dev", rel)
		}
	}

	runCmd(t, projectDir, forgeBin, "generate")
	if !exists(".github/workflows/ci.yml") {
		t.Error("a dev-only project lost ci.yml")
	}
	for _, rel := range []string{".github/workflows/deploy.yml", ".github/workflows/release.yml", ".github/workflows/build-images.yml"} {
		if exists(rel) {
			t.Errorf("%s was generated for a project with no env to deploy:\n%s", rel, readFileE2E(t, filepath.Join(projectDir, rel)))
		}
	}
	runCmd(t, projectDir, forgeBin, "lint", "--quiet", "--no-fix")

	// The first deployed env, added later: --shape deployed renders the shape
	// `project new` gives prod — not a copy of dev's local lifecycle and host
	// processes — with the API and the migration job bound to a cluster you
	// operate.
	runCmd(t, projectDir, forgeBin, "env", "new", "prod", "--from", "dev", "--shape", "deployed", "--bind", "api=cluster", "--bind", "migrate=cluster")
	prod := readFileE2E(t, filepath.Join(projectDir, "deploy", "kcl", "prod", "main.k"))
	for _, want := range []string{"_on_cluster(_api)", "_on_cluster(wl.migrate)", "import ..base.env as envbase"} {
		if !strings.Contains(prod, want) {
			t.Errorf("deploy/kcl/prod/main.k lacks %q:\n%s", want, prod)
		}
	}
	if strings.Contains(prod, `lifecycle = "local"`) || strings.Contains(prod, "forge.HostInfra {") {
		t.Errorf("deploy/kcl/prod/main.k carries dev's local shape:\n%s", prod)
	}
	runCmd(t, projectDir, forgeBin, "generate")
	// prod publishes its managed database to the control plane and runs its
	// workloads on the cluster: one env, released through release.yml.
	if !exists(".github/workflows/release.yml") {
		t.Error("release.yml was not generated once the project declared a deployed env")
	}
	runCmd(t, projectDir, forgeBin, "lint", "--quiet", "--no-fix")
	render := runCmdKeep(t, projectDir, forgeBin, "env", "render", "prod")
	for _, want := range []string{"kind: Deployment", "forge.dev/env: prod", "REPLACE_ME_NAMESPACE"} {
		if !strings.Contains(render, want) {
			t.Errorf("forge env render prod lacks %q: not a deployed env on the cluster:\n%s", want, render)
		}
	}

	// Without --shape, env new copies, as it always has: from a deployable
	// env, unnamed writes what --shape copy writes; from the local dev env
	// it copies dev and hints (stderr, not failing) at --shape deployed.
	local := runCmdKeep(t, projectDir, forgeBin, "env", "new", "dev2", "--from", "dev")
	if !strings.Contains(readFileE2E(t, filepath.Join(projectDir, "deploy", "kcl", "dev2", "main.k")), `lifecycle = "local"`) {
		t.Error("env new dev2 --from dev no longer copies dev")
	}
	if !strings.Contains(local, "copied a local env; for a deployable env use --shape deployed") {
		t.Errorf("env new --from dev printed no --shape deployed hint:\n%s", local)
	}
	preview := filepath.Join(projectDir, "deploy", "kcl", "preview", "main.k")
	runCmd(t, projectDir, forgeBin, "env", "new", "preview", "--from", "prod")
	derived := readFileE2E(t, preview)
	runCmd(t, projectDir, forgeBin, "env", "new", "preview", "--from", "prod", "--shape", "copy", "--force")
	if copied := readFileE2E(t, preview); derived != copied {
		t.Errorf("env new --from prod is no longer the copy:\n--- unnamed\n%s\n--- --shape copy\n%s", derived, copied)
	}
	if !strings.Contains(derived, "_on_cluster(_api)") {
		t.Errorf("preview did not copy prod's bindings:\n%s", derived)
	}
}
