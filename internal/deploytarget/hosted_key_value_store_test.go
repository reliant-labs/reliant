package deploytarget

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/cluster"
	"github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
	"github.com/reliant-labs/forge/pkg/release"
)

// keyValueStoreGroup is hostedGroup plus a hosted key-value store "queue"
// that the api reads through keyValueStoreRef.
func keyValueStoreGroup() ServiceGroup {
	g := hostedGroup("v1", map[string]string{"api": digestA}, v1alpha1.Resources{})
	api := g.Services[0].Hosted.Workload
	api.Env = append(api.Env,
		v1alpha1.EnvVar{Name: "REDIS_URL", KeyValueStoreRef: &v1alpha1.KeyValueStoreRef{Name: "queue"}},
		v1alpha1.EnvVar{Name: "REDIS_PASSWORD", KeyValueStoreRef: &v1alpha1.KeyValueStoreRef{Name: "queue", Key: v1alpha1.KeyValueStoreKeyPassword}},
	)
	g.Services = append(g.Services, ResolvedService{Name: "queue", Hosted: &HostedWorkload{Tier: HostedTierKeyValueStore,
		KeyValueStore: &v1alpha1.ManagedKeyValueStoreSpec{MemoryMiB: 512}}})
	return g
}

// A hosted key-value store rides the bundle as a forge.dev
// ManagedKeyValueStore: its spec with the defaults filled (valkey, durable,
// the derived volume, retain), and like every record no namespace, no
// identity and no status.
func TestHostedRecordsPublishAManagedKeyValueStore(t *testing.T) {
	recs, err := HostedRecords(keyValueStoreGroup())
	if err != nil {
		t.Fatal(err)
	}
	var doc string
	for _, r := range recs {
		if r.Name == "queue" {
			if r.Kind != "ManagedKeyValueStore" {
				t.Fatalf("queue record kind = %q, want ManagedKeyValueStore", r.Kind)
			}
			doc = string(r.YAML)
		}
	}
	if doc == "" {
		t.Fatalf("no ManagedKeyValueStore record among %d", len(recs))
	}
	for _, want := range []string{"apiVersion: forge.dev/v1alpha1", "kind: ManagedKeyValueStore", "engine: valkey", "mode: durable", "memoryMiB: 512", "storageGiB: 1", "deletionPolicy: retain"} {
		if !strings.Contains(doc, want) {
			t.Errorf("ManagedKeyValueStore record lacks %q:\n%s", want, doc)
		}
	}
	for _, forbidden := range []string{"namespace:", "status:", "forge.dev/org-id"} {
		if strings.Contains(doc, forbidden) {
			t.Errorf("ManagedKeyValueStore record carries %q:\n%s", forbidden, doc)
		}
	}
}

// A keyValueStoreRef naming no ManagedKeyValueStore reads a Secret nothing
// will ever write: the plan refuses it before anything is published.
func TestHostedRefusesAKeyValueStoreRefItCannotSatisfy(t *testing.T) {
	g := keyValueStoreGroup()
	g.Services = g.Services[:2] // drop the store
	_, err := planHosted(g)
	if err == nil || !strings.Contains(err.Error(), `references a key-value store the env does not declare (keyValueStoreRef "queue"`) ||
		!strings.Contains(err.Error(), "forge-kvs-queue") {
		t.Fatalf("planHosted = %v, want the dangling keyValueStoreRef refused", err)
	}
	if _, err := PreflightHosted(g); err == nil || !strings.Contains(err.Error(), "references a key-value store the env does not declare") {
		t.Fatalf("PreflightHosted = %v, want the same refusal", err)
	}
}

// The plan validates the store like every other spec: an invalid one is
// refused before any RPC.
func TestHostedRefusesAnInvalidKeyValueStore(t *testing.T) {
	for name, mutate := range map[string]func(*ServiceGroup){
		"memory tier": func(g *ServiceGroup) { g.Services[2].Hosted.KeyValueStore.MemoryMiB = 300 },
		"volume on cache": func(g *ServiceGroup) {
			g.Services[2].Hosted.KeyValueStore.Mode = v1alpha1.KeyValueStoreModeCache
			g.Services[2].Hosted.KeyValueStore.StorageGiB = 1
		},
		"name":    func(g *ServiceGroup) { g.Services[2].Name = "Queue" },
		"no spec": func(g *ServiceGroup) { g.Services[2].Hosted.KeyValueStore = nil },
		"below the volume": func(g *ServiceGroup) {
			g.Services[2].Hosted.KeyValueStore.MemoryMiB = 8192
			g.Services[2].Hosted.KeyValueStore.StorageGiB = 2
		},
	} {
		t.Run(name, func(t *testing.T) {
			g := keyValueStoreGroup()
			mutate(&g)
			if _, err := planHosted(g); err == nil || !strings.Contains(err.Error(), "refusing to publish anything") {
				t.Fatalf("planHosted = %v, want a refusal", err)
			}
		})
	}
}

// A store is never release-bound, and PreflightHosted hands back its
// defaulted spec.
func TestHostedKeyValueStoreIsNotReleaseBound(t *testing.T) {
	kv := &HostedWorkload{Tier: HostedTierKeyValueStore, Artifact: "queue", KeyValueStore: &v1alpha1.ManagedKeyValueStoreSpec{}}
	if got := hostedArtifactOf("queue", kv); got != "" {
		t.Errorf("hostedArtifactOf(key-value store) = %q, want \"\" (never release-bound)", got)
	}
	if hostedGroupHasPinnedArtifact(ServiceGroup{Services: []ResolvedService{{Name: "queue", Hosted: kv}}}) {
		t.Error("a store-only group must need no release")
	}
	items, err := PreflightHosted(keyValueStoreGroup())
	if err != nil {
		t.Fatal(err)
	}
	var got *v1alpha1.ManagedKeyValueStoreSpec
	for _, it := range items {
		if it.Name == "queue" {
			got = it.KeyValueStore
		}
	}
	if got == nil || got.Mode != v1alpha1.KeyValueStoreModeDurable || got.StorageGiB != 1 || got.Engine != v1alpha1.EngineValkey {
		t.Errorf("preflight store spec = %+v, want the defaulted durable valkey", got)
	}
}

// THE SAFETY PROPERTY. A control plane that does not run hosted key-value
// stores would refuse the ManagedKeyValueStore kind, or prune
// keyValueStoreRef and start the api with its connection settings empty.
// forge refuses before ensuring the environment or recording the bundle,
// naming the store and the capability. A pin bump (every decode feature) is
// not running them.
//
// MUTATION VERIFIED RED: dropping the checkKeyValueStoresRun call from
// Deploy → the deploy ensures the environment and succeeds.
func TestHostedDeployRefusesKeyValueStoresTheControlPlaneDoesNotRun(t *testing.T) {
	for name, features := range map[string][]string{
		"predates it":                      nil,
		"a pin bump: every decode feature": release.BundleDocFeatures(),
	} {
		t.Run(name, func(t *testing.T) {
			cp := &autoscaleCP{fakeCP: &fakeCP{status: readyStatus(digestA)}, features: features}
			recorded := false
			p := HostedProvider{Client: cp, PollInterval: time.Millisecond,
				RecordBundle: func(context.Context, string) (string, error) { recorded = true; return "", nil }}
			err := p.Deploy(context.Background(), keyValueStoreGroup())
			if err == nil || !strings.Contains(err.Error(), `forge.KeyValueStore queue is on forge.OnHosted`) || !strings.Contains(err.Error(), `"manages-key-value-stores"`) {
				t.Fatalf("Deploy = %v, want the hosted key-value store refused naming the capability", err)
			}
			if got := cp.procs(); !slices.Equal(got, []string{"GetCapabilities"}) {
				t.Errorf("refused, but the calls were %v; want only GetCapabilities", got)
			}
			if recorded {
				t.Error("refused, but the bundle was recorded")
			}
		})
	}
}

// A control plane that runs hosted key-value stores takes the deploy. It
// keeps no deployment row for a ManagedKeyValueStore, so the readiness wait
// observes only the workloads and the store is reported not_waited, never
// silently absent.
func TestHostedDeployPublishesKeyValueStoreAndDoesNotWaitOnIt(t *testing.T) {
	cp := &autoscaleCP{fakeCP: &fakeCP{status: readyStatus(digestA)}, features: []string{release.CapabilityManagesKeyValueStores}}
	var outcomes []cluster.RolloutObservation
	p := HostedProvider{Client: cp, PollInterval: time.Millisecond,
		RecordBundle: func(context.Context, string) (string, error) { return "", nil },
		OnRollout:    func(o cluster.RolloutObservation) { outcomes = append(outcomes, o) }}
	if err := p.Deploy(context.Background(), keyValueStoreGroup()); err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	if len(outcomes) != 3 {
		t.Fatalf("rollout outcomes = %+v, want the api and orders ready and the store not waited", outcomes)
	}
	for _, o := range outcomes {
		want := cluster.RolloutStateReady
		if o.Name == "queue" {
			want = cluster.RolloutStateNotWaited
			if o.Kind != "ManagedKeyValueStore" {
				t.Errorf("store outcome %+v, want kind ManagedKeyValueStore", o)
			}
		}
		if o.State != want {
			t.Errorf("outcome %+v, want %v", o, want)
		}
	}
}

// An env with no hosted key-value store never asks the control plane about
// them.
func TestHostedDeployWithoutKeyValueStoreAsksNothing(t *testing.T) {
	cp := &fakeCP{status: readyStatus(digestA)}
	if err := checkKeyValueStoresRun(context.Background(), cp, nil); err != nil {
		t.Fatal(err)
	}
	if len(cp.calls) != 0 {
		t.Errorf("calls = %v, want none", cp.procs())
	}
}
