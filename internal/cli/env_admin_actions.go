package cli

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/reliant-labs/forge/pkg/deploy"
	"github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
	"github.com/reliant-labs/forge/pkg/release"
)

// AdminActionsEntity is Bundle.admin_actions as the render records it
// (kcl/schema.k _render_admin_actions): the env's admin-actions policy and its
// per-action overrides, keyed "Service.Method" or "pkg.Service/Method". The
// render emits it only when the env enables admin actions.
type AdminActionsEntity struct {
	// Enabled is true: the render omits a disabled declaration.
	Enabled bool `json:"enabled"`
	// Port is the admin listener's port (forge-admin), never routed.
	Port int `json:"port"`
	// Roles are the app roles operators hold in this env, keyed by role.
	Roles map[string]release.ShapeAdminRole `json:"roles,omitempty"`
	// Approvals is the rule every mutating action needs here, nil for none.
	Approvals *release.ShapeApprovals `json:"approvals,omitempty"`
	// Impersonation lets an action declaring impersonate run as a user.
	Impersonation bool `json:"impersonation"`
	// RatePerMinute limits one operator in this env.
	RatePerMinute int `json:"rate_per_minute"`
	// BulkMaxRows caps one bulk run, over the proto's cap.
	BulkMaxRows int `json:"bulk_max_rows"`
	// KeyGeneration is the env's operator-key generation.
	KeyGeneration int `json:"key_generation"`
	// Actions are the per-action overrides, keyed "Service.Method" or
	// "pkg.Service/Method".
	Actions map[string]release.AdminActionPolicy `json:"actions,omitempty"`
}

// shapeAdminActionsOf projects the env's admin actions: nil unless the env
// enables them, else its policy joined with manifest, the release's declared
// admin actions (nil while the release carries no manifest: the policy is
// recorded with no actions, and the per-action overrides wait for one).
func shapeAdminActionsOf(e *KCLEntities, manifest *release.AdminActionsManifest) (*release.ShapeAdminActions, error) {
	if e == nil || e.AdminActions == nil || !e.AdminActions.Enabled {
		return nil, nil
	}
	a := e.AdminActions
	return release.ResolveAdminActions(&release.ShapeAdminActions{
		Enabled:       true,
		Port:          a.Port,
		Roles:         a.Roles,
		Approvals:     a.Approvals,
		Impersonation: a.Impersonation,
		RatePerMinute: a.RatePerMinute,
		BulkMaxRows:   a.BulkMaxRows,
		KeyGeneration: a.KeyGeneration,
	}, a.Actions, manifest)
}

// refuseRoutedAdminPort refuses a render in which any object of the
// applyable stream — a raw forge.Manifests route or Ingress included, which
// the KCL route check cannot see — routes traffic to a workload's internal
// admin port (forge-admin). Nothing to judge unless the env enables admin
// actions.
func refuseRoutedAdminPort(data []byte, admin *AdminActionsEntity) error {
	if admin == nil || !admin.Enabled {
		return nil
	}
	var doc struct {
		Manifests []map[string]any `json:"manifests"`
		Workloads []struct {
			Name string `json:"name"`
			Spec struct {
				Ports []struct {
					Name string `json:"name"`
				} `json:"ports"`
			} `json:"spec"`
		} `json:"workloads"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("parse kcl json: %w", err)
	}
	var services []string
	for _, w := range doc.Workloads {
		for _, p := range w.Spec.Ports {
			if p.Name == release.AdminPortName {
				services = append(services, w.Name)
			}
		}
	}
	if routed := deploy.AdminPortRoutes(doc.Manifests, admin.Port, services); len(routed) > 0 {
		return fmt.Errorf("%s routed by %s: %w. The admin listener serves the control plane's operators only; route the workload's own port",
			release.AdminPortName, strings.Join(routed, ", "), v1alpha1.ErrAdminPortRouted)
	}
	return nil
}
