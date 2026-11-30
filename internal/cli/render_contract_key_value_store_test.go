package cli

import (
	"strings"
	"testing"

	deployv1alpha1 "github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
	"github.com/reliant-labs/forge/pkg/release"
)

// The key-value-store golden decodes its stores into KeyValueStoreEntity with
// the generated tier spec, and its workloads' keyValueStoreRef env vars into
// the wire channel, strictly.
func TestRenderContract_KeyValueStoresDecode(t *testing.T) {
	e, _ := loadContract(t, "key-value-store")
	want := map[string]KeyValueStoreEntity{
		"sessions": {Name: "sessions", Runtime: RuntimeHosted, Spec: deployv1alpha1.ManagedKeyValueStoreSpec{
			Engine: deployv1alpha1.EngineValkey, Mode: deployv1alpha1.KeyValueStoreModeCache, MemoryMiB: 256, DeletionPolicy: deployv1alpha1.DeletionPolicyRetain,
		}},
	}
	if len(e.KeyValueStores) != len(want) {
		t.Fatalf("decoded %d key-value stores, want %d (the hosted one; compose and external stores are env values): %+v", len(e.KeyValueStores), len(want), e.KeyValueStores)
	}
	for _, s := range e.KeyValueStores {
		w, ok := want[s.Name]
		if !ok {
			t.Fatalf("unexpected key-value store %q", s.Name)
		}
		if s != w {
			t.Errorf("store %s = %+v, want %+v", s.Name, s, w)
		}
		// The spec the render carries is one Go's own Validate accepts.
		if err := s.Spec.Validate(); err != nil {
			t.Errorf("store %s: spec refused by Go: %v", s.Name, err)
		}
	}
	if !e.HasHosted() {
		t.Error("a hosted key-value store makes the env hosted")
	}
	var refs int
	for _, w := range e.Workloads {
		for _, ev := range w.Spec.Env {
			if ev.KeyValueStoreRef != nil {
				refs++
			}
		}
	}
	if refs != 5 {
		t.Errorf("decoded %d keyValueStoreRef env vars, want 5 (api's five of sessions)", refs)
	}
}

// Until the hosted deploy carries a store and checks the control plane runs
// them, an env with a hosted key-value store is refused, naming the
// capability, rather than deployed without it.
func TestHostedGroupRefusesHostedKeyValueStores(t *testing.T) {
	e, _ := loadContract(t, "key-value-store")
	_, err := buildHostedGroup("dev", e)
	if err == nil {
		t.Fatal("buildHostedGroup accepted a hosted key-value store it does not publish")
	}
	for _, want := range []string{"sessions", "forge.OnHosted", release.CapabilityManagesKeyValueStores, "forge.KeyValueStoreExternal"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal does not name %q:\n%v", want, err)
		}
	}

	// A cluster store is not the hosted group's.
	e.KeyValueStores = []KeyValueStoreEntity{{Name: "jobs", Runtime: RuntimeCluster, Cluster: "k3d-acme", Namespace: "acme-dev"}}
	if _, err := buildHostedGroup("dev", e); err != nil && strings.Contains(err.Error(), "key-value store") {
		t.Errorf("a cluster key-value store was refused by the hosted group: %v", err)
	}
}
