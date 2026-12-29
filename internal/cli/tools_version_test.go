package cli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
)

// The codegen tools are installed at the version go.mod resolves, not
// @latest. protoc-gen-go stamps its own version into every file it writes
// (`// protoc-gen-go v1.36.12`), so a verify-generated run whose plugin came
// from @latest reports every stub as drifted the day a new plugin release
// ships — a failure caused by the calendar, not by the code.
func TestResolveToolVersion_FromGoMod(t *testing.T) {
	testkit.Slow(t, "execs go")
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not on PATH")
	}
	dir := t.TempDir()
	goMod := "module example.com/p\n\ngo 1.24\n\nrequire google.golang.org/protobuf v1.36.12\n"
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOPROXY", "off")
	ctx := context.Background()

	protocGenGo := requiredProtoTools[0]
	if got := resolveToolVersion(ctx, dir, protocGenGo, ""); got != "v1.36.12" {
		t.Errorf("protoc-gen-go resolved to %q, want go.mod's v1.36.12", got)
	}
	// A module the graph does not contain falls back to latest rather than
	// failing the install.
	connect := requiredProtoTools[1]
	if got := resolveToolVersion(ctx, dir, connect, ""); got != "latest" {
		t.Errorf("a tool absent from go.mod resolved to %q, want latest", got)
	}
	// An explicit --version wins.
	if got := resolveToolVersion(ctx, dir, protocGenGo, "v1.30.0"); got != "v1.30.0" {
		t.Errorf("--version was ignored: got %q", got)
	}
}

// project new installs tools before entering the target directory.
func TestToolsInstallUsesTargetProjectConnectVersion(t *testing.T) {
	testkit.Slow(t, "execs go")
	project := t.TempDir()
	goMod := "module example.com/newproject\n\ngo 1.27\n\nrequire connectrpc.com/connect/v2 v2.2.0\n"
	if err := os.WriteFile(filepath.Join(project, "go.mod"), []byte(goMod), 0o644); err != nil {
		t.Fatal(err)
	}
	// Make installation fail before it can download anything.
	gobin := filepath.Join(t.TempDir(), "blocked")
	if err := os.WriteFile(gobin, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOBIN", gobin)
	prev := goListModuleVersion
	t.Cleanup(func() { goListModuleVersion = prev })
	goListModuleVersion = func(_ context.Context, dir, module string) (string, error) {
		if dir != project || module != "connectrpc.com/connect/v2" {
			t.Errorf("resolved version of %s in %s, want Connect v2 in %s", module, dir, project)
		}
		return "v2.2.0", nil
	}

	var err error
	out := captureStdout(t, func() {
		err = runToolsInstall(context.Background(), project, "", true, "protoc-gen-connect-go")
	})
	if err == nil || !strings.Contains(out, "go install connectrpc.com/connect/v2/cmd/protoc-gen-connect-go@v2.2.0") {
		t.Fatalf("install returned %v, output:\n%s", err, out)
	}
}
