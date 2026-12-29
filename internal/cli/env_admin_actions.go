package cli

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/reliant-labs/forge/internal/adminserve"
	"github.com/reliant-labs/forge/pkg/adminaction"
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

// adminActionsManifestFor is the release's admin actions as env e serves
// them: every action of projectDir's generated manifest
// (adminaction.ReadManifest), each with the env's workloads whose process
// serves its service (internal/adminserve). nil when the env does not
// enable admin actions; no actions (and no digest) when the project
// declares none, so an override in the env is refused as naming no action.
//
// It also holds the render to the same join: the workloads the render gave
// the admin port (kcl/render.k _admin_serves, from the forge_admin_serves
// binding) must be exactly those serving an action. They are computed from
// the same files by the same rule, so a difference is forge's defect, and
// recording a workload the cluster never opened the port on would send every
// operator call to a closed port.
func adminActionsManifestFor(projectDir string, e *KCLEntities) (*release.AdminActionsManifest, error) {
	if e == nil || e.AdminActions == nil || !e.AdminActions.Enabled {
		return nil, nil
	}
	p, err := adminserve.Load(projectDir)
	if err != nil {
		return nil, fmt.Errorf("admin actions: %w", err)
	}
	out := &release.AdminActionsManifest{Actions: []release.AdminActionDecl{}}
	servedBy := map[string][]string{}
	serving := map[string]bool{}
	for _, w := range e.Workloads {
		for _, svc := range p.Serves(adminServeWorkload(w)) {
			servedBy[svc] = append(servedBy[svc], w.Name)
			serving[w.Name] = true
		}
	}
	if err := checkAdminPortsAgree(e, serving); err != nil {
		return nil, err
	}
	if !p.Found {
		return out, nil
	}
	if out.Digest, err = adminaction.Digest(p.Manifest); err != nil {
		return nil, err
	}
	for _, a := range p.Manifest.Actions {
		ws := append([]string{}, servedBy[a.Service]...)
		sort.Strings(ws)
		out.Actions = append(out.Actions, release.AdminActionDecl{Action: a, Workloads: ws})
	}
	return out, nil
}

// adminServeWorkload is what internal/adminserve reads of w.
func adminServeWorkload(w WorkloadEntity) adminserve.Workload {
	out := adminserve.Workload{
		Name:    w.Name,
		Kind:    w.Kind,
		Built:   w.Build.Type != "",
		Runtime: w.Runtime.Type,
		Command: w.Spec.Command,
		Args:    w.Spec.Args,
	}
	if g := w.GoBuild(); g != nil {
		out.GoCmd = g.Cmd
	}
	return out
}

// checkAdminPortsAgree refuses a render whose workloads carrying the admin
// port (release.AdminPortName) are not exactly serving, the workloads the
// admin-action join says serve an action.
func checkAdminPortsAgree(e *KCLEntities, serving map[string]bool) error {
	var extra, missing []string
	for _, w := range e.Workloads {
		has := slices.ContainsFunc(w.Spec.Ports, func(p v1alpha1.Port) bool { return p.Name == release.AdminPortName })
		switch {
		case has && !serving[w.Name]:
			extra = append(extra, w.Name)
		case !has && serving[w.Name]:
			missing = append(missing, w.Name)
		}
	}
	if len(extra) == 0 && len(missing) == 0 {
		return nil
	}
	return fmt.Errorf("admin actions: the render and the admin-action join disagree on which workloads serve an action "+
		"(given the %s port but serving none: [%s]; serving one but not given the port: [%s]). "+
		"Both read gen/forge_admin_actions and gen/forge_service_catalog.json (or forge.processes.yaml) by one rule, so this is a forge defect: report it with `forge report-bug`",
		release.AdminPortName, strings.Join(extra, ", "), strings.Join(missing, ", "))
}

// projectAdminActions is the env's admin actions as its shape records them:
// shapeAdminActionsOf over adminActionsManifestFor.
func projectAdminActions(projectDir string, e *KCLEntities) (*release.ShapeAdminActions, error) {
	m, err := adminActionsManifestFor(projectDir, e)
	if err != nil {
		return nil, err
	}
	return shapeAdminActionsOf(e, m)
}

// shapeAdminActionsOf projects the env's admin actions: nil unless the env
// enables them, else its policy joined with manifest, the release's declared
// admin actions (adminActionsManifestFor; nil records the policy with no
// actions and leaves the per-action overrides unchecked).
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
