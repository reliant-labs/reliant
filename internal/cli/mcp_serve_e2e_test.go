//go:build e2e

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestE2ENightlyMCPOptedInRPCBuilds: an rpc opted in with (forge.v1.method).mcp
// lands in the generated tool table (middleware.MCPTools, filled at package
// init by one mcp_tools_<service>_gen.go per serving service), the scaffolded
// API listener hands that table to /mcp, and the project builds. A project
// born with no opted-in rpc gets the empty table, no per-service file and the
// same providers.go line, and builds too.
func TestE2ENightlyMCPOptedInRPCBuilds(t *testing.T) {
	t.Parallel() // independent project in its own t.TempDir; binary shared via sync.Once
	forgeBin := buildforgeBinary(t)
	dir := t.TempDir()

	runCmd(t, dir, forgeBin, "project", "new", "mcpapp", "--mod", "example.com/mcpapp", "--service", "widget")
	projectDir := filepath.Join(dir, "mcpapp")
	addCorpusForgePkgReplace(t, projectDir)

	providers := readFileE2E(t, filepath.Join(projectDir, "internal", "app", "providers.go"))
	if !strings.Contains(strings.Join(strings.Fields(providers), " "), "Tools: middleware.MCPTools(),") {
		t.Fatalf("providers.go does not hand the API listener the MCP table:\n%s", providers)
	}
	middlewareDir := filepath.Join(projectDir, "internal", "middleware")
	if table := readFileE2E(t, filepath.Join(middlewareDir, "mcp_tools.go")); strings.Contains(table, "Procedure:") {
		t.Errorf("a project with no opted-in rpc has a non-empty table:\n%s", table)
	}
	if perService, _ := filepath.Glob(filepath.Join(middlewareDir, "mcp_tools_*_gen.go")); len(perService) > 0 {
		t.Errorf("a project with no opted-in rpc has per-service MCP tool files: %v", perService)
	}

	protoPath := filepath.Join(projectDir, "proto", "services", "widget", "v1", "widget.proto")
	src := readFileE2E(t, protoPath)
	const anchor = "  // TODO: Add your RPC methods here.\n"
	if !strings.Contains(src, anchor) {
		t.Fatalf("widget.proto has no %q anchor — fixture is stale:\n%s", anchor, src)
	}
	src = strings.Replace(src, anchor, `  // Look up a gizmo's status by name.
  rpc LookupGizmo(LookupGizmoRequest) returns (LookupGizmoResponse) {
    option idempotency_level = NO_SIDE_EFFECTS;
    option (forge.v1.method) = {mcp: true};
  }
`, 1) + "\nmessage LookupGizmoRequest { string name = 1; }\nmessage LookupGizmoResponse { string status = 1; }\n"
	if err := os.WriteFile(protoPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	runCmd(t, projectDir, forgeBin, "scaffold")
	runCmd(t, projectDir, forgeBin, "generate")

	table := readFileE2E(t, filepath.Join(middlewareDir, "mcp_tools_widget_gen.go"))
	for _, want := range []string{`"widget_lookup_gizmo"`, "LookupGizmoProcedure", "ReadOnly:"} {
		if !strings.Contains(table, want) {
			t.Errorf("mcp_tools_widget_gen.go lacks %q:\n%s", want, table)
		}
	}
	runCmd(t, projectDir, "go", "build", "./...")

	// What the listener is handed is the registered value, not a file: print
	// middleware.MCPTools from a program in the project, so the per-service
	// init() is proven to have filled it.
	dumpDir := filepath.Join(projectDir, "hack", "mcpdump")
	if err := os.MkdirAll(dumpDir, 0o755); err != nil {
		t.Fatal(err)
	}
	const dump = `package main

import (
	"fmt"

	"example.com/mcpapp/internal/middleware"
)

func main() {
	for _, tool := range middleware.MCPTools() {
		fmt.Printf("%s %s read_only=%t\n", tool.Name, tool.Procedure, tool.ReadOnly)
	}
}
`
	if err := os.WriteFile(filepath.Join(dumpDir, "main.go"), []byte(dump), 0o644); err != nil {
		t.Fatal(err)
	}
	got := strings.TrimSpace(runCmdStdout(t, projectDir, "go", "run", "./hack/mcpdump"))
	if want := "widget_lookup_gizmo /services.widget.v1.WidgetService/LookupGizmo read_only=true"; got != want {
		t.Errorf("middleware.MCPTools = %q, want %q", got, want)
	}
}
