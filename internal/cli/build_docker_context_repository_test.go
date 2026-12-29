package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
)

// anywhere excludes the protected files at every depth, which docker's
// root-anchored patterns do not do on their own.
const anywhere = "**/.env*\n**/.forge\n**/.git\n"

// contextRepository is a repository whose forge project is the subdirectory
// platform/, beside the code its image is built from.
func contextRepository(t *testing.T, files map[string]string) (repo, project string) {
	t.Helper()
	testkit.Slow(t, "execs git")
	repo = filepath.Join(t.TempDir(), "repo")
	tracked := map[string]string{
		"platform/forge.yaml": "name: shop\n",
		"platform/Dockerfile": "FROM scratch\nCOPY . /src\n",
		"server/main.c":       "int main(void) { return 0; }\n",
		".gitignore":          ".env\n.forge/\nserver/gen/\n",
	}
	for path, body := range files {
		tracked[path] = body
	}
	initGitRepo(t, repo, tracked)
	return repo, filepath.Join(repo, "platform")
}

func TestCheckServiceDockerContext_ReachesUpToTheRepositoryRootAndNoFurther(t *testing.T) {
	repo, project := contextRepository(t, map[string]string{".dockerignore": anywhere})
	if err := os.Symlink(filepath.Dir(repo), filepath.Join(repo, "elsewhere")); err != nil {
		t.Skipf("symlinks are not available: %v", err)
	}
	for _, contextPath := range []string{"..", "../server"} {
		if _, err := checkServiceDockerContext(context.Background(), project, "svc", &DockerBuild{Context: contextPath}); err != nil {
			t.Errorf("context %q is inside the repository and must pass: %v", contextPath, err)
		}
	}
	for _, contextPath := range []string{"../..", "../../sibling", "../elsewhere"} {
		_, err := checkServiceDockerContext(context.Background(), project, "svc", &DockerBuild{Context: contextPath})
		if err == nil || !strings.Contains(err.Error(), "escapes the project root") {
			t.Errorf("context %q leads out of the repository and must be refused; got: %v", contextPath, err)
		}
	}
	// A project at its repository's root has nowhere further to reach.
	if _, err := checkServiceDockerContext(context.Background(), repo, "svc", &DockerBuild{Context: ".."}); err == nil {
		t.Error(`context ".." of a project at the repository root must be refused`)
	}
}

// An ignore file that exists protects nothing by existing: what docker would
// send is what is judged.
func TestCheckServiceDockerContext_RefusesSecretsAContextOutsideTheProjectWouldSend(t *testing.T) {
	for name, tc := range map[string]struct {
		ignore map[string]string
		want   []string // "" expected when nil
	}{
		"no ignore file": {want: []string{".env", ".git/", "platform/.forge/", "it has no ignore file", "**/.env*"}},
		"an empty one":   {ignore: map[string]string{".dockerignore": ""}, want: []string{".env", ".git/", "platform/.forge/", ".dockerignore"}},
		"one for another image": {ignore: map[string]string{".dockerignore": "docs\n*.md\n"},
			want: []string{".env", "platform/.forge/"}},
		"patterns anchored at the root only": {ignore: map[string]string{".dockerignore": ".env*\n.forge\n.git\n"},
			want: []string{"platform/.forge/", "**/.forge"}},
		"a later ! brings one back": {ignore: map[string]string{".dockerignore": anywhere + "!.env\n"}, want: []string{".env"}},
		"the Dockerfile's own ignore file is the one read": {
			ignore: map[string]string{".dockerignore": anywhere, "platform/Dockerfile.dockerignore": "docs\n"},
			want:   []string{".env", "Dockerfile.dockerignore"}},
		"a correct one":                       {ignore: map[string]string{".dockerignore": anywhere}},
		"a correct one beside the Dockerfile": {ignore: map[string]string{"platform/Dockerfile.dockerignore": anywhere}},
	} {
		t.Run(name, func(t *testing.T) {
			repo, project := contextRepository(t, tc.ignore)
			t.Chdir(project)
			writeInput(t, repo, ".env", "TOKEN=secret\n")
			writeInput(t, repo, "platform/.forge/state/build-prod.json", "{}")
			writeInput(t, repo, "platform/.env.example", "TOKEN=\n")

			_, err := checkServiceDockerContext(context.Background(), project, "server",
				&DockerBuild{Context: "..", Dockerfile: "Dockerfile"})
			if tc.want == nil {
				if err != nil {
					t.Fatalf("want it accepted: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("want it refused")
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error lacks %q:\n%v", want, err)
				}
			}
			if strings.Contains(err.Error(), ".env.example") {
				t.Errorf("a committed placeholder is not a secret:\n%v", err)
			}
		})
	}
}

// A context inside the project is judged as before, ignore file or none.
func TestCheckServiceDockerContext_AContextInsideTheProjectIsNotJudged(t *testing.T) {
	_, project := contextRepository(t, nil)
	writeInput(t, project, ".env", "TOKEN=secret\n")
	for _, contextPath := range []string{"", "."} {
		warning, err := checkServiceDockerContext(context.Background(), project, "svc", &DockerBuild{Context: contextPath})
		if err != nil || warning != "" {
			t.Errorf("context %q: warning %q, err %v, want neither", contextPath, warning, err)
		}
	}
}

// Generated files are often gitignored on purpose, so they are named, not
// refused.
func TestCheckServiceDockerContext_WarnsOfGitignoredFilesItWouldSend(t *testing.T) {
	repo, project := contextRepository(t, map[string]string{".dockerignore": anywhere})
	writeInput(t, repo, "server/gen/a.h", "generated")
	writeInput(t, repo, "server/gen/b.h", "generated")

	warning, err := checkServiceDockerContext(context.Background(), project, "server", &DockerBuild{Context: ".."})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"2 gitignored file(s)", "server/gen/a.h", "server/gen/b.h"} {
		if !strings.Contains(warning, want) {
			t.Errorf("warning lacks %q: %q", want, warning)
		}
	}
}

// git collapses a wholly ignored directory to its name, and fails when asked
// from beneath one.
func TestCheckServiceDockerContext_WarnsOfAContextInsideAnIgnoredDirectory(t *testing.T) {
	repo, project := contextRepository(t, nil)
	writeInput(t, repo, "server/gen/deep/a.h", "generated")

	warning, err := checkServiceDockerContext(context.Background(), project, "server", &DockerBuild{Context: "../server/gen/deep"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(warning, "1 gitignored file(s)") || !strings.Contains(warning, "a.h") {
		t.Errorf("warning = %q, want it to name a.h", warning)
	}
}

// A release reuses an earlier image only when its declared inputs are
// unchanged, so those must reach what a repository-root context reaches.
func TestDockerReleaseBuild_AnEditOutsideTheProjectRebuilds(t *testing.T) {
	f := newDockerReleaseFixture(t)
	repo, project := contextRepository(t, map[string]string{".dockerignore": anywhere})
	f.projDir = project
	t.Chdir(project)
	w := f.workload(func(d *DockerBuild) { d.Context, d.Inputs = "..", []string{"../server/**"} })

	f.cut("v1", w, buildOptions{})
	if second := f.cut("v2", w, buildOptions{}); !second.upToDate || f.runs != 1 {
		t.Fatalf("unchanged: upToDate=%v runs=%d, want v1's image reused", second.upToDate, f.runs)
	}
	writeInput(t, repo, "server/main.c", "int main(void) { return 1; }\n")
	if third := f.cut("v3", w, buildOptions{}); third.upToDate || f.runs != 2 {
		t.Fatalf("edited outside the project: upToDate=%v runs=%d, want a build", third.upToDate, f.runs)
	}

	// Inputs that name nothing out there could not notice such an edit.
	blind := f.workload(func(d *DockerBuild) { d.Context = ".."; d.Inputs = []string{"Dockerfile"} })
	f.cut("v4", blind, buildOptions{})
	if fifth := f.cut("v5", blind, buildOptions{}); fifth.upToDate || f.runs != 4 {
		t.Errorf("inputs inside the project only: upToDate=%v runs=%d, want every release built", fifth.upToDate, f.runs)
	}
}
