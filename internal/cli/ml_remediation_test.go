package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/reliant-labs/forge/pkg/mlremediate"
)

func remediationFixture() []runtime.Object {
	gpu := func(name string, conds ...corev1.NodeCondition) *corev1.Node {
		return &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name},
			Status: corev1.NodeStatus{
				Conditions:  append([]corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}, conds...),
				Capacity:    corev1.ResourceList{"nvidia.com/gpu": resource.MustParse("8")},
				Allocatable: corev1.ResourceList{"nvidia.com/gpu": resource.MustParse("8")},
			}}
	}
	bad := gpu("gpu-a", corev1.NodeCondition{Type: "GPUProblem", Status: corev1.ConditionTrue, Reason: "Xid79"})
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "research", Name: "train-0", UID: "p1",
		Labels: map[string]string{mlremediate.LabelJobSetUID: "js-1", mlremediate.LabelJobSetName: "train", mlremediate.LabelRestartAttempt: "2"}},
		Spec: corev1.PodSpec{NodeName: "gpu-a"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}}
	return []runtime.Object{bad, gpu("gpu-b"), pod}
}

// TestMLRemediationPlanReadsOnly proves the read never writes: the client
// sees only get, list and watch verbs.
func TestMLRemediationPlanReadsOnly(t *testing.T) {
	t.Parallel()
	kube := fake.NewClientset(remediationFixture()...)
	cl, err := readMLRemediationCluster(context.Background(), kube)
	if err != nil {
		t.Fatal(err)
	}
	if len(cl.Nodes) != 2 || len(cl.Pods) != 1 || cl.Nodes[0].Capacity != 8 {
		t.Fatalf("read %+v", cl)
	}
	for _, a := range kube.Actions() {
		switch a.GetVerb() {
		case "get", "list", "watch":
		default:
			t.Errorf("the plan wrote to the cluster: %s %s", a.GetVerb(), a.GetResource().Resource)
		}
	}
}

func stubRead(_ *testing.T) func(context.Context, string) (mlRemediationCluster, error) {
	return func(ctx context.Context, kctx string) (mlRemediationCluster, error) {
		cl, err := readMLRemediationCluster(ctx, fake.NewClientset(remediationFixture()...))
		if kctx == "" {
			kctx = "current"
		}
		cl.Context = kctx
		return cl, err
	}
}

func runPlan(t *testing.T, o mlRemediationPlanOptions) (MLRemediationPlanDocument, error) {
	t.Helper()
	var out bytes.Buffer
	o.stdout, o.jsonOut = &out, true
	o.now = func() time.Time { return time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC) }
	err := runMLRemediationPlan(context.Background(), o)
	var doc MLRemediationPlanDocument
	if out.Len() > 0 {
		if jerr := json.Unmarshal(out.Bytes(), &doc); jerr != nil {
			t.Fatalf("not a document: %v\n%s", jerr, out.String())
		}
	}
	return doc, err
}

func TestMLRemediationPlanDefaults(t *testing.T) {
	t.Parallel()
	doc, err := runPlan(t, mlRemediationPlanOptions{kubeContext: "k3d-x", read: stubRead(t)})
	if got := exitCodeForError(err); got != exitWrong {
		t.Fatalf("exit %d (%v), want 1", got, err)
	}
	if doc.Schema != MLRemediationPlanSchema || doc.PolicySource != policySourceDefault || doc.Context != "k3d-x" {
		t.Errorf("doc head = %+v", doc)
	}
	if len(doc.Warnings) != 1 || doc.Warnings[0] != "no forge.Remediation declared for k3d-x; planning with the defaults" {
		t.Errorf("warnings = %v", doc.Warnings)
	}
	if doc.Proposed != 3 || doc.Actions[0].Do != "cordon_node" || doc.Actions[1].Run.UID != "js-1" || doc.Actions[1].Run.Attempt != 2 {
		t.Errorf("actions = %+v", doc.Actions)
	}
}

func TestMLRemediationPlanEnvPolicy(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "deploy", "kcl", "prod"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "deploy", "kcl", "prod", "main.k"), []byte("import forge\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := mlremediate.DefaultPolicy("gke_h100")
	p.Namespaces = []string{"other"}
	other := mlremediate.DefaultPolicy("elsewhere")
	rendered, _ := json.Marshal(map[string]any{"output": map[string]any{"ml_remediation": []mlremediate.Policy{other, p}}})
	render := func(context.Context, string, string) ([]byte, error) { return rendered, nil }

	doc, err := runPlan(t, mlRemediationPlanOptions{env: "prod", kubeContext: "gke_h100", projectDir: dir, render: render, read: stubRead(t)})
	if got := exitCodeForError(err); got != exitWrong {
		t.Fatalf("exit %d (%v)", got, err)
	}
	if doc.PolicySource != policySourceEnv || len(doc.NotSelected) != 1 || doc.Proposed != 1 {
		t.Errorf("source %s, not selected %+v, proposed %d", doc.PolicySource, doc.NotSelected, doc.Proposed)
	}

	// An env without the key (main today) plans with the defaults.
	bare := func(context.Context, string, string) ([]byte, error) { return []byte(`{"output":{}}`), nil }
	doc, _ = runPlan(t, mlRemediationPlanOptions{env: "prod", kubeContext: "gke_h100", projectDir: dir, render: bare, read: stubRead(t)})
	if doc.PolicySource != policySourceDefault {
		t.Errorf("source = %s", doc.PolicySource)
	}

	// An env that does not render: --context alone still plans.
	broken := func(context.Context, string, string) ([]byte, error) { return nil, errors.New("kcl boom") }
	doc, _ = runPlan(t, mlRemediationPlanOptions{env: "prod", kubeContext: "gke_h100", projectDir: dir, render: broken, read: stubRead(t)})
	if doc.PolicySource != policySourceDefault || !strings.Contains(strings.Join(doc.Warnings, "\n"), "kcl boom") {
		t.Errorf("warnings = %v", doc.Warnings)
	}
	// ...but without --context there is no cluster to name.
	if _, err := runPlan(t, mlRemediationPlanOptions{env: "prod", projectDir: dir, render: broken, read: stubRead(t)}); err == nil {
		t.Error("no context and no policy: want an error")
	}
}

func TestMLRemediationPlanExitCodes(t *testing.T) {
	t.Parallel()
	healthy := func(context.Context, string) (mlRemediationCluster, error) {
		return mlRemediationCluster{Context: "c", Nodes: []mlremediate.Node{{Name: "n"}}}, nil
	}
	if _, err := runPlan(t, mlRemediationPlanOptions{kubeContext: "c", read: healthy}); err != nil {
		t.Errorf("healthy: %v, want exit 0", err)
	}
	unreachable := func(context.Context, string) (mlRemediationCluster, error) {
		return mlRemediationCluster{}, errors.New("dial tcp: refused")
	}
	if _, err := runPlan(t, mlRemediationPlanOptions{kubeContext: "c", read: unreachable}); exitCodeForError(err) != exitUndetermined {
		t.Errorf("unreachable: %v, want exit 2", err)
	}
	if _, err := runPlan(t, mlRemediationPlanOptions{read: healthy}); err == nil {
		t.Error("neither env nor context: want an error")
	}
}

func TestMLRemediationPlanHuman(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	err := runMLRemediationPlan(context.Background(), mlRemediationPlanOptions{kubeContext: "k3d-x", read: stubRead(t), stdout: &out})
	if exitCodeForError(err) != exitWrong {
		t.Fatal(err)
	}
	for _, want := range []string{"planning with the defaults", "gpu-a", "patch nodes", "delete pods -n research", "kubectl --context k3d-x cordon gpu-a"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("human output lacks %q:\n%s", want, out.String())
		}
	}
}
