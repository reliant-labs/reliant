package cli

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/kclplugin"
	"github.com/reliant-labs/forge/internal/kclrender"
	"github.com/reliant-labs/forge/pkg/adminaction"
	"github.com/reliant-labs/forge/pkg/release"
)

// renderAdminActions renders a one-workload env that delivers through a
// control plane with the given `admin_actions = ...` expression ("" for none)
// through the seam `forge env shape` uses, and returns the decoded entities.
func renderAdminActions(t *testing.T, decl string) *KCLEntities {
	t.Helper()
	if testing.Short() {
		t.Skip("-short: renders KCL; runs in task test")
	}
	dir := t.TempDir()
	if decl != "" {
		decl = "admin_actions = " + decl
	}
	files := map[string]string{
		"kcl.mod": "[package]\nname = \"adminactions\"\nedition = \"v0.11.0\"\nversion = \"0.0.1\"\n",
		"main.k": `import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    ` + decl + `
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})
`,
	}
	for f, c := range files {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	kclplugin.Register()
	out, err := kclrender.Run(dir, dir, nil)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	e, err := parseKCLEntities(out)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	return e
}

// Admin actions, end to end: KCL -> render contract -> shape field. Until the
// release carries a manifest, the policy is recorded with no actions.
func TestAdminActionsReachTheShape(t *testing.T) {
	e := renderAdminActions(t, `forge.AdminActions {
        enabled = True
        roles = {support = forge.AdminRole {members = ["bo@acme.test", "ana@acme.test"]}, billing = forge.AdminRole {org_roles = ["admin"]}}
        approvals = forge.Approvals {mode = "enforce", required = 1, requester_counts = False, approver_roles = ["admin"]}
        impersonation = True
        rate_per_minute = 12
        bulk_max_rows = 40
        key_generation = 3
        actions = {"OrderService.RefundOrder" = forge.AdminActionPolicy {roles = ["billing"], bulk_max_rows = 5}}
    }`)
	no := false
	five := 5
	if want := map[string]release.AdminActionPolicy{"OrderService.RefundOrder": {Enabled: true, Roles: []string{"billing"}, BulkMaxRows: &five}}; !reflect.DeepEqual(e.AdminActions.Actions, want) {
		t.Errorf("overrides:\n got %+v\nwant %+v", e.AdminActions.Actions, want)
	}
	got, err := shapeAdminActionsOf(e, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := &release.ShapeAdminActions{
		Enabled: true, Port: release.DefaultAdminPort, Impersonation: true, RatePerMinute: 12, BulkMaxRows: 40, KeyGeneration: 3,
		Roles: map[string]release.ShapeAdminRole{
			"support": {Members: []string{"ana@acme.test", "bo@acme.test"}},
			"billing": {OrgRoles: []string{"admin"}},
		},
		Approvals: &release.ShapeApprovals{Mode: release.DeliveryEnforce, Required: 1, Approvers: []string{}, ApproverRoles: []string{"admin"}, RequesterCounts: &no},
		Actions:   []release.ShapeAdminAction{},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("shape:\n got %+v\nwant %+v", got, want)
	}
	if err := (release.Shape{AdminActions: got}).Validate(); err != nil {
		t.Errorf("the rendered declaration does not validate: %v", err)
	}

	// With a manifest, the overrides join it, and one naming no action of
	// it is refused at projection.
	joined, err := shapeAdminActionsOf(e, &release.AdminActionsManifest{Digest: "sha256:" + rep64('e'), Actions: []release.AdminActionDecl{{
		Action:    adminaction.Action{Procedure: "/acme.orders.v1.OrderService/RefundOrder", Service: "acme.orders.v1.OrderService", Roles: []string{"support"}, BulkMaxRows: 100},
		Workloads: []string{"api"},
	}}})
	if err != nil || len(joined.Actions) != 1 || !reflect.DeepEqual(joined.Actions[0].Roles, []string{"billing"}) || joined.Actions[0].BulkMaxRows != 5 {
		t.Fatalf("joined = %+v, %v", joined, err)
	}
	_, err = shapeAdminActionsOf(e, &release.AdminActionsManifest{Digest: "sha256:" + rep64('e'), Actions: []release.AdminActionDecl{}})
	if err == nil || !errors.Is(err, release.ErrInvalid) || !strings.Contains(err.Error(), "OrderService.RefundOrder") {
		t.Fatalf("an override naming no action: %v", err)
	}
}

// An env that leaves admin actions unset, or disabled, records none: the
// shape is the one it recorded before them.
func TestAdminActionsOffRecordsNothing(t *testing.T) {
	for name, decl := range map[string]string{
		"unset":    "",
		"disabled": `forge.AdminActions {roles = {support = forge.AdminRole {members = ["ana@acme.test"]}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			e := renderAdminActions(t, decl)
			if e.AdminActions != nil {
				t.Errorf("the render recorded %+v", e.AdminActions)
			}
			if got, err := shapeAdminActionsOf(e, nil); got != nil || err != nil {
				t.Errorf("shape = %+v, %v", got, err)
			}
		})
	}
}

// forge.AdminActions {enabled = True} renders the defaults Go holds.
func TestAdminActionsDefaultsAgreeWithKCL(t *testing.T) {
	e := renderAdminActions(t, `forge.AdminActions {enabled = True}`)
	got, err := shapeAdminActionsOf(e, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Port != release.DefaultAdminPort || got.RatePerMinute != release.DefaultAdminRatePerMinute ||
		got.BulkMaxRows != release.DefaultAdminBulkMaxRows || got.KeyGeneration != 1 || got.Impersonation || got.Approvals != nil {
		t.Errorf("defaults drifted: %+v", got)
	}
}
