package cli

import (
	"testing"

	deployv1alpha1 "github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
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
		"jobs": {Name: "jobs", Runtime: RuntimeCluster, Cluster: "k3d-acme", Namespace: "acme-dev", PasswordSecret: "FORGE_KVS_JOBS_PASSWORD", Spec: deployv1alpha1.ManagedKeyValueStoreSpec{
			Engine: deployv1alpha1.EngineValkey, Mode: deployv1alpha1.KeyValueStoreModeDurable, MemoryMiB: 512, StorageGiB: 1, DeletionPolicy: deployv1alpha1.DeletionPolicyRetain,
		}},
	}
	if len(e.KeyValueStores) != len(want) {
		t.Fatalf("decoded %d key-value stores, want %d (the hosted and the cluster one; compose and external stores are env values): %+v", len(e.KeyValueStores), len(want), e.KeyValueStores)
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
	if refs != 6 {
		t.Errorf("decoded %d keyValueStoreRef env vars, want 6 (api's five of sessions, the worker's one of jobs)", refs)
	}
	// forge mints the cluster store's password in this FileSecrets env.
	if g := e.SecretProvider.Generate["FORGE_KVS_JOBS_PASSWORD"]; g.Encoding != "hex" || g.Bytes != 24 {
		t.Errorf("secret_provider.generate[FORGE_KVS_JOBS_PASSWORD] = %+v, want 24 hex bytes", g)
	}
}
