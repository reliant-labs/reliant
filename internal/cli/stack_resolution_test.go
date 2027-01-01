package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/config"
)

func TestNestedStackTemplateAdoptionAndDockerfile(t *testing.T) {
	for _, write := range []bool{false, true} {
		t.Run(map[bool]string{false: "maintained", true: "written"}[write], func(t *testing.T) {
			root := writeAppTree(t, map[string]string{
				"api/package.json": `{"dependencies":{"express":"^4.0.0"},"scripts":{"start":"node server.js"}}`,
				"api/server.js":    `require("express")().listen(3000)`,
			})
			units := stackTemplateUnits(root)
			if len(units) != 1 || units[0].Dir != "api" {
				t.Fatalf("units = %+v", units)
			}
			var out bytes.Buffer
			if err := detectDockerfiles(&out, root, units, false, false); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), "FROM ") {
				t.Fatalf("Dockerfile not printed: %s", &out)
			}
			d := &appDetection{}
			if err := d.fromStackTemplates(root, units, write, false); err != nil {
				t.Fatal(err)
			}
			if len(d.spec.Workloads) != 1 || d.spec.Workloads[0].Build.Context != "api" {
				t.Fatalf("adoption = %+v", d.spec.Workloads)
			}
			if write {
				if _, err := os.Stat(filepath.Join(root, "api", "Dockerfile")); err != nil {
					t.Fatal(err)
				}
			} else {
				if d.spec.Workloads[0].Build.Stack != units[0].Build.Template {
					t.Fatal("maintained stack lost")
				}
				if err := detectDockerfiles(&out, root, units, true, false); err != nil {
					t.Fatal(err)
				}
				if _, err := os.Stat(filepath.Join(root, "api", "Dockerfile")); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestStackDockerfileGitSourceContext(t *testing.T) {
	project := t.TempDir()
	source := writeAppTree(t, map[string]string{
		"package.json": `{"dependencies":{"express":"^4.0.0"},"scripts":{"start":"node server.js"}}`,
		"server.js":    `require("express")().listen(3000)`,
	})
	units := stackTemplateUnits(source)
	if len(units) != 1 {
		t.Fatalf("units = %+v", units)
	}
	writeOverrides(t, project, map[string]string{"github.com/acme/api": source})
	d := &DockerBuild{Stack: units[0].Build.Template, ContextSource: &config.GitSource{Repo: "github.com/acme/api", Ref: "v1.2.3"}}
	if err := resolveDockerBuildSources(context.Background(), project, "api", d); err != nil {
		t.Fatal(err)
	}
	if d.ContextDir != source || d.DockerfilePath != "" {
		t.Fatalf("resolved = %+v", d)
	}
	if err := resolveStackDockerfile(project, "api", d); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(d.DockerfilePath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "FROM ") || !strings.HasPrefix(d.DockerfilePath, filepath.Join(project, stackDockerfileDir)) {
		t.Fatalf("rendered Dockerfile = %s: %s", d.DockerfilePath, body)
	}
	if _, err := os.Stat(filepath.Join(source, "Dockerfile")); !os.IsNotExist(err) {
		t.Fatalf("source modified: %v", err)
	}
}
