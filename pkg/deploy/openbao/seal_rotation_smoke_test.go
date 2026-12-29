package openbao

// The seal-key rotation rehearsal: a throwaway store, a real OpenBao 2.6.2 on
// one data volume, restarted through the three releases of a rotation exactly
// as forge renders them. Each server's seal environment is resolved from the
// rendered ExternalSecret and pod template, so the test covers the wiring that
// ESO and the kubelet do, not a hand-written copy of it.
//
// It settles, against a live server:
//
//   - a value written under the old key is readable at every step and after the
//     old key is gone;
//   - the store is re-encrypted to the new key on unseal (root and recovery
//     keys), so dropping `previous` really drops the old key;
//   - a pod of the previous release that restarts with the next release's
//     config.hcl still opens the store (its environment names both ids), which
//     is also the rollback from step 2 to step 1;
//   - the old key alone no longer opens the rotated store.
//
// Gated by -short (it boots containers).

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/testdocker"
)

// sealRelease is what one release gives a server: its config.hcl and the seal
// environment its pods get once ESO has synced.
type sealRelease struct {
	config string
	env    []string
}

// renderSealRelease renders spec and resolves the pod's seal variables against
// gsm (Secret Manager id -> value) through the rendered ExternalSecret.
func renderSealRelease(t *testing.T, spec Spec, gsm map[string]string) sealRelease {
	t.Helper()
	objs, err := Render(spec)
	if err != nil {
		t.Fatal(err)
	}
	var out sealRelease
	secret := map[string]string{}
	for _, o := range objs {
		switch {
		case o.GetKind() == "ConfigMap" && o.GetName() == spec.Name+"-config":
			data, _ := o.Object["data"].(map[string]any)
			out.config, _ = data["config.hcl"].(string)
		case o.GetKind() == "ExternalSecret" && o.GetName() == spec.UnsealSecret():
			sp, _ := o.Object["spec"].(map[string]any)
			entries, _ := sp["data"].([]any)
			for _, e := range entries {
				m := e.(map[string]any)
				id := m["remoteRef"].(map[string]any)["key"].(string)
				v, ok := gsm[id]
				if !ok {
					t.Fatalf("the ExternalSecret reads %q, which Secret Manager does not hold", id)
				}
				secret[m["secretKey"].(string)] = v
			}
		}
	}
	for _, o := range objs {
		if o.GetKind() != "StatefulSet" {
			continue
		}
		sp, _ := o.Object["spec"].(map[string]any)
		pod, _ := sp["template"].(map[string]any)["spec"].(map[string]any)
		c, _ := pod["containers"].([]any)[0].(map[string]any)
		envs, _ := c["env"].([]any)
		for _, e := range envs {
			m := e.(map[string]any)
			name := m["name"].(string)
			if !strings.HasPrefix(name, "BAO_STATIC") {
				continue
			}
			if v, ok := m["value"].(string); ok {
				out.env = append(out.env, name+"="+v)
				continue
			}
			key := m["valueFrom"].(map[string]any)["secretKeyRef"].(map[string]any)["key"].(string)
			v, ok := secret[key]
			if !ok {
				t.Fatalf("pod variable %s reads Secret key %q, which the ExternalSecret does not produce", name, key)
			}
			out.env = append(out.env, name+"="+v)
		}
	}
	if out.config == "" || len(out.env) == 0 {
		t.Fatalf("rendered no config.hcl or no seal environment")
	}
	return out
}

func TestSmoke_SealKeyRotationRehearsal(t *testing.T) {
	if testing.Short() {
		t.Skip("-short: boots OpenBao and the converge image; runs in task test")
	}
	if exec.Command("docker", "version").Run() != nil {
		t.Skip("docker is not available")
	}
	s := newSmoke(t)

	const oldID, newID = "rehearsal-1", "rehearsal-2"
	const oldSecret, newSecret = "openbao-unseal-rehearsal", "openbao-unseal-rehearsal-2"
	kb := make([]byte, 32)
	if _, err := rand.Read(kb); err != nil {
		t.Fatal(err)
	}
	gsm := map[string]string{oldSecret: s.hexKey, newSecret: hex.EncodeToString(kb)}

	// A volume that outlives each server container, owned by the image's user.
	// It hangs off a stopped, labelled holder, so `docker rm -v` (the cleanup,
	// or ReapStale after a killed run) takes it with it.
	holder := s.server + "-data"
	args := append([]string{"run", "--name", holder}, testdocker.Labels(smokeDockerOwner)...)
	args = append(args, "--user", "0", "-v", "/openbao/data", "--entrypoint", "chown", smokeOpenBaoImage, "100:1000", "/openbao/data")
	if out, err := exec.Command("docker", args...).CombinedOutput(); err != nil {
		t.Fatalf("create the data volume: %v\n%s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-fv", holder).Run() })
	s.dataFrom = holder

	spec := s.spec
	spec.Bootstrap = &Bootstrap{
		Project: "acme-prod", ReaderServiceAccount: "openbao-bootstrap-reader",
		ReaderGSA:    "openbao-bootstrap-reader@acme-prod.iam.gserviceaccount.com",
		EscrowGSA:    "openbao-escrow-writer@acme-prod.iam.gserviceaccount.com",
		ESONamespace: "external-secrets", SealSecretID: oldSecret, EscrowSecretID: "openbao-recovery-rehearsal",
	}
	release := func(current, currentSecret, previous, previousSecret string) sealRelease {
		sp := spec
		b := *spec.Bootstrap
		b.SealSecretID, b.PreviousSealSecretID = currentSecret, previousSecret
		sp.Bootstrap = &b
		sp.Seal = Seal{KeyID: current, PreviousKeyID: previous}
		return renderSealRelease(t, sp, gsm)
	}
	before := release(oldID, oldSecret, "", "")
	learn := release(oldID, oldSecret, newID, newSecret) // step 1
	swap := release(newID, newSecret, oldID, oldSecret)  // step 2
	after := release(newID, newSecret, "", "")           // step 3

	// boot replaces the server with one holding cfg and env, on the same data.
	boot := func(cfg string, env []string) {
		t.Helper()
		s.stop()
		mustWrite(t, filepath.Join(s.dir, "config.hcl"), cfg, 0o644)
		s.sealEnv = env
		s.start()
	}
	logs := func() string {
		out, _ := exec.Command("docker", "logs", s.server).CombinedOutput()
		return string(out)
	}
	// active waits for an unsealed, active node: sys/health answers 200 only then.
	active := func(step string) {
		t.Helper()
		deadline := time.Now().Add(60 * time.Second)
		for {
			if code, _ := s.api("", http.MethodGet, "sys/health", nil); code == 200 {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: the store did not unseal:\n%s", step, logs())
			}
			time.Sleep(300 * time.Millisecond)
		}
	}
	writer := func() string {
		return s.login("jwt-local", "consumer-control-plane-service", s.audience(), "system:serviceaccount:cp:admin-server", s.rsaKey)
	}
	write := func(name, value string) {
		t.Helper()
		s.must(writer(), http.MethodPut, "secret/data/tenants/demo/prod/"+name, map[string]any{"data": map[string]any{"value": value}})
	}
	read := func(step, name, want string) {
		t.Helper()
		tok := s.login("jwt-local", s.role("app"), s.audience(), "system:serviceaccount:app:reliant-secrets", s.rsaKey)
		code, out := s.api(tok, http.MethodGet, "secret/data/tenants/demo/prod/"+name, nil)
		if code != 200 {
			t.Fatalf("%s: read %s = %d", step, name, code)
		}
		got := out["data"].(map[string]any)["data"].(map[string]any)["value"]
		if got != want {
			t.Fatalf("%s: %s = %v, want %q", step, name, got, want)
		}
	}
	upgraded := []string{"upgrading stored keys", "upgrading recovery key"}

	// ---- the store as it runs today, holding a value written under the old key
	boot(before.config, before.env)
	s.converge(PhaseConverge, 0)
	write("A_NAME", "written-under-the-old-key")
	read("before", "A_NAME", "written-under-the-old-key")

	// ---- step 1: every pod learns the new key; nothing is re-encrypted
	boot(learn.config, learn.env)
	active("step 1")
	read("step 1", "A_NAME", "written-under-the-old-key")
	for _, line := range upgraded {
		if strings.Contains(logs(), line) {
			t.Errorf("step 1 re-encrypted the store before every pod had the new key:\n%s", logs())
		}
	}

	// ---- step 2: the swap. The node re-encrypts to the new key as it unseals.
	boot(swap.config, swap.env)
	active("step 2")
	for _, line := range upgraded {
		mustContain(t, logs(), line)
	}
	read("step 2", "A_NAME", "written-under-the-old-key")
	write("B_NAME", "written-under-the-new-key")

	// ---- a step-1 pod restarting under step 2's config.hcl (the ConfigMap is
	// not versioned), which is also the rollback to step 1.
	boot(swap.config, learn.env)
	active("step 1 pod, step 2 config")
	read("step 1 pod, step 2 config", "B_NAME", "written-under-the-new-key")

	// ---- forward again, then step 3: the old key is gone
	boot(swap.config, swap.env)
	active("step 2 again")
	boot(after.config, after.env)
	active("step 3")
	read("step 3", "A_NAME", "written-under-the-old-key")
	read("step 3", "B_NAME", "written-under-the-new-key")
	for _, e := range after.env {
		if strings.Contains(e, gsm[oldSecret]) || strings.Contains(e, "PREVIOUS") {
			t.Errorf("step 3 still carries the old key: %s", strings.SplitN(e, "=", 2)[0])
		}
	}

	// ---- the old key alone no longer opens the store
	boot(before.config, before.env)
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if code, _ := s.api("", http.MethodGet, "sys/health", nil); code == 200 {
			t.Fatal("the old key alone unsealed the rotated store: the rotation re-encrypted nothing")
		}
		time.Sleep(500 * time.Millisecond)
	}
}
