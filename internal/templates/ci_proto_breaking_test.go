package templates

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

type protoBreakingStep struct {
	Name string            `yaml:"name"`
	ID   string            `yaml:"id"`
	If   string            `yaml:"if"`
	Uses string            `yaml:"uses"`
	Run  string            `yaml:"run"`
	With map[string]string `yaml:"with"`
}

func renderProtoBreakingSteps(t *testing.T) []protoBreakingStep {
	t.Helper()
	content, err := CITemplates("github").Render("proto-breaking.yml.tmpl", CIWorkflowData{PermContents: "read"})
	if err != nil {
		t.Fatalf("render proto-breaking.yml: %v", err)
	}
	var wf struct {
		Jobs map[string]struct {
			Steps []protoBreakingStep `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(content, &wf); err != nil {
		t.Fatalf("invalid YAML: %v\n%s", err, content)
	}
	return wf.Jobs["buf-breaking"].Steps
}

// proto-breaking.yml checks breaking changes and nothing else.
//
// bufbuild/buf-action@v1 defaults to running lint, format, breaking, push and
// archive, and to posting a PR comment. Under this workflow's `contents: read`
// the comment failed every PR ("Resource not accessible by integration"), and
// the format step duplicated pre-commit's `buf format` with a second, noisier
// failure (houndersclub PR #1). Input names are buf-action's own, from its
// action.yml.
func TestProtoBreakingWorkflow_BreakingOnly(t *testing.T) {
	var buf *protoBreakingStep
	steps := renderProtoBreakingSteps(t)
	for i := range steps {
		if strings.HasPrefix(steps[i].Uses, "bufbuild/buf-action@") {
			buf = &steps[i]
		}
	}
	if buf == nil {
		t.Fatal("no bufbuild/buf-action step")
	}
	var directional *protoBreakingStep
	for i := range steps {
		if steps[i].Name == "Check directional proto compatibility" {
			directional = &steps[i]
		}
	}
	if directional == nil || directional.If != buf.If || !strings.Contains(directional.Run, "buf breaking --against") {
		t.Fatal("buf-action must be followed by a baseline-aware compatibility gate with the same condition")
	}
	for input, want := range map[string]string{
		"breaking":   "false",
		"lint":       "false",
		"format":     "false",
		"push":       "false",
		"archive":    "false",
		"pr_comment": "false",
	} {
		if got := buf.With[input]; got != want {
			t.Errorf("buf-action input %s = %q, want %q", input, got, want)
		}
	}
	if !strings.Contains(buf.With["breaking_against"], "github.base_ref") {
		t.Errorf("breaking_against = %q, want it to compare against the PR's base branch", buf.With["breaking_against"])
	}
	if buf.If == "" {
		t.Error("buf-action runs unconditionally, so the first PR that introduces protos fails with `had no .proto files`")
	}
}

// Exercise the rendered gate with real buf findings, not name-based lint.
func TestProtoBreakingWorkflow_DirectionalIdempotency(t *testing.T) {
	if testing.Short() {
		t.Skip("executes buf against temporary modules")
	}
	for _, tool := range []string{"buf", "jq", "bash"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " not on PATH")
		}
	}
	var script string
	for _, step := range renderProtoBreakingSteps(t) {
		if step.Name == "Check directional proto compatibility" {
			script = step.Run
		}
	}
	if script == "" {
		t.Fatal("missing directional compatibility check")
	}
	for _, tc := range []struct {
		name, before, after string
		pass                bool
	}{
		{"Health gains GET", "", "NO_SIDE_EFFECTS", true},
		{"Health loses GET", "NO_SIDE_EFFECTS", "", false},
		{"Health loses idempotency", "IDEMPOTENT", "", false},
		{"Health changes guarantee", "IDEMPOTENT", "NO_SIDE_EFFECTS", false},
		{"Health gains idempotency", "", "IDEMPOTENT", true},
		{"Health unchanged", "NO_SIDE_EFFECTS", "NO_SIDE_EFFECTS", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			module := func(level string) string {
				dir := t.TempDir()
				option := ""
				if level != "" {
					option = "option idempotency_level = " + level + ";"
				}
				proto := "syntax = \"proto3\"; package test.v1; message Request {} message Response {} service Service { rpc Health(Request) returns (Response) { " + option + " } }"
				for path, text := range map[string]string{"buf.yaml": "version: v2\nmodules:\n  - path: .\nbreaking:\n  use:\n    - FILE\n", "service.proto": proto} {
					if err := os.WriteFile(filepath.Join(dir, path), []byte(text), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				return dir
			}
			before, after := module(tc.before), module(tc.after)
			run := strings.ReplaceAll(script, ".git#branch=origin/${BASE_REF}", before)
			cmd := exec.Command("bash", "-c", run)
			cmd.Dir = after
			out, err := cmd.CombinedOutput()
			if (err == nil) != tc.pass {
				t.Fatalf("pass=%v, error=%v\n%s", tc.pass, err, out)
			}
		})
	}
}

// The first PR that introduces protos has no base to break. buf fails that
// comparison with `Module "path: "proto"" had no .proto files`, which is not
// a breaking change — so the check must pass with a notice, and must still
// run on every PR after it.
func TestProtoBreakingWorkflow_SkipsWhenBaseHasNoProtos(t *testing.T) {
	if testing.Short() {
		t.Skip("builds git repositories")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	var probe *protoBreakingStep
	steps := renderProtoBreakingSteps(t)
	for i := range steps {
		if steps[i].ID == "base" {
			probe = &steps[i]
		}
	}
	if probe == nil {
		t.Fatal("no step with id `base` deciding whether the base branch has protos")
	}

	for _, c := range []struct {
		name       string
		baseProtos bool
		want       string
	}{
		{"first proto PR: base has none", false, "has_protos=false"},
		{"later PR: base has protos", true, "has_protos=true"},
	} {
		t.Run(c.name, func(t *testing.T) {
			// origin: the base branch. clone: what actions/checkout leaves.
			origin := t.TempDir()
			git := func(dir string, args ...string) {
				t.Helper()
				cmd := exec.Command("git", args...)
				cmd.Dir = dir
				cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("git %v: %v\n%s", args, err, out)
				}
			}
			git(origin, "init", "-q", "-b", "main")
			if err := os.WriteFile(filepath.Join(origin, "README"), []byte("x\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if c.baseProtos {
				if err := os.MkdirAll(filepath.Join(origin, "proto", "a", "v1"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(origin, "proto", "a", "v1", "a.proto"), []byte("syntax = \"proto3\";\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			git(origin, "add", "-A")
			git(origin, "commit", "-qm", "base")
			clone := filepath.Join(t.TempDir(), "clone")
			git(filepath.Dir(clone), "clone", "-q", origin, clone)

			outFile := filepath.Join(t.TempDir(), "github_output")
			cmd := exec.Command("bash", "-e", "-o", "pipefail", "-c", probe.Run)
			cmd.Dir = clone
			cmd.Env = append(os.Environ(), "BASE_REF=main", "GITHUB_OUTPUT="+outFile)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("probe step failed: %v\n%s", err, out)
			}
			got, err := os.ReadFile(outFile)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(got), c.want) {
				t.Errorf("probe wrote %q, want %q", got, c.want)
			}
		})
	}
}
