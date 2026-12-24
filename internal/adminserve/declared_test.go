package adminserve

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/adminaction"
	"github.com/reliant-labs/forge/pkg/servicecatalog"
)

const declaredDoc = `# Which process serves what.
processes:
  - command: [admin-api]
    services:
      - billing_admin.v1.BillingAdminService
      - user_admin.v1.UserAdminService
  - command: [server, api]
    services: [shop.v1.OrderService]
`

// A declaration decodes into the catalog the join reads: each entry a
// process with its command, a declared Serve per service, and its line.
func TestDecodeDeclared(t *testing.T) {
	c, err := DecodeDeclared([]byte(declaredDoc))
	if err != nil {
		t.Fatal(err)
	}
	if c.Schema != servicecatalog.Schema || len(c.Processes) != 2 {
		t.Fatalf("catalog = %+v", c)
	}
	serve := func(s string) servicecatalog.Serve {
		return servicecatalog.Serve{Service: s, Resolution: DeclaredResolution}
	}
	want := []servicecatalog.Process{
		{ID: "forge.processes.yaml#admin-api", Command: []string{"admin-api"}, Components: []string{}, Clients: []string{},
			Serves: []servicecatalog.Serve{serve("billing_admin.v1.BillingAdminService"), serve("user_admin.v1.UserAdminService")},
			Source: servicecatalog.Source{Path: DeclaredPath, Line: 3}},
		{ID: "forge.processes.yaml#server api", Command: []string{"server", "api"}, Components: []string{}, Clients: []string{},
			Serves: []servicecatalog.Serve{serve("shop.v1.OrderService")},
			Source: servicecatalog.Source{Path: DeclaredPath, Line: 7}},
	}
	if !reflect.DeepEqual(c.Processes, want) {
		t.Errorf("processes = %+v\nwant %+v", c.Processes, want)
	}
	// The join reads it as it reads a generated catalog.
	p := Project{Found: true, Binary: "control-plane", Catalog: c,
		Manifest: adminaction.Manifest{Actions: []adminaction.Action{{Service: "user_admin.v1.UserAdminService"}}}}
	if got := p.Binding(); !reflect.DeepEqual(got.Commands, [][]string{{"admin-api"}}) {
		t.Errorf("Binding = %+v", got)
	}
	w := Workload{Name: "admin-api", Kind: "service", Built: true, GoCmd: "./cmd/control-plane", Runtime: "cluster", Args: []string{"admin-api"}}
	if got := p.Serves(w); !reflect.DeepEqual(got, []string{"user_admin.v1.UserAdminService"}) {
		t.Errorf("Serves = %v", got)
	}
}

func TestDecodeDeclaredRefuses(t *testing.T) {
	for name, tc := range map[string]struct{ doc, want string }{
		"empty":               {"", "declares no process"},
		"no processes":        {"processes: []\n", "declares no process"},
		"unknown key":         {"processes:\n  - command: [api]\n    services: [a.v1.S]\n    port: 1\n", "field port not found"},
		"unknown top key":     {"procs: []\n", "field procs not found"},
		"no command":          {"processes:\n  - services: [a.v1.S]\n", "has no command"},
		"empty word":          {"processes:\n  - command: [server, '']\n    services: [a.v1.S]\n", "empty word"},
		"no service":          {"processes:\n  - command: [api]\n", "serves no service"},
		"unqualified service": {"processes:\n  - command: [api]\n    services: [OrderService]\n", "not a fully-qualified"},
		"bad service":         {"processes:\n  - command: [api]\n    services: [a.v1/S]\n", "not a fully-qualified"},
		"service twice":       {"processes:\n  - command: [api]\n    services: [a.v1.S, a.v1.S]\n", "listed twice"},
		"command twice":       {"processes:\n  - command: [api]\n    services: [a.v1.S]\n  - command: [api]\n    services: [a.v1.T]\n", "processes[0]'s too"},
		"not yaml":            {"processes: [", "yaml"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := DecodeDeclared([]byte(tc.doc)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("DecodeDeclared = %v, want an error containing %q", err, tc.want)
			}
		})
	}
}

// writeActions gives dir a manifest declaring one action of service.
func writeActions(t *testing.T, dir, service string) {
	t.Helper()
	a := adminaction.Action{ID: service + ".M", Procedure: "/" + service + "/M", Service: service, Method: "M", Label: "M", Confirm: adminaction.ConfirmClick, Reason: adminaction.ReasonRequired,
		RequestSchema: []byte(`{}`), ResponseSchema: []byte(`{}`), SchemaDigest: adminaction.SchemaDigest([]byte(`{}`), []byte(`{}`))}
	raw, err := adminaction.Encode(adminaction.Manifest{Schema: adminaction.ManifestSchema, Actions: []adminaction.Action{a}})
	if err != nil {
		t.Fatal(err)
	}
	writeRel(t, dir, filepath.Join(filepath.FromSlash(adminaction.ManifestDir), adminaction.ManifestFileName(service)), string(raw))
}

func writeRel(t *testing.T, dir, rel, content string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Load reads the declaration when the project has no generated catalog, and
// the generated catalog when it has both: the roots win.
func TestLoadDeclared(t *testing.T) {
	dir := t.TempDir()
	writeRel(t, dir, "forge.yaml", "name: control-plane\n")
	writeActions(t, dir, "user_admin.v1.UserAdminService")
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), servicecatalog.GeneratedPath) || !strings.Contains(err.Error(), DeclaredPath) {
		t.Fatalf("neither catalog nor declaration: %v, want both named", err)
	}

	writeRel(t, dir, DeclaredPath, declaredDoc)
	p, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Binding{Binary: "control-plane", Commands: [][]string{{"admin-api"}}}); !reflect.DeepEqual(p.Binding(), want) {
		t.Errorf("declared Binding = %+v, want %+v", p.Binding(), want)
	}
	if got := DArg(dir); got != BindingDArg(p.Binding()) {
		t.Errorf("DArg = %q", got)
	}

	writeRel(t, dir, DeclaredPath, "processes: [")
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), DeclaredPath) {
		t.Errorf("a declaration that does not decode: %v, want an error naming it", err)
	}

	// A generated catalog wins over the declaration, even a broken one.
	writeRel(t, dir, servicecatalog.GeneratedPath, `{"schema":"`+servicecatalog.Schema+`","module":"m","processes":[{"id":"m#Server","root":"Server","command":["server"],"components":[],"serves":[{"component":"u","service":"user_admin.v1.UserAdminService","route_set":"r","audience":"user","resolution":"declared_route_set"}],"clients":[],"source":{"path":"","line":0}}],"services":[],"components":[],"bindings":[],"clients":[],"diagnostics":[]}`)
	p, err = Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Binding{Binary: "control-plane", Commands: [][]string{{"server"}}}); !reflect.DeepEqual(p.Binding(), want) {
		t.Errorf("roots and a declaration: Binding = %+v, want the roots' %+v", p.Binding(), want)
	}
}
