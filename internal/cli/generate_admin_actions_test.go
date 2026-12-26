package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"google.golang.org/protobuf/compiler/protogen"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/pluginpb"

	"github.com/reliant-labs/forge/internal/checksums"
	"github.com/reliant-labs/forge/internal/codegen"
	"github.com/reliant-labs/forge/pkg/adminaction"
)

// A project that declares no admin action gets no manifest, and the step
// runs no plugin (so it needs neither buf nor network).
func TestStepAdminActions_NoActionsWritesNothing(t *testing.T) {
	dir := t.TempDir()
	ctx := &pipelineContext{ProjectDir: dir, ModulePath: "example.com/x", Checksums: &checksums.FileChecksums{},
		DeclaredServices: mcpStepServices(nil)}
	if err := stepAdminActions(ctx); err != nil {
		t.Fatalf("stepAdminActions: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(adminaction.ManifestDir))); !os.IsNotExist(err) {
		t.Fatalf("a project with no action got %s (stat: %v)", adminaction.ManifestDir, err)
	}
}

// admin on a streaming rpc is refused before any plugin runs.
func TestStepAdminActions_RefusesStreaming(t *testing.T) {
	svcs := mcpStepServices(nil)
	svcs[0].Methods[0].ServerStreaming = true
	svcs[0].Methods[0].Admin = &codegen.MethodAdmin{Roles: []string{"support"}}
	ctx := &pipelineContext{ProjectDir: t.TempDir(), Checksums: &checksums.FileChecksums{}, DeclaredServices: svcs}
	if err := stepAdminActions(ctx); err == nil || !strings.Contains(err.Error(), "streaming") {
		t.Fatalf("stepAdminActions = %v, want a streaming refusal", err)
	}
}

// End to end with the real buf and the pinned plugin: the fixture protos
// (internal/codegen/testdata/admin_actions/proto) are compiled, their
// services extracted as the descriptor step extracts them, and the step
// writes exactly the manifest files internal/codegen's golden test pins, so
// the parse of (forge.v1.method).admin and (forge.v1.admin_field), the
// plugin's schemas and the projection agree. ReadManifest reads them back.
func TestStepAdminActions_EndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("runs buf and protoc-gen-connect-openapi (go-installed once); runs in task test")
	}
	if _, err := exec.LookPath("buf"); err != nil {
		t.Skip("buf is not on PATH")
	}
	dir := t.TempDir()
	fixture := filepath.Join("..", "codegen", "testdata", "admin_actions")
	mcpCopyTree(t, filepath.Join(fixture, "proto"), filepath.Join(dir, "proto"))
	mcpCopyTree(t, filepath.Join("..", "assets", "proto", "buf"), filepath.Join(dir, "proto", "buf"))
	mcpCopyTree(t, filepath.Join("..", "assets", "proto", "forge"), filepath.Join(dir, "proto", "forge"))
	if err := os.WriteFile(filepath.Join(dir, "buf.yaml"), []byte("version: v2\nmodules:\n  - path: proto\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	services := adminFixtureExtract(t, dir, "services/orders/v1/orders.proto", "services/users/v1/users.proto")
	ctx := &pipelineContext{ProjectDir: dir, ModulePath: "example.com/x", Checksums: &checksums.FileChecksums{}, DeclaredServices: services}
	if err := stepAdminActions(ctx); err != nil {
		t.Fatalf("stepAdminActions: %v", err)
	}

	goldens, err := filepath.Glob(filepath.Join(fixture, "golden", "*.json.golden"))
	if err != nil || len(goldens) == 0 {
		t.Fatalf("no goldens (%v)", err)
	}
	written, err := os.ReadDir(filepath.Join(dir, filepath.FromSlash(adminaction.ManifestDir)))
	if err != nil {
		t.Fatal(err)
	}
	if len(written) != len(goldens) {
		t.Errorf("wrote %d manifest files, want %d", len(written), len(goldens))
	}
	for _, g := range goldens {
		name := strings.TrimSuffix(filepath.Base(g), ".golden")
		got := mcpRead(t, filepath.Join(dir, filepath.FromSlash(adminaction.ManifestDir), name))
		if want := mcpRead(t, g); !bytes.Equal(got, want) {
			t.Errorf("%s from the compiled fixture differs from %s (the descriptor parse and the hand-built fixture disagree, or the plugin changed):\n%s", name, g, got)
		}
		if !checksums.IsTier1Target(adminaction.ManifestDir + "/" + name) {
			t.Errorf("%s is missing from the Tier-1 inventory, so the stale sweep could never remove it", name)
		}
	}

	m, found, err := adminaction.ReadManifest(os.DirFS(dir))
	if err != nil || !found || len(m.Actions) != 3 {
		t.Fatalf("ReadManifest = %d actions, found %v, %v", len(m.Actions), found, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "buf.gen.mcp.yaml")); !os.IsNotExist(err) {
		t.Error("the ephemeral buf template was left behind")
	}
}

// adminFixtureExtract compiles files under dir/proto with buf and extracts
// their services exactly as the descriptor step does (extractService).
func adminFixtureExtract(t *testing.T, dir string, files ...string) []codegen.ServiceDef {
	t.Helper()
	image := filepath.Join(t.TempDir(), "image.binpb")
	cmd := exec.Command("buf", "build", "--as-file-descriptor-set", "-o", image)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("buf build: %v\n%s", err, out)
	}
	var set descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(mcpRead(t, image), &set); err != nil {
		t.Fatal(err)
	}
	p, err := protogen.Options{}.New(&pluginpb.CodeGeneratorRequest{FileToGenerate: files, ProtoFile: set.GetFile()})
	if err != nil {
		t.Fatalf("protogen.New: %v", err)
	}
	var out []codegen.ServiceDef
	for _, name := range files {
		f := p.FilesByPath[name]
		if f == nil {
			t.Fatalf("buf built no %s", name)
		}
		for _, svc := range f.Services {
			out = append(out, extractService(f, svc))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
