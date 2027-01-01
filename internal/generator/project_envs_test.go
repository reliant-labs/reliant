package generator

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
)

// TestScaffoldEnvsFollowDeployedEnvs: `forge project new --envs` writes the
// env directories asked for and nothing of the others — no main.k, no
// ingress.k beside it, no shared base a dev-only project would import from
// nowhere — and the CI scaffolded next follows what was written: a dev-only
// project gets no release pipeline and no deploy.yml with nothing to deploy.
func TestScaffoldEnvsFollowDeployedEnvs(t *testing.T) {
	testkit.Slow(t, "scaffolds three projects")
	for _, tc := range []struct {
		name     string
		deployed []string
		want     []string
	}{
		{"unset keeps every env", nil, []string{"staging", "prod"}},
		{"dev alone", []string{}, nil},
		{"prod alone", []string{"prod"}, []string{"prod"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "ranger")
			g := NewProjectGenerator("ranger", root, "example.com/ranger")
			g.ServiceName = "api"
			g.DeployedEnvs = tc.deployed
			if err := g.Generate(); err != nil {
				t.Fatalf("Generate: %v", err)
			}
			exists := func(rel string) bool {
				_, err := os.Stat(filepath.Join(root, rel))
				return err == nil
			}
			if !exists("deploy/kcl/dev/main.k") {
				t.Fatal("dev/main.k missing: dev is always scaffolded")
			}
			want := map[string]bool{}
			for _, env := range tc.want {
				want[env] = true
			}
			for _, env := range hostedEnvNames() {
				for _, rel := range []string{"deploy/kcl/" + env + "/main.k", "deploy/kcl/" + env + "/ingress.k"} {
					if exists(rel) != want[env] {
						t.Errorf("%s exists = %v, want %v", rel, exists(rel), want[env])
					}
				}
			}
			if exists("deploy/kcl/base/env.k") != (len(tc.want) > 0) {
				t.Errorf("deploy/kcl/base/env.k exists = %v with deployed envs %v", exists("deploy/kcl/base/env.k"), tc.want)
			}
			if got := len(g.hostedEnvs); got != len(tc.want) {
				t.Errorf("hostedEnvs = %v, want %v", g.hostedEnvs, tc.want)
			}
			hasDeployEnv := len(tc.want) > 0
			for rel, want := range map[string]bool{
				".github/workflows/ci.yml":           true,
				".github/workflows/release.yml":      hasDeployEnv,
				".github/workflows/build-images.yml": hasDeployEnv,
				// Hosted envs deploy through release.yml, and a dev-only
				// project has nothing to deploy: deploy.yml in neither.
				".github/workflows/deploy.yml": false,
			} {
				if exists(rel) != want {
					t.Errorf("%s exists = %v, want %v", rel, exists(rel), want)
				}
			}
		})
	}
}
