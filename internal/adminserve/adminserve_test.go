package adminserve

import (
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/adminaction"
	"github.com/reliant-labs/forge/pkg/servicecatalog"
)

func project() Project {
	serve := func(svc string) servicecatalog.Serve { return servicecatalog.Serve{Service: svc} }
	return Project{
		Found:  true,
		Binary: "acme",
		Manifest: adminaction.Manifest{Actions: []adminaction.Action{
			{Service: "acme.orders.v1.OrderService"}, {Service: "acme.users.v1.UserService"},
		}},
		Catalog: servicecatalog.Catalog{Processes: []servicecatalog.Process{
			{Command: []string{"server"}, Serves: []servicecatalog.Serve{serve("acme.users.v1.UserService"), serve("acme.orders.v1.OrderService"), serve("acme.web.v1.WebService")}},
			{Command: []string{"server", "api"}, Serves: []servicecatalog.Serve{serve("acme.orders.v1.OrderService")}},
			{Command: []string{"server", "api"}, Serves: []servicecatalog.Serve{serve("acme.users.v1.UserService")}},
			{Command: []string{"web"}, Serves: []servicecatalog.Serve{serve("acme.web.v1.WebService")}},
		}},
	}
}

// The binding names each command path serving an action once, sorted, and
// none that serves no action.
func TestBinding(t *testing.T) {
	got := project().Binding()
	want := Binding{Binary: "acme", Commands: [][]string{{"server"}, {"server", "api"}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Binding = %+v, want %+v", got, want)
	}
	if b := (Project{Binary: "acme"}).Binding(); b.Commands == nil || len(b.Commands) != 0 {
		t.Errorf("no action: %+v, want an empty (non-nil) list", b)
	}
	d := BindingDArg(want)
	name, val, _ := strings.Cut(d, "=")
	if unq, err := strconv.Unquote(val); name != DArgName || err != nil || unq != `{"binary":"acme","commands":[["server"],["server","api"]]}` {
		t.Errorf("BindingDArg = %s", d)
	}
}

func TestServes(t *testing.T) {
	svc := Workload{Name: "api", Kind: "service", Built: true, GoCmd: "./cmd/acme/", Runtime: "cluster", Args: []string{"server"}}
	for name, tc := range map[string]struct {
		mut  func(*Workload)
		want []string
	}{
		"the server process":        {func(*Workload) {}, []string{"acme.orders.v1.OrderService", "acme.users.v1.UserService"}},
		"hosted":                    {func(w *Workload) { w.Runtime = "hosted" }, []string{"acme.orders.v1.OrderService", "acme.users.v1.UserService"}},
		"two processes, one path":   {func(w *Workload) { w.Args = []string{"server", "api"} }, []string{"acme.orders.v1.OrderService", "acme.users.v1.UserService"}},
		"a process serving none":    {func(w *Workload) { w.Args = []string{"web"} }, nil},
		"no such process":           {func(w *Workload) { w.Args = []string{"server", "x"} }, nil},
		"the binary by its command": {func(w *Workload) { w.GoCmd, w.Command = "", []string{"/app/acme"} }, []string{"acme.orders.v1.OrderService", "acme.users.v1.UserService"}},
		"another binary":            {func(w *Workload) { w.Command = []string{"/app/acmectl"} }, nil},
		"a binary forge cannot see": {func(w *Workload) { w.GoCmd = "" }, nil},
		"a worker":                  {func(w *Workload) { w.Kind = "worker" }, nil},
		"not forge-built":           {func(w *Workload) { w.Built = false }, nil},
		"on the host":               {func(w *Workload) { w.Runtime = "host" }, nil},
	} {
		t.Run(name, func(t *testing.T) {
			w := svc
			tc.mut(&w)
			if got := project().Serves(w); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Serves = %v, want %v", got, tc.want)
			}
		})
	}
	if got := (Project{}).Serves(svc); got != nil {
		t.Errorf("a project declaring no action: %v", got)
	}
}

// Load reads nothing more than the manifest of a project that declares no
// action, and refuses one that declares actions without a catalog.
func TestLoad(t *testing.T) {
	dir := t.TempDir()
	if p, err := Load(dir); err != nil || p.Found {
		t.Fatalf("no manifest: %+v, %v", p, err)
	}
	if DArg(dir) != "" {
		t.Error("a project declaring no action binds something")
	}
	a := adminaction.Action{ID: "a.v1.S.M", Procedure: "/a.v1.S/M", Service: "a.v1.S", Method: "M", Label: "M", Confirm: adminaction.ConfirmClick, Reason: adminaction.ReasonRequired,
		RequestSchema: []byte(`{}`), ResponseSchema: []byte(`{}`), SchemaDigest: adminaction.SchemaDigest([]byte(`{}`), []byte(`{}`))}
	raw, err := adminaction.Encode(adminaction.Manifest{Schema: adminaction.ManifestSchema, Actions: []adminaction.Action{a}})
	if err != nil {
		t.Fatal(err)
	}
	mdir := filepath.Join(dir, filepath.FromSlash(adminaction.ManifestDir))
	if err := os.MkdirAll(mdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mdir, adminaction.ManifestFileName("a.v1.S")), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), servicecatalog.GeneratedPath) {
		t.Fatalf("actions without a catalog: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "forge.yaml"), []byte("name: acme\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if DArg(dir) != "" {
		t.Error("a project whose catalog does not read binds something")
	}
	if got := BinaryName(dir); got != "acme" {
		t.Errorf("BinaryName = %q", got)
	}
}
