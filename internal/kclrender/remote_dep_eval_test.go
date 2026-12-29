package kclrender_test

// A kcl.mod dependency that is not a local path — git here, resolved the same
// way as OCI and registry ones — is resolved by the pinned KCL CLI (internal/kclmod)
// and rendered. Its progress ("cloning ...", "downloading ...") must stay off
// stdout: stdout carries the evaluated value, and kpm, which forge linked
// through v1.14, once handed callers `cloning '...'` ahead of the JSON.

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/kclrender"
	"github.com/reliant-labs/forge/internal/kclvendor"
	"github.com/reliant-labs/forge/internal/toolfetch"
)

func TestRunResolvesAGitDependencyWithProgressOffStdout(t *testing.T) {
	if testing.Short() {
		t.Skip("evaluates KCL and runs git and the KCL CLI; runs in task test")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	if _, ok := toolfetch.Find(toolfetch.KCL); !ok {
		if _, err := exec.LookPath("kcl"); err != nil {
			t.Skip("the KCL CLI is not installed (forge tools install kcl)")
		}
	}
	t.Cleanup(kclvendor.SetCacheDirForTest(t.TempDir()))
	pkgHome := t.TempDir()
	t.Setenv("KCL_PKG_PATH", pkgHome)

	// A local git repo stands in for a registry, so the CLI has something to
	// fetch and the test needs no network.
	dep := t.TempDir()
	write := func(root, rel, body string) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(dep, "kcl.mod", "[package]\nname = \"fakedep\"\nedition = \"v0.11.0\"\nversion = \"0.0.1\"\n")
	write(dep, "main.k", "greeting = \"hi\"\n")
	for _, args := range [][]string{
		{"init", "-q"}, {"add", "-A"},
		{"-c", "user.email=t@t", "-c", "user.name=t", "commit", "-qm", "i"},
		{"tag", "v0.0.1"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dep
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	proj := t.TempDir()
	write(proj, "deploy/kcl/kcl.mod", "[package]\nname = \"p\"\nedition = \"v0.11.0\"\nversion = \"0.0.1\"\n\n[dependencies]\nfakedep = { git = \"file://"+filepath.ToSlash(dep)+"\", tag = \"v0.0.1\" }\n")
	write(proj, "deploy/kcl/dev/main.k", "import fakedep\nx = fakedep.greeting\n")

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	realStdout := os.Stdout
	os.Stdout = w
	out, runErr := kclrender.Run(proj, filepath.Join(proj, "deploy", "kcl", "dev"), []string{"env=dev"})
	os.Stdout = realStdout
	w.Close()
	leaked, _ := io.ReadAll(r)

	if runErr != nil {
		t.Fatalf("render: %v", runErr)
	}
	if !strings.Contains(string(out), `"hi"`) {
		t.Fatalf("dependency was not resolved: %s", out)
	}
	if len(leaked) != 0 {
		t.Errorf("dependency progress leaked onto stdout: %q", leaked)
	}
}
