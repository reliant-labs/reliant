package cluster

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func ownerObjects(t *testing.T, docs ...string) []map[string]any {
	t.Helper()
	out := make([]map[string]any, len(docs))
	for i, d := range docs {
		if err := json.Unmarshal([]byte(d), &out[i]); err != nil {
			t.Fatalf("object %d: %v", i, err)
		}
	}
	return out
}

func externalSecretObject(name, spec, syncedVersion string) string {
	return `{"apiVersion":"external-secrets.io/v1","kind":"ExternalSecret",
		"metadata":{"name":"` + name + `","generation":2},"spec":` + spec + `,
		"status":{"syncedResourceVersion":"` + syncedVersion + `","conditions":[{"type":"Ready","status":"True"}]}}`
}

// readyPod is a Ready pod whose container reads secret/key, plus a pull Secret
// and an optional reference, neither of which its readiness proves.
const readyPod = `{"apiVersion":"v1","kind":"Pod","metadata":{"name":"api-1"},
	"spec":{"imagePullSecrets":[{"name":"pull"}],"containers":[{"image":"x","env":[
		{"name":"A","valueFrom":{"secretKeyRef":{"name":"hand-made","key":"url"}}},
		{"name":"B","valueFrom":{"secretKeyRef":{"name":"opt","key":"k","optional":true}}}]}]},
	"status":{"conditions":[{"type":"Ready","status":"True"}]}}`

func TestSecretEvidenceJudgesByOwner(t *testing.T) {
	evidence := NewSecretEvidence(ownerObjects(t,
		externalSecretObject("synced", `{"data":[{"secretKey":"token"}]}`, "2-abc"),
		externalSecretObject("stale", `{"data":[{"secretKey":"token"}]}`, "1-abc"),
		externalSecretObject("whole", `{"dataFrom":[{"extract":{"key":"x"}}]}`, "2-abc"),
		externalSecretObject("renamed", `{"data":[{"secretKey":"pw"}],"target":{"name":"templated","template":{"data":{"dsn":"{{ .pw }}"}}}}`, "2-abc"),
		`{"apiVersion":"cert-manager.io/v1","kind":"Certificate","metadata":{"name":"web","generation":3},
			"spec":{"secretName":"web-tls"},"status":{"conditions":[{"type":"Ready","status":"True","observedGeneration":3}]}}`,
		`{"apiVersion":"cert-manager.io/v1","kind":"Certificate","metadata":{"name":"late","generation":3},
			"spec":{"secretName":"late-tls"},"status":{"conditions":[{"type":"Ready","status":"True","observedGeneration":2}]}}`,
		`{"apiVersion":"postgresql.cnpg.io/v1","kind":"Cluster","metadata":{"name":"db"},
			"spec":{"bootstrap":{"initdb":{"database":"app"}}},"status":{"conditions":[{"type":"Ready","status":"True"}]}}`,
		`{"apiVersion":"postgresql.cnpg.io/v1","kind":"Cluster","metadata":{"name":"handed"},
			"spec":{"bootstrap":{"initdb":{"secret":{"name":"handed-app"}}}},"status":{"conditions":[{"type":"Ready","status":"True"}]}}`,
		readyPod,
		`{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"idle"},"spec":{"template":{"spec":
			{"containers":[{"image":"x","envFrom":[{"secretRef":{"name":"declared-only"}}]}]}}}}`,
	))

	for _, tc := range []struct {
		name, key string
		want      SecretState
		why       string
	}{
		{name: "synced", key: "token", want: SecretProven},
		{name: "synced", key: "", want: SecretProven},
		{name: "synced", key: "other", want: SecretMissing, why: `writes no key "other"`},
		{name: "stale", key: "token", want: SecretUnverified, why: "older spec"},
		{name: "whole", key: "", want: SecretProven},
		{name: "whole", key: "anything", want: SecretUnverified, why: "does not list"},
		{name: "templated", key: "dsn", want: SecretProven},
		// The default template merge policy, Replace, drops the fetched key.
		{name: "templated", key: "pw", want: SecretMissing},
		{name: "web-tls", key: "tls.crt", want: SecretProven},
		{name: "web-tls", key: "ca.crt", want: SecretUnverified},
		{name: "late-tls", key: "tls.crt", want: SecretUnverified, why: "not Ready"},
		{name: "db-app", key: "uri", want: SecretProven},
		{name: "db-superuser", key: "password", want: SecretUnverified},
		{name: "handed-app", key: "password", want: SecretUnverified},
		{name: "hand-made", key: "url", want: SecretProven},
		{name: "hand-made", key: "", want: SecretProven},
		{name: "hand-made", key: "other", want: SecretUnverified},
		{name: "opt", key: "k", want: SecretUnverified},
		{name: "pull", key: "", want: SecretUnverified},
		{name: "declared-only", key: "", want: SecretUnverified},
	} {
		got := evidence.Judge(tc.name, tc.key)
		if got.State != tc.want || !strings.Contains(got.Why, tc.why) {
			t.Errorf("Judge(%q, %q) = %d %q, want %d with %q", tc.name, tc.key, got.State, got.Why, tc.want, tc.why)
		}
	}
	for _, name := range []string{"pull", "declared-only", "opt"} {
		if !evidence.Referenced(name, "") {
			t.Errorf("%s: a live object references it", name)
		}
	}
	if evidence.Referenced("hand-made", "new-key") {
		t.Error("new-key: nothing live references it")
	}
}

func TestCNPGCustomCertificates(t *testing.T) {
	for _, tc := range []struct {
		name, certificates      string
		ca, server, replication SecretState
	}{
		{"defaults", `{}`, SecretProven, SecretProven, SecretProven},
		{"custom", `{"serverCASecret":"custom-ca","clientCASecret":"custom-client-ca","serverTLSSecret":"custom-server","replicationTLSSecret":"custom-replication"}`, SecretUnverified, SecretUnverified, SecretUnverified},
		{"server-ca-only", `{"serverCASecret":"custom-ca"}`, SecretProven, SecretProven, SecretProven},
		{"client-ca-only", `{"clientCASecret":"custom-ca"}`, SecretProven, SecretProven, SecretProven},
		{"server-tls-only", `{"serverTLSSecret":"custom-server"}`, SecretProven, SecretUnverified, SecretProven},
		{"replication-tls-only", `{"replicationTLSSecret":"custom-replication"}`, SecretProven, SecretProven, SecretUnverified},
	} {
		t.Run(tc.name, func(t *testing.T) {
			evidence := NewSecretEvidence(ownerObjects(t, `{"apiVersion":"postgresql.cnpg.io/v1","kind":"Cluster","metadata":{"name":"db"},
				"spec":{"certificates":`+tc.certificates+`},"status":{"conditions":[{"type":"Ready","status":"True"}]}}`))
			for _, secret := range []struct {
				name string
				keys []string
				want SecretState
			}{
				{"db-ca", []string{"", "ca.crt", "ca.key"}, tc.ca},
				{"db-server", []string{"", "tls.crt", "tls.key"}, tc.server},
				{"db-replication", []string{"", "tls.crt", "tls.key"}, tc.replication},
			} {
				for _, key := range secret.keys {
					if got := evidence.Judge(secret.name, key); got.State != secret.want {
						t.Errorf("Judge(%q, %q) = %v, want %v", secret.name, key, got, secret.want)
					}
				}
			}
		})
	}
}

func TestPreflightDeclaredOptionalOwnerReadFailure(t *testing.T) {
	result, err := PreflightReport(context.Background(), PreflightOpts{
		Context: "prod", Namespace: "app",
		Manifests: `apiVersion: v1
kind: Pod
metadata: {name: api}
spec:
  containers:
    - name: api
      image: ghcr.io/acme/api:v2
      env:
        - {name: TOKEN, valueFrom: {secretKeyRef: {name: integration, key: token, optional: true}}}
`,
		Owners: fakeSecretOwners{err: errors.New("certificates is forbidden")},
	})
	if err != nil || !result.OK() {
		t.Fatalf("optional-only owner failure must not block: %v, %v", result, err)
	}
	if len(result.OptionalKeyWarnings) != 1 || !strings.Contains(result.OptionalKeyWarnings[0], "certificates is forbidden") || !strings.Contains(result.OptionalKeyWarnings[0], "token") {
		t.Errorf("want optional lookup warning, got %v", result.OptionalKeyWarnings)
	}
}

type fakeSecretOwners struct {
	objects map[string][]map[string]any // by namespace
	err     error
}

func (f fakeSecretOwners) NamespaceObjects(_ context.Context, _, namespace string) ([]map[string]any, error) {
	return f.objects[namespace], f.err
}

// refusingSecrets fails the test if any check reads a Secret.
type refusingSecrets struct{ t *testing.T }

func (r refusingSecrets) GetSecretKeys(context.Context, string, string, string) (map[string]struct{}, bool, error) {
	r.t.Error("declared mode read a Secret's keys")
	return nil, false, nil
}

func (r refusingSecrets) GetSecretValues(context.Context, string, string, string) (map[string][]byte, bool, error) {
	r.t.Error("declared mode read a Secret's values")
	return nil, false, nil
}

func (r refusingSecrets) ResolveDockerConfig(context.Context, string, string, []string) ([]byte, error) {
	r.t.Error("declared mode read a pull Secret")
	return nil, nil
}

func TestPreflightDeclaredSecretChecks(t *testing.T) {
	const manifests = `apiVersion: apps/v1
kind: Deployment
metadata: {name: api}
spec:
  template:
    spec:
      containers:
        - name: api
          image: ghcr.io/acme/api:v2
          env:
            - {name: OLD, valueFrom: {secretKeyRef: {name: hand-made, key: url}}}
            - {name: NEW, valueFrom: {secretKeyRef: {name: hand-made, key: fresh}}}
            - {name: ESO, valueFrom: {secretKeyRef: {name: synced, key: absent}}}
            - {name: STALE, valueFrom: {secretKeyRef: {name: crashing, key: k}}}
`
	// The live Deployment references crashing/k but no pod of it is Ready: the
	// release changes nothing, so it warns.
	live := ownerObjects(t,
		readyPod,
		externalSecretObject("synced", `{"data":[{"secretKey":"token"}]}`, "2-abc"),
		`{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"api"},"spec":{"template":{"spec":
			{"containers":[{"env":[{"name":"STALE","valueFrom":{"secretKeyRef":{"name":"crashing","key":"k"}}}]}]}}}}`,
	)
	refuse := refusingSecrets{t: t}
	opts := PreflightOpts{
		Manifests: manifests, Context: "prod", Namespace: "app",
		Secrets: refuse, SecretValues: refuse, PullCreds: refuse,
		Owners: fakeSecretOwners{objects: map[string][]map[string]any{"app": live}},
		RequiredSecrets: []RequiredSecret{
			{Name: "synced", Namespace: "app", Keys: []string{"token"}, ValueGroup: "g", StoreReads: map[string]string{"token": "openbao//T@1"}},
			{Name: "copy", Namespace: "app", Keys: []string{"token"}, ValueGroup: "g"},
		},
		RequiredSecretContexts: []string{"prod"},
	}
	result, err := PreflightReport(context.Background(), opts)
	if err == nil {
		t.Fatal("want a refusal")
	}
	if got := result.MissingSecretKeys["app/synced"]; !slices.Equal(got, []string{"absent"}) {
		t.Errorf("missing = %v", result.MissingSecretKeys)
	}
	if got := slices.Collect(maps.Keys(result.UnverifiedNewSecretKeys)); !slices.Equal(got, []string{"app/hand-made"}) {
		t.Errorf("unverified new = %v", result.UnverifiedNewSecretKeys)
	}
	if got := result.UnverifiedNewSecretKeys["app/hand-made"]; len(got) != 1 || !strings.HasPrefix(got[0], "fresh (") {
		t.Errorf("unverified new hand-made = %v", got)
	}
	warnings := strings.Join(result.SecretWarnings, "\n")
	for _, want := range []string{"Secret app/crashing k is unverified", "Secret app/copy token is unverified", `value-group "g": not verified for key(s) token`} {
		if !strings.Contains(warnings, want) {
			t.Errorf("warnings lack %q:\n%s", want, warnings)
		}
	}
	// A declared Secret's referenced keys are required of it, as in live mode.
	if got := result.MissingRequiredSecretKeys["app/synced"]; !slices.Equal(got, []string{"absent"}) || len(result.MissingRequiredSecretKeys) != 1 {
		t.Errorf("required = %v", result.MissingRequiredSecretKeys)
	}
	if len(result.ByteMatchMismatches) != 0 {
		t.Errorf("byte match %v", result.ByteMatchMismatches)
	}
	if !strings.Contains(err.Error(), "secret_checks") {
		t.Errorf("report does not name the mode:\n%s", err)
	}

	// The same store name and pinned version on every member proves a group.
	opts.RequiredSecrets[1].StoreReads = map[string]string{"token": "openbao//T@1"}
	result, _ = PreflightReport(context.Background(), opts)
	if strings.Contains(strings.Join(result.SecretWarnings, "\n"), "value-group") {
		t.Errorf("equal store reads warned: %v", result.SecretWarnings)
	}

	opts.Owners = fakeSecretOwners{err: errors.New("pods is forbidden")}
	if _, err := PreflightReport(context.Background(), opts); err == nil || !strings.Contains(err.Error(), "pods is forbidden") {
		t.Errorf("a failed owner read must abort: %v", err)
	}
}

// The live reader names no Secret, and a kind the cluster does not serve costs
// only itself.
func TestKubectlSecretOwnersNeverReadsASecret(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake kubectl")
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "argv")
	script := "#!/bin/sh\necho \"$*\" >> " + log + `
case "$*" in
  *certificates*) echo 'error: the server doesn'"'"'t have a resource type "certificates"' >&2; exit 1 ;;
  *externalsecrets*) echo '{"items":[{"kind":"ExternalSecret"}]}' ;;
  *) echo '{"items":[]}' ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "kubectl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	objects, err := KubectlSecretOwners{}.NamespaceObjects(context.Background(), "prod", "app")
	if err != nil || len(objects) != 1 {
		t.Fatalf("objects %v, err %v", objects, err)
	}
	argv, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(argv)), "\n") {
		for _, field := range strings.Fields(line) {
			for _, resource := range strings.Split(field, ",") {
				if resource == "secret" || resource == "secrets" {
					t.Errorf("read a Secret: kubectl %s", line)
				}
			}
		}
	}
}
