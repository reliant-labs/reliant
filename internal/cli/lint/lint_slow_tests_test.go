package lint

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/linter/slowtest"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// The lane end to end on a real module: the analyzer's finding comes back
// with a module-relative file:line, and a `forge:lint-disable-next-line`
// directive with a reason silences it like any other forge lint rule.
func TestSlowTestsLaneReportsAndHonoursSuppression(t *testing.T) {
	testkit.Slow(t, "loads a scratch module through `go list`")
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.com/m\n\ngo 1.22\n")
	write("m.go", "package m\n")
	write("m_test.go", `package m

import (
	"os/exec"
	"testing"
)

func TestBuilds(t *testing.T) {
	_ = exec.Command("go", "build", "./...").Run()
}

// forge:lint-disable-next-line forge-slow-test-unmarked: measured at 40ms; the repo is t.TempDir
func TestInitsRepo(t *testing.T) {
	_ = exec.Command("git", "init", t.TempDir()).Run()
}
`)
	t.Chdir(dir)

	findings, err := runSlowTestAnalysis(context.Background(), []string{"./..."})
	if err != nil {
		t.Fatal(err)
	}
	// TestBuilds is unmarked and its `go build` reads the module behind the
	// test cache's back; TestInitsRepo's unmarked finding is suppressed and
	// its git runs in a temp dir, which the cache rule leaves alone.
	if len(findings) != 2 {
		t.Fatalf("got %d findings, want 2 (TestBuilds, twice; TestInitsRepo is suppressed): %+v", len(findings), findings)
	}
	for _, f := range findings {
		if f.File != "m_test.go" || f.Line != 8 || !strings.Contains(f.Message, "TestBuilds") {
			t.Errorf("finding = %+v, want one at m_test.go:8 naming TestBuilds", f)
		}
		switch f.Rule {
		case slowtest.RuleUnmarked:
			if !strings.Contains(f.Remediation, "testkit.Slow") {
				t.Errorf("remediation does not say how to mark the test: %q", f.Remediation)
			}
		case slowtest.RuleCacheUnsound:
			for _, fix := range []string{"testkit.Inputs", "testkit.DeclareInputs", "testkit.Uncached", "ci.test.uncached"} {
				if !strings.Contains(f.Remediation, fix) {
					t.Errorf("remediation does not name %s: %q", fix, f.Remediation)
				}
			}
		default:
			t.Errorf("unexpected rule %s: %+v", f.Rule, f)
		}
	}
	if findings[0].Rule == findings[1].Rule {
		t.Errorf("want one finding of each rule, got %s twice", findings[0].Rule)
	}
}
