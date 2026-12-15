package deploytarget

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
	"github.com/reliant-labs/forge/pkg/release"
)

// featuredGroup is hostedGroup with the database declaring every optional
// feature and the api reading it pooled.
func featuredGroup() ServiceGroup {
	g := hostedGroup("v1", map[string]string{"api": digestA}, v1alpha1.Resources{})
	g.Services[0].Hosted.Workload.Env = []v1alpha1.EnvVar{{Name: "DATABASE_URL", DatabaseRef: &v1alpha1.DatabaseRef{Name: "orders", Pooled: true}}}
	*g.Services[1].Hosted.Database = v1alpha1.ManagedDatabaseSpec{
		Instances:       3,
		Backup:          &v1alpha1.DatabaseBackupSpec{RetentionDays: 14},
		StorageAutogrow: &v1alpha1.DatabaseStorageAutogrow{MaxGiB: 50},
		Pooler:          &v1alpha1.DatabasePooler{},
		Synchronous:     &v1alpha1.DatabaseSynchronous{},
	}
	return g
}

// allDatabaseCapabilities is every capability the optional features need.
func allDatabaseCapabilities() []string {
	return []string{release.CapabilityAppliesDatabaseRetention, release.CapabilityAutogrowsDatabaseStorage,
		release.CapabilityPoolsDatabaseConnections, release.CapabilityReplicatesDatabaseSynchronously}
}

// THE SAFETY PROPERTY. A control plane that predates a managed-database
// feature decodes the spec and its CRD prunes the field: no retention, no
// autogrow, no pooler, an asynchronous "synchronous" database, all with the
// deploy green. forge refuses before ensuring the environment or recording
// the bundle, naming each declaration and the capability it lacks.
//
// MUTATIONS VERIFIED RED:
//   - dropping the checkDatabaseFeaturesApplied call from Deploy → the
//     deploy ensures the environment and succeeds;
//   - dropping a feature from hostedDatabaseFeatureUses → its line is missing.
func TestHostedDeployRefusesDatabaseFeaturesTheControlPlaneDoesNotApply(t *testing.T) {
	wants := []string{
		`managed database "orders" declares backup.retentionDays, but this control plane does not apply it yet (it does not advertise "applies-database-retention")`,
		`managed database "orders" declares storageAutogrow, but this control plane does not apply it yet (it does not advertise "autogrows-database-storage")`,
		`managed database "orders" declares pooler, but this control plane does not apply it yet (it does not advertise "pools-database-connections")`,
		`managed database "orders" declares synchronous, but this control plane does not apply it yet (it does not advertise "replicates-database-synchronously")`,
		`workload "api" env var DATABASE_URL declares databaseRef.pooled, but this control plane does not apply it yet (it does not advertise "pools-database-connections")`,
	}
	for name, features := range map[string][]string{
		"predates them":                    nil,
		"a pin bump: every decode feature": release.BundleDocFeatures(),
	} {
		t.Run(name, func(t *testing.T) {
			cp := &autoscaleCP{fakeCP: &fakeCP{status: readyStatus(digestA)}, features: features}
			recorded := false
			p := HostedProvider{Client: cp, PollInterval: time.Millisecond,
				RecordBundle: func(context.Context, string) (string, error) { recorded = true; return "", nil }}
			err := p.Deploy(context.Background(), featuredGroup())
			if err == nil {
				t.Fatal("Deploy accepted features the control plane does not apply")
			}
			for _, want := range wants {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("Deploy error does not contain %q:\n%v", want, err)
				}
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

// One missing capability refuses only the features it gates.
func TestHostedDeployRefusesOnlyTheUnadvertisedDatabaseFeature(t *testing.T) {
	var caps []string
	for _, c := range allDatabaseCapabilities() {
		if c != release.CapabilityPoolsDatabaseConnections {
			caps = append(caps, c)
		}
	}
	cp := &autoscaleCP{fakeCP: &fakeCP{status: readyStatus(digestA)}, features: caps}
	p := HostedProvider{Client: cp, PollInterval: time.Millisecond, RecordBundle: func(context.Context, string) (string, error) { return "", nil }}
	err := p.Deploy(context.Background(), featuredGroup())
	if err == nil || !strings.Contains(err.Error(), "declares pooler") || !strings.Contains(err.Error(), "declares databaseRef.pooled") {
		t.Fatalf("Deploy = %v, want the pooler and the pooled ref refused", err)
	}
	for _, f := range []string{"backup.retentionDays", "storageAutogrow", "declares synchronous"} {
		if strings.Contains(err.Error(), f) {
			t.Errorf("refused %s, whose capability is advertised: %v", f, err)
		}
	}
}

// A control plane that advertises every capability takes the deploy as usual,
// and a deploy that uses no feature never asks.
func TestHostedDeployAcceptsDatabaseFeaturesTheControlPlaneApplies(t *testing.T) {
	cp := &autoscaleCP{fakeCP: &fakeCP{status: readyStatus(digestA)}, features: allDatabaseCapabilities()}
	p := HostedProvider{Client: cp, PollInterval: time.Millisecond, RecordBundle: func(context.Context, string) (string, error) { return "", nil }}
	if err := p.Deploy(context.Background(), featuredGroup()); err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	if got, want := cp.procs(), []string{"GetCapabilities", "EnsureEnvironment", "GetStatus"}; !slices.Equal(got, want) {
		t.Errorf("calls = %v, want %v", got, want)
	}

	plain := &autoscaleCP{fakeCP: &fakeCP{status: readyStatus(digestA)}}
	p.Client = plain
	if err := p.Deploy(context.Background(), hostedGroup("v1", map[string]string{"api": digestA}, v1alpha1.Resources{})); err != nil {
		t.Fatalf("plain Deploy: %v", err)
	}
	if slices.Contains(plain.procs(), "GetCapabilities") {
		t.Errorf("a deploy using no optional feature asked for capabilities: %v", plain.procs())
	}
}

// A pooled reference to a database that declares no pooler can never
// resolve: refused at planning, whatever the control plane advertises.
func TestHostedPlanRefusesAPooledRefWithoutAPooler(t *testing.T) {
	g := featuredGroup()
	g.Services[1].Hosted.Database.Pooler = nil
	_, err := planHosted(g)
	for _, want := range []string{
		`api: env var DATABASE_URL reads databaseRef "orders" pooled, but that ManagedDatabase declares no pooler`,
		`its pooled credential Secret orders-pooler-app will never exist`,
	} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("planHosted = %v, want it to contain %q", err, want)
		}
	}
}

// A workload named like a database's pooler would share the Pooler's
// Deployment, Service and ServiceAccount in the env's one namespace: refused
// at planning, before anything is published.
func TestHostedPlanRefusesAWorkloadNamedLikeAPooler(t *testing.T) {
	g := featuredGroup()
	g.Services[0].Name = "orders-pooler-rw"
	_, err := planHosted(g)
	want := `workload "orders-pooler-rw" is the name of database "orders"'s pooler`
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("planHosted = %v, want it to contain %q", err, want)
	}
}

// Every DatabaseFeature forge can declare has a capability that gates it, so
// a new field cannot reach a control plane ungated.
func TestEveryDatabaseFeatureHasACapability(t *testing.T) {
	for _, f := range v1alpha1.DatabaseFeatures {
		if release.ManagedDatabaseFeatureCapability(string(f)) == "" {
			t.Errorf("v1alpha1.DatabaseFeature %q has no capability in release.ManagedDatabaseFeatureCapability", f)
		}
	}
}
