package deploy

import (
	"bytes"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/resource"
	"sigs.k8s.io/yaml"

	"github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
)

func keyValueStore(name string, spec v1alpha1.ManagedKeyValueStoreSpec) *v1alpha1.ManagedKeyValueStore {
	kvs := &v1alpha1.ManagedKeyValueStore{Spec: spec}
	kvs.Name = name
	return kvs
}

func renderKVS(t *testing.T, spec v1alpha1.ManagedKeyValueStoreSpec) map[string]map[string]any {
	t.Helper()
	objs, err := Render(keyValueStore("queue", spec), ctx)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	return objects(t, objs)
}

// TestGoldenKeyValueStore pins RenderManagedKeyValueStore's complete output
// for each mode, so any change to the store's objects is a reviewed diff.
// Regenerate with: go test ./pkg/deploy -run TestGoldenKeyValueStore -update
func TestGoldenKeyValueStore(t *testing.T) {
	for _, c := range []struct {
		golden string
		spec   v1alpha1.ManagedKeyValueStoreSpec
	}{
		{"key_value_store_cache", v1alpha1.ManagedKeyValueStoreSpec{Mode: v1alpha1.KeyValueStoreModeCache, MemoryMiB: 512}},
		{"key_value_store_durable", v1alpha1.ManagedKeyValueStoreSpec{}},
	} {
		t.Run(c.golden, func(t *testing.T) {
			objs, err := RenderManagedKeyValueStore("queue", c.spec, goldenCtx)
			if err != nil {
				t.Fatal(err)
			}
			var buf bytes.Buffer
			for _, o := range objs {
				b, err := yaml.Marshal(o.Object)
				if err != nil {
					t.Fatal(err)
				}
				buf.WriteString("---\n")
				buf.Write(b)
			}
			path := filepath.Join("testdata", c.golden+".golden.yaml")
			if *updateGolden {
				if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v (regenerate with -update)", err)
			}
			if !bytes.Equal(want, buf.Bytes()) {
				t.Errorf("%s differs from the render (-update to accept):\n--- got\n%s", path, buf.String())
			}
		})
	}
}

// TestRenderManagedKeyValueStoreObjects: the object set, and that the store
// renders no Secret (the password is the executor's) and no NetworkPolicy.
func TestRenderManagedKeyValueStoreObjects(t *testing.T) {
	got := keysOf(renderKVS(t, v1alpha1.ManagedKeyValueStoreSpec{}))
	want := []string{"ConfigMap/queue-valkey-config", "Service/queue", "Service/queue-hl", "StatefulSet/queue"}
	if !slices.Equal(got, want) {
		t.Fatalf("objects = %v, want %v", got, want)
	}
}

// TestRenderManagedKeyValueStoreModes: durable persists and refuses writes
// when full, on a claim of the derived size; cache persists nothing and
// evicts, on an emptyDir. maxmemory is the sizing table's.
func TestRenderManagedKeyValueStoreModes(t *testing.T) {
	for _, c := range []struct {
		spec       v1alpha1.ManagedKeyValueStoreSpec
		confHas    []string
		confHasNot []string
		claim      string
		retention  string
		deletion   string
	}{
		{
			spec:       v1alpha1.ManagedKeyValueStoreSpec{},
			confHas:    []string{"maxmemory 153mb", "maxmemory-policy noeviction", "appendonly yes", "appendfsync everysec", "save 3600 1 300 100 60 10000"},
			confHasNot: []string{"allkeys-lru", `save ""`},
			claim:      "1Gi", retention: "Retain", deletion: "retain",
		},
		{
			spec:    v1alpha1.ManagedKeyValueStoreSpec{MemoryMiB: 4096, StorageGiB: 20, DeletionPolicy: v1alpha1.DeletionPolicyDelete},
			confHas: []string{"maxmemory 2457mb", "maxmemory-policy noeviction"},
			claim:   "20Gi", retention: "Delete", deletion: "delete",
		},
		{
			spec:       v1alpha1.ManagedKeyValueStoreSpec{Mode: v1alpha1.KeyValueStoreModeCache},
			confHas:    []string{"maxmemory 204mb", "maxmemory-policy allkeys-lru", `save ""`, "appendonly no"},
			confHasNot: []string{"noeviction", "appendonly yes"},
			deletion:   "delete",
		},
	} {
		t.Run(fmt.Sprintf("%s-%d", c.spec.Mode, c.spec.MemoryMiB), func(t *testing.T) {
			objs := renderKVS(t, c.spec)
			conf := get(objs["ConfigMap/queue-valkey-config"], "data", "valkey.conf").(string)
			if want := fmt.Sprintf("maxmemory %dmb", c.spec.Sizing().MaxMemoryMiB); !strings.Contains(conf, want+"\n") {
				t.Errorf("conf lacks the sizing table's %q:\n%s", want, conf)
			}
			for _, s := range c.confHas {
				if !strings.Contains(conf, s+"\n") {
					t.Errorf("conf lacks %q:\n%s", s, conf)
				}
			}
			for _, s := range c.confHasNot {
				if strings.Contains(conf, s) {
					t.Errorf("conf has %q:\n%s", s, conf)
				}
			}
			sts := objs["StatefulSet/queue"]
			claims := asSlice(get(sts, "spec", "volumeClaimTemplates"))
			var dataVolume any
			for _, v := range asSlice(get(podOf(sts), "volumes")) {
				if get(v, "name") == "data" {
					dataVolume = v
				}
			}
			if c.claim == "" {
				if len(claims) != 0 || get(sts, "spec", "persistentVolumeClaimRetentionPolicy") != nil {
					t.Errorf("a cache has a volume claim: %v", claims)
				}
				if get(dataVolume, "emptyDir") == nil {
					t.Errorf("a cache's /data is not an emptyDir: %v", dataVolume)
				}
			} else {
				if len(claims) != 1 || get(claims[0], "spec", "resources", "requests", "storage") != c.claim {
					t.Errorf("claims = %v, want one of %s", claims, c.claim)
				}
				if get(claims[0], "status") != nil {
					t.Error("the claim template carries a status")
				}
				if dataVolume != nil {
					t.Errorf("a durable store also has a pod volume named data: %v", dataVolume)
				}
				if got := get(sts, "spec", "persistentVolumeClaimRetentionPolicy", "whenDeleted"); got != c.retention {
					t.Errorf("whenDeleted = %v, want %s", got, c.retention)
				}
				if got := get(sts, "spec", "persistentVolumeClaimRetentionPolicy", "whenScaled"); got != "Retain" {
					t.Errorf("whenScaled = %v: a lapse must never delete the data", got)
				}
			}
			if got := get(sts, "metadata", "annotations", AnnotationDeletionPolicy); got != c.deletion {
				t.Errorf("%s = %v, want %s", AnnotationDeletionPolicy, got, c.deletion)
			}
			valkey := get(podOf(sts), "containers", 0)
			if got := resource.MustParse(get(valkey, "resources", "limits", "memory").(string)); got.Value() != c.spec.Sizing().MemoryBytes() {
				t.Errorf("memory limit = %v, want the sizing table's %d MiB", got.String(), c.spec.Sizing().MemoryMiB)
			}
			if get(valkey, "resources", "limits", "memory") != get(valkey, "resources", "requests", "memory") {
				t.Error("memory request != limit: the OOM killer must never be the eviction policy")
			}
		})
	}
}

// TestRenderManagedKeyValueStoreHardening: Pod Security restricted, the
// image's valkey user, a read-only root filesystem, no token, and every
// image pinned by digest.
func TestRenderManagedKeyValueStoreHardening(t *testing.T) {
	for _, mode := range []v1alpha1.KeyValueStoreMode{v1alpha1.KeyValueStoreModeCache, v1alpha1.KeyValueStoreModeDurable} {
		pod := podOf(renderKVS(t, v1alpha1.ManagedKeyValueStoreSpec{Mode: mode})["StatefulSet/queue"])
		if msg := psaRestrictedViolation(pod); msg != "" {
			t.Errorf("%s: %s", mode, msg)
		}
		if get(pod, "securityContext", "runAsUser") != float64(999) || get(pod, "securityContext", "fsGroup") != float64(1000) {
			t.Errorf("%s: pod identity = %v", mode, get(pod, "securityContext"))
		}
		if get(pod, "automountServiceAccountToken") != false || get(pod, "enableServiceLinks") != false {
			t.Errorf("%s: token or service links not off", mode)
		}
		containers := append(asSlice(get(pod, "containers")), asSlice(get(pod, "initContainers"))...)
		if len(containers) != 3 {
			t.Fatalf("%s: %d containers, want valkey, metrics and the auth init", mode, len(containers))
		}
		for _, c := range containers {
			if get(c, "securityContext", "readOnlyRootFilesystem") != true {
				t.Errorf("%s: %v has a writable root filesystem", mode, get(c, "name"))
			}
			if img := get(c, "image").(string); !strings.Contains(img, "@sha256:") {
				t.Errorf("%s: %v image %s is not pinned by digest", mode, get(c, "name"), img)
			}
		}
	}
}

// TestRenderManagedKeyValueStoreCredential: the password reaches the pod only
// from the credential Secret, never as a literal, an argument or ConfigMap
// data, and the init container writes a hash of it into a memory volume.
func TestRenderManagedKeyValueStoreCredential(t *testing.T) {
	objs := renderKVS(t, v1alpha1.ManagedKeyValueStoreSpec{})
	pod := podOf(objs["StatefulSet/queue"])
	secret := KeyValueStoreCredentialSecretName("queue")
	if secret != "forge-kvs-queue" {
		t.Fatalf("credential Secret = %s; the hosted operator writes forge-kvs-<name>", secret)
	}
	for _, c := range append(asSlice(get(pod, "containers")), asSlice(get(pod, "initContainers"))...) {
		for _, e := range asSlice(get(c, "env")) {
			name := get(e, "name").(string)
			if !strings.Contains(name, "AUTH") && !strings.Contains(name, "PASSWORD") {
				continue
			}
			if get(e, "value") != nil || get(e, "valueFrom", "secretKeyRef", "name") != secret || get(e, "valueFrom", "secretKeyRef", "key") != "password" {
				t.Errorf("%v %s is not read from %s/password: %v", get(c, "name"), name, secret, e)
			}
		}
	}
	var auth, cred any
	for _, v := range asSlice(get(pod, "volumes")) {
		switch get(v, "name") {
		case "auth":
			auth = v
		case "credential":
			cred = v
		}
	}
	if get(auth, "emptyDir", "medium") != "Memory" {
		t.Errorf("the ACL file's volume is not in memory: %v", auth)
	}
	if get(cred, "secret", "secretName") != secret {
		t.Errorf("credential volume = %v", cred)
	}
	script := strings.Join(anyStrings(get(pod, "initContainers", 0, "command")), " ")
	if !strings.Contains(script, "sha256sum /secret/password") || !strings.Contains(script, "#%s") {
		t.Errorf("the init container does not write the password's hash:\n%s", script)
	}
	conf := get(objs["ConfigMap/queue-valkey-config"], "data", "valkey.conf").(string)
	if !strings.Contains(conf, "aclfile /run/valkey/users.acl\n") {
		t.Errorf("valkey.conf does not load the ACL file:\n%s", conf)
	}
}

// TestKeyValueStoreACL: an explicit deny list, not -@dangerous, so what queue
// libraries call (INFO, KEYS, EVAL, blocking pops, CONFIG GET) still works.
func TestKeyValueStoreACL(t *testing.T) {
	rules := get(renderKVS(t, v1alpha1.ManagedKeyValueStoreSpec{})["ConfigMap/queue-valkey-config"], "data", "acl-rules").(string)
	fields := strings.Fields(rules)
	if !slices.Equal(fields[:3], []string{"~*", "&*", "+@all"}) {
		t.Errorf("rules start %v, want every key, channel and command first", fields[:3])
	}
	for _, deny := range []string{"-config|set", "-config|rewrite", "-shutdown", "-module", "-debug", "-replicaof", "-slaveof", "-sync", "-psync", "-monitor", "-acl|setuser", "-acl|load", "-acl|save", "-restore", "-migrate", "-bgsave"} {
		if !slices.Contains(fields, deny) {
			t.Errorf("rules do not deny %s", deny)
		}
	}
	for _, f := range fields {
		if strings.HasPrefix(f, "-@") {
			t.Errorf("rules deny the category %s, which strips commands queue libraries need", f)
		}
		for _, needed := range []string{"info", "keys", "eval", "evalsha", "brpop", "blmove", "config|get", "client", "flushdb", "function", "xadd"} {
			if f == "-"+needed {
				t.Errorf("rules deny %s", needed)
			}
		}
	}
}

// TestRenderManagedKeyValueStoreConfigRolls: a config change changes the pod
// template, so the pod restarts onto it (Valkey reads its config at start).
func TestRenderManagedKeyValueStoreConfigRolls(t *testing.T) {
	hash := func(spec v1alpha1.ManagedKeyValueStoreSpec) any {
		return get(renderKVS(t, spec)["StatefulSet/queue"], "spec", "template", "metadata", "annotations", "forge.dev/config-hash")
	}
	a, b := hash(v1alpha1.ManagedKeyValueStoreSpec{}), hash(v1alpha1.ManagedKeyValueStoreSpec{Mode: v1alpha1.KeyValueStoreModeCache})
	if a == nil || a == b {
		t.Errorf("config hash %v / %v: a mode change must roll the pod", a, b)
	}
	if a != hash(v1alpha1.ManagedKeyValueStoreSpec{}) {
		t.Error("config hash is not deterministic")
	}
}

// TestRenderManagedKeyValueStoreNoVersionStamp: a release must not restart
// the store.
func TestRenderManagedKeyValueStoreNoVersionStamp(t *testing.T) {
	c := ctx
	c.Version, c.Env = "v9.9.9", "prod"
	objs, err := RenderManagedKeyValueStore("queue", v1alpha1.ManagedKeyValueStoreSpec{}, c)
	if err != nil {
		t.Fatal(err)
	}
	sts := objects(t, objs)["StatefulSet/queue"]
	if get(sts, "spec", "template", "metadata", "labels", LabelVersion) != nil {
		t.Error("the pod template carries the release version: every release would restart the store")
	}
	if get(sts, "spec", "template", "metadata", "labels", LabelEnv) != "prod" {
		t.Error("the pod template lacks the env stamp")
	}
	for _, claim := range asSlice(get(sts, "spec", "volumeClaimTemplates")) {
		if get(claim, "metadata", "labels", LabelEnv) != nil || get(claim, "metadata", "labels", LabelPartOf) != nil {
			t.Error("the claim template carries a mutable label; claim templates are immutable")
		}
	}
}

func TestRenderManagedKeyValueStoreRefuses(t *testing.T) {
	_, err := RenderManagedKeyValueStore("queue", v1alpha1.ManagedKeyValueStoreSpec{Mode: v1alpha1.KeyValueStoreModeCache, StorageGiB: 5}, ctx)
	mustErr(t, err, "cache mode persists nothing")
	_, err = RenderManagedKeyValueStore("queue", v1alpha1.ManagedKeyValueStoreSpec{MemoryMiB: 300}, ctx)
	mustErr(t, err, "memoryMiB 300")
	_, err = RenderManagedKeyValueStore("1queue", v1alpha1.ManagedKeyValueStoreSpec{}, ctx)
	mustErr(t, err, "managedkeyvaluestore")
	_, err = RenderManagedKeyValueStore("queue", v1alpha1.ManagedKeyValueStoreSpec{}, Context{})
	mustErr(t, err, "no namespace")
}

// TestKeyValueStoreCredentialSecret: every credential key, derived from one
// password, with the URL escaping what a URL must.
func TestKeyValueStoreCredentialSecret(t *testing.T) {
	c := ctx
	c.Env = "prod"
	s, err := KeyValueStoreCredentialSecret("queue", "p@ss:w/rd", c)
	if err != nil {
		t.Fatal(err)
	}
	if s.GetName() != "forge-kvs-queue" || s.GetNamespace() != ctx.Namespace || s.GetLabels()[LabelEnv] != "prod" {
		t.Errorf("metadata = %v", s.Object["metadata"])
	}
	data := s.Object["stringData"].(map[string]any)
	for _, k := range v1alpha1.KeyValueStoreCredentialKeys {
		if _, ok := data[string(k)]; !ok {
			t.Errorf("Secret lacks key %s", k)
		}
	}
	if len(data) != len(v1alpha1.KeyValueStoreCredentialKeys) {
		t.Errorf("Secret keys = %v", data)
	}
	if data["host"] != "queue.acme-prod.svc" || data["port"] != "6379" || data["username"] != "default" || data["password"] != "p@ss:w/rd" {
		t.Errorf("stringData = %v", data)
	}
	u, err := url.Parse(data["url"].(string))
	if err != nil {
		t.Fatal(err)
	}
	pw, _ := u.User.Password()
	if u.Scheme != "redis" || u.Host != "queue.acme-prod.svc:6379" || u.Path != "/0" || u.User.Username() != "default" || pw != "p@ss:w/rd" {
		t.Errorf("url = %s", data["url"])
	}
	_, err = KeyValueStoreCredentialSecret("queue", "", ctx)
	mustErr(t, err, "needs a password")
}
