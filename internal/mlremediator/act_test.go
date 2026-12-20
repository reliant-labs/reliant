package mlremediator

import (
	"context"
	"fmt"
	"strconv"
	"testing"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	k8stesting "k8s.io/client-go/testing"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/reliant-labs/forge/pkg/mlremediate"
)

func jobSet(uid string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetAPIVersion("jobset.x-k8s.io/v1alpha2")
	u.SetKind("JobSet")
	u.SetNamespace("research")
	u.SetName("train")
	u.SetUID(typesUID(uid))
	u.SetResourceVersion("7")
	return u
}

// newActExecutor is an executor in mode act whose reader and writer see the
// same cluster: nodes a (GPUProblem) and b, the JobSet train (uid js-uid)
// and its pod w-0 on a, and the executor's Lease.
func newActExecutor(t *testing.T, cp *stubCP, mut func(*mlremediate.Policy), objs ...runtime.Object) (*Executor, *kubefake.Clientset, *dynfake.FakeDynamicClient) {
	t.Helper()
	if len(objs) == 0 {
		objs = []runtime.Object{gpuNode("a", true), gpuNode("b", false), runPod("w-0", "a")}
	}
	e, _ := newTestExecutor(t, cp, objs...)
	lease := &coordinationv1.Lease{ObjectMeta: metav1.ObjectMeta{Name: LeaseName, Namespace: "forge-ml-remediation"}}
	kube := kubefake.NewSimpleClientset(append(append([]runtime.Object{}, objs...), lease)...)
	scheme := runtime.NewScheme()
	dyn := dynfake.NewSimpleDynamicClientWithCustomListKinds(scheme,
		map[schema.GroupVersionResource]string{gvrJobSet: "JobSetList"}, jobSet("js-uid"))
	p := mlremediate.DefaultPolicy("k3d-x")
	p.Mode, p.Namespaces = mlremediate.ModeAct, []string{"research"}
	if mut != nil {
		mut(&p)
	}
	e.Policy, e.Kube, e.Dynamic = p, kube, dyn
	e.recorder = Recorder{Kube: kube}
	return e, kube, dyn
}

func reportsOf(e *Executor, transition string) map[string]Report {
	out := map[string]Report{}
	for _, r := range e.History() {
		if r.Transition == transition {
			out[r.Action.Do] = r
		}
	}
	return out
}

// gpu_error on a: cordon (spec and annotation), the run's pod deleted, and
// once the next attempt is Ready the resume is applied and the JobSet is
// marked with the replace's id, under a UID/resourceVersion precondition. A
// replan repeats nothing. The budget is exactly cordon plus replace: resume
// changes nothing on the cluster and spends none.
func TestAct_CordonReplaceResumeMark(t *testing.T) {
	cp := &stubCP{}
	e, kube, dyn := newActExecutor(t, cp, func(p *mlremediate.Policy) { p.MaxActionsPerHour = 2 })
	ctx := context.Background()
	if err := e.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	applied := reportsOf(e, TransitionApplied)
	if applied[mlremediate.DoCordonNode].Action.ID == "" || applied[mlremediate.DoReplace].Action.ID == "" {
		t.Fatalf("applied = %v", applied)
	}
	if _, ok := applied[mlremediate.DoResume]; ok {
		t.Fatal("resume applied before the run restarted")
	}
	n, _ := kube.CoreV1().Nodes().Get(ctx, "a", metav1.GetOptions{})
	if !n.Spec.Unschedulable || n.Annotations[mlremediate.AnnotationRemediation] != applied[mlremediate.DoCordonNode].Action.ID {
		t.Errorf("node a: unschedulable=%v annotations=%v", n.Spec.Unschedulable, n.Annotations)
	}
	if _, err := kube.CoreV1().Pods("research").Get(ctx, "w-0", metav1.GetOptions{}); err == nil {
		t.Error("the run's pod on a was not deleted")
	}

	// The gang restarts on b with restart-attempt 1, Ready.
	next := runPod("w-0-r1", "b")
	next.Labels[mlremediate.LabelRestartAttempt] = "1"
	next.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
	if _, err := kube.CoreV1().Pods("research").Create(ctx, next, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := e.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	applied = reportsOf(e, TransitionApplied)
	if _, ok := applied[mlremediate.DoResume]; !ok {
		t.Fatalf("resume not applied after the restart: %v", e.History())
	}
	if e.Halted() {
		t.Error("halted though only cordon and replace spent the budget")
	}
	js, err := dyn.Resource(gvrJobSet).Namespace("research").Get(ctx, "train", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := js.GetAnnotations()[mlremediate.AnnotationRemediation]; got != applied[mlremediate.DoReplace].Action.ID {
		t.Errorf("JobSet completion annotation = %q, want the replace id %s", got, applied[mlremediate.DoReplace].Action.ID)
	}

	// A replan (the reader still sees the old state) repeats nothing.
	before := len(kube.Actions())
	n0 := len(e.History())
	if err := e.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	for _, a := range kube.Actions()[before:] {
		if v := a.GetVerb(); v == "patch" || v == "delete" {
			t.Errorf("replan wrote %s %s", v, a.GetResource().Resource)
		}
	}
	if len(e.History()) != n0 {
		t.Errorf("replan emitted %d more reports", len(e.History())-n0)
	}
}

// A JobSet replaced since the plan (same name, another UID) is not marked.
func TestAct_MarkRefusesAReplacedJobSet(t *testing.T) {
	e, _, dyn := newActExecutor(t, &stubCP{}, nil)
	a := mlremediate.Action{ID: "x", Run: &mlremediate.Run{UID: "old-uid", Name: "train", Namespace: "research", Kind: "JobSet"}}
	if err := e.markJobSet(context.Background(), a, "x"); err == nil {
		t.Fatal("marked a JobSet of another UID")
	}
	js, _ := dyn.Resource(gvrJobSet).Namespace("research").Get(context.Background(), "train", metav1.GetOptions{})
	if js.GetAnnotations()[mlremediate.AnnotationRemediation] != "" {
		t.Error("the replaced JobSet carries the record")
	}
}

// A mark that loses a race with the JobSet controller's status write (its
// resourceVersion test fails) is read again and retried, not dropped.
func TestAct_MarkRetriesAStaleResourceVersion(t *testing.T) {
	e, _, dyn := newActExecutor(t, &stubCP{}, nil)
	failed := 0
	dyn.PrependReactor("patch", "jobsets", func(k8stesting.Action) (bool, runtime.Object, error) {
		if failed < 2 {
			failed++
			return true, nil, fmt.Errorf("the server rejected our request: test operation failed on /metadata/resourceVersion")
		}
		return false, nil, nil
	})
	a := mlremediate.Action{ID: "x", Run: &mlremediate.Run{UID: "js-uid", Name: "train", Namespace: "research", Kind: "JobSet"}}
	if err := e.markJobSet(context.Background(), a, "x"); err != nil {
		t.Fatalf("markJobSet: %v", err)
	}
	if failed != 2 {
		t.Errorf("failed patches = %d, want 2", failed)
	}
	js, _ := dyn.Resource(gvrJobSet).Namespace("research").Get(context.Background(), "train", metav1.GetOptions{})
	if got := js.GetAnnotations()[mlremediate.AnnotationRemediation]; got != "x" {
		t.Errorf("completion annotation = %q, want x", got)
	}
}

// A node someone else cordoned (NVSentinel, a person) is never cordoned
// again; replace still moves the run off it, without touching the node.
func TestAct_UpstreamCordonIsNotRepeated(t *testing.T) {
	a := gpuNode("a", true)
	a.Spec.Unschedulable = true
	e, kube, _ := newActExecutor(t, &stubCP{}, nil, a, gpuNode("b", false), gpuNode("c", false), runPod("w-0", "a"))
	ctx := context.Background()
	if err := e.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	applied := reportsOf(e, TransitionApplied)
	if _, ok := applied[mlremediate.DoCordonNode]; ok {
		t.Error("cordoned a node already cordoned upstream")
	}
	if _, ok := applied[mlremediate.DoReplace]; !ok {
		t.Errorf("replace not applied: %v", e.History())
	}
	for _, act := range kube.Actions() {
		if act.GetVerb() == "patch" && act.GetResource().Resource == "nodes" {
			t.Error("patched the upstream-cordoned node")
		}
	}
}

// At max_actions_per_hour the executor halts (R7): the over-budget action
// is suppressed, the Lease carries the halt, later triggers only propose,
// and removing the annotation resumes with a fresh count.
func TestAct_BudgetHaltsUntilResumed(t *testing.T) {
	e, kube, _ := newActExecutor(t, &stubCP{}, func(p *mlremediate.Policy) { p.MaxActionsPerHour = 1 })
	ctx := context.Background()
	if err := e.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := reportsOf(e, TransitionApplied)[mlremediate.DoCordonNode]; !ok {
		t.Fatalf("the first action was not applied: %v", e.History())
	}
	sup := reportsOf(e, TransitionSuppressed)
	if sup[mlremediate.DoReplace].Reason != mlremediate.SuppressedBudget {
		t.Errorf("replace = %+v, want suppressed budget", sup[mlremediate.DoReplace])
	}
	if !e.Halted() {
		t.Fatal("not halted at the cap")
	}
	lease, _ := kube.CoordinationV1().Leases("forge-ml-remediation").Get(ctx, LeaseName, metav1.GetOptions{})
	if lease.Annotations[AnnotationHalted] == "" {
		t.Error("the Lease does not carry the halt")
	}
	if _, err := kube.CoreV1().Pods("research").Get(ctx, "w-0", metav1.GetOptions{}); err != nil {
		t.Error("a halted executor deleted the run's pod")
	}

	// A person removes the annotation: resumed, the count restarts.
	lease.Annotations = nil
	if _, err := kube.CoordinationV1().Leases("forge-ml-remediation").Update(ctx, lease, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	e.Now = func() time.Time { return time.Date(2026, 12, 10, 12, 1, 0, 0, time.UTC) }
	// The cache has observed the cordon applied before the halt.
	node, err := kube.CoreV1().Nodes().Get(ctx, "a", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	e.Reader = fake.NewClientBuilder().WithScheme(clientgoscheme.Scheme).
		WithRuntimeObjects(node, gpuNode("b", false), runPod("w-0", "a")).Build()
	if err := e.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if e.Halted() {
		t.Fatal("still halted after the annotation was removed")
	}
	if _, ok := reportsOf(e, TransitionApplied)[mlremediate.DoReplace]; !ok {
		t.Fatalf("replace did not proceed after resume: %v", e.History())
	}
	if _, err := kube.CoreV1().Pods("research").Get(ctx, "w-0", metav1.GetOptions{}); err == nil {
		t.Fatal("resume did not delete the run's pod")
	}
}

// A halt reported by the control plane stops acting, and its lifting after
// the control plane saw the local halt (ResumeMlRemediation) resumes.
func TestAct_ControlPlaneHaltAndResume(t *testing.T) {
	e, kube, _ := newActExecutor(t, &stubCP{}, nil)
	ctx := context.Background()
	e.work = Work{Halted: true, HaltReason: "storm"}
	if err := e.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if len(reportsOf(e, TransitionApplied)) != 0 {
		t.Fatal("acted while the control plane reports a halt")
	}
	for _, act := range kube.Actions() {
		if act.GetVerb() == "patch" && act.GetResource().Resource == "nodes" {
			t.Fatal("cordoned while halted")
		}
	}
	e.halt(ctx, "local")
	e.syncHalt(ctx) // the control plane has seen it
	e.work, e.workFresh = Work{}, true
	e.syncHalt(ctx)
	if e.Halted() {
		t.Error("ResumeMlRemediation (halted → not halted on a pull) did not resume")
	}
}

// approve = True: no approval proposes and waits; another digest is
// config_skew; an expired one is stale; a matching one acts.
func TestAct_Approval(t *testing.T) {
	approveAll := func(p *mlremediate.Policy) {
		for i := range p.Rules {
			p.Rules[i].Approve = true
		}
	}
	ctx := context.Background()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	e, kube, _ := newActExecutor(t, &stubCP{}, approveAll)
	if err := e.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if len(reportsOf(e, TransitionApplied)) != 0 {
		t.Fatal("acted without an approval")
	}
	prop := reportsOf(e, TransitionProposed)[mlremediate.DoCordonNode]
	if prop.Reason != ReasonAwaitApproval {
		t.Fatalf("cordon = %+v, want proposed awaiting approval", prop)
	}
	id := prop.Action.ID

	for _, tc := range []struct {
		name   string
		ap     Approval
		reason string
	}{
		{"another digest", Approval{ActionID: id, PolicyDigest: "other", ExpiresAt: now.Add(time.Hour)}, ReasonConfigSkew},
		{"expired", Approval{ActionID: id, PolicyDigest: e.Policy.Digest(), ExpiresAt: now.Add(-time.Minute)}, ReasonStale},
	} {
		e.work = Work{Approved: []Approval{tc.ap}}
		if err := e.PlanOnce(ctx); err != nil {
			t.Fatal(err)
		}
		found := false
		for _, r := range e.History() {
			if r.Action.ID == id && r.Transition == TransitionFailed && r.Reason == tc.reason {
				found = true
				if r.OccurrenceID == OccurrenceOnce || r.OccurrenceID == "" {
					t.Errorf("%s: failed carries occurrence %q, want a fresh id", tc.name, r.OccurrenceID)
				}
			}
		}
		if !found {
			t.Errorf("%s: no failed %s report", tc.name, tc.reason)
		}
	}
	// The same refusal replanned adds no event.
	n := len(e.History())
	if err := e.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if len(e.History()) != n {
		t.Errorf("a repeated refusal added %d reports", len(e.History())-n)
	}

	e.work = Work{Approved: []Approval{{ActionID: id, PolicyDigest: e.Policy.Digest(), ExpiresAt: now.Add(30 * time.Minute)}}}
	if err := e.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if reportsOf(e, TransitionApplied)[mlremediate.DoCordonNode].Action.ID != id {
		t.Errorf("the approved cordon was not applied: %v", e.History())
	}
	nd, _ := kube.CoreV1().Nodes().Get(ctx, "a", metav1.GetOptions{})
	if !nd.Spec.Unschedulable {
		t.Error("node a not cordoned after the approval")
	}
}

// A resume whose run never restarts fails after ResumeTimeout.
func TestAct_ResumeTimesOut(t *testing.T) {
	e, _, _ := newActExecutor(t, &stubCP{}, nil)
	ctx := context.Background()
	if err := e.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	e.ResumeTimeout = time.Minute
	e.Now = func() time.Time { return time.Date(2026, 12, 10, 12, 5, 0, 0, time.UTC) }
	if err := e.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	f := reportsOf(e, TransitionFailed)[mlremediate.DoResume]
	if f.Reason != ReasonResumeTimeout {
		t.Errorf("resume = %+v, want failed %s", f, ReasonResumeTimeout)
	}
}

// writes are the mutating calls a fake clientset received: node patches
// and pod deletions.
func writes(kube *kubefake.Clientset) []string {
	var out []string
	for _, a := range kube.Actions() {
		if v := a.GetVerb(); (v == "patch" || v == "delete") && a.GetResource().Resource != "leases" {
			out = append(out, v+" "+a.GetResource().Resource)
		}
	}
	return out
}

func jobSetNamed(name, uid string) *unstructured.Unstructured {
	u := jobSet(uid)
	u.SetName(name)
	return u
}

// jsPod is a pod of the JobSet name (uid) at an attempt, Running and Ready.
func jsPod(name, node, js, uid string, attempt int) *corev1.Pod {
	p := runPod(name, node)
	p.Labels[mlremediate.LabelJobSetUID], p.Labels[mlremediate.LabelJobSetName] = uid, js
	p.Labels[mlremediate.LabelRestartAttempt] = strconv.Itoa(attempt)
	p.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
	return p
}

// jobPod is worker index of the plain Indexed Job train-job (uid job-uid),
// Running and Ready.
func jobPod(name, node, index string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "research", UID: typesUID("pod-" + name),
			Labels:          map[string]string{mlremediate.LabelCompletionIdx: index, "batch.kubernetes.io/controller-uid": "job-uid"},
			OwnerReferences: []metav1.OwnerReference{{Kind: "Job", Name: "train-job", UID: "job-uid", APIVersion: "batch/v1"}}},
		Spec: corev1.PodSpec{NodeName: node},
		Status: corev1.PodStatus{Phase: corev1.PodRunning,
			Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}},
	}
}

func replaceOnly(on string) func(*mlremediate.Policy) {
	return func(p *mlremediate.Policy) {
		p.Rules = []mlremediate.Rule{{On: on, Do: []string{mlremediate.DoReplace, mlremediate.DoResume}}}
	}
}

// [B1] A declared max_actions_per_hour of 0 is propose only (§4.1): act
// reports every action proposed and changes nothing on the cluster.
func TestAct_ZeroBudgetOnlyProposes(t *testing.T) {
	e, kube, dyn := newActExecutor(t, &stubCP{}, func(p *mlremediate.Policy) { p.MaxActionsPerHour = 0 })
	if err := e.PlanOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if w := writes(kube); len(w) != 0 {
		t.Errorf("a zero budget wrote %v", w)
	}
	for _, a := range dyn.Actions() {
		if a.GetVerb() == "patch" {
			t.Errorf("a zero budget patched the %s", a.GetResource().Resource)
		}
	}
	if applied := reportsOf(e, TransitionApplied); len(applied) != 0 {
		t.Errorf("applied with a zero budget: %v", applied)
	}
	prop := reportsOf(e, TransitionProposed)
	for _, do := range []string{mlremediate.DoCordonNode, mlremediate.DoReplace, mlremediate.DoResume} {
		if _, ok := prop[do]; !ok {
			t.Errorf("%s not proposed: %v", do, e.History())
		}
	}
	if e.Halted() {
		t.Error("a zero budget halted")
	}
}

// [B2] A rule without cordon_node never cordons: on a Ready, schedulable
// node replace is refused (node_schedulable) whatever the pool, so no
// cordon escapes the last-schedulable-node and max_cordoned guards or the
// budget. On a node that is not Ready it replaces without touching the node.
func TestAct_ReplaceOnlyRuleNeverCordons(t *testing.T) {
	ctx := context.Background()
	pool := func(n int) []runtime.Object {
		objs := []runtime.Object{gpuNode("a", true), runPod("w-0", "a")}
		for i := 1; i < n; i++ {
			objs = append(objs, gpuNode(fmt.Sprintf("n%d", i), false))
		}
		return objs
	}
	for _, tc := range []struct {
		name string
		objs []runtime.Object
	}{
		{"the last schedulable node of its pool", pool(1)},
		{"a pool at max_cordoned", func() []runtime.Object {
			objs := pool(10)
			objs[2].(*corev1.Node).Spec.Unschedulable = true // 1 of 10 cordoned: 10% allows 1
			return objs
		}()},
		{"a pool with room", pool(3)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, kube, _ := newActExecutor(t, &stubCP{}, replaceOnly(mlremediate.TriggerGPUError), tc.objs...)
			if err := e.PlanOnce(ctx); err != nil {
				t.Fatal(err)
			}
			if w := writes(kube); len(w) != 0 {
				t.Errorf("wrote %v", w)
			}
			if f := reportsOf(e, TransitionFailed)[mlremediate.DoReplace]; f.Reason != ReasonNodeSchedulable {
				t.Errorf("replace = %+v, want failed %s", f, ReasonNodeSchedulable)
			}
		})
	}

	lost := gpuNode("a", false)
	lost.Status.Conditions = []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionFalse}}
	e, kube, _ := newActExecutor(t, &stubCP{}, replaceOnly(mlremediate.TriggerNodeLost), lost, gpuNode("b", false), runPod("w-0", "a"))
	if err := e.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := reportsOf(e, TransitionApplied)[mlremediate.DoReplace]; !ok {
		t.Fatalf("node_lost replace not applied: %v", e.History())
	}
	if w := writes(kube); len(w) != 1 || w[0] != "delete pods" {
		t.Errorf("node_lost wrote %v, want the pod's deletion only", w)
	}
}

// [B3] A planned cordon is not a cordon: while it has not taken effect
// (its patch failed, or only the replace is approved) replace deletes
// nothing and waits for it.
func TestAct_ReplaceWaitsForTheCordonToTakeEffect(t *testing.T) {
	ctx := context.Background()
	t.Run("failed cordon", func(t *testing.T) {
		e, kube, _ := newActExecutor(t, &stubCP{}, nil)
		kube.PrependReactor("patch", "nodes", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, fmt.Errorf("the API server is unavailable")
		})
		if err := e.PlanOnce(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := kube.CoreV1().Pods("research").Get(ctx, "w-0", metav1.GetOptions{}); err != nil {
			t.Fatal("replace deleted the run's pod though the cordon failed")
		}
		if p := reportsOf(e, TransitionProposed)[mlremediate.DoReplace]; p.Reason != ReasonAwaitCordon {
			t.Errorf("replace = %+v, want proposed %s", p, ReasonAwaitCordon)
		}
		// The API server recovers: the cordon, then the replace.
		kube.ReactionChain = kube.ReactionChain[1:]
		if err := e.PlanOnce(ctx); err != nil {
			t.Fatal(err)
		}
		applied := reportsOf(e, TransitionApplied)
		if _, ok := applied[mlremediate.DoReplace]; !ok || applied[mlremediate.DoCordonNode].Action.ID == "" {
			t.Errorf("after the cordon took effect: %v", e.History())
		}
	})
	t.Run("only the replace approved", func(t *testing.T) {
		e, kube, _ := newActExecutor(t, &stubCP{}, func(p *mlremediate.Policy) {
			for i := range p.Rules {
				p.Rules[i].Approve = true
			}
		})
		if err := e.PlanOnce(ctx); err != nil {
			t.Fatal(err)
		}
		id := reportsOf(e, TransitionProposed)[mlremediate.DoReplace].Action.ID
		e.work = Work{Approved: []Approval{{ActionID: id, PolicyDigest: e.Policy.Digest(),
			ExpiresAt: time.Date(2026, 12, 10, 13, 0, 0, 0, time.UTC)}}}
		if err := e.PlanOnce(ctx); err != nil {
			t.Fatal(err)
		}
		if w := writes(kube); len(w) != 0 {
			t.Errorf("an approved replace on an uncordoned node wrote %v", w)
		}
		if _, ok := reportsOf(e, TransitionApplied)[mlremediate.DoReplace]; ok {
			t.Error("replace applied while its cordon awaits approval")
		}
	})
}

// [B4] replace deletes only the pod the plan saw: another run's pod
// created since under the planned name, on the same node, is spared.
func TestAct_ReplaceSparesASameNamePodOfAnotherRun(t *testing.T) {
	ctx := context.Background()
	e, kube, _ := newActExecutor(t, &stubCP{}, nil)
	if err := kube.CoreV1().Pods("research").Delete(ctx, "w-0", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	other := jsPod("w-0", "a", "other", "other-js-uid", 0)
	other.UID = "pod-w-0-other"
	if _, err := kube.CoreV1().Pods("research").Create(ctx, other, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	kube.ClearActions()
	if err := e.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := kube.CoreV1().Pods("research").Get(ctx, "w-0", metav1.GetOptions{}); err != nil {
		t.Fatal("deleted another run's pod that took the planned pod's name")
	}
	for _, w := range writes(kube) {
		if w == "delete pods" {
			t.Error("deleted a pod the plan did not name")
		}
	}
}

// [B5] Two runs on one failed node: each resume pairs with its own run's
// replace, and each JobSet is marked with its own replace's id.
func TestAct_RunsSharingANodeResumeWithTheirOwnReplace(t *testing.T) {
	ctx := context.Background()
	e, kube, _ := newActExecutor(t, &stubCP{}, nil, gpuNode("a", true), gpuNode("b", false), gpuNode("c", false),
		jsPod("p-1", "a", "train-1", "js-1", 0), jsPod("p-2", "a", "train-2", "js-2", 0))
	dyn := dynfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{gvrJobSet: "JobSetList"}, jobSetNamed("train-1", "js-1"), jobSetNamed("train-2", "js-2"))
	e.Dynamic = dyn
	if err := e.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	replaceOf := map[string]string{}
	for _, r := range e.History() {
		if r.Transition == TransitionApplied && r.Action.Do == mlremediate.DoReplace {
			replaceOf[r.Action.Run.Name] = r.Action.ID
		}
	}
	if len(replaceOf) != 2 {
		t.Fatalf("replaces applied: %v", replaceOf)
	}
	for _, p := range []*corev1.Pod{jsPod("p-1-r", "b", "train-1", "js-1", 1), jsPod("p-2-r", "c", "train-2", "js-2", 1)} {
		if _, err := kube.CoreV1().Pods("research").Create(ctx, p, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"train-1", "train-2"} {
		js, err := dyn.Resource(gvrJobSet).Namespace("research").Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if got := js.GetAnnotations()[mlremediate.AnnotationRemediation]; got != replaceOf[name] {
			t.Errorf("JobSet %s marked %q, want its own replace %s", name, got, replaceOf[name])
		}
	}
}

// [B6] A plain Indexed Job resumes only once the worker on the faulty node
// is replaced: a sibling elsewhere, Ready all along, does not count.
func TestAct_IndexedJobResumeWaitsForTheAffectedWorker(t *testing.T) {
	ctx := context.Background()
	e, kube, _ := newActExecutor(t, &stubCP{}, nil, gpuNode("a", true), gpuNode("b", false), gpuNode("c", false),
		jobPod("job-0", "a", "0"), jobPod("job-1", "b", "1"))
	if err := e.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := reportsOf(e, TransitionApplied)[mlremediate.DoReplace]; !ok {
		t.Fatalf("replace not applied: %v", e.History())
	}
	if err := e.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := reportsOf(e, TransitionApplied)[mlremediate.DoResume]; ok {
		t.Fatal("resume applied on an unaffected sibling before worker 0 was replaced")
	}
	repl := jobPod("job-0-r", "c", "0")
	if _, err := kube.CoreV1().Pods("research").Create(ctx, repl, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := e.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := reportsOf(e, TransitionApplied)[mlremediate.DoResume]; !ok {
		t.Errorf("resume not applied once worker 0 was replaced: %v", e.History())
	}
}

// [B8] A resume pending when the executor stops (its run's pods deleted,
// the next attempt not Ready) is rebuilt from the replayed record by the
// next leader: applied with its original start, the JobSet marked with the
// replace's id.
func TestAct_PendingResumeSurvivesARestart(t *testing.T) {
	ctx := context.Background()
	ns := "forge-ml-remediation"
	first, kube, dyn := newActExecutor(t, &stubCP{}, nil)
	first.recorder.Namespace = ns
	if err := first.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	replaceID := reportsOf(first, TransitionApplied)[mlremediate.DoReplace].Action.ID
	var resumeID string
	for id := range first.resumes {
		resumeID = id
	}
	if replaceID == "" || resumeID == "" {
		t.Fatalf("before the restart: replace %q, pending resumes %v", replaceID, first.resumes)
	}

	// The next leader reads the cluster as it is now: a cordoned, no pod of
	// the run on it.
	cordoned := gpuNode("a", true)
	cordoned.Spec.Unschedulable = true
	next, _, _ := newActExecutor(t, &stubCP{}, nil, cordoned, gpuNode("b", false))
	next.Kube, next.Dynamic, next.recorder = kube, dyn, Recorder{Kube: kube, Namespace: ns}
	next.Now = func() time.Time { return time.Date(2026, 12, 10, 12, 3, 0, 0, time.UTC) }
	if err := next.replay(ctx); err != nil {
		t.Fatal(err)
	}

	restarted := jsPod("w-0-r1", "b", "train", "js-uid", 1)
	if _, err := kube.CoreV1().Pods("research").Create(ctx, restarted, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := next.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	res, ok := reportsOf(next, TransitionApplied)[mlremediate.DoResume]
	if !ok {
		t.Fatalf("the pending resume was lost across the restart: %v", next.History())
	}
	if res.Action.ID != resumeID || res.TimeToResumeSeconds != 180 {
		t.Errorf("resume %s after %ds, want %s after 180s (from the replace)", res.Action.ID, res.TimeToResumeSeconds, resumeID)
	}
	js, _ := dyn.Resource(gvrJobSet).Namespace("research").Get(ctx, "train", metav1.GetOptions{})
	if got := js.GetAnnotations()[mlremediate.AnnotationRemediation]; got != replaceID {
		t.Errorf("JobSet marked %q, want the replace %s", got, replaceID)
	}
}

// [B2/B3] Restoring a pending resume authorizes nothing: under approve =
// True, a restart after cordon and replace were approved but the resume was
// not leaves the resume waiting (no JobSet mark), a wrong-digest or expired
// resume approval fails it, and only its own valid approval completes it.
func TestAct_RestoredResumeNeedsItsOwnApproval(t *testing.T) {
	ctx := context.Background()
	ns := "forge-ml-remediation"
	approveAll := func(p *mlremediate.Policy) { p.Rules[0].Approve = true }
	restart := func(t *testing.T) (*Executor, string, func(Approval)) {
		t.Helper()
		first, kube, dyn := newActExecutor(t, &stubCP{}, approveAll)
		first.recorder.Namespace = ns
		if err := first.PlanOnce(ctx); err != nil {
			t.Fatal(err)
		}
		proposed := reportsOf(first, TransitionProposed)
		cordonID, replaceID, resumeID := proposed[mlremediate.DoCordonNode].Action.ID, proposed[mlremediate.DoReplace].Action.ID, proposed[mlremediate.DoResume].Action.ID
		if cordonID == "" || replaceID == "" || resumeID == "" {
			t.Fatalf("not every action awaits approval: %v", first.History())
		}
		now := first.now()
		ok := func(id string) Approval {
			return Approval{ActionID: id, PolicyDigest: first.Policy.Digest(), ExpiresAt: now.Add(time.Hour)}
		}
		first.work = Work{Approved: []Approval{ok(cordonID), ok(replaceID)}}
		if err := first.PlanOnce(ctx); err != nil {
			t.Fatal(err)
		}
		if _, applied := reportsOf(first, TransitionApplied)[mlremediate.DoReplace]; !applied {
			t.Fatalf("the approved replace was not applied: %v", first.History())
		}

		cordoned := gpuNode("a", true)
		cordoned.Spec.Unschedulable = true
		next, _, _ := newActExecutor(t, &stubCP{}, approveAll, cordoned, gpuNode("b", false))
		next.Kube, next.Dynamic, next.recorder = kube, dyn, Recorder{Kube: kube, Namespace: ns}
		next.Now = func() time.Time { return time.Date(2026, 12, 10, 12, 3, 0, 0, time.UTC) }
		if err := next.replay(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := kube.CoreV1().Pods("research").Create(ctx, jsPod("w-0-r1", "b", "train", "js-uid", 1), metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		withResume := func(ap Approval) {
			next.work = Work{Approved: []Approval{ok(cordonID), ok(replaceID), ap}}
		}
		withResume(Approval{ActionID: "another-action", PolicyDigest: first.Policy.Digest()})
		return next, resumeID, withResume
	}
	marked := func(t *testing.T, e *Executor) bool {
		js, _ := e.Dynamic.Resource(gvrJobSet).Namespace("research").Get(ctx, "train", metav1.GetOptions{})
		return js.GetAnnotations()[mlremediate.AnnotationRemediation] != ""
	}

	t.Run("no resume approval waits", func(t *testing.T) {
		next, resumeID, _ := restart(t)
		if err := next.PlanOnce(ctx); err != nil {
			t.Fatal(err)
		}
		if _, applied := reportsOf(next, TransitionApplied)[mlremediate.DoResume]; applied || marked(t, next) {
			t.Fatalf("an unapproved restored resume completed: %v", next.History())
		}
		if _, pending := next.resumes[resumeID]; !pending {
			t.Error("the restored resume stopped waiting for its approval")
		}
	})
	for name, ap := range map[string]func(string, string) Approval{
		"wrong digest": func(id, _ string) Approval { return Approval{ActionID: id, PolicyDigest: "other"} },
		"expired": func(id, digest string) Approval {
			return Approval{ActionID: id, PolicyDigest: digest, ExpiresAt: time.Date(2026, 12, 10, 12, 1, 0, 0, time.UTC)}
		},
	} {
		t.Run(name+" fails", func(t *testing.T) {
			next, resumeID, withResume := restart(t)
			withResume(ap(resumeID, next.Policy.Digest()))
			if err := next.PlanOnce(ctx); err != nil {
				t.Fatal(err)
			}
			if _, applied := reportsOf(next, TransitionApplied)[mlremediate.DoResume]; applied || marked(t, next) {
				t.Fatalf("a restored resume completed on a %s approval: %v", name, next.History())
			}
			if _, failed := reportsOf(next, TransitionFailed)[mlremediate.DoResume]; !failed {
				t.Errorf("a %s approval did not fail the resume: %v", name, next.History())
			}
		})
	}
	t.Run("its own approval completes", func(t *testing.T) {
		next, resumeID, withResume := restart(t)
		withResume(Approval{ActionID: resumeID, PolicyDigest: next.Policy.Digest(), ExpiresAt: time.Date(2026, 12, 10, 13, 0, 0, 0, time.UTC)})
		if err := next.PlanOnce(ctx); err != nil {
			t.Fatal(err)
		}
		if _, applied := reportsOf(next, TransitionApplied)[mlremediate.DoResume]; !applied || !marked(t, next) {
			t.Fatalf("an approved restored resume did not complete: %v", next.History())
		}
	})
}
