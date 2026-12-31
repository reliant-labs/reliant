package cli

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/connectmajor"
	"github.com/reliant-labs/forge/internal/goexec"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// buildConnectPlugin builds protoc-gen-connect-go of major m into dir: a real
// binary, so `go version -m` reports the major it was built from.
func buildConnectPlugin(t *testing.T, m connectmajor.Major, dir string) string {
	t.Helper()
	bin := filepath.Join(dir, "protoc-gen-connect-go"+exeSuffix())
	cmd := exec.Command("go", "build", "-o", bin, m.PluginModule())
	cmd.Env = goexec.Env("GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build %s: %v\n%s", m.PluginModule(), err, out)
	}
	return bin
}

// pathWithoutProtoTools is PATH with gobin first and every directory holding a
// codegen tool removed, so a test sees only the tools it put there.
func pathWithoutProtoTools(gobin string) string {
	dirs := []string{gobin}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if !slices.ContainsFunc(requiredProtoTools, func(tool protoTool) bool {
			_, err := os.Stat(filepath.Join(dir, tool.Binary+exeSuffix()))
			return err == nil
		}) {
			dirs = append(dirs, dir)
		}
	}
	return strings.Join(dirs, string(os.PathListSeparator))
}

// recordInstalls stubs `go install`, returning the specs it was asked for.
func recordInstalls(t *testing.T) *[]string {
	t.Helper()
	prev := goInstallPinned
	t.Cleanup(func() { goInstallPinned = prev })
	var specs []string
	goInstallPinned = func(_ context.Context, spec, dir string) error {
		specs = append(specs, spec)
		fakeTool(t, dir, spec)
		return nil
	}
	return &specs
}

// `project new` picks the connect-go major from the project it just wrote, not
// from where it was run, and replaces no tool the machine already has: the
// scaffold's generate run has already decided what it will run.
func TestNewProjectPluginStepReplacesNothing(t *testing.T) {
	testkit.Slow(t, "builds protoc-gen-connect-go with the go toolchain")
	plugin := buildConnectPlugin(t, connectmajor.V2, t.TempDir())
	v2Plugin, err := os.ReadFile(plugin)
	if err != nil {
		t.Fatal(err)
	}
	v2Spec := connectmajor.V2.PluginModule() + "@latest"
	for name, tc := range map[string]struct {
		cwdGoMod  string // "" runs outside any module
		project   string // the new project's go.mod
		installed bool   // the three tools are in the Go bin directory
		offPath   bool   // ... which is not on PATH
		install   []string
	}{
		"v2 plugin on PATH, run outside any project": {project: v2ProjectGoMod, installed: true},
		"v2 plugin on PATH, run inside a v1 project": {cwdGoMod: v1ProjectGoMod, project: v2ProjectGoMod, installed: true},
		"new v1 project beside a v2 plugin keeps it": {project: v1ProjectGoMod, installed: true},
		"a Go bin directory that is not on PATH":     {project: v2ProjectGoMod, installed: true, offPath: true},
		"nothing installed: the new project's major": {cwdGoMod: v1ProjectGoMod, project: v2ProjectGoMod, install: []string{
			"google.golang.org/protobuf/cmd/protoc-gen-go@latest", v2Spec, "golang.org/x/tools/cmd/goimports@latest"}},
	} {
		t.Run(name, func(t *testing.T) {
			gobin, project, cwd := t.TempDir(), t.TempDir(), t.TempDir()
			writeGoModIn(t, project, tc.project)
			if tc.cwdGoMod != "" {
				writeGoModIn(t, cwd, tc.cwdGoMod)
			}
			held := map[string][]byte{}
			if tc.installed {
				held["protoc-gen-go"], held["goimports"] = []byte("theirs"), []byte("theirs")
				held["protoc-gen-connect-go"] = v2Plugin
			}
			for tool, body := range held {
				if err := os.WriteFile(filepath.Join(gobin, tool+exeSuffix()), body, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("GOBIN", gobin)
			onPath := gobin
			if tc.offPath {
				onPath = t.TempDir()
			}
			t.Setenv("PATH", pathWithoutProtoTools(onPath))
			t.Chdir(cwd)
			specs := recordInstalls(t)
			prev := bootstrapGenerate
			t.Cleanup(func() { bootstrapGenerate = prev })
			bootstrapGenerate = func(string, bool) error { return nil }

			_, err := finalizeNewProject(context.Background(), newFinalizeInput{
				targetPath: project, kind: config.ProjectKindService, bufPlugins: "local",
				markerPath: filepath.Join(project, "marker"),
			})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(*specs, tc.install) {
				t.Errorf("installed %q, want %q", *specs, tc.install)
			}
			for tool, body := range held {
				got, err := os.ReadFile(filepath.Join(gobin, tool+exeSuffix()))
				if err != nil || !bytes.Equal(got, body) {
					t.Errorf("%s in the Go bin directory was replaced (err %v)", tool, err)
				}
			}
		})
	}
}

// `forge tools install` replaces the other major's plugin for a project that
// says which it wants. Elsewhere, the v1 default is no reason to.
func TestToolsInstallKeepsAV2PluginUnlessAGoModAsksForV1(t *testing.T) {
	testkit.Slow(t, "builds protoc-gen-connect-go with the go toolchain")
	gobin := t.TempDir()
	buildConnectPlugin(t, connectmajor.V2, gobin)
	t.Setenv("GOBIN", gobin)
	t.Setenv("PATH", pathWithoutProtoTools(gobin))
	for name, tc := range map[string]struct {
		goMod    string
		replaces bool
	}{
		"outside any module":        {},
		"a module without connect":  {goMod: "module example.com/tool\n\ngo 1.26\n"},
		"a project that requires 1": {goMod: v1ProjectGoMod, replaces: true},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.goMod != "" {
				writeGoModIn(t, dir, tc.goMod)
			}
			t.Chdir(dir)
			// Records without writing: the v2 binary serves the next case.
			prev := goInstallPinned
			t.Cleanup(func() { goInstallPinned = prev })
			installs := 0
			goInstallPinned = func(_ context.Context, spec, stage string) error {
				installs++
				return os.WriteFile(filepath.Join(stage, "protoc-gen-connect-go"+exeSuffix()), []byte(spec), 0o755)
			}
			original, err := os.ReadFile(filepath.Join(gobin, "protoc-gen-connect-go"+exeSuffix()))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				_ = os.WriteFile(filepath.Join(gobin, "protoc-gen-connect-go"+exeSuffix()), original, 0o755)
			})
			if err := runToolsInstall(context.Background(), ".", "", false, "protoc-gen-connect-go"); err != nil {
				t.Fatal(err)
			}
			if (installs > 0) != tc.replaces {
				t.Errorf("installs = %d, want replaced = %v", installs, tc.replaces)
			}
		})
	}
}
