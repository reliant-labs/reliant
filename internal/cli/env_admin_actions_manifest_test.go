package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/adminserve"
	"github.com/reliant-labs/forge/internal/kclplugin"
	"github.com/reliant-labs/forge/internal/kclrender"
	"github.com/reliant-labs/forge/pkg/adminaction"
	"github.com/reliant-labs/forge/pkg/release"
	"github.com/reliant-labs/forge/pkg/servicecatalog"
)

const (
	refundOrder = "/acme.orders.v1.OrderService/RefundOrder"
	deleteUser  = "/acme.users.v1.UserService/DeleteUser"
)

// fixtureAdminAction is a manifest entry as `forge generate` writes it.
func fixtureAdminAction(procedure, label string, roles ...string) adminaction.Action {
	svc, method, _ := strings.Cut(strings.TrimPrefix(procedure, "/"), "/")
	req := json.RawMessage(`{"type":"object","description":"Refunds < 10 & > 0.","properties":{"orderId":{"type":"string","description":"The order."}}}`)
	resp := json.RawMessage(`{"type":"object","properties":{"card":{"type":"string","x-forge-redact":true}}}`)
	return adminaction.Action{
		ID: svc + "." + method, Procedure: procedure, Service: svc, Method: method, Audience: "user",
		Label: label, Help: "Runs " + label + ".", Roles: roles, Subject: "orders",
		Fields:  []adminaction.Field{{Name: "order_id", JSONName: "orderId", FromRow: "id", Hidden: true}},
		Confirm: adminaction.ConfirmTyped, Reason: adminaction.ReasonRequired, DryRun: true, Mutating: true, BulkMaxRows: 20,
		RequestSchema: req, ResponseSchema: resp, SchemaDigest: adminaction.SchemaDigest(req, resp),
	}
}

// adminFixtureProject writes a project (forge.yaml naming the binary acme)
// whose generated manifest declares actions (nil: none, no manifest
// directory) and whose service catalog says the binary's `server` process
// serves OrderService and UserService, and its `web` process WebService. Its
// one env is main.k, the workloads given.
func adminFixtureProject(t *testing.T, actions []adminaction.Action, admin, workloads string) string {
	t.Helper()
	dir := t.TempDir()
	write := func(rel string, data []byte) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("forge.yaml", []byte("name: acme\nmodule_path: example.com/acme\n"))
	bySvc := map[string][]adminaction.Action{}
	for _, a := range actions {
		bySvc[a.Service] = append(bySvc[a.Service], a)
	}
	for svc, as := range bySvc {
		raw, err := adminaction.Encode(adminaction.Manifest{Schema: adminaction.ManifestSchema, Actions: as})
		if err != nil {
			t.Fatal(err)
		}
		write(adminaction.ManifestDir+"/"+adminaction.ManifestFileName(svc), raw)
	}
	serve := func(svc string) servicecatalog.Serve {
		return servicecatalog.Serve{Component: "C", Service: svc, RouteSet: "UserRoutes", Audience: "user", Resolution: "declared_route_set"}
	}
	catalog, err := json.Marshal(servicecatalog.Catalog{
		Schema: servicecatalog.Schema, Module: "example.com/acme",
		Processes: []servicecatalog.Process{
			{ID: "example.com/acme#server", Root: "Server", Command: []string{"server"}, Components: []string{}, Clients: []string{},
				Serves: []servicecatalog.Serve{serve("acme.orders.v1.OrderService"), serve("acme.users.v1.UserService")}},
			{ID: "example.com/acme#web", Root: "Web", Command: []string{"web"}, Components: []string{}, Clients: []string{},
				Serves: []servicecatalog.Serve{serve("acme.web.v1.WebService")}},
		},
		Services: []servicecatalog.Service{}, Components: []servicecatalog.Component{}, Bindings: []servicecatalog.Binding{},
		Clients: []servicecatalog.Client{}, Diagnostics: []servicecatalog.Diagnostic{},
	})
	if err != nil {
		t.Fatal(err)
	}
	write(servicecatalog.GeneratedPath, catalog)
	write("kcl.mod", []byte("[package]\nname = \"acme\"\nedition = \"v0.11.0\"\nversion = \"0.0.1\"\n"))
	write("main.k", []byte(`import forge
import forge.workloads as fw

_prod = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-prod", connected_cluster = "acme-prod"}
_build = forge.GoBuild {cmd = "./cmd/acme"}
_on = forge.OnCluster {target = _prod}

output = forge.render(forge.Bundle {
    project = "acme"
    control_plane = forge.ControlPlane {}
    admin_actions = forge.AdminActions {
        enabled = True
        roles = {support = forge.AdminRole {members = ["ana@acme.test"]}}
        `+admin+`
    }
    workloads = [`+workloads+`]
})
`))
	return dir
}

const (
	apiWorkload    = `fw.Workload {name = "api", image = "ghcr.io/acme/acme", build = _build, args = ["server"], ports = [fw.Port {name = "http", port = 8080, expose = True}], runtime = _on}`
	webWorkload    = `fw.Workload {name = "web", image = "ghcr.io/acme/acme", build = _build, args = ["web"], ports = [fw.Port {name = "http", port = 8081}], runtime = _on}`
	toolsWorkload  = `fw.Workload {name = "tools", image = "ghcr.io/acme/acme", build = _build, command = ["/app/acmectl"], args = ["server"], ports = [fw.Port {name = "http", port = 8082}], runtime = _on}`
	workerWorkload = `fw.Workload {name = "jobs", kind = "worker", image = "ghcr.io/acme/acme", build = _build, args = ["server"], runtime = _on}`
	api2Workload   = `fw.Workload {name = "api-canary", image = "ghcr.io/acme/acme", build = _build, args = ["server"], ports = [fw.Port {name = "http", port = 8080}], runtime = _on}`
)

// renderAdminProject renders the fixture project's env the way every forge
// render does (kclrender.Run derives forge_admin_serves from the project
// unless dArgs binds it) and projects its admin actions.
func renderAdminProject(t *testing.T, dir string, dArgs ...string) (*KCLEntities, *release.ShapeAdminActions, error) {
	t.Helper()
	if testing.Short() {
		t.Skip("-short: renders KCL; runs in task test")
	}
	kclplugin.Register()
	out, err := kclrender.Run(dir, dir, dArgs)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	e, err := parseKCLEntities(out)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	m, err := adminActionsManifestFor(dir, e)
	if err != nil {
		return e, nil, err
	}
	shape, err := shapeAdminActionsOf(e, m)
	return e, shape, err
}

func hasAdminPort(e *KCLEntities, workload string) bool {
	for _, w := range e.Workloads {
		if w.Name == workload {
			for _, p := range w.Spec.Ports {
				if p.Name == release.AdminPortName {
					return true
				}
			}
		}
	}
	return false
}

// THE JOIN, end to end: a project's generated manifest and service catalog
// -> the render (forge_admin_serves) -> the release shape. Each action is
// recorded with its whole manifest entry and the one workload whose process
// serves its service; only that workload gets the admin port, and a
// service running another process (web) or another binary (tools), and a
// worker, get none. This is also where the KCL half of the rule
// (kcl/render.k _admin_serves_action) is held to the Go half
// (adminserve.Project.Serves): adminActionsManifestFor refuses any
// difference.
func TestAdminActionsShapeFromTheProjectManifest(t *testing.T) {
	actions := []adminaction.Action{fixtureAdminAction(refundOrder, "Refund order", "support"), fixtureAdminAction(deleteUser, "Delete user", "support")}
	dir := adminFixtureProject(t, actions, "", strings.Join([]string{apiWorkload, webWorkload, toolsWorkload, workerWorkload}, "\n        "))
	e, got, err := renderAdminProject(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"api": true, "web": false, "tools": false, "jobs": false} {
		if hasAdminPort(e, name) != want {
			t.Errorf("workload %s has the admin port: %v, want %v", name, !want, want)
		}
	}
	m, _, _ := adminaction.ReadManifest(os.DirFS(dir))
	if digest, _ := adminaction.Digest(m); got.ManifestDigest != digest {
		t.Errorf("manifest_digest %q, want %q", got.ManifestDigest, digest)
	}
	if len(got.Actions) != 2 {
		t.Fatalf("actions = %+v", got.Actions)
	}
	refund, ok := got.Action(refundOrder)
	if !ok || refund.Workload != "api" || refund.Label != "Refund order" || refund.Help != "Runs Refund order." ||
		refund.Confirm != adminaction.ConfirmTyped || !refund.DryRun || !refund.Mutating || refund.Fields[0].FromRow != "id" ||
		!strings.Contains(string(refund.RequestSchema), "The order.") || refund.BulkMaxRows != 20 {
		t.Errorf("refund = %+v", refund)
	}
	if err := (release.Shape{AdminActions: got}).Validate(); err != nil {
		t.Errorf("the projected declaration does not validate: %v", err)
	}
}

// The refusals at projection: an action nothing in the env serves, one
// served twice, and an override naming no action — each unless the env
// disables the action.
func TestAdminActionsShapeRefusals(t *testing.T) {
	refund := []adminaction.Action{fixtureAdminAction(refundOrder, "Refund order", "support")}
	for name, tc := range map[string]struct {
		actions   []adminaction.Action
		admin     string
		workloads []string
		want      string
		workload  string // when it projects: the refund action's workload
	}{
		"no workload serves it":          {actions: refund, workloads: []string{webWorkload}, want: "is served by no workload of this env"},
		"two workloads serve it":         {actions: refund, workloads: []string{apiWorkload, api2Workload}, want: "is served by 2 workloads (api, api-canary)"},
		"an override naming no action":   {actions: refund, admin: `actions = {"OrderService.Refund" = forge.AdminActionPolicy {enabled = False}}`, workloads: []string{apiWorkload}, want: `names "OrderService.Refund"`},
		"an override, no action at all":  {admin: `actions = {"OrderService.RefundOrder" = forge.AdminActionPolicy {enabled = False}}`, workloads: []string{apiWorkload}, want: "no admin action this release declares"},
		"disabled, served by none":       {actions: refund, admin: `actions = {"OrderService.RefundOrder" = forge.AdminActionPolicy {enabled = False}}`, workloads: []string{webWorkload}},
		"disabled, served by two":        {actions: refund, admin: `actions = {"OrderService.RefundOrder" = forge.AdminActionPolicy {enabled = False}}`, workloads: []string{apiWorkload, api2Workload}},
		"served by api, on the worker's": {actions: refund, workloads: []string{apiWorkload, workerWorkload}, workload: "api"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := adminFixtureProject(t, tc.actions, tc.admin, strings.Join(tc.workloads, "\n        "))
			_, got, err := renderAdminProject(t, dir)
			if tc.want != "" {
				if err == nil || !errors.Is(err, release.ErrInvalid) || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("err = %v, want a refusal naming %q", err, tc.want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if a, _ := got.Action(refundOrder); a.Workload != tc.workload {
				t.Errorf("refund workload = %q, want %q", a.Workload, tc.workload)
			}
		})
	}
}

// A project that declares no action binds nothing: no workload gets the
// admin port, and the env records its policy with no actions and no digest.
func TestAdminActionsNoManifestOpensNoPort(t *testing.T) {
	dir := adminFixtureProject(t, nil, "", apiWorkload)
	e, got, err := renderAdminProject(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	if hasAdminPort(e, "api") {
		t.Error("a project declaring no action gave api the admin port")
	}
	if got == nil || len(got.Actions) != 0 || got.ManifestDigest != "" {
		t.Errorf("shape = %+v", got)
	}
}

// The guard: a render whose admin ports disagree with the join (here, a
// caller binding forge_admin_serves to the wrong process) is refused rather
// than recorded, naming both sides.
func TestAdminActionsRefuseARenderTheJoinDisagreesWith(t *testing.T) {
	dir := adminFixtureProject(t, []adminaction.Action{fixtureAdminAction(refundOrder, "Refund order", "support")}, "",
		strings.Join([]string{apiWorkload, webWorkload}, "\n        "))
	wrong := adminserve.BindingDArg(adminserve.Binding{Binary: "acme", Commands: [][]string{{"web"}}})
	_, _, err := renderAdminProject(t, dir, wrong)
	if err == nil || !strings.Contains(err.Error(), "disagree") || !strings.Contains(err.Error(), "serving none: [web]") || !strings.Contains(err.Error(), "not given the port: [api]") {
		t.Fatalf("err = %v, want the disagreement naming web and api", err)
	}
}

// The binding forge derives for the fixture: the module binary and the
// command paths whose processes serve an action, sorted, nothing else.
func TestAdminServeBindingOfTheFixture(t *testing.T) {
	dir := adminFixtureProject(t, []adminaction.Action{fixtureAdminAction(refundOrder, "Refund order", "support")}, "", apiWorkload)
	p, err := adminserve.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	b := p.Binding()
	if b.Binary != "acme" || len(b.Commands) != 1 || !slices.Equal(b.Commands[0], []string{"server"}) {
		t.Errorf("binding = %+v", b)
	}
	if got := adminserve.DArg(filepath.Join(dir, "deploy")); got != adminserve.BindingDArg(b) {
		t.Errorf("DArg from a directory below the project = %q, want %q", got, adminserve.BindingDArg(b))
	}
}

// A project that composes its servers by hand has no //forge:root and so no
// generated catalog: it declares its processes in forge.processes.yaml, and
// the join — render and shape alike — reads them as it reads roots. Here the
// `admin-api` process serves OrderService, so the admin-api workload, not
// api (`server`, a process the declaration does not list), gets the port
// and records the action.
func TestAdminActionsFromDeclaredProcesses(t *testing.T) {
	adminAPI := `fw.Workload {name = "admin-api", image = "ghcr.io/acme/acme", build = _build, args = ["admin-api"], ports = [fw.Port {name = "http", port = 8090}], runtime = _on}`
	dir := adminFixtureProject(t, []adminaction.Action{fixtureAdminAction(refundOrder, "Refund order", "support")}, "",
		strings.Join([]string{apiWorkload, adminAPI}, "\n        "))
	if err := os.Remove(filepath.Join(dir, filepath.FromSlash(servicecatalog.GeneratedPath))); err != nil {
		t.Fatal(err)
	}
	declared := filepath.Join(dir, filepath.FromSlash(adminserve.DeclaredPath))
	if err := os.MkdirAll(filepath.Dir(declared), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(declared, []byte("processes:\n  - command: [admin-api]\n    services: [acme.orders.v1.OrderService]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e, got, err := renderAdminProject(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"admin-api": true, "api": false} {
		if hasAdminPort(e, name) != want {
			t.Errorf("workload %s has the admin port: %v, want %v", name, !want, want)
		}
	}
	if a, ok := got.Action(refundOrder); !ok || a.Workload != "admin-api" {
		t.Errorf("refund = %+v, want it served by admin-api", a)
	}
}
