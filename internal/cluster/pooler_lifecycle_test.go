package cluster

import (
	"context"
	"strings"
	"testing"
)

func TestPoolerGuardNamespaceScopedCredentials(t *testing.T) {
	if testing.Short() {
		t.Skip("stateful kubectl subprocess permissions; runs in task test")
	}
	cl := newFakeCluster(t)
	t.Setenv("FORGE_FAKE_NAMESPACE_READS_ONLY", "1")
	ctx := context.Background()
	// Ordinary namespace-scoped workloads need neither CNPG nor cluster reads.
	ordinary := ownedDoc("Deployment", "apps/v1", "api", ownedNS, "spec: {}\n")
	if err := guardLivePoolerNames(ctx, ownedTestCtx, ordinary); err != nil {
		t.Fatal(err)
	}
	applyStamped(t, ordinary)
	if !cl.has("Deployment", ownedNS, "api") {
		t.Fatal("ordinary workload was not deployed")
	}
	cl.seed(map[string]any{"apiVersion": "apiextensions.k8s.io/v1", "kind": "CustomResourceDefinition", "metadata": map[string]any{"name": "poolers.postgresql.cnpg.io"}})
	// Even an at-risk name uses discovery and exact namespace/name GETs.
	replacement := ownedDoc("Cluster", "postgresql.cnpg.io/v1", "orders-pooler-rw", ownedNS, "spec: {}\n")
	if err := guardLivePoolerNames(ctx, ownedTestCtx, replacement); err != nil {
		t.Fatal(err)
	}
	cl.seed(map[string]any{"apiVersion": "postgresql.cnpg.io/v1", "kind": "Pooler", "metadata": map[string]any{"namespace": "another-app", "name": "orders-pooler-rw"}})
	if err := guardLivePoolerNames(ctx, ownedTestCtx, replacement); err != nil {
		t.Fatalf("unrelated namespace blocked deploy: %v", err)
	}
	cl.seed(map[string]any{"apiVersion": "postgresql.cnpg.io/v1", "kind": "Pooler", "metadata": map[string]any{"namespace": ownedNS, "name": "orders-pooler-rw"}})
	if err := guardLivePoolerNames(ctx, ownedTestCtx, replacement); err == nil {
		t.Fatal("namespace-scoped guard admitted a live collision")
	}
}

func TestPoolerRemovalLifecycle(t *testing.T) {
	if testing.Short() {
		t.Skip("stateful kubectl subprocess lifecycle; runs in task test")
	}
	cl := newFakeCluster(t)
	ctx := context.Background()
	// No CNPG: discovery returns an empty inventory, not a failed list.
	if ps, err := livePoolers(ctx, ownedTestCtx); err != nil || len(ps) != 0 {
		t.Fatalf("no CRD: %v, %v", ps, err)
	}
	cl.seed(map[string]any{"apiVersion": "apiextensions.k8s.io/v1", "kind": "CustomResourceDefinition", "metadata": map[string]any{"name": "poolers.postgresql.cnpg.io"}})
	pooler := ownedDoc("Pooler", "postgresql.cnpg.io/v1", "orders-pooler-rw", ownedNS, "spec: {cluster: {name: orders}}\n")
	next := stream(storeDeploy)
	applyStamped(t, stream(next, pooler))
	workload := ownedDoc("Deployment", "apps/v1", "orders-pooler-rw", ownedNS, "spec: {}\n")
	database := ownedDoc("Cluster", "postgresql.cnpg.io/v1", "orders-pooler-rw", ownedNS, "spec: {}\n")
	for _, replacement := range []string{workload, database} {
		if err := guardLivePoolerNames(ctx, ownedTestCtx, replacement); err == nil {
			t.Fatal("live Pooler name was released")
		}
	}
	// A declaration-only removal can roll out; then it prunes the controlling CR.
	if err := guardLivePoolerNames(ctx, ownedTestCtx, next); err != nil {
		t.Fatal(err)
	}
	applyStamped(t, next)
	pruned, _, err := PruneOwned(ctx, ownedTestCtx, next, ownedTestOwner)
	if err != nil || len(pruned) != 1 || !strings.Contains(pruned[0], "orders-pooler-rw") {
		t.Fatalf("prune = %v, %v", pruned, err)
	}
	if cl.has("Pooler", ownedNS, "orders-pooler-rw") {
		t.Fatal("Pooler survived removal")
	}
	// The fake does not implement GC: explicitly seed each lingering identity.
	for _, kind := range []string{"Deployment", "Service", "ServiceAccount"} {
		cl.seed(map[string]any{"apiVersion": "v1", "kind": kind, "metadata": map[string]any{"name": "orders-pooler-rw", "namespace": ownedNS, "uid": "identity-" + kind, "resourceVersion": "900", "ownerReferences": []any{map[string]any{"apiVersion": "postgresql.cnpg.io/v1", "kind": "Pooler", "name": "orders-pooler-rw", "uid": "old"}}}})
		for _, replacement := range []string{workload, database} {
			if err := guardLivePoolerNames(ctx, ownedTestCtx, replacement); err == nil {
				t.Fatalf("pending %s GC released name", kind)
			}
		}
		obj, err := getChartObject(ctx, ownedTestCtx, inventoryEntry{Kind: kind, Namespace: ownedNS, Name: "orders-pooler-rw"})
		if err != nil || obj == nil {
			t.Fatalf("read identity: %v, %v", obj, err)
		}
		if err := deleteChartObject(ctx, ownedTestCtx, *obj); err != nil {
			t.Fatal(err)
		}
	}
	if err := guardLivePoolerNames(ctx, ownedTestCtx, workload); err != nil {
		t.Fatalf("collected identities still reserve name: %v", err)
	}
	applyStamped(t, workload)
	if !cl.has("Deployment", ownedNS, "orders-pooler-rw") {
		t.Fatal("replacement workload was not deployed")
	}
	// Neither a foreign, unstamped, exempt nor controller-owned Pooler is pruned.
	for _, tc := range []struct {
		name                string
		labels, annotations map[string]any
		refs                []any
	}{
		{name: "unstamped"},
		{name: "foreign", labels: map[string]any{OwnerLabel: "other.prod"}},
		{name: "exempt", labels: map[string]any{OwnerLabel: ownedTestOwner}, annotations: map[string]any{PruneAnnotation: PruneDisabled}},
		{name: "controlled", labels: map[string]any{OwnerLabel: ownedTestOwner}, refs: []any{map[string]any{"kind": "Cluster", "name": "orders", "uid": "db"}}},
	} {
		cl.seed(map[string]any{"apiVersion": "postgresql.cnpg.io/v1", "kind": "Pooler", "metadata": map[string]any{"name": tc.name, "namespace": ownedNS, "labels": tc.labels, "annotations": tc.annotations, "ownerReferences": tc.refs}})
	}
	pruned, _, err = PruneOwned(ctx, ownedTestCtx, next, ownedTestOwner)
	if err != nil || len(pruned) != 0 {
		t.Fatalf("protected Poolers pruned: %v, %v", pruned, err)
	}
	for _, name := range []string{"unstamped", "foreign", "exempt", "controlled"} {
		if !cl.has("Pooler", ownedNS, name) {
			t.Errorf("protected Pooler %s deleted", name)
		}
	}
}
