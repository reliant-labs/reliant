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
		"backup":          {map[string]any{"backup": map[string]any{"retentionDays": 14}}, `managed database "orders": backup.retentionDays applies to Reliant hosting; on a cluster you run, forge renders no backups`},
		"storageAutogrow": {map[string]any{"storageAutogrow": map[string]any{"maxGiB": 50}}, `managed database "orders": storageAutogrow applies to Reliant hosting`},
		"pooler":          {map[string]any{"pooler": map[string]any{}}, `managed database "orders": pooler is not rendered on a cluster you run by this forge release`},
		"synchronous":     {map[string]any{"instances": 2, "synchronous": map[string]any{}}, `managed database "orders": synchronous is not rendered on a cluster you run by this forge release`},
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

// A cluster-bound workload that reads a database pooled is refused: forge
// does not compose the pooler's credential Secret on a cluster you run, so
// the pod would wait on a Secret that never exists.
func TestExpandTierDeclarationsRefusesAPooledDatabaseRef(t *testing.T) {
	w := workloadRecord("api", "")
	spec := w["spec"].(map[string]any)
	spec["env"] = []any{map[string]any{"name": "DATABASE_URL", "databaseRef": map[string]any{"name": "orders", "pooled": true}}}
	_, err := expandTierDeclarations([]any{w}, nil, nil)
	want := `workload "api" env var DATABASE_URL: a pooled databaseRef needs Reliant hosting for now`
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("expand = %v, want it to contain %q", err, want)
	}

	spec["env"] = []any{map[string]any{"name": "DATABASE_URL", "databaseRef": map[string]any{"name": "orders"}}}
	if _, err := expandTierDeclarations([]any{w}, nil, nil); err != nil {
		t.Errorf("an unpooled databaseRef was refused: %v", err)
	}
}
