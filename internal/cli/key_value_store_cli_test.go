package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/deploytarget"
	forgeconfig "github.com/reliant-labs/forge/pkg/config"
	"github.com/reliant-labs/forge/pkg/deploy"
	deployv1alpha1 "github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
)

// A bucketRef, emailRef or keyValueStoreRef is a reference resolved to a
// Secret where the workload runs, exactly like a databaseRef: the config
// check hands it a placeholder (not the empty literal the spec's unset Value
// is, which would fail a required field the pod does get), and the
// KCLEnvVar projection — host env layering and the secret preflight — never
// reads it as an empty literal.
//
// MUTATION VERIFIED RED: dropping BucketRef/EmailRef/KeyValueStoreRef from
// envReadsResource fails both halves.
func TestResourceRefsAreReferencesNotEmptyLiterals(t *testing.T) {
	refs := []deployv1alpha1.EnvVar{
		{Name: "REDIS_URL", KeyValueStoreRef: &deployv1alpha1.KeyValueStoreRef{Name: "queue"}},
		{Name: "S3_BUCKET", BucketRef: &deployv1alpha1.BucketRef{Name: "uploads", Key: deployv1alpha1.BucketKeyBucket}},
		{Name: "SMTP_HOST", EmailRef: &deployv1alpha1.EmailRef{Name: "mail", Key: deployv1alpha1.EmailKeySMTPHost}},
	}
	w := signerWorkload(refs...)
	env := configCheckEnv(w.Spec)
	for _, e := range refs {
		if env[e.Name] != forgeconfig.CheckPlaceholder {
			t.Errorf("config check env[%s] = %q, want the placeholder for a reference", e.Name, env[e.Name])
		}
	}
	if got, want := env[forgeconfig.CheckPresentEnv], "REDIS_URL,S3_BUCKET,SMTP_HOST"; got != want {
		t.Errorf("%s = %q, want %q", forgeconfig.CheckPresentEnv, got, want)
	}
	for _, ev := range w.EnvVars() {
		t.Errorf("EnvVars projected reference %s as a literal %q", ev.Name, ev.Value)
	}
	if host := w.HostEnv(); len(host) != 0 {
		t.Errorf("HostEnv = %v, want no literal for a reference", host)
	}
}

// valuesProvider is a file-kind secrets.Provider over a fixed map.
type valuesProvider map[string]string

func (p valuesProvider) Kind() string { return "file" }
func (p valuesProvider) Resolve(name string) (string, bool) {
	v, ok := p[name]
	return v, ok
}
func (p valuesProvider) All() map[string]string { return p }

// mintedStoreEntities is an env on forge.FileSecrets with one cluster store
// whose password forge mints, one supplied by a required ExternalSecret (no
// password_secret), and one on hosting.
func mintedStoreEntities(cluster string) *KCLEntities {
	return &KCLEntities{
		Project: "acme", Env: "dev",
		SecretProvider: &SecretProviderEntity{Type: "file", Path: "secrets/dev.yaml"},
		KeyValueStores: []KeyValueStoreEntity{
			{Name: "jobs", Runtime: RuntimeCluster, Cluster: cluster, Namespace: "acme-dev", PasswordSecret: "FORGE_KVS_JOBS_PASSWORD"},
			{Name: "other", Runtime: RuntimeCluster, Cluster: cluster, Namespace: "acme-dev"},
			{Name: "sessions", Runtime: RuntimeHosted},
		},
	}
}

// On forge.FileSecrets forge writes a minted store's credential Secret from
// the password in the env's secret file: every key a reference reads, the
// URL built from that password, in the store's namespace and cluster. A
// store the env supplies another way, and a hosted one, get nothing.
func TestKeyValueStoreSecretPlacementsWriteTheMintedCredential(t *testing.T) {
	e := mintedStoreEntities("k3d-acme")
	ps, err := keyValueStoreSecretPlacements(e, valuesProvider{"FORGE_KVS_JOBS_PASSWORD": "0123abcd"})
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 1 || ps[0].cluster != "k3d-acme" || ps[0].namespace != "acme-dev" || len(ps[0].mans) != 1 {
		t.Fatalf("placements = %+v, want one Secret into k3d-acme/acme-dev", ps)
	}
	m := ps[0].mans[0]
	md := m["metadata"].(map[string]any)
	if m["kind"] != "Secret" || md["name"] != "forge-kvs-jobs" || md["namespace"] != "acme-dev" {
		t.Errorf("rendered %v %v/%v, want Secret acme-dev/forge-kvs-jobs", m["kind"], md["namespace"], md["name"])
	}
	data := m["stringData"].(map[string]any)
	want := map[string]string{
		"url": "redis://default:0123abcd@jobs.acme-dev.svc:6379/0", "host": "jobs.acme-dev.svc",
		"port": "6379", "username": "default", "password": "0123abcd",
	}
	for k, v := range want {
		if data[k] != v {
			t.Errorf("stringData[%s] = %v, want %q", k, data[k], v)
		}
	}
	if len(data) != len(deployv1alpha1.KeyValueStoreCredentialKeys) {
		t.Errorf("stringData has %d keys, want one per KeyValueStoreCredentialKey: %v", len(data), data)
	}

	if got := keyValueStorePasswordNames(e); len(got) != 1 || got[0] != "FORGE_KVS_JOBS_PASSWORD" {
		t.Errorf("keyValueStorePasswordNames = %v, want the minted store's alone", got)
	}
	if !slices.Contains(generatableSecretNames(e), "FORGE_KVS_JOBS_PASSWORD") {
		t.Error("generate cannot mint a store's password nothing else references: its own pod reads it")
	}
	var supplied bool
	for _, s := range secretSupplyForPreflight(e) {
		if s.Name == "forge-kvs-jobs" {
			supplied = true
		}
	}
	if !supplied {
		t.Error("the render-time secret gate does not see forge-kvs-jobs as supplied, so the store's own pod mount reads as undeclared")
	}
}

// The minted Secret is plaintext rendered on this machine: a store on a
// cluster forge does not create is refused, and a password the file lacks is
// named with its fix rather than written empty.
func TestKeyValueStoreSecretPlacementsRefuse(t *testing.T) {
	_, err := keyValueStoreSecretPlacements(mintedStoreEntities("gke_acme_us-central1_prod"), valuesProvider{"FORGE_KVS_JOBS_PASSWORD": "x"})
	if err == nil || !strings.Contains(err.Error(), "LOCAL clusters only") || !strings.Contains(err.Error(), "forge.key_value_store_secret") {
		t.Errorf("remote cluster: err = %v, want the local-only refusal naming forge.key_value_store_secret", err)
	}
	_, err = keyValueStoreSecretPlacements(mintedStoreEntities("k3d-acme"), valuesProvider{})
	if err == nil || !strings.Contains(err.Error(), "FORGE_KVS_JOBS_PASSWORD has no value") || !strings.Contains(err.Error(), "forge secret ensure") {
		t.Errorf("missing password: err = %v, want it named with its fix", err)
	}
}

func TestKeyValueStoreCredentialsStayInTheirNamespace(t *testing.T) {
	e := mintedStoreEntities("k3d-acme")
	e.KeyValueStores = append(e.KeyValueStores, KeyValueStoreEntity{
		Name: "isolated", Runtime: RuntimeCluster, Cluster: "k3d-other", Namespace: "other-data", PasswordSecret: "OTHER_PASSWORD",
	})
	ps, err := keyValueStoreSecretPlacements(e, valuesProvider{"FORGE_KVS_JOBS_PASSWORD": "jobs-only", "OTHER_PASSWORD": "other-only"})
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 2 {
		t.Fatalf("placements = %d", len(ps))
	}
	for _, p := range ps {
		want := "jobs-only"
		if p.namespace == "other-data" {
			want = "other-only"
			if p.cluster != "k3d-other" {
				t.Fatal("wrong cluster")
			}
		} else if p.namespace != "acme-dev" || p.cluster != "k3d-acme" {
			t.Fatal("wrong placement")
		}
		if len(p.mans) != 1 {
			t.Fatal("credentials crossed namespaces")
		}
		m := p.mans[0]
		if m["metadata"].(map[string]any)["namespace"] != p.namespace || m["stringData"].(map[string]any)["password"] != want {
			t.Fatal("credential crossed namespaces")
		}
	}
}

func TestKeyValueStoreDryRunDoesNotWrite(t *testing.T) {
	for _, existing := range []bool{false, true} {
		t.Run(fmt.Sprint(existing), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "secrets.yaml")
			original := "OTHER: keep-me\n"
			if existing {
				if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			e := mintedStoreEntities("k3d-acme")
			e.SecretProvider.Path = path
			err := applyKeyValueStoreSecretsTo(context.Background(), "dev", e, valuesProvider{}, true, secretTarget{sink: func(context.Context, secretPlacement) error {
				t.Fatal("dry-run reached sink")
				return nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			body, err := os.ReadFile(path)
			if existing {
				if err != nil || string(body) != original {
					t.Fatalf("dry-run changed file: %v", err)
				}
			} else if !os.IsNotExist(err) {
				t.Fatalf("dry-run created file: %v", err)
			}
		})
	}
}

type kvsCredentialGetter struct{ values map[string][]byte }

func (g kvsCredentialGetter) GetSecretValues(_ context.Context, cluster, namespace, name string) (map[string][]byte, bool, error) {
	if cluster != "k3d-acme" || namespace != "acme-dev" || name != "forge-kvs-jobs" {
		return nil, false, fmt.Errorf("wrong placement")
	}
	return g.values, g.values != nil, nil
}

func TestKeyValueStoreCredentialCreateOnly(t *testing.T) {
	ps, err := keyValueStoreSecretPlacements(mintedStoreEntities("k3d-acme"), valuesProvider{"FORGE_KVS_JOBS_PASSWORD": "new-password"})
	if err != nil {
		t.Fatal(err)
	}
	if !ps[0].createOnly {
		t.Fatal("placement permits ordinary apply")
	}
	values := map[string][]byte{}
	for k, v := range ps[0].mans[0]["stringData"].(map[string]any) {
		values[k] = []byte(v.(string))
	}
	for _, scenario := range []string{"same", "different", "missing-key", "absent", "race"} {
		t.Run(scenario, func(t *testing.T) {
			stored := map[string][]byte{}
			for k, v := range values {
				stored[k] = v
			}
			switch scenario {
			case "different":
				stored["password"] = []byte("original-password")
			case "missing-key":
				delete(stored, "url")
			case "absent", "race":
				stored = nil
			}
			calls := 0
			getter := &kvsMutableGetter{values: stored}
			err := createKeyValueStoreSecrets(context.Background(), ps[0], getter, func(context.Context, secretPlacement) error {
				calls++
				if scenario == "race" {
					getter.values = map[string][]byte{"password": []byte("original-password")}
					return fmt.Errorf("AlreadyExists")
				}
				return nil
			})
			wantError := scenario == "different" || scenario == "missing-key" || scenario == "race"
			if (err != nil) != wantError {
				t.Fatalf("error = %v", err)
			}
			wantCalls := 0
			if scenario == "absent" || scenario == "race" {
				wantCalls = 1
			}
			if calls != wantCalls {
				t.Fatalf("creates = %d, want %d", calls, wantCalls)
			}
			if scenario == "different" && string(stored["password"]) != "original-password" {
				t.Fatal("existing password changed")
			}
		})
	}
}

type kvsMutableGetter struct{ values map[string][]byte }

func (g *kvsMutableGetter) GetSecretValues(ctx context.Context, cluster, namespace, name string) (map[string][]byte, bool, error) {
	return (kvsCredentialGetter{g.values}).GetSecretValues(ctx, cluster, namespace, name)
}

// The hosted group publishes a hosted key-value store as its own tier beside
// the workload whose keyValueStoreRef reads it; the preflight admits the
// pair; and the platform's objects for it are the Valkey forge renders. A
// cluster store is not the hosted group's.
func TestHostedKeyValueStoresDecodeAndPublish(t *testing.T) {
	e, _ := loadContract(t, "key-value-store")
	group, err := buildHostedGroup("dev", e)
	if err != nil || group == nil {
		t.Fatalf("buildHostedGroup: %v (group %v)", err, group)
	}
	var store *deploytarget.ResolvedService
	for i, s := range group.Services {
		if s.Name == "jobs" {
			t.Error("the cluster store joined the hosted group")
		}
		if s.Name == "sessions" {
			store = &group.Services[i]
		}
	}
	if store == nil || store.Hosted == nil || store.Hosted.Tier != deploytarget.HostedTierKeyValueStore || store.Hosted.KeyValueStore == nil {
		t.Fatalf("services = %+v, want a key-value-store tier sessions", group.Services)
	}
	if store.Hosted.KeyValueStore.Mode != deployv1alpha1.KeyValueStoreModeCache {
		t.Errorf("sessions spec = %+v, want the declared cache", *store.Hosted.KeyValueStore)
	}
	items, err := deploytarget.PreflightHosted(*group)
	if err != nil {
		t.Fatalf("a hosted env with a store and its reader must be admissible: %v", err)
	}
	objs, err := platformObjectsOf(items)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"kind":"StatefulSet"`, `"name":"sessions"`, `"forge-kvs-sessions"`} {
		if !strings.Contains(string(objs), want) {
			t.Errorf("the platform's objects lack %s", want)
		}
	}
}

// An unclaimed deploy runs at most the plan's stores, each at most its
// memory and (durable) volume; a control plane that publishes no store caps
// runs none.
func TestClaimableKeyValueStoreReasons(t *testing.T) {
	caps := deploy.ClaimableLimitsFallback()
	store := func(name string, spec deployv1alpha1.ManagedKeyValueStoreSpec) KeyValueStoreEntity {
		return KeyValueStoreEntity{Name: name, Runtime: RuntimeHosted, Spec: spec}
	}
	fits := &KCLEntities{KeyValueStores: []KeyValueStoreEntity{
		store("queue", deployv1alpha1.ManagedKeyValueStoreSpec{MemoryMiB: 128}),
		{Name: "local", Runtime: RuntimeCluster, Spec: deployv1alpha1.ManagedKeyValueStoreSpec{MemoryMiB: 8192}},
	}}
	if got := claimableKeyValueStoreReasons(fits, caps); len(got) != 0 {
		t.Errorf("one 128 MiB store (and a cluster one): reasons %v, want none", got)
	}
	big := &KCLEntities{KeyValueStores: []KeyValueStoreEntity{
		store("queue", deployv1alpha1.ManagedKeyValueStoreSpec{MemoryMiB: 256, StorageGiB: 4}),
		store("cache", deployv1alpha1.ManagedKeyValueStoreSpec{MemoryMiB: 128, Mode: deployv1alpha1.KeyValueStoreModeCache}),
	}}
	got := strings.Join(claimableKeyValueStoreReasons(big, caps), "\n")
	for _, want := range []string{`key-value store "queue" asks for 256 MiB of memory (at most 128 MiB)`, "memory_mib = 128", `"queue" asks for a 4 GiB volume (at most 1 GiB)`, "2 key-value stores (1 is allowed)"} {
		if !strings.Contains(got, want) {
			t.Errorf("reasons lack %q:\n%s", want, got)
		}
	}
	if none := claimableKeyValueStoreReasons(fits, deploy.ClaimableLimits{}); len(none) == 0 {
		t.Error("a control plane that publishes no store caps admitted a store")
	}
}
