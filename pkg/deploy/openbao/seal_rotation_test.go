package openbao

import (
	"fmt"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// Outside a rotation the render is what it always was: the pod reads one
// variable and the ExternalSecret one key. A rotation must not be something a
// store pays for by declaring nothing.
func TestSealEnv_NoRotationIsOneVariable(t *testing.T) {
	env := raftSpec().sealEnv()
	if len(env) != 1 || env[0].Name != "BAO_STATIC_KEY" || env[0].ValueFrom.SecretKeyRef.Key != StaticKeyKey {
		t.Fatalf("seal env without a previous key = %+v, want BAO_STATIC_KEY from %s alone", env, StaticKeyKey)
	}
}

// During a rotation every id is paired with its own key, in the pod's
// environment: config.hcl is not versioned and must not be what pairs them.
func TestSealEnv_RotationPairsEachIDWithItsKey(t *testing.T) {
	s := raftSpec()
	s.Seal = Seal{KeyID: "prod-2", PreviousKeyID: "prod-1"}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, e := range s.sealEnv() {
		if e.ValueFrom != nil {
			got[e.Name] = e.ValueFrom.SecretKeyRef.Name + "/" + e.ValueFrom.SecretKeyRef.Key
		} else {
			got[e.Name] = e.Value
		}
	}
	want := map[string]string{
		"BAO_STATIC_KEY":                  "openbao-unseal/static-key-prod-2",
		"BAO_STATIC_SEAL_CURRENT_KEY_ID":  "prod-2",
		"BAO_STATIC_SEAL_PREVIOUS_KEY":    "openbao-unseal/static-key-prod-1",
		"BAO_STATIC_SEAL_PREVIOUS_KEY_ID": "prod-1",
	}
	if len(got) != len(want) {
		t.Fatalf("seal env = %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
}

// Model ESO resyncing before any old container restarts, including the
// release that removes previous. Orphan targets survive ExternalSecret prune;
// within a target, reconciliation replaces the keys rather than merging them.
func TestSealRotation_PreviousPodsResolveAfterNextSecretSync(t *testing.T) {
	s := bootstrapRaftSpec()
	oldID := s.Seal.KeyID
	oldSecret := s.Bootstrap.SealSecretID
	const newID, newSecret = "prod-2", "unseal-prod-2"
	gsm := map[string]string{oldSecret: "old-key", newSecret: "new-key"}
	secrets := map[string]map[string]string{}
	sync := func(spec Spec) []corev1.EnvVar {
		t.Helper()
		objs, err := Render(spec)
		if err != nil {
			t.Fatal(err)
		}
		var env []corev1.EnvVar
		for _, o := range objs {
			if o.GetKind() == "ExternalSecret" && o.GetName() == spec.UnsealSecret() {
				sp := o.Object["spec"].(map[string]any)
				target := sp["target"].(map[string]any)
				if target["creationPolicy"] != "Orphan" || target["deletionPolicy"] != "Retain" {
					t.Fatal("rotation targets must survive pruning")
				}
				data := map[string]string{}
				for _, entry := range sp["data"].([]any) {
					e := entry.(map[string]any)
					id := e["remoteRef"].(map[string]any)["key"].(string)
					data[e["secretKey"].(string)] = gsm[id]
				}
				secrets[target["name"].(string)] = data
			}
			if o.GetKind() == "StatefulSet" {
				var pod corev1.PodTemplateSpec
				template := o.Object["spec"].(map[string]any)["template"].(map[string]any)
				if err := runtime.DefaultUnstructuredConverter.FromUnstructured(template, &pod); err != nil {
					t.Fatal(err)
				}
				for _, e := range pod.Spec.Containers[0].Env {
					if strings.HasPrefix(e.Name, "BAO_STATIC") {
						env = append(env, e)
					}
				}
			}
		}
		return env
	}
	resolve := func(env []corev1.EnvVar) string {
		t.Helper()
		values := map[string]string{}
		for _, e := range env {
			v := e.Value
			if e.ValueFrom != nil {
				r := e.ValueFrom.SecretKeyRef
				var ok bool
				v, ok = secrets[r.Name][r.Key]
				if !ok {
					t.Fatalf("restarting pod cannot resolve %s/%s", r.Name, r.Key)
				}
			}
			values[e.Name] = v
		}
		return fmt.Sprint(values)
	}
	previous := sync(s)
	var rollback Spec
	for release := 1; release <= 3; release++ {
		s.Seal.PreviousKeyID, s.Bootstrap.PreviousSealSecretID = newID, newSecret
		if release >= 2 {
			s.Seal.KeyID, s.Bootstrap.SealSecretID = newID, newSecret
			s.Seal.PreviousKeyID, s.Bootstrap.PreviousSealSecretID = oldID, oldSecret
		}
		if release == 2 {
			rollback = s
			b := *s.Bootstrap
			rollback.Bootstrap = &b
		}
		if release == 3 {
			s.Seal.PreviousKeyID, s.Bootstrap.PreviousSealSecretID = "", ""
		}
		before := resolve(previous)
		current := sync(s)
		if after := resolve(previous); after != before {
			t.Fatalf("release %d changed restarting previous pod's keys: %s -> %s", release, before, after)
		}
		resolve(current)
		previous = current
	}
	// Roll back to release 2 after release 3 has synchronized. Both releases'
	// pod templates must still resolve through the rollback and roll-forward.
	final := resolve(previous)
	rolledBack := sync(rollback)
	if got := resolve(previous); got != final {
		t.Fatalf("rollback changed release 3 keys: %s -> %s", final, got)
	}
	before := resolve(rolledBack)
	previous = sync(s)
	if got := resolve(rolledBack); got != before {
		t.Fatalf("roll-forward changed release 2 keys: %s -> %s", before, got)
	}
	// After release 3 completes and its rollback window closes, remove all
	// orphan rotation targets. The final pod still uses only the base Secret.
	for name := range secrets {
		if name != s.UnsealSecret() {
			delete(secrets, name)
		}
	}
	resolve(previous)
}

func TestSealRotation_OutOfBandStagedCleanup(t *testing.T) {
	s := raftSpec()
	s.Seal = Seal{KeyID: "prod-2", PreviousKeyID: "prod-1"}
	previous := s.sealEnv()
	// The operator updates static-key before release 3, retaining the
	// ID-addressed entries until all previous pods have been replaced.
	secret := map[string]string{
		StaticKeyKey: "new", staticKeyFor("prod-2"): "new", staticKeyFor("prod-1"): "old",
	}
	check := func(env []corev1.EnvVar) {
		t.Helper()
		for _, e := range env {
			if e.ValueFrom != nil {
				r := e.ValueFrom.SecretKeyRef
				if r.Name != s.Name+"-unseal" || secret[r.Key] == "" {
					t.Fatalf("restarting pod cannot resolve %s/%s", r.Name, r.Key)
				}
			}
		}
	}
	s.Seal.PreviousKeyID = ""
	current := s.sealEnv()
	check(previous)
	check(current)
	delete(secret, staticKeyFor("prod-1"))
	delete(secret, staticKeyFor("prod-2"))
	check(current)
}

func TestValidate_SealRotationRefusals(t *testing.T) {
	bootstrap := func(previous string) *Bootstrap {
		return &Bootstrap{
			Project: "acme-prod", ReaderServiceAccount: "openbao-bootstrap-reader",
			ReaderGSA:    "openbao-bootstrap-reader@acme-prod.iam.gserviceaccount.com",
			EscrowGSA:    "openbao-escrow-writer@acme-prod.iam.gserviceaccount.com",
			ESONamespace: "external-secrets", SealSecretID: "unseal", EscrowSecretID: "recovery",
			PreviousSealSecretID: previous,
		}
	}
	for name, tc := range map[string]struct {
		seal      Seal
		bootstrap *Bootstrap
		want      string
	}{
		"one id for both keys":       {Seal{KeyID: "prod-1", PreviousKeyID: "prod-1"}, nil, "need different ids"},
		"an id that is no key name":  {Seal{KeyID: "prod-2", PreviousKeyID: "prod/1"}, nil, "seal key id"},
		"a previous id and no value": {Seal{KeyID: "prod-2", PreviousKeyID: "prod-1"}, bootstrap(""), "declared together"},
		"a value and no previous id": {Seal{KeyID: "prod-2"}, bootstrap("unseal-1"), "declared together"},
		"one secret for both keys":   {Seal{KeyID: "prod-2", PreviousKeyID: "prod-1"}, bootstrap("unseal"), "each bootstrap value is its own secret"},
	} {
		s := raftSpec()
		s.Seal, s.Bootstrap = tc.seal, tc.bootstrap
		if err := s.WithDefaults().Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: Validate() = %v, want an error saying %q", name, err, tc.want)
		}
	}
}
