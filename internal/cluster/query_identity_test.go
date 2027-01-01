package cluster

import (
	"strings"
	"testing"
)

func TestQueryIdentityCollisions(t *testing.T) {
	account := func(name, namespace string) map[string]any {
		return map[string]any{"apiVersion": "v1", "kind": "ServiceAccount", "metadata": map[string]any{"name": name, "namespace": namespace, "labels": map[string]any{ClusterRoutingLabel: "gke-prod"}}}
	}
	for _, tc := range []struct {
		name     string
		record   any
		identity string
	}{
		{"privileged workload", workloadRecord("dbquery-ana", ""), "dbquery-ana"},
		{"managed database", databaseRecord("forge-query", "shop-prod"), "forge-query"},
		{"another generated identity", account("dbquery-ana", "shop-prod"), "dbquery-ana"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := expandTierDeclarations([]any{tc.record, account(tc.identity, "shop-prod")}, nil, nil)
			if err == nil || !strings.Contains(err.Error(), "identity collision") {
				t.Fatalf("collision accepted or wrong refusal: %v", err)
			}
			if _, err := expandTierDeclarations([]any{tc.record, account(tc.identity, "other")}, nil, nil); err != nil {
				t.Fatalf("distinct namespace refused: %v", err)
			}
			otherCluster := account(tc.identity, "shop-prod")
			otherCluster["metadata"].(map[string]any)["labels"].(map[string]any)[ClusterRoutingLabel] = "other-cluster"
			if _, err := expandTierDeclarations([]any{tc.record, otherCluster}, nil, nil); err != nil {
				t.Fatalf("distinct cluster refused: %v", err)
			}
		})
	}
}
