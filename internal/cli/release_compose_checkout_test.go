package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
)

// One refusal covers three states of the checkout. A clean one without an
// origin remote must not read as a dirty one.
func TestCompositionCheckoutRefusalNamesItsReason(t *testing.T) {
	testkit.Slow(t, "execs git")
	dir := t.TempDir()
	const refused = "snapshot composition requires a clean resolved source checkout: "
	check := func(state, want string) {
		t.Helper()
		_, provenance, err := prepareCompositionCheckout(t.Context(), dir, "prod")
		if want == "" {
			if err != nil || provenance.Repo != "github.com/acme/app" {
				t.Fatalf("%s: repo %q, err %v", state, provenance.Repo, err)
			}
			return
		}
		if err == nil || !strings.HasPrefix(err.Error(), refused+want) {
			t.Fatalf("%s: got %v, want %q", state, err, refused+want)
		}
	}
	check("no repository", "it is not a git checkout with a commit")
	initGitRepo(t, dir, map[string]string{"main.go": "package main\n"})
	check("clean, no remote", "it has no origin remote")
	if out, err := exec.Command("git", "-C", dir, "remote", "add", "origin", "https://github.com/acme/app.git").CombinedOutput(); err != nil {
		t.Fatalf("git remote add: %v\n%s", err, out)
	}
	check("clean, with a remote", "")
	if err := os.WriteFile(filepath.Join(dir, "new.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	check("an untracked file", "it has uncommitted or untracked changes")
}
