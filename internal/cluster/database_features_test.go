package cluster

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// A cluster-bound ManagedDatabase record that declares an optional feature a
// cluster you run cannot apply is refused at expansion, naming the field and
// the fix, rather than expanded into a Cluster that silently lacks it. KCL
// accepts the fields (one declaration moves between bindings), so this is the
// only place the refusal can happen.
//
// MUTATION VERIFIED RED: dropping the refuseSelfManagedDatabaseFeatures call
// from expandTierRecord → every case expands.
func TestExpandTierDeclarationsRefusesSelfManagedDatabaseFeatures(t *testing.T) {
	cases := map[string]struct {
		spec map[string]any
		want string
	}{
		"backup":          {map[string]any{"backup": map[string]any{"retentionDays": 14}}, `managed database "orders": backup.retentionDays applies to Reliant Cloud; on a cluster you run, forge renders no backups`},
		"storageAutogrow": {map[string]any{"storageAutogrow": map[string]any{"maxGiB": 50}}, `managed database "orders": storageAutogrow applies to Reliant Cloud`},
		"branchFrom":      {map[string]any{"branchFrom": map[string]any{"environment": "prod"}}, `managed database "orders": branchFrom applies to Reliant Cloud for now`},
		"branching":       {map[string]any{"branching": map[string]any{"allow": []any{map[string]any{"environments": []any{"staging"}, "forms": []any{"schema"}}}}}, `managed database "orders": branching applies to Reliant Cloud for now`},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			rec := databaseRecord("orders", "shop-data")
			rec["spec"] = c.spec
			_, err := expandTierDeclarations([]any{rec}, nil, nil)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("expand = %v, want it to contain %q", err, c.want)
			}
		})
	}
}

// A database that declares none of the features expands exactly as it did
// before they existed: the record's spec carries no new key, and the
// rendered Cluster is byte-identical to one rendered from an empty spec.
func TestExpandTierDeclarationsUndeclaredFeaturesRenderUnchanged(t *testing.T) {
	plain, err := expandTierDeclarations([]any{databaseRecord("orders", "shop-data")}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	rec := databaseRecord("orders", "shop-data")
	rec["spec"] = map[string]any{"instances": 1, "storageGiB": 10, "engine": "postgres", "deletionPolicy": "retain"}
	defaulted, err := expandTierDeclarations([]any{rec}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(plain)
	b, _ := json.Marshal(defaulted)
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("an explicitly defaulted spec rendered differently from an empty one:\n%s\n%s", a, b)
	}
	for _, k := range []string{"pooler", "synchronous", "resizeInUseVolumes", "retentionPolicy"} {
		if strings.Contains(string(a), k) {
			t.Errorf("a database declaring no optional feature rendered %q:\n%s", k, a)
		}
	}
}

// A cluster-bound database that declares synchronous replication expands
// into a Cluster carrying it: CNPG applies the stanza itself, so a cluster you
// run gets the same commit guarantee as hosting, and the declaration is no
// longer refused.
//
// MUTATION VERIFIED RED: restoring synchronous's selfManagedDatabaseRefusals
// line refuses the expansion; dropping the render leaves no stanza.
func TestExpandTierDeclarationsRendersSynchronousReplication(t *testing.T) {
	rec := databaseRecord("orders", "shop-data")
	rec["spec"] = map[string]any{"instances": 3, "synchronous": map[string]any{"dataDurability": "required"}}
	out, err := expandTierDeclarations([]any{rec}, nil, nil)
	if err != nil {
		t.Fatalf("a synchronous database on a cluster you run was refused: %v", err)
	}
	var got any
	for _, o := range out {
		m, _ := o.(map[string]any)
		if m["kind"] != "Cluster" {
			continue
		}
		spec, _ := m["spec"].(map[string]any)
		pg, _ := spec["postgresql"].(map[string]any)
		got = pg["synchronous"]
	}
	want := map[string]any{"method": "any", "number": int64(1), "dataDurability": "required"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Cluster spec.postgresql.synchronous = %#v, want %#v", got, want)
	}
}

// A cluster-bound workload that reads a database pooled is refused: forge
// does not compose the pooler's credential Secret on a cluster you run, so
// the pod would wait on a Secret that never exists.
func TestExpandTierDeclarationsRefusesAPooledDatabaseRef(t *testing.T) {
	w := workloadRecord("api", "")
	spec := w["spec"].(map[string]any)
	spec["env"] = []any{map[string]any{"name": "DATABASE_URL", "databaseRef": map[string]any{"name": "orders", "pooled": true}}}
	_, err := expandTierDeclarations([]any{w}, nil, nil)
	want := `workload "api" env var DATABASE_URL: a pooled databaseRef needs Reliant Cloud for now`
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("expand = %v, want it to contain %q", err, want)
	}

	spec["env"] = []any{map[string]any{"name": "DATABASE_URL", "databaseRef": map[string]any{"name": "orders"}}}
	if _, err := expandTierDeclarations([]any{w}, nil, nil); err != nil {
		t.Errorf("an unpooled databaseRef was refused: %v", err)
	}
}

// A cluster-bound database that declares a pooler expands into its Cluster
// and a CloudNativePG Pooler in front of it: the same declaration renders the
// same PgBouncer on a cluster you run as on hosting, and is no longer
// refused. The refusal message of a pooled reference names what to dial by
// hand meanwhile.
//
// MUTATION VERIFIED RED: restoring pooler's selfManagedDatabaseRefusals line
// refuses the expansion; dropping the render leaves no Pooler.
func TestExpandTierDeclarationsRendersAPooler(t *testing.T) {
	rec := databaseRecord("orders", "shop-data")
	rec["spec"] = map[string]any{"pooler": map[string]any{"mode": "session", "instances": 2}}
	out, err := expandTierDeclarations([]any{rec}, nil, nil)
	if err != nil {
		t.Fatalf("a pooler on a cluster you run was refused: %v", err)
	}
	var pooler map[string]any
	for _, o := range out {
		if m, _ := o.(map[string]any); m["kind"] == "Pooler" {
			pooler = m
		}
	}
	if pooler == nil {
		t.Fatalf("no Pooler expanded: %v", out)
	}
	md, _ := pooler["metadata"].(map[string]any)
	spec, _ := pooler["spec"].(map[string]any)
	pgb, _ := spec["pgbouncer"].(map[string]any)
	if md["name"] != "orders-pooler-rw" || md["namespace"] != "shop-data" || spec["type"] != "rw" ||
		spec["instances"] != int64(2) || pgb["poolMode"] != "session" ||
		!reflect.DeepEqual(spec["cluster"], map[string]any{"name": "orders"}) {
		t.Errorf("Pooler = %#v", pooler)
	}

	w := workloadRecord("api", "")
	w["spec"].(map[string]any)["env"] = []any{map[string]any{"name": "DATABASE_URL", "databaseRef": map[string]any{"name": "orders", "pooled": true}}}
	_, err = expandTierDeclarations([]any{rec, w}, nil, nil)
	for _, want := range []string{"orders-pooler-app", "host orders-pooler-rw, port 5432", "Secret orders-app"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("expand = %v, want it to name %q", err, want)
		}
	}
}

// A name that collides with what a database's pooler creates in the same
// namespace is refused before anything is applied, workloads or not.
func TestExpandTierDeclarationsRefusesPoolerNameCollisions(t *testing.T) {
	pooled := databaseRecord("orders", "shop-data")
	pooled["spec"] = map[string]any{"pooler": map[string]any{}}
	_, err := expandTierDeclarations([]any{pooled, databaseRecord("orders-pooler", "shop-data")}, nil, nil)
	if want := `database "orders-pooler" publishes its credential as "orders-pooler-app"`; err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("expand = %v, want it to contain %q", err, want)
	}
	if _, err := expandTierDeclarations([]any{databaseRecord("orders", "shop-data"), databaseRecord("orders-pooler", "shop-data")}, nil, nil); err != nil {
		t.Errorf("the same names with no pooler were refused: %v", err)
	}
}
