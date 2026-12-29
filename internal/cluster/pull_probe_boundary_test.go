package cluster

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
)

func TestPullProbePodIsolationAndPlacement(t *testing.T) {
	site := PullSite{
		Namespace: "app", ServiceAccount: "api", PullSecrets: []string{"registry", "backup"},
		NodeSelector: map[string]any{"pool": "app"},
		Tolerations:  []any{map[string]any{"key": "dedicated", "operator": "Equal", "value": "app", "effect": "NoSchedule"}},
	}
	body, err := json.Marshal(pullProbePod(site, []string{"a:1", "b:1"}))
	if err != nil {
		t.Fatal(err)
	}
	var pod corev1.Pod
	if err := json.Unmarshal(body, &pod); err != nil {
		t.Fatal(err)
	}
	spec := pod.Spec
	if pod.Namespace != "app" || spec.ServiceAccountName != "api" ||
		!reflect.DeepEqual(spec.NodeSelector, map[string]string{"pool": "app"}) ||
		!reflect.DeepEqual(spec.Tolerations, []corev1.Toleration{{Key: "dedicated", Operator: corev1.TolerationOpEqual, Value: "app", Effect: corev1.TaintEffectNoSchedule}}) ||
		!reflect.DeepEqual(spec.ImagePullSecrets, []corev1.LocalObjectReference{{Name: "registry"}, {Name: "backup"}}) {
		t.Fatalf("placement changed: %+v", spec)
	}
	if len(spec.InitContainers) != 0 || len(spec.EphemeralContainers) != 0 || len(spec.Containers) != 2 {
		t.Fatalf("unexpected executable containers: %+v", spec)
	}
	// Exact VolumeSource equality rules out image, hostPath, PVC or projected
	// contents. No init container can populate this fresh emptyDir either.
	if len(spec.Volumes) != 1 || !reflect.DeepEqual(spec.Volumes[0].VolumeSource, corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}) {
		t.Fatalf("command volume is not a fresh emptyDir: %+v", spec.Volumes)
	}
	for _, c := range spec.Containers {
		if len(c.Command) != 1 || len(c.Args) != 0 || len(c.VolumeMounts) != 1 {
			t.Fatalf("container execution boundary changed: %+v", c)
		}
		mount := c.VolumeMounts[0]
		command := path.Clean(c.Command[0])
		if mount.Name != spec.Volumes[0].Name || !mount.ReadOnly || mount.SubPath != "" || mount.SubPathExpr != "" ||
			!path.IsAbs(mount.MountPath) || !strings.HasPrefix(command, path.Clean(mount.MountPath)+"/") {
			t.Errorf("command %q is not isolated beneath a read-only emptyDir: %+v", command, mount)
		}
		sc := c.SecurityContext
		if sc == nil || sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation ||
			sc.ReadOnlyRootFilesystem == nil || !*sc.ReadOnlyRootFilesystem || sc.Capabilities == nil ||
			!reflect.DeepEqual(sc.Capabilities.Drop, []corev1.Capability{"ALL"}) || len(sc.Capabilities.Add) != 0 {
			t.Errorf("container is not restricted: %+v", sc)
		}
		if c.ImagePullPolicy != corev1.PullAlways {
			t.Errorf("cached image can bypass registry check: %s", c.ImagePullPolicy)
		}
	}
	sc := spec.SecurityContext
	if sc == nil || sc.RunAsNonRoot == nil || !*sc.RunAsNonRoot || sc.RunAsUser == nil || *sc.RunAsUser <= 0 ||
		sc.SeccompProfile == nil || sc.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
		t.Errorf("pod is not restricted: %+v", sc)
	}
	if spec.HostNetwork || spec.HostPID || spec.HostIPC || spec.AutomountServiceAccountToken == nil || *spec.AutomountServiceAccountToken ||
		spec.RestartPolicy != corev1.RestartPolicyNever || spec.ActiveDeadlineSeconds == nil || *spec.ActiveDeadlineSeconds <= 0 {
		t.Errorf("pod isolation or lifetime changed: %+v", spec)
	}
}

// Deliberately put the account before its namespace in the bundle. Only the
// matching namespace/account may be created, regardless of document order.
const firstPullManifests = `apiVersion: v1
kind: ServiceAccount
metadata: {name: api, namespace: app, annotations: {keep: bundle}}
imagePullSecrets: [{name: registry}]
---
apiVersion: v1
kind: Namespace
metadata:
  name: app
  labels: {pod-security.kubernetes.io/enforce: restricted}
---
apiVersion: v1
kind: ServiceAccount
metadata: {name: unrelated, namespace: app}
---
apiVersion: v1
kind: Namespace
metadata: {name: unrelated}
---
apiVersion: v1
kind: Pod
metadata: {name: api, namespace: app}
spec:
  serviceAccountName: api
  containers: [{name: api, image: private.example/api:v1}]
`

func TestPullProbeFirstDeployPrerequisites(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake kubectl")
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "argv")
	// Persist each prerequisite's original body. An existing object rejects
	// create with AlreadyExists; apply/replace or deleting it fails the test.
	script := `#!/bin/sh
set -eu
echo "$*" >> '` + log + `'
case "$*" in
  *create*)
    body=$(cat)
    case "$body" in
      *'"kind":"Namespace"'*) kind=Namespace ;;
      *'"kind":"ServiceAccount"'*) kind=ServiceAccount ;;
      *'"kind":"Pod"'*) kind=Pod ;;
      *) exit 1 ;;
    esac
    echo "$body" >> '` + dir + `/bodies'
    if [ "$kind" != Pod ]; then
      if [ -f '` + dir + `/'"$kind" ]; then
        echo 'Error from server (AlreadyExists)' >&2
        exit 1
      fi
      echo "$body" > '` + dir + `/'"$kind"
    fi
    echo '{"metadata":{"name":"forge-pull-probe-x"}}'
    ;;
  *"get pod"*) echo '{"status":{"containerStatuses":[{"name":"c0","state":{"terminated":{}}}]}}' ;;
  *"delete pod"*) ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "kubectl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx := WithWritesFenced(context.Background(), "preflight")
	// Preview has the same first-deploy bundle, but no prober. Even the
	// persistent prerequisites must remain untouched under this fence.
	_, err := PreflightReport(ctx, PreflightOpts{
		Manifests: firstPullManifests, Context: "prod", Namespace: "fallback",
		Images: deniedRegistry{}, Owners: fakeSecretOwners{objects: map[string][]map[string]any{
			"app": ownerObjects(t, `{"apiVersion":"v1","kind":"Pod","metadata":{"name":"ready"},"spec":{"containers":[{"image":"other:1"}],"imagePullSecrets":[{"name":"registry"}]},"status":{"conditions":[{"type":"Ready","status":"True"}]}}`),
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(log); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("preview invoked kubectl: %v", err)
	}
	sites := pullSites(firstPullManifests, RefPlacement{Context: "prod", Namespace: "fallback"}, map[string]error{"private.example/api:v1": nil})
	if len(sites["private.example/api:v1"]) != 1 {
		t.Fatalf("sites = %+v", sites)
	}
	site := sites["private.example/api:v1"][0]
	if site.Context != "prod" || site.Namespace != "app" || len(site.Prerequisites) != 2 ||
		stringAt(site.Prerequisites[0], "kind") != "Namespace" || stringAt(site.Prerequisites[1], "kind") != "ServiceAccount" {
		t.Fatalf("prerequisites are not namespace then matching account: %+v", site)
	}
	for attempt := 0; attempt < 2; attempt++ {
		got, err := (KubectlPullProber{}).ProbePulls(ctx, site, []string{"private.example/api:v1"})
		if err != nil || got["private.example/api:v1"].State != PullSucceeded {
			t.Fatalf("attempt %d (second sees AlreadyExists): outcomes %v, error %v", attempt, got, err)
		}
	}
	argv, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		"--context prod create -f - -n app",
		"--context prod create -f - -n app",
		"--context prod create -f - -o json",
		"--context prod get pod forge-pull-probe-x -n app -o json",
		"--context prod delete pod forge-pull-probe-x -n app --wait=false --ignore-not-found",
	}, "\n") + "\n"
	if string(argv) != want+want {
		t.Errorf("unexpected writes, placement, order or cleanup:\n%s", argv)
	}
	bodies, err := os.ReadFile(filepath.Join(dir, "bodies"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(bodies)), "\n")
	if len(lines) != 6 {
		t.Fatalf("want namespace, account, pod twice: %s", bodies)
	}
	for i, kind := range []string{"Namespace", "ServiceAccount", "Pod", "Namespace", "ServiceAccount", "Pod"} {
		var obj map[string]any
		if err := json.Unmarshal([]byte(lines[i]), &obj); err != nil || stringAt(obj, "kind") != kind {
			t.Fatalf("write %d: %s (%v)", i, lines[i], err)
		}
		if kind != "Pod" {
			original, err := os.ReadFile(filepath.Join(dir, kind))
			if err != nil || strings.TrimSpace(string(original)) != lines[i] {
				t.Errorf("existing %s was replaced: %s (%v)", kind, original, err)
			}
			if !reflect.DeepEqual(obj, site.Prerequisites[i%3]) {
				t.Errorf("bundle prerequisite was changed: %+v", obj)
			}
		}
	}
	if cmd := KubectlCommand(ctx, "create", "-f", "-"); !errors.Is(cmd.Err, ErrWritesFenced) {
		t.Errorf("probe lifted the caller's write fence: %v", cmd.Err)
	}
}
