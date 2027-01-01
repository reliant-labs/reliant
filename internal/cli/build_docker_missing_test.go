package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/cli/cmdutil"
	"github.com/reliant-labs/forge/internal/config"
)

// dockerShop is a project whose workload builds from sib.Dockerfile, with a
// docker on PATH that writes down how it was called.
func dockerShop(t *testing.T) (root, dockerLog string) {
	t.Helper()
	root = t.TempDir()
	writeTreeFileT(t, filepath.Join(root, "forge.yaml"), "name: shop\n")
	writeTreeFileT(t, filepath.Join(root, "sib.Dockerfile"), "FROM scratch\n")
	writeTreeFileT(t, filepath.Join(root, "sub", "a.txt"), "a")
	prev, prevStorage := dockerDaemonReachable, checkBuildStorageFn
	dockerDaemonReachable = func(context.Context) error { return nil }
	checkBuildStorageFn = func(string) error { return nil }
	t.Cleanup(func() {
		dockerDaemonReachable, checkBuildStorageFn = prev, prevStorage
		_ = cmdutil.SetProjectDir("")
	})
	return root, fakeDocker(t)
}

func shopBuild(d DockerBuild) buildResult {
	return buildServiceDocker(context.Background(), &config.ProjectConfig{Name: "shop"}, "sib", "sib", &d, buildOptions{}, "", "v1")
}

// Forge issue #4076: a build whose Dockerfile does not exist was reported OK
// with exit 0, so a script went on without an image.
func TestDockerBuildWithoutItsDockerfileFails(t *testing.T) {
	root, dockerLog := dockerShop(t)
	t.Chdir(root)
	for _, d := range []DockerBuild{{Dockerfile: "typo.Dockerfile"}, {}} {
		want := filepath.Join(root, "Dockerfile")
		if d.Dockerfile != "" {
			want = filepath.Join(root, d.Dockerfile)
		}
		if res := shopBuild(d); res.err == nil || !strings.Contains(res.err.Error(), want) {
			t.Errorf("dockerfile %q: the build must fail naming %s, got %v", d.Dockerfile, want, res.err)
		}
		steps := planKCLDockerRemote(planInputs{cfg: &config.ProjectConfig{Name: "shop"}, projectDir: root, entities: &KCLEntities{
			Workloads: []WorkloadEntity{{Name: "sib", Build: BuildConfigEntity{Type: "docker", Docker: &d}}}}})
		if len(steps) != 1 || !strings.Contains(steps[0].problem, want) || steps[0].pushes != nil {
			t.Errorf("dockerfile %q: --plan must report what the build fails on, got %+v", d.Dockerfile, steps)
		}
	}
	if _, err := os.Stat(dockerLog); err == nil {
		t.Errorf("docker ran: %s", readTrim(t, dockerLog))
	}
}

// With -C, or from a subdirectory, every path a DockerBuild names is still the
// project's.
func TestDockerBuildFromOutsideTheProjectRoot(t *testing.T) {
	root, dockerLog := dockerShop(t)
	d := DockerBuild{Dockerfile: "sib.Dockerfile", Context: "sub", BuildContexts: map[string]config.BuildContext{"lib": {Path: "sub"}}}
	want := "--build-context lib=" + filepath.Join(root, "sub") + " -f " + filepath.Join(root, "sib.Dockerfile") + " " + filepath.Join(root, "sub")

	t.Run("-C", func(t *testing.T) {
		t.Chdir(t.TempDir())
		if err := cmdutil.SetProjectDir(root); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = cmdutil.SetProjectDir("") }()
		if res := shopBuild(d); res.err != nil {
			t.Fatal(res.err)
		}
		if got := readTrim(t, dockerLog); !strings.HasSuffix(got, want) {
			t.Errorf("docker %s\nwant it to end in %s", got, want)
		}
		if got := serviceDockerContext(&DockerBuild{}); got != root {
			t.Errorf("the default context is %s, want the project root %s", got, root)
		}
	})
	t.Run("subdirectory", func(t *testing.T) {
		t.Chdir(filepath.Join(root, "sub"))
		if res := shopBuild(d); res.err != nil {
			t.Fatal(res.err)
		}
	})
	t.Run("in the project root the command is as declared", func(t *testing.T) {
		t.Chdir(root)
		if got := serviceDockerfile(&d) + " " + serviceDockerContext(&d) + " " + serviceDockerContext(&DockerBuild{}); got != "sib.Dockerfile sub ." {
			t.Errorf("got %s", got)
		}
	})
}
