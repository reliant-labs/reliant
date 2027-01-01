package deploy

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
)

// TestGoldenManagedDatabasePooler pins the complete render of a database that
// declares a pooler: the Cluster, unchanged from "managed_database", then the
// CloudNativePG Pooler. "managed_database_pooler" is forge's cluster path (no
// placement); "managed_database_pooler_placement" is the hosted shape, whose
// pooler follows the instances' node selector and tolerations.
// Regenerate with: go test ./pkg/deploy -run TestGoldenManagedDatabasePooler -update
func TestGoldenManagedDatabasePooler(t *testing.T) {
	placed := goldenCtx
	placed.DatabasePlacement = &DatabasePlacement{
		NodeSelector: map[string]string{"cloud.google.com/gke-nodepool": "default-pool"},
		Tolerations: []v1alpha1.Toleration{{
			Key: "reliant.dev/data", Operator: v1alpha1.TolerationOpExists, Effect: v1alpha1.TaintNoSchedule,
		}},
		ZoneSpread: true,
	}
	spec := v1alpha1.ManagedDatabaseSpec{Instances: 3, StorageGiB: 10, Pooler: &v1alpha1.DatabasePooler{}}
	for _, c := range []struct {
		golden string
		ctx    Context
	}{
		{"managed_database_pooler", goldenCtx},
		{"managed_database_pooler_placement", placed},
	} {
		t.Run(c.golden, func(t *testing.T) {
			objs, err := RenderManagedDatabase("orders", spec, c.ctx)
			if err != nil {
				t.Fatal(err)
			}
			var buf bytes.Buffer
			for _, o := range objs {
				b, err := yaml.Marshal(o.Object)
				if err != nil {
					t.Fatal(err)
				}
				buf.WriteString("---\n")
				buf.Write(b)
			}
			path := filepath.Join("testdata", c.golden+".golden.yaml")
			if *updateGolden {
				if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v (regenerate with -update)", err)
			}
			if !bytes.Equal(want, buf.Bytes()) {
				t.Errorf("%s differs from the render (-update to accept):\n--- got\n%s", path, buf.String())
			}
		})
	}
}

// A database that declares no pooler renders exactly what it did before the
// pooler existed: no Pooler object, and a Cluster byte-identical to the one
// rendered with a pooler (the pooler never reaches into the Cluster).
func TestRenderManagedDatabasePoolerOnlyWhenDeclared(t *testing.T) {
	plain, err := RenderManagedDatabase("orders", v1alpha1.ManagedDatabaseSpec{Instances: 2}, ctx)
	if err != nil {
		t.Fatal(err)
	}
	pooled, err := RenderManagedDatabase("orders", v1alpha1.ManagedDatabaseSpec{Instances: 2, Pooler: &v1alpha1.DatabasePooler{}}, ctx)
	if err != nil {
		t.Fatal(err)
	}
	p, q := objects(t, plain), objects(t, pooled)
	if got := keysOf(p); !reflect.DeepEqual(got, []string{"Cluster/orders"}) {
		t.Errorf("undeclared pooler rendered %v, want the Cluster alone", got)
	}
	if got := keysOf(q); !reflect.DeepEqual(got, []string{"Cluster/orders", "Pooler/orders-pooler-rw"}) {
		t.Errorf("declared pooler rendered %v", got)
	}
	if !reflect.DeepEqual(p["Cluster/orders"], q["Cluster/orders"]) {
		t.Error("declaring a pooler changed the Cluster")
	}
}

// The Pooler's spec: defaults inside the declared block, the declared mode
// and size, the fixed PgBouncer parameters, and the hardened, explicitly
// sized pgbouncer container a restricted namespace admits.
func TestRenderManagedDatabasePooler(t *testing.T) {
	for name, c := range map[string]struct {
		pooler        v1alpha1.DatabasePooler
		mode          string
		instances     float64
		wantRefuseErr string
	}{
		"defaults":    {v1alpha1.DatabasePooler{}, "transaction", 1, ""},
		"session x3":  {v1alpha1.DatabasePooler{Mode: v1alpha1.DatabasePoolerSession, Instances: 3}, "session", 3, ""},
		"too many":    {v1alpha1.DatabasePooler{Instances: 4}, "", 0, "pooler.instances 4 must be 1-3"},
		"bad mode":    {v1alpha1.DatabasePooler{Mode: "statement"}, "", 0, `pooler.mode "statement" must be session or transaction`},
		"transaction": {v1alpha1.DatabasePooler{Mode: v1alpha1.DatabasePoolerTransaction, Instances: 2}, "transaction", 2, ""},
	} {
		t.Run(name, func(t *testing.T) {
			p := c.pooler
			objs, err := RenderManagedDatabase("order-db", v1alpha1.ManagedDatabaseSpec{Pooler: &p}, ctx)
			if c.wantRefuseErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantRefuseErr) {
					t.Fatalf("render = %v, want %q", err, c.wantRefuseErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			pl := objects(t, objs)["Pooler/order-db-pooler-rw"]
			if pl == nil {
				t.Fatal("no Pooler rendered")
			}
			for path, want := range map[string]any{
				"cluster.name":                    "order-db",
				"type":                            "rw",
				"instances":                       c.instances,
				"pgbouncer.poolMode":              c.mode,
				"pgbouncer.parameters":            map[string]any{"max_client_conn": "500", "default_pool_size": "20", "max_prepared_statements": "200"},
				"template.metadata.labels":        map[string]any{LabelPartOf: "proj"},
				"template.spec.securityContext":   map[string]any{"runAsNonRoot": true, "seccompProfile": map[string]any{"type": "RuntimeDefault"}},
				"template.spec.containers.0.name": "pgbouncer",
				"template.spec.containers.0.resources": map[string]any{
					"requests": map[string]any{"cpu": "100m", "memory": "128Mi"},
					"limits":   map[string]any{"cpu": "500m", "memory": "128Mi"},
				},
				"template.spec.containers.0.securityContext": map[string]any{
					"runAsNonRoot": true, "allowPrivilegeEscalation": false, "readOnlyRootFilesystem": true,
					"capabilities": map[string]any{"drop": []any{"ALL"}}, "seccompProfile": map[string]any{"type": "RuntimeDefault"},
				},
			} {
				keys := []any{"spec"}
				for _, k := range strings.Split(path, ".") {
					if k == "0" {
						keys = append(keys, 0)
						continue
					}
					keys = append(keys, k)
				}
				if got := get(pl, keys...); !reflect.DeepEqual(got, want) {
					t.Errorf("spec.%s = %#v, want %#v", path, got, want)
				}
			}
			if get(pl, "spec", "template", "spec", "nodeSelector") != nil || get(pl, "spec", "template", "spec", "tolerations") != nil {
				t.Error("a render with no placement pinned the pooler")
			}
		})
	}
}

// The pooled credential and pooler names are contracts with the platform that
// composes the Secret and with the NetworkPolicies that select the Pooler.
func TestDatabasePoolerNames(t *testing.T) {
	if got := DatabasePoolerName("orders"); got != "orders-pooler-rw" {
		t.Errorf("DatabasePoolerName = %q", got)
	}
	if got := DatabasePoolerCredentialSecretName("orders"); got != "orders-pooler-app" {
		t.Errorf("DatabasePoolerCredentialSecretName = %q", got)
	}
}

func TestCheckDatabasePoolerNames(t *testing.T) {
	for name, c := range map[string]struct {
		workloads, databases, pooled []string
		want                         string
	}{
		"no pooler":                  {[]string{"orders-pooler-rw"}, []string{"orders", "orders-pooler"}, nil, ""},
		"distinct names":             {[]string{"api"}, []string{"orders", "billing"}, []string{"orders", "billing"}, ""},
		"workload named the pooler":  {[]string{"orders-pooler-rw"}, []string{"orders"}, []string{"orders"}, `workload "orders-pooler-rw" is the name of database "orders"'s pooler`},
		"database named the pooler":  {nil, []string{"orders", "orders-pooler-rw"}, []string{"orders"}, `database "orders-pooler-rw" is the name of database "orders"'s pooler`},
		"database owning the secret": {nil, []string{"orders", "orders-pooler"}, []string{"orders"}, `database "orders-pooler" publishes its credential as "orders-pooler-app"`},
	} {
		t.Run(name, func(t *testing.T) {
			err := CheckDatabasePoolerNames(c.workloads, c.databases, c.pooled)
			switch {
			case c.want == "" && err != nil:
				t.Fatalf("refused: %v", err)
			case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
				t.Fatalf("err = %v, want it to contain %q", err, c.want)
			}
		})
	}
}
