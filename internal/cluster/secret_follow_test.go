package cluster

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/secretroll"
	"github.com/reliant-labs/forge/pkg/release"
)

// followStream is an ExternalSecret that follows CP_READ (as KCL marks it),
// another that follows nothing, a Deployment reading each, a StatefulSet
// reading the followed one optionally, and a CronJob reading it.
const followStream = `apiVersion: external-secrets.io/v1
kind: ExternalSecret
metadata:
  name: cp-read
  namespace: app
  labels:
    forge.dev/cluster: prod-ctx
    app.kubernetes.io/part-of: fixture
    forge.dev/secret-stage: secrets
  annotations:
    forge.dev/secret-follow: CP_READ
spec:
  target:
    name: cp-read
  data:
    - secretKey: token
      remoteRef:
        key: tenants/o/e/CP_READ
        property: value
---
apiVersion: external-secrets.io/v1
kind: ExternalSecret
metadata:
  name: plain
  namespace: app
  labels:
    forge.dev/cluster: prod-ctx
spec:
  target:
    name: plain
  data:
    - secretKey: k
      remoteRef:
        key: tenants/o/e/PLAIN
        property: value
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: api
  namespace: app
spec:
  template:
    spec:
      containers:
        - name: api
          image: reg/api@sha256:1
          envFrom:
            - secretRef:
                name: cp-read
            - secretRef:
                name: plain
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: other
  namespace: app
spec:
  template:
    spec:
      containers:
        - name: o
          image: reg/o@sha256:1
          envFrom:
            - secretRef:
                name: plain
---
apiVersion: apps/v1
kind: StatefulSet
metadata:
  name: worker
  namespace: app
spec:
  template:
    spec:
      containers:
        - name: w
          image: reg/w@sha256:1
          env:
            - name: TOKEN
              valueFrom:
                secretKeyRef:
                  name: cp-read
                  key: token
                  optional: true
---
apiVersion: batch/v1
kind: CronJob
metadata:
  name: nightly
  namespace: app
spec:
  jobTemplate:
    spec:
      template:
        spec:
          containers:
            - name: n
              image: reg/n@sha256:1
              envFrom:
                - secretRef:
                    name: cp-read
`

func followAnnotationOf(doc any) string {
	tpl, _ := doc.(map[string]any)["spec"].(map[string]any)["template"].(map[string]any)
	md, _ := tpl["metadata"].(map[string]any)
	ann, _ := md["annotations"].(map[string]any)
	v, _ := ann[release.AnnotationSecretFollow].(string)
	return v
}

func byKindName(items []any) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, it := range items {
		m := it.(map[string]any)
		md, _ := m["metadata"].(map[string]any)
		out[m["kind"].(string)+"/"+md["name"].(string)] = m
	}
	return out
}

func TestStampSecretFollows(t *testing.T) {
	got := byKindName(stampSecretFollows(yamlDocs(t, followStream)))
	if v := followAnnotationOf(got["Deployment/api"]); v != "cp-read" {
		t.Errorf("api reads cp-read: follow = %q", v)
	}
	if v := followAnnotationOf(got["StatefulSet/worker"]); v != "cp-read" {
		t.Errorf("an optional reference counts: follow = %q", v)
	}
	if v := followAnnotationOf(got["Deployment/other"]); v != "" {
		t.Errorf("other reads no followed Secret: follow = %q", v)
	}
	cron := got["CronJob/nightly"]["spec"].(map[string]any)["jobTemplate"].(map[string]any)
	if strings.Contains(mustJSON(cron), release.AnnotationSecretFollow) {
		t.Error("a CronJob reads the current value every run and is never marked")
	}
}

func TestStampSecretFollows_NothingFollowedIsInert(t *testing.T) {
	stream := strings.Replace(followStream, "    forge.dev/secret-follow: CP_READ\n", "    forge.dev/other: x\n", 1)
	items := stampSecretFollows(yamlDocs(t, stream))
	if strings.Contains(mustJSON(items), release.AnnotationSecretFollow) {
		t.Error("with nothing followed, nothing is marked")
	}
	if out, err := expandSecretRollers(yamlDocs(t, stream), secretRollerOpts{}); err != nil || len(out) != len(yamlDocs(t, stream)) {
		t.Errorf("with nothing followed, no roller: %d items, %v", len(out), err)
	}
}

func TestExpandSecretRollers(t *testing.T) {
	in := yamlDocs(t, followStream)
	out, err := expandSecretRollers(in, secretRollerOpts{Schedule: "*/15 * * * *", ImagePullSecrets: map[workloadGroupKey][]string{{cluster: "prod-ctx", namespace: "app"}: {"pull"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != len(in)+5 {
		t.Fatalf("want the 5 roller objects added, got %d -> %d", len(in), len(out))
	}
	// Right after the ExternalSecret it serves.
	kinds := []string{}
	for _, it := range out[:6] {
		kinds = append(kinds, it.(map[string]any)["kind"].(string))
	}
	if strings.Join(kinds, ",") != "ExternalSecret,ServiceAccount,Role,RoleBinding,NetworkPolicy,CronJob" {
		t.Errorf("order = %v", kinds)
	}
	got := byKindName(out)
	cron := got["CronJob/"+secretroll.Name]
	md := cron["metadata"].(map[string]any)
	labels := md["labels"].(map[string]any)
	if md["namespace"] != "app" || labels[ClusterRoutingLabel] != "prod-ctx" || labels["app.kubernetes.io/part-of"] != "fixture" {
		t.Errorf("the roller deploys where the ExternalSecret does: %v", md)
	}
	if _, staged := labels[release.LabelSecretStage]; staged {
		t.Error("the roller is not a secret-stage object")
	}
	if cron["spec"].(map[string]any)["schedule"] != "*/15 * * * *" {
		t.Errorf("schedule = %v", cron["spec"])
	}
	role := mustJSON(got["Role/"+secretroll.Name])
	if !strings.Contains(role, `"resourceNames":["cp-read"]`) || strings.Contains(role, "plain") {
		t.Errorf("the roller reads the followed Secret only: %s", role)
	}
	if sa := mustJSON(got["ServiceAccount/"+secretroll.Name]); !strings.Contains(sa, `"pull"`) {
		t.Errorf("pull secrets: %s", sa)
	}

	for _, opts := range []secretRollerOpts{{Disabled: true}, {Lifecycle: "local"}, {Lifecycle: "ephemeral"}} {
		if out, _ := expandSecretRollers(yamlDocs(t, followStream), opts); len(out) != len(in) {
			t.Errorf("%+v: no roller, got %d items", opts, len(out))
		}
	}
}

func TestDecodeSecretRoller(t *testing.T) {
	got, err := decodeSecretRoller(map[string]any{"image": "mirror/k8s:1", "schedule": "0 * * * *", "release_owner": "roller", "disabled": true})
	if err != nil || !got.Disabled || got.Image != "mirror/k8s:1" || got.Schedule != "0 * * * *" || got.ReleaseOwner != "roller" {
		t.Fatalf("got %+v %v", got, err)
	}
	// What KCL projects for the fields an env leaves out.
	if got, err := decodeSecretRoller(map[string]any{"image": nil, "schedule": "*/5 * * * *", "release_owner": nil, "disabled": false}); err != nil || got.Image != "" || got.ReleaseOwner != "" {
		t.Fatalf("unset: %+v %v", got, err)
	}
	if got, err := decodeSecretRoller(nil); err != nil || !reflect.DeepEqual(got, secretRollerOpts{}) {
		t.Fatalf("absent: %+v %v", got, err)
	}
}

// A complete snapshot binds every runtime image to a consumer. The roller is
// forge's own object, so its env names the consumer that owns it.
func TestSecretRollerExplicitReleaseOwner(t *testing.T) {
	consumers := func(cluster, image string) []any {
		return []any{map[string]any{"name": "roller", "cluster": cluster, "release_inputs": map[string]any{"container:roll": image}}}
	}
	out, err := expandSecretRollers(yamlDocs(t, followStream), secretRollerOpts{ReleaseOwner: "roller", ReleaseConsumers: consumers("prod-ctx", secretroll.DefaultImage)})
	if err != nil {
		t.Fatal(err)
	}
	owned := 0
	for _, it := range out {
		md := it.(map[string]any)["metadata"].(map[string]any)
		ann, _ := md["annotations"].(map[string]any)
		if (ann["forge.dev/release-owners"] == `["roller"]`) != (md["name"] == secretroll.Name) {
			t.Errorf("%v %v: owners %v", it.(map[string]any)["kind"], md["name"], ann["forge.dev/release-owners"])
		}
		if md["name"] == secretroll.Name {
			owned++
		}
	}
	if owned != 5 {
		t.Errorf("want the 5 roller objects owned, got %d", owned)
	}
	for name, raw := range map[string]any{
		"unknown owner":   []any{},
		"wrong cluster":   consumers("other", secretroll.DefaultImage),
		"different image": consumers("prod-ctx", "mirror/k8s:1"),
	} {
		if _, err := expandSecretRollers(yamlDocs(t, followStream), secretRollerOpts{ReleaseOwner: "roller", ReleaseConsumers: raw}); err == nil || !strings.Contains(err.Error(), "SecretRoller.release_owner") {
			t.Errorf("%s: want it refused naming the field, got %v", name, err)
		}
	}
}

// The wiring: the extracted stream (what render, shape, bundle and apply all
// read) carries the consumer mark and the roller.
func TestSecretFollow_ReachesTheExtractedStream(t *testing.T) {
	doc, err := json.Marshal(map[string]any{"output": map[string]any{"manifests": yamlDocs(t, followStream)}})
	if err != nil {
		t.Fatal(err)
	}
	stream, err := ExtractManifests(doc)
	if err != nil {
		t.Fatalf("ExtractManifests: %v", err)
	}
	for _, want := range []string{"forge.dev/secret-follow: cp-read", "kind: CronJob\nmetadata:\n    labels:", "name: " + secretroll.Name} {
		if !strings.Contains(stream, want) {
			t.Errorf("the extracted stream lacks %q:\n%s", want, stream)
		}
	}
}
