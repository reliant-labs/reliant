//go:build !windows

package mlremediator

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/reliant-labs/forge/internal/kclrender"
	"github.com/reliant-labs/forge/pkg/controller/controllertest"
	"github.com/reliant-labs/forge/pkg/mlremediate"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// renderActObjects renders forge.Remediation{mode = "act"} through forge's
// own KCL module and returns the executor's objects, as the bundle would
// carry them.
func renderActObjects(t *testing.T) []map[string]any {
	t.Helper()
	dir := t.TempDir()
	src := `import forge
_ct = forge.ClusterTarget {cluster = "envtest", namespace = "forge-ml"}
_out = forge.render(forge.Bundle {
    project = "e", env = "e", cluster_target = _ct
    ml_stacks = [forge.MLStack {cluster = _ct, remediation = forge.Remediation {
        mode = "act", namespaces = ["research"]
        executor = forge.RemediationExecutor {image = "forge-ml-remediator:test"}
    }}]
})
items = [m for m in _out.manifests if m.metadata.labels and m.metadata.labels["forge.dev/component"] == "ml-remediation-executor" and m.kind != "Deployment"]
`
	file := filepath.Join(dir, "main.k")
	if err := os.WriteFile(file, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	raw, err := kclrender.Run(dir, file, nil)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	var doc struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Items
}

// TestEnvtest_AdmissionPolicy applies the rendered act objects (the act
// ClusterRole, the Roles, the ValidatingAdmissionPolicy and its binding) to
// a real API server and, as the executor's ServiceAccount, proves §4.4 and
// §6's required cases: a cordon with the forge.dev/remediation annotation
// and a forge.dev/ taint pass; an uncordon, a label, another annotation or
// another taint is denied; a Job pod's deletion passes and any other pod's
// is denied, as is every eviction; a JobSet patch of only
// forge.dev/remediation passes, and changing its spec, status, labels,
// owner references, another annotation, an empty value, or a JobSet outside
// the declared namespaces is denied. Another identity is not constrained.
func TestEnvtest_AdmissionPolicy(t *testing.T) {
	if testing.Short() {
		t.Skip("starts kube-apiserver and etcd; runs in task test")
	}
	testkit.Slow(t, "starts kube-apiserver and etcd and renders forge's KCL")
	env := controllertest.New(t, controllertest.WithCRDs("testdata/crds"))
	cfg, err := env.Start()
	if err != nil {
		t.Fatalf("envtest start: %v", err)
	}
	t.Cleanup(func() { _ = env.Stop() })
	ctx := context.Background()
	admin := kubernetes.NewForConfigOrDie(cfg)
	cl, err := client.New(cfg, client.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, ns := range []string{"forge-ml-remediation", "research", "other"} {
		if _, err := admin.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	for _, it := range renderActObjects(t) {
		u := &unstructured.Unstructured{Object: it}
		if err := cl.Create(ctx, u); err != nil {
			t.Fatalf("create %s %s: %v", u.GetKind(), u.GetName(), err)
		}
	}
	// A Role in "other" too, so a write there reaches admission: the policy,
	// not only the missing grant, refuses it.
	other := &unstructured.Unstructured{}
	_ = json.Unmarshal([]byte(`{"apiVersion":"rbac.authorization.k8s.io/v1","kind":"RoleBinding","metadata":{"name":"x","namespace":"other"},
	  "roleRef":{"apiGroup":"rbac.authorization.k8s.io","kind":"ClusterRole","name":"cluster-admin"},
	  "subjects":[{"kind":"ServiceAccount","name":"forge-ml-remediator","namespace":"forge-ml-remediation"}]}`), &other.Object)
	if err := cl.Create(ctx, other); err != nil {
		t.Fatal(err)
	}

	// The cluster's objects, as an admin.
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "gpu-a", Labels: map[string]string{"pool": "gpu"}, Annotations: map[string]string{"keep": "me"}},
		Spec: corev1.NodeSpec{Taints: []corev1.Taint{{Key: "nvidia.com/gpu", Effect: corev1.TaintEffectNoSchedule}}}}
	if _, err := admin.CoreV1().Nodes().Create(ctx, node, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	mkPod := func(ns, name string, labels map[string]string) {
		p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Labels: labels},
			Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "c", Image: "busybox"}}}}
		if _, err := admin.CoreV1().Pods(ns).Create(ctx, p, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	jobPod := map[string]string{"batch.kubernetes.io/job-completion-index": "0", mlremediate.LabelJobSetName: "train"}
	mkPod("research", "worker", jobPod)
	mkPod("research", "web", map[string]string{"app": "web"})
	mkPod("research", "evict-me", jobPod)
	mkPod("other", "worker", jobPod)
	adminDyn := dynamic.NewForConfigOrDie(cfg)
	mkJS := func(ns string) {
		js := jobSet("ignored")
		js.SetNamespace(ns)
		js.SetUID("")
		js.SetResourceVersion("")
		js.SetLabels(map[string]string{"team": "ml"})
		js.SetAnnotations(map[string]string{"keep": "me"})
		js.Object["spec"] = map[string]any{"replicatedJobs": []any{map[string]any{"name": "w", "replicas": int64(1)}}}
		if _, err := adminDyn.Resource(gvrJobSet).Namespace(ns).Create(ctx, js, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	mkJS("research")
	mkJS("other")

	// The executor's identity.
	sa := rest.CopyConfig(cfg)
	sa.Impersonate = rest.ImpersonationConfig{UserName: "system:serviceaccount:forge-ml-remediation:forge-ml-remediator",
		Groups: []string{"system:serviceaccounts", "system:serviceaccounts:forge-ml-remediation", "system:authenticated"}}
	ex := kubernetes.NewForConfigOrDie(sa)
	exDyn := dynamic.NewForConfigOrDie(sa)

	nodePatch := func(c kubernetes.Interface, patch string) error {
		_, err := c.CoreV1().Nodes().Patch(ctx, "gpu-a", types.MergePatchType, []byte(patch), metav1.PatchOptions{})
		return err
	}
	jsPatch := func(ns, patch string) error {
		_, err := exDyn.Resource(gvrJobSet).Namespace(ns).Patch(ctx, "train", types.MergePatchType, []byte(patch), metav1.PatchOptions{})
		return err
	}
	denied := func(what string, err error) {
		t.Helper()
		if err == nil {
			t.Errorf("%s: admitted, want denied", what)
			return
		}
		if !apierrors.IsForbidden(err) && !apierrors.IsInvalid(err) {
			t.Errorf("%s: %v, want a denial", what, err)
		}
	}
	allowed := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Errorf("%s: %v, want admitted", what, err)
		}
	}

	// The policy is live once it denies a label change.
	var last error
	testkit.Eventually(t, "the admission policy enforcing", func() bool {
		_, last = ex.CoreV1().Nodes().Patch(ctx, "gpu-a", types.MergePatchType, []byte(`{"metadata":{"labels":{"pool":"probe"}}}`),
			metav1.PatchOptions{DryRun: []string{metav1.DryRunAll}})
		return last != nil && strings.Contains(last.Error(), "forge-ml-remediator")
	})

	// Nodes.
	allowed("cordon with the remediation annotation", nodePatch(ex, `{"spec":{"unschedulable":true},"metadata":{"annotations":{"forge.dev/remediation":"abc"}}}`))
	_, err = ex.CoreV1().Nodes().Patch(ctx, "gpu-a", types.JSONPatchType,
		[]byte(`[{"op":"add","path":"/spec/taints/-","value":{"key":"forge.dev/spare","value":"standby","effect":"NoSchedule"}}]`), metav1.PatchOptions{})
	allowed("a forge.dev/ taint", err)
	denied("uncordon", nodePatch(ex, `{"spec":{"unschedulable":false}}`))
	denied("a node label", nodePatch(ex, `{"metadata":{"labels":{"pool":"cpu"}}}`))
	denied("another node annotation", nodePatch(ex, `{"metadata":{"annotations":{"keep":"changed"}}}`))
	denied("a non-forge taint", nodePatch(ex, `{"spec":{"taints":[{"key":"forge.dev/spare","value":"standby","effect":"NoSchedule"}]}}`))
	denied("a providerID", nodePatch(ex, `{"spec":{"providerID":"fake://x"}}`))
	allowed("another identity is not constrained", nodePatch(admin, `{"spec":{"unschedulable":false},"metadata":{"labels":{"pool":"cpu"}}}`))

	// Pods.
	allowed("delete a Job pod in a declared namespace", ex.CoreV1().Pods("research").Delete(ctx, "worker", metav1.DeleteOptions{}))
	denied("delete a pod that is no Job's", ex.CoreV1().Pods("research").Delete(ctx, "web", metav1.DeleteOptions{}))
	denied("delete a Job pod outside the declared namespaces", ex.CoreV1().Pods("other").Delete(ctx, "worker", metav1.DeleteOptions{}))
	// No Role grants pods/eviction (Kubernetes returns Forbidden), and the
	// policy refuses one besides.
	denied("an eviction", ex.PolicyV1().Evictions("research").Evict(ctx, &policyv1.Eviction{ObjectMeta: metav1.ObjectMeta{Name: "evict-me", Namespace: "research"}}))

	// JobSets.
	allowed("set forge.dev/remediation", jsPatch("research", `{"metadata":{"annotations":{"forge.dev/remediation":"act-1"}}}`))
	denied("an empty forge.dev/remediation", jsPatch("research", `{"metadata":{"annotations":{"forge.dev/remediation":""}}}`))
	denied("the spec", jsPatch("research", `{"spec":{"replicatedJobs":[{"name":"w","replicas":2}]},"metadata":{"annotations":{"forge.dev/remediation":"act-2"}}}`))
	denied("a label", jsPatch("research", `{"metadata":{"labels":{"team":"x"},"annotations":{"forge.dev/remediation":"act-2"}}}`))
	denied("another annotation", jsPatch("research", `{"metadata":{"annotations":{"keep":"x","forge.dev/remediation":"act-2"}}}`))
	denied("owner references", jsPatch("research", fmt.Sprintf(`{"metadata":{"ownerReferences":[{"apiVersion":"v1","kind":"ConfigMap","name":"x","uid":"%s"}],"annotations":{"forge.dev/remediation":"act-2"}}}`, "00000000-0000-0000-0000-000000000001")))
	denied("a JobSet outside the declared namespaces", jsPatch("other", `{"metadata":{"annotations":{"forge.dev/remediation":"act-1"}}}`))
	_, err = exDyn.Resource(gvrJobSet).Namespace("research").Patch(ctx, "train", types.MergePatchType, []byte(`{"status":{"restarts":9}}`), metav1.PatchOptions{}, "status")
	denied("a status write", err)
	err = exDyn.Resource(gvrJobSet).Namespace("other").Delete(ctx, "train", metav1.DeleteOptions{})
	denied("a JobSet delete", err)

	// ConfigMaps: only a rewind's (slice 7).
	if _, err := admin.CoreV1().ConfigMaps("research").Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "app"},
		Data: map[string]string{"k": "v"}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.CoreV1().ConfigMaps("research").Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "forge-rewind-squat"},
		Data: map[string]string{"k": "v"}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	apply := func(ns, name string, labels, data map[string]string) error {
		body, _ := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "ConfigMap",
			"metadata": map[string]any{"name": name, "namespace": ns, "labels": labels}, "data": data})
		force := true
		_, err := ex.CoreV1().ConfigMaps(ns).Patch(ctx, name, types.ApplyPatchType, body, metav1.PatchOptions{FieldManager: LeaseName, Force: &force})
		return err
	}
	rewindLabel := map[string]string{mlremediate.LabelComponent: mlremediate.ComponentRewind}
	rewindEnv := map[string]string{mlremediate.EnvResumeFrom: "/ckpt/m.json", mlremediate.EnvResumeAttempt: "2", mlremediate.EnvSkipData: "200:250"}
	allowed("apply a rewind's ConfigMap", apply("research", "forge-rewind-train", rewindLabel, rewindEnv))
	allowed("re-apply it", apply("research", "forge-rewind-train", rewindLabel, map[string]string{mlremediate.EnvResumeFrom: "/ckpt/n.json"}))
	denied("another key", apply("research", "forge-rewind-train", rewindLabel, map[string]string{"AWS_SECRET_ACCESS_KEY": "x"}))
	denied("another name", apply("research", "app-config", rewindLabel, rewindEnv))
	denied("without the label", apply("research", "forge-rewind-other", nil, rewindEnv))
	denied("outside the declared namespaces", apply("other", "forge-rewind-train", rewindLabel, rewindEnv))
	denied("take over a ConfigMap that is not a rewind's", apply("research", "forge-rewind-squat", rewindLabel, rewindEnv))
	denied("delete a ConfigMap that is not a rewind's", ex.CoreV1().ConfigMaps("research").Delete(ctx, "app", metav1.DeleteOptions{}))
	if _, err := ex.CoreV1().ConfigMaps("research").Get(ctx, "app", metav1.GetOptions{}); !apierrors.IsForbidden(err) {
		t.Errorf("read another ConfigMap: %v, want forbidden (no get granted)", err)
	}
	allowed("delete a rewind's ConfigMap", ex.CoreV1().ConfigMaps("research").Delete(ctx, "forge-rewind-train", metav1.DeleteOptions{}))

	js, _ := adminDyn.Resource(gvrJobSet).Namespace("research").Get(ctx, "train", metav1.GetOptions{})
	if got := js.GetAnnotations(); got["forge.dev/remediation"] != "act-1" || got["keep"] != "me" {
		t.Errorf("JobSet annotations = %v", got)
	}
}
