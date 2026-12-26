//go:build e2e

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/adminaction"
)

// TestE2ENightlyAdminActionRPCBuilds: in a freshly scaffolded project an rpc
// declaring (forge.v1.method).admin, with a (forge.v1.admin_field) request
// field, lands in gen/forge_admin_actions/<service>.json (which
// adminaction.ReadManifest reads back) and in procedures_gen.go's
// AdminProcedures and AdminOnlyProcedures, internal/app/admin_listener.go is
// scaffolded and the default root runs its AdminListener, and the project
// builds. A project born with no action has no manifest directory, empty
// admin tables and no admin listener.
func TestE2ENightlyAdminActionRPCBuilds(t *testing.T) {
	t.Parallel() // independent project in its own t.TempDir; binary shared via sync.Once
	forgeBin := buildforgeBinary(t)
	dir := t.TempDir()

	runCmd(t, dir, forgeBin, "project", "new", "adminapp", "--mod", "example.com/adminapp", "--service", "widget")
	projectDir := filepath.Join(dir, "adminapp")
	addCorpusForgePkgReplace(t, projectDir)

	if _, err := os.Stat(filepath.Join(projectDir, filepath.FromSlash(adminaction.ManifestDir))); !os.IsNotExist(err) {
		t.Errorf("a project with no action has %s (stat: %v)", adminaction.ManifestDir, err)
	}
	adminListener := filepath.Join(projectDir, "internal", "app", "admin_listener.go")
	if _, err := os.Stat(adminListener); !os.IsNotExist(err) {
		t.Errorf("a project with no action has internal/app/admin_listener.go (stat: %v)", err)
	}
	procedures := filepath.Join(projectDir, "internal", "middleware", "procedures_gen.go")
	if src := readFileE2E(t, procedures); !strings.Contains(src, "var AdminProcedures = map[string]struct{}{}") {
		t.Errorf("a project with no action lacks the empty AdminProcedures table:\n%s", src)
	}

	protoPath := filepath.Join(projectDir, "proto", "services", "widget", "v1", "widget.proto")
	src := readFileE2E(t, protoPath)
	const anchor = "  // TODO: Add your RPC methods here.\n"
	if !strings.Contains(src, anchor) {
		t.Fatalf("widget.proto has no %q anchor — fixture is stale:\n%s", anchor, src)
	}
	src = strings.Replace(src, anchor, `  // Recalls a gizmo from every customer that bought it.
  rpc RecallGizmo(RecallGizmoRequest) returns (RecallGizmoResponse) {
    option (forge.v1.method) = {
      admin: {roles: ["support"], confirm: ADMIN_CONFIRM_TYPED}
      activity: {none: "an e2e fixture"}
    };
  }
`, 1) + `
// RecallGizmoRequest names the gizmo to recall.
message RecallGizmoRequest {
  // The gizmo's name.
  string name = 1 [(forge.v1.admin_field) = {label: "Gizmo"}];
}
// RecallGizmoResponse counts the recalled orders.
message RecallGizmoResponse {
  // How many orders were recalled.
  int32 recalled = 1;
}
`
	if err := os.WriteFile(protoPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	runCmd(t, projectDir, forgeBin, "scaffold")
	runCmd(t, projectDir, forgeBin, "generate")

	m, found, err := adminaction.ReadManifest(os.DirFS(projectDir))
	if err != nil || !found || len(m.Actions) != 1 {
		t.Fatalf("ReadManifest = %+v, found %v, %v", m, found, err)
	}
	a := m.Actions[0]
	if a.Procedure != "/services.widget.v1.WidgetService/RecallGizmo" || a.Label != "Recall gizmo" || a.Confirm != adminaction.ConfirmTyped ||
		len(a.Fields) != 1 || a.Fields[0].Label != "Gizmo" || !strings.Contains(string(a.RequestSchema), "The gizmo's name.") {
		t.Errorf("manifest action = %+v", a)
	}
	got := readFileE2E(t, procedures)
	for _, want := range []string{"WidgetServiceRecallGizmoProcedure: {}, // services.widget.v1.WidgetService/RecallGizmo — admin", "var AdminOnlyProcedures"} {
		if !strings.Contains(got, want) {
			t.Errorf("procedures_gen.go lacks %q:\n%s", want, got)
		}
	}
	if src := readFileE2E(t, adminListener); !strings.Contains(src, "func NewAdminListener(d AdminListenerDeps) (*AdminListener, error)") {
		t.Errorf("internal/app/admin_listener.go lacks the provider:\n%s", src)
	}
	if graph := readFileE2E(t, filepath.Join(projectDir, "internal", "app", "graph_gen.go")); !strings.Contains(graph, "AdminListener *AdminListener") {
		t.Errorf("the default root does not run the admin listener:\n%s", graph)
	}
	runCmd(t, projectDir, "go", "build", "./...")
}
