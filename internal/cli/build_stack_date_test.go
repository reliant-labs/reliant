package cli

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/config"
)

// TestStackBuildPassesTheTimeOfTheBuild: forge's Go Dockerfile upgrades its
// base image's packages, and without a FORGE_DATE of its own a rebuild gets the
// earlier build's layer from docker's cache. A Dockerfile that does not
// declare the arg is not given one: it would only cost a stack its digest.
func TestStackBuildPassesTheTimeOfTheBuild(t *testing.T) {
	if testing.Short() {
		t.Skip("execs a fake docker and git; runs in task test")
	}
	goApp := map[string]string{"go.mod": "module example.com/api\n\ngo 1.26\n", "main.go": "package main\n\nimport _ \"net/http\"\n\nfunc main() {}\n"}
	pythonApp := map[string]string{
		"pyproject.toml": "[project]\nname = \"api\"\nversion = \"0.1.0\"\ndependencies = [\"fastapi\"]\n",
		"main.py":        "from fastapi import FastAPI\napp = FastAPI()\n",
	}
	own := maps.Clone(goApp)
	own["Dockerfile"] = "FROM scratch\nARG FORGE_DATE=unknown\n"
	for name, tc := range map[string]struct {
		files map[string]string
		build DockerBuild
		want  string // a pattern for every FORGE_DATE docker gets, "" for none
	}{
		"go":                       {goApp, DockerBuild{Stack: "go"}, `^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ$`},
		"go, with its own date":    {goApp, DockerBuild{Stack: "go", BuildArgs: map[string]string{"FORGE_DATE": "mine"}}, `^mine$`},
		"a stack without the step": {pythonApp, DockerBuild{Stack: "fastapi"}, ""},
		"a Dockerfile of its own":  {own, DockerBuild{}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			for f, body := range tc.files {
				if err := os.WriteFile(filepath.Join(root, f), []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			t.Chdir(root)
			t.Setenv("FORGE_STORAGE_POLICY", filepath.Join(t.TempDir(), "storage.json"))
			dockerLog := fakeDocker(t)
			d := tc.build
			if err := resolveStackDockerfile(root, "api", &d); err != nil {
				t.Fatal(err)
			}
			var res buildResult
			out := captureStdout(t, func() {
				res = buildServiceDocker(context.Background(), &config.ProjectConfig{Name: "p"}, "api", "api", &d, buildOptions{}, "", "v1")
			})
			if res.err != nil {
				t.Fatalf("buildServiceDocker: %v\n%s", res.err, out)
			}
			var ran string
			for _, line := range strings.Split(readTrim(t, dockerLog), "\n") {
				if strings.HasPrefix(line, "build ") {
					ran = line
				}
			}
			if ran == "" {
				t.Fatalf("docker build never ran:\n%s", readTrim(t, dockerLog))
			}
			var dates []string
			for _, arg := range strings.Fields(ran) {
				if v, ok := strings.CutPrefix(arg, "FORGE_DATE="); ok {
					dates = append(dates, v)
				}
			}
			if tc.want == "" {
				if len(dates) != 0 {
					t.Errorf("docker got FORGE_DATE %q, want none: %s", dates, ran)
				}
			} else if len(dates) != 1 || !regexp.MustCompile(tc.want).MatchString(dates[0]) {
				t.Errorf("docker got FORGE_DATE %q, want one matching %s: %s", dates, tc.want, ran)
			}
		})
	}
}
