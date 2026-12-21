package cluster

import (
	"testing"

	"github.com/reliant-labs/forge/pkg/deploy"
)

// A cluster-bound ManagedKeyValueStore record (kcl/render.k
// _render_managed_key_value_store_record) expands in place into the objects
// deploy.RenderManagedKeyValueStore renders: its config, its two Services and
// its StatefulSet, in the record's namespace and carrying the record's
// routing and ownership labels. The record itself never reaches the cluster,
// and neither does a credential: the env supplies forge-kvs-<name>.
//
// MUTATION VERIFIED RED: dropping the ManagedKeyValueStore case from
// expandTierRecord refuses the record as "not a forge.dev deploy kind".
func TestExpandTierDeclarationsRendersAKeyValueStore(t *testing.T) {
	rec := map[string]any{
		"apiVersion": "forge.dev/v1alpha1",
		"kind":       "ManagedKeyValueStore",
		"metadata": map[string]any{"name": "jobs", "namespace": "shop-data", "labels": map[string]any{
			deploy.LabelName: "jobs", deploy.LabelManagedBy: "forge", deploy.LabelPartOf: "shop",
			ClusterRoutingLabel: "gke-prod", deploy.LabelEnv: "prod",
		}},
		"spec": map[string]any{"mode": "durable", "memoryMiB": 512},
	}
	out, err := expandTierDeclarations([]any{rec}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]int{}
	for _, o := range out {
		m := o.(map[string]any)
		kind, _ := m["kind"].(string)
		kinds[kind]++
		if kind == "ManagedKeyValueStore" || kind == "Secret" {
			t.Errorf("expansion emitted a %s: the record expands into plain objects, and the env supplies the credential", kind)
		}
		md, _ := m["metadata"].(map[string]any)
		if ns, _ := md["namespace"].(string); ns != "shop-data" {
			t.Errorf("%s %v landed in namespace %q, want the record's shop-data", kind, md["name"], ns)
		}
		labels, _ := md["labels"].(map[string]any)
		if labels[ClusterRoutingLabel] != "gke-prod" || labels[deploy.LabelEnv] != "prod" {
			t.Errorf("%s %v lost the record's routing/env labels: %v", kind, md["name"], labels)
		}
	}
	if kinds["StatefulSet"] != 1 || kinds["Service"] != 2 || kinds["ConfigMap"] != 1 {
		t.Errorf("expanded kinds = %v, want one StatefulSet, two Services and one ConfigMap", kinds)
	}
}
