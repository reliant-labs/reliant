package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A project that composes by hand disowns internal/app/compose.go, and no
// forge run edits a disowned file. `forge scaffold package` in such a project
// (the control plane) still promised "forge generate ... wires
// internal/<name> into internal/app/compose.go": nothing was wired, and the
// author's hand-wiring with New then failed `forge lint --tracing`. These
// tests pin the truthful message on every surface: the --dry-run plan, the
// scaffold summary, and the note after the generate run.

// packageWiringFixture is a service project in a temp dir (the working
// directory for the test) with an internal/app/compose.go that imports
// nothing of the project, disowned when disown is set.
func packageWiringFixture(t *testing.T, disown bool) string {
	t.Helper()
	dir := t.TempDir()
	orig, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(orig) })
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("forge.yaml", []byte("name: testproject\nmodule_path: example.com/testproject\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	markServiceProject(t, dir)
	writeWiringFile(t, filepath.Join(dir, "internal", "app", "compose.go"), "package app\n\nfunc NewComponents() {}\n")
	if disown {
		writeWiringFile(t, filepath.Join(dir, ".forge", "disowned.json"),
			`{"files": {"internal/app/compose.go": {"reason": "composed by hand", "disowned_at": "2026-06-22T00:30:00Z"}}}`)
	}
	return dir
}

func writeWiringFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

const wiredClaim = "into internal/app/compose.go"

func TestPackageDryRun_DisownedComposeIsNotClaimedWired(t *testing.T) {
	packageWiringFixture(t, true)
	cmd := newTestPackageNewCmd("")
	cmd.Flags().Bool("dry-run", false, "")
	_ = cmd.Flags().Set("dry-run", "true")
	out := captureStdout(t, func() {
		if err := cmd.RunE(cmd, []string{"credentialrequest"}); err != nil {
			t.Fatalf("runPackageNew(--dry-run): %v", err)
		}
	})
	if strings.Contains(out, wiredClaim) {
		t.Errorf("the plan claims generate wires the package into a disowned compose.go:\n%s", out)
	}
	for _, want := range []string{"disowned", "credentialrequest.NewInstrumented(deps)"} {
		if !strings.Contains(out, want) {
			t.Errorf("the plan does not say %q:\n%s", want, out)
		}
	}
}

func TestPackageDryRun_OwnedComposeIsClaimedWired(t *testing.T) {
	packageWiringFixture(t, false)
	cmd := newTestPackageNewCmd("")
	cmd.Flags().Bool("dry-run", false, "")
	_ = cmd.Flags().Set("dry-run", "true")
	out := captureStdout(t, func() {
		if err := cmd.RunE(cmd, []string{"credentialrequest"}); err != nil {
			t.Fatalf("runPackageNew(--dry-run): %v", err)
		}
	})
	if !strings.Contains(out, "wires internal/credentialrequest "+wiredClaim) {
		t.Errorf("the plan no longer says generate wires the package into compose.go:\n%s", out)
	}
}

func TestPackageSummary_DisownedComposeNamesNewInstrumented(t *testing.T) {
	packageWiringFixture(t, true)
	cmd := newTestPackageNewCmd("")
	out := captureStdout(t, func() {
		if err := cmd.RunE(cmd, []string{"credentialrequest"}); err != nil {
			t.Fatalf("runPackageNew: %v", err)
		}
	})
	if strings.Contains(out, "compose.go is wired by") {
		t.Errorf("the summary claims generate wires a disowned compose.go:\n%s", out)
	}
	for _, want := range []string{"will not wire it", "internal/app/compose.go is disowned", "credentialrequest.NewInstrumented(deps)"} {
		if !strings.Contains(out, want) {
			t.Errorf("the summary does not say %q:\n%s", want, out)
		}
	}
}

func TestReportPackageWiring(t *testing.T) {
	dir := packageWiringFixture(t, true)

	out := captureStdout(t, func() { reportPackageWiring(dir, "credentials/vault") })
	for _, want := range []string{
		"did not wire internal/credentials/vault",
		"internal/app/compose.go is disowned",
		"vault.NewInstrumented(vault.Deps{...})",
		"forge-tracing-contract-uninstrumented",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the unwired note does not say %q:\n%s", want, out)
		}
	}

	// A construction anywhere in internal/app — compose.go or a file beside
	// it — is wiring, and a test file is not.
	writeWiringFile(t, filepath.Join(dir, "internal", "app", "compose_test.go"),
		"package app\n\nimport _ \"example.com/testproject/internal/credentials/vault\"\n")
	if out := captureStdout(t, func() { reportPackageWiring(dir, "credentials/vault") }); out == "" {
		t.Error("an import from a _test.go file counted as wiring")
	}
	writeWiringFile(t, filepath.Join(dir, "internal", "app", "compose_platform.go"),
		"package app\n\nimport vault \"example.com/testproject/internal/credentials/vault\"\n\nvar _ vault.Service\n")
	if out := captureStdout(t, func() { reportPackageWiring(dir, "credentials/vault") }); out != "" {
		t.Errorf("a wired package still printed the unwired note:\n%s", out)
	}
}
