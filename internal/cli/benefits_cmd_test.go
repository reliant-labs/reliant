package cli

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/benefits"
)

// The front door's promise: in a repo with no forge.yaml, `forge project
// benefits` offers only what works there (scope: any), each with a recipe
// and an estimate to quote, and counts the rest; in a forge project it offers
// every shipped benefit.
func TestBuildBenefitsReport(t *testing.T) {
	reg, err := benefits.Load()
	if err != nil {
		t.Fatal(err)
	}
	outside := buildBenefitsReport(reg, false, false, "", nil)
	if outside.ForgeProject || len(outside.Benefits) == 0 || outside.More == 0 {
		t.Fatalf("outside a forge project: got forge_project=%v, %d benefits, %d more; want false, some, some",
			outside.ForgeProject, len(outside.Benefits), outside.More)
	}
	for _, b := range outside.Benefits {
		if b.Scope != benefits.ScopeAny || b.Adopt == "" || b.Estimate == "" {
			t.Errorf("benefit %q offered outside a forge project without scope: any, a recipe and an estimate", b.ID)
		}
	}
	inside := buildBenefitsReport(reg, true, false, "", nil)
	if !inside.ForgeProject || inside.More != 0 || len(inside.Benefits) != len(outside.Benefits)+outside.More {
		t.Errorf("in a forge project: %d benefits, %d more; want every shipped one (%d) and none more",
			len(inside.Benefits), inside.More, len(outside.Benefits)+outside.More)
	}
	if all := buildBenefitsReport(reg, false, true, "", nil); len(all.Benefits) != len(inside.Benefits) || all.More != 0 {
		t.Errorf("--all outside a forge project: %d benefits, %d more; want %d and none more", len(all.Benefits), all.More, len(inside.Benefits))
	}
	for _, b := range buildBenefitsReport(reg, true, false, "run", nil).Benefits {
		if b.Category != "run" {
			t.Errorf("--category run returned %q from %q", b.ID, b.Category)
		}
	}
}

// Dogfood e3d99762: in a repo with no Go module (a Swift app, Deno edge
// functions) the front door listed Go-only rows (pgtest, slow tests, test
// budgets, tracing, svcerr, ...) as working "in this repo as it is", and none
// of the any-stack entry points (security scan, gate run, heartbeats, obs init
// --lang, presets, --kind any/observe). Rows needing a stack the repo lacks
// are now listed apart, and those entry points are offered.
func TestBenefitsCmd_ARepoWithNoGoModuleIsNotOfferedGoRows(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"project.yml":                      "name: App\n",
		"backend/functions/hello/index.ts": "Deno.serve(() => new Response('hi'));\n",
		"node_modules/x/package.json":      "{}",
	} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir)
	var out strings.Builder
	cmd := newBenefitsCmd()
	cmd.SetArgs([]string{"--json"})
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	var rep benefitsReport
	if err := json.Unmarshal([]byte(out.String()), &rep); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if rep.ForgeProject || len(rep.Stacks) != 0 {
		t.Fatalf("forge_project=%v stacks=%v; want false and none (node_modules is not the repo's package)", rep.ForgeProject, rep.Stacks)
	}
	offered := map[string]bool{}
	for _, b := range rep.Benefits {
		offered[b.ID] = true
		if len(b.Needs) > 0 {
			t.Errorf("%q needs %v and is offered to a repo with neither", b.ID, b.Needs)
		}
	}
	other := map[string]bool{}
	for _, b := range rep.OtherStacks {
		other[b.ID] = true
	}
	for _, id := range []string{"pgtest-real-postgres", "slow-test-enforcement", "test-budget", "lint-rules-tracing", "svcerr-redaction", "node-telemetry"} {
		if offered[id] || !other[id] {
			t.Errorf("%q: offered=%v, listed apart=%v; want it listed apart", id, offered[id], other[id])
		}
	}
	for _, id := range []string{"security-scan-any-repo", "gate-run-any-check", "heartbeats-external-jobs", "otel-bootstrap-any-language", "deploy-presets", "adopt-any-stack", "migration-safety", "record-deploys"} {
		if !offered[id] {
			t.Errorf("%q is not offered to a repo with no Go module", id)
		}
	}

	// A Go module two directories down is a Go repo.
	if err := os.MkdirAll(filepath.Join(dir, "services", "api"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "services", "api", "go.mod"), []byte("module x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reg, err := benefits.Load()
	if err != nil {
		t.Fatal(err)
	}
	stacks := repoStacks(dir)
	if !stacks[benefits.StackGo] || stacks[benefits.StackNode] {
		t.Fatalf("stacks = %v, want go only", stacks)
	}
	goRepo := buildBenefitsReport(reg, false, false, "", stacks)
	for _, b := range goRepo.OtherStacks {
		if b.ID == "pgtest-real-postgres" {
			t.Error("a repo with a Go module had pgtest listed apart")
		}
	}

	// The text names the missing stack instead of listing the rows as working.
	var text strings.Builder
	if err := writeBenefits(&text, reg, buildBenefitsReport(reg, false, false, "", map[benefits.Stack]bool{}), false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text.String(), "These need a stack this repo does not have:") ||
		!strings.Contains(text.String(), "in a Go module: ") || !strings.Contains(text.String(), "One security scan, any repo") {
		t.Errorf("text:\n%s", text.String())
	}
}

// The MCP `benefits` tool answers for the directory it is pointed at.
func TestMCP_BenefitsForADirectoryWithNoForgeYAML(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name":"shop"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cs := connectMCP(t, dir)
	out, isErr := callMCP(t, cs, "benefits", map[string]any{"dir": dir})
	if isErr {
		t.Fatalf("benefits failed:\n%s", out)
	}
	var rep benefitsReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("benefits did not print JSON: %v\n%s", err, out)
	}
	if rep.ForgeProject {
		t.Error("a directory with no forge.yaml reported as a forge project")
	}
	if len(rep.Benefits) == 0 {
		t.Fatal("no benefits offered to a repo with no forge.yaml")
	}
	for _, b := range rep.Benefits {
		if b.Scope != benefits.ScopeAny {
			t.Errorf("benefit %q (scope %q) offered to a repo with no forge.yaml", b.ID, b.Scope)
		}
	}
}

// A project-root lookup that fails is the command's error, not a quiet "not
// a forge project" answered with the any-repo catalog.
func TestBenefitsCmd_ALookupFailureIsAnError(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "gone")
	if err := os.Mkdir(gone, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(gone)
	if err := os.Remove(gone); err != nil {
		if runtime.GOOS == "windows" {
			t.Skip("host resource missing: Windows cannot remove a process's working directory, so there is no removed cwd to look up from")
		}
		t.Fatal(err)
	}
	if _, err := os.Getwd(); err == nil {
		t.Skip("host resource missing: this OS still resolves a removed working directory")
	}
	cmd := newBenefitsCmd()
	cmd.SetArgs([]string{"--json"})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "finding the project root") {
		t.Fatalf("err = %v, want the lookup failure", err)
	}
}
