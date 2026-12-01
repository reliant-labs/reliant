//go:build e2e

package cli

import (
	"os"
	"path/filepath"
	"testing"
)

// TestE2EScaffoldDevOnlyProject: `forge project new --envs dev` is a project
// that deploys nowhere yet. It is born with the local loop alone, and stays
// a complete project through the commands that read the env set: `forge
// generate` writes CI with no deploy pipeline (no deploy.yml with nothing to
// deploy, no release.yml, no image build with no registry), `forge lint`
// passes, and `forge env new` adds an env later, after which generate births
// the deploy workflow that env needs.
func TestE2EScaffoldDevOnlyProject(t *testing.T) {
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

	// The first deployed env, added later, brings its deploy workflow.
	runCmd(t, projectDir, forgeBin, "env", "new", "staging", "--from", "dev")
	if !exists("deploy/kcl/staging/main.k") {
		t.Fatal("forge env new staging --from dev wrote no deploy/kcl/staging/main.k")
	}
	runCmd(t, projectDir, forgeBin, "generate")
	if !exists(".github/workflows/deploy.yml") {
		t.Error("deploy.yml was not generated once the project declared an env to deploy")
	}
}
