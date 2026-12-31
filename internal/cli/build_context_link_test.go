package cli

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/config"
)

// linkedShop is a project at real/shop, linked as group/shop, with a lib beside
// the ones named in libs. Each lib says where it lies.
func linkedShop(t *testing.T, libs ...string) (realDir, link string) {
	t.Helper()
	tmp := t.TempDir()
	realDir, link = filepath.Join(tmp, "real", "shop"), filepath.Join(tmp, "group", "shop")
	writeTreeFileT(t, filepath.Join(realDir, "Dockerfile"), "FROM scratch\nCOPY --from=lib lib.txt /\n")
	writeTreeFileT(t, filepath.Join(realDir, "sub", "lib.txt"), "sub")
	for _, beside := range libs {
		writeTreeFileT(t, filepath.Join(tmp, beside, "lib", "lib.txt"), beside)
	}
	mustMkdirAllT(t, filepath.Dir(link))
	if err := os.Symlink(realDir, link); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	return realDir, link
}

// In a linked project "../lib" is the lib beside the link, as it is for a go.mod
// replace. Docker looks beside the directory the link leads to, so it has to be
// told. A lib that is only there keeps working.
func TestBuildContextBesideALinkedProject(t *testing.T) {
	for _, tc := range []struct {
		name     string
		libs     []string
		fromLink bool
		path     string
		want     string
	}{
		{"beside the link", []string{"group"}, true, "../lib", "group"},
		{"beside both, from the link", []string{"group", "real"}, true, "../lib", "group"},
		{"beside both, from the project's own path", []string{"group", "real"}, false, "../lib", "real"},
		{"only beside the real directory", []string{"real"}, true, "../lib", "real"},
		{"inside the project", nil, true, "sub", "sub"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if runtime.GOOS == "windows" && tc.name == "only beside the real directory" {
				t.Skip("Windows takes ../lib as beside the link, so this never worked there")
			}
			realDir, link := linkedShop(t, tc.libs...)
			t.Chdir(realDir)
			if tc.fromLink {
				t.Chdir(link)
			}
			contexts := map[string]config.BuildContext{"lib": {Path: tc.path}}
			own, _ := serviceDockerBuildArgs(&config.ProjectConfig{}, "web", "Dockerfile", &DockerBuild{BuildContexts: contexts}, buildOptions{}, "", "")
			project, _ := serviceDockerBuildArgs(&config.ProjectConfig{Docker: config.DockerConfig{BuildContexts: contexts}}, "web", "Dockerfile", &DockerBuild{}, buildOptions{}, "", "")
			for _, args := range [][]string{own, project} {
				_, value, _ := strings.Cut(strings.Join(args, "\n"), "--build-context\nlib=")
				value, _, _ = strings.Cut(value, "\n")
				got, err := os.ReadFile(filepath.Join(value, "lib.txt"))
				if err != nil || string(got) != tc.want {
					t.Errorf("docker is given lib=%s, which holds %q, %v; want %q", value, got, err, tc.want)
				}
			}
		})
	}
}

// The context and the Dockerfile are taken from beside the link too, and what
// forge checks before docker runs is what docker is sent.
func TestDockerContextBesideALinkedProject(t *testing.T) {
	realDir, link := linkedShop(t, "group", "real")
	// One repository holds them all, so a context may name either lib.
	writeTreeFileT(t, filepath.Join(realDir, "..", "..", ".git", "HEAD"), "ref: refs/heads/main\n")
	writeTreeFileT(t, filepath.Join(link, "..", "lib", "Dockerfile"), "FROM scratch\n")
	writeTreeFileT(t, filepath.Join(link, "..", "lib", ".env"), "TOKEN=x\n")
	writeTreeFileT(t, filepath.Join(realDir, "..", "lib", ".dockerignore"), "**\n")
	t.Chdir(link)
	d := &DockerBuild{Context: "../lib", Dockerfile: "../lib/Dockerfile"}
	args, _ := serviceDockerBuildArgs(&config.ProjectConfig{}, "web", serviceDockerfile(d), d, buildOptions{}, "", "")
	contextDir := args[len(args)-1]
	if got, err := os.ReadFile(filepath.Join(contextDir, "lib.txt")); err != nil || string(got) != "group" {
		t.Errorf("docker is sent %s, which holds %q, %v; want the lib beside the link", contextDir, got, err)
	}
	if _, err := os.Stat(args[len(args)-2]); err != nil {
		t.Errorf("the Dockerfile beside the link is not found: %v", err)
	}
	if _, err := checkServiceDockerContext(t.Context(), ".", "web", d); err == nil || !strings.Contains(err.Error(), ".env") {
		t.Errorf("the .env docker would be sent must be refused, got %v", err)
	}
}

// A frontend in a sibling repository has its image built from there.
func TestFrontendImageBesideALinkedProject(t *testing.T) {
	argv := fakeDocker(t)
	prev, prevStorage := dockerDaemonReachable, checkBuildStorageFn
	dockerDaemonReachable = func(context.Context) error { return nil }
	checkBuildStorageFn = func(string) error { return nil }
	t.Cleanup(func() { dockerDaemonReachable, checkBuildStorageFn = prev, prevStorage })
	_, link := linkedShop(t)
	web := filepath.Join(link, "..", "sibling", "web")
	writeTreeFileT(t, filepath.Join(web, "Dockerfile"), "FROM scratch\n")
	t.Chdir(link)
	if res := dockerBuild(t.Context(), &config.ProjectConfig{}, "web", "../sibling/web", dockerImageTags{}, ""); res.err != nil {
		t.Fatal(res.err)
	}
	if got := readTrim(t, argv); !strings.HasSuffix(got, "-f "+filepath.Join(web, "Dockerfile")+" "+web) {
		t.Errorf("docker %s; want the build of %s", got, web)
	}
}

// A release reuses the last one's image while the declared inputs are unchanged.
// They have to be the files docker is given.
func TestReleaseInputsBesideALinkedProject(t *testing.T) {
	realDir, link := linkedShop(t, "group", "real")
	writeTreeFileT(t, filepath.Join(realDir, "..", "..", ".git", "HEAD"), "ref: refs/heads/main\n")
	t.Chdir(link)
	w := WorkloadEntity{Name: "web", Build: BuildConfigEntity{Type: "docker", Docker: &DockerBuild{
		Dockerfile: "Dockerfile", BuildContexts: map[string]config.BuildContext{"lib": {Path: "../lib"}}, Inputs: []string{"../lib/**"}}}}
	digest := func() string {
		fp, err := dockerReleaseInputsFingerprint(&config.ProjectConfig{}, w, "web", buildOptions{}, "", link)
		if err != nil {
			t.Fatal(err)
		}
		return fp.Digest
	}
	// The way in does not change the fingerprint of what lies in the project.
	w.Build.Docker.Inputs = []string{"sub/**"}
	fromLink := digest()
	t.Chdir(realDir)
	fp, err := dockerReleaseInputsFingerprint(&config.ProjectConfig{}, w, "web", buildOptions{}, "", realDir)
	if err != nil || fp.Digest != fromLink {
		t.Errorf("inputs in the project hash to %s from the link and %s from its own path, %v", fromLink, fp.Digest, err)
	}
	t.Chdir(link)
	w.Build.Docker.Inputs = []string{"../lib/**"}
	before := digest()
	writeTreeFileT(t, filepath.Join(link, "..", "lib", "lib.txt"), "edited")
	if digest() == before {
		t.Error("the lib docker is given changed, and the release would reuse the old image")
	}
}
