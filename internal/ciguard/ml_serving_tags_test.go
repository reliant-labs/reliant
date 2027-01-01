package ciguard

import (
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	yaml "gopkg.in/yaml.v3"
)

// Read the workflow and source files in-process so this guard remains cache-sound
// under -short, without compiling or running the cluster-dependent ML test.
func TestMLServingE2EBuildCoverage(t *testing.T) {
	t.Parallel()
	var wf struct {
		Jobs map[string]struct {
			Steps []struct {
				Name string `yaml:"name"`
				Run  string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	raw, err := os.ReadFile(ciWorkflow)
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, step := range wf.Jobs["lint"].Steps {
		if step.Name != "go vet -tags e2e" {
			continue
		}
		found = true
		if !strings.Contains(step.Run, `go vet -tags e2e,ml_serving_e2e "${pkgs[@]}"`) {
			t.Error("e2e vet must compile tagged packages with both e2e and ml_serving_e2e")
		}
	}
	if !found {
		t.Fatal("lint job has no e2e vet step")
	}

	suite, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "e2e-suite.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(suite), `go test -c -ldflags=-w -tags e2e -o "$dist/e2e.test" ./internal/cli/`) {
		t.Error("ordinary e2e suite must still compile internal/cli with e2e alone")
	}

	dir := filepath.Join("..", "cli")
	const mlFile = "ml_serving_k3d_e2e_test.go"
	src, err := os.ReadFile(filepath.Join(dir, mlFile))
	if err != nil {
		t.Fatal(err)
	}
	file, err := parser.ParseFile(token.NewFileSet(), mlFile, src, 0)
	if err != nil {
		t.Fatal(err)
	}
	found = false
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Name.Name == "TestE2EMLServingKServeCPU" {
			found = true
		}
	}
	if !found {
		t.Fatal("guarded file no longer declares TestE2EMLServingKServeCPU")
	}

	for _, tc := range []struct {
		name string
		tags []string
		ml   bool
	}{
		{"ordinary", []string{"e2e"}, false},
		{"opt-in", []string{"e2e", "ml_serving_e2e"}, true},
		{"ml tag alone", []string{"ml_serving_e2e"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := build.Default
			ctx.BuildTags = tc.tags
			for _, check := range []struct {
				file string
				want bool
			}{
				{mlFile, tc.ml},
				{"account_settings_e2e_test.go", tc.name != "ml tag alone"},
			} {
				got, err := ctx.MatchFile(dir, check.file)
				if err != nil {
					t.Fatal(err)
				}
				if got != check.want {
					t.Errorf("%s with tags %v: included = %v, want %v", check.file, tc.tags, got, check.want)
				}
			}
		})
	}
}
