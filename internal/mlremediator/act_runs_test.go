package mlremediator

import (
	"context"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/reliant-labs/forge/pkg/mlremediate"
)

func withSignals(e *Executor, ss ...Signal) {
	e.mu.Lock()
	e.signals = ss
	e.mu.Unlock()
}

// A run-stalled signal for the JobSet: dump is recorded on each pod (no
// budget, nothing changed in the pods), restart_workers deletes every pod
// of the current attempt (one budget unit), and once the next attempt is
// Ready the resume is applied and the JobSet marked with the restart's id.
// A replan repeats nothing.
func TestAct_HangDumpRestartResume(t *testing.T) {
	objs := []runtime.Object{gpuNode("a", false), gpuNode("b", false), runPod("w-0", "a"), runPod("w-1", "b")}
	e, kube, dyn := newActExecutor(t, &stubCP{}, func(p *mlremediate.Policy) {
		p.MaxActionsPerHour = 1
		p.Rules = []mlremediate.Rule{{On: mlremediate.TriggerHang, Do: []string{mlremediate.DoDump, mlremediate.DoRestartWorkers, mlremediate.DoResume}}}
	}, objs...)
	ctx := context.Background()
	withSignals(e, Signal{FindingID: "f1", RuleID: mlremediate.RuleRunStalled, RunUID: "js-uid", ObservedAt: e.now()})
	if err := e.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	applied := reportsOf(e, TransitionApplied)
	dump, restart := applied[mlremediate.DoDump], applied[mlremediate.DoRestartWorkers]
	if dump.Action.ID == "" || restart.Action.ID == "" {
		t.Fatalf("applied = %v", applied)
	}
	if dump.Reason != ReasonDumpRequested {
		t.Errorf("dump reason = %q", dump.Reason)
	}
	if restart.Action.Subject.Kind != "JobSet" || restart.Action.Subject.Name != "train" {
		t.Errorf("subject = %+v", restart.Action.Subject)
	}
	for _, p := range []string{"w-0", "w-1"} {
		if _, err := kube.CoreV1().Pods("research").Get(ctx, p, metav1.GetOptions{}); err == nil {
			t.Errorf("pod %s of the hung attempt was not deleted", p)
		}
	}
	evs, _ := kube.CoreV1().Events("research").List(ctx, metav1.ListOptions{})
	dumps := 0
	for _, ev := range evs.Items {
		if ev.Annotations[AnnotationDumpRequest] == dump.Action.ID && ev.InvolvedObject.Kind == "Pod" {
			dumps++
		}
	}
	if dumps != 2 {
		t.Errorf("dump request events on pods = %d, want 2", dumps)
	}
	nodeEvents, _ := kube.CoreV1().Events("default").List(ctx, metav1.ListOptions{})
	for _, ev := range nodeEvents.Items {
		if ev.InvolvedObject.Kind == "Node" && ev.InvolvedObject.Name == "train" {
			t.Errorf("a run action was recorded on a Node named after the run: %s", ev.Name)
		}
	}
	for _, a := range kube.Actions() {
		if a.GetSubresource() == "exec" {
			t.Fatal("the executor exec'd into a pod")
		}
	}
	if e.Halted() {
		t.Fatal("halted: dump must not spend the budget of 1")
	}

	next := runPod("w-0-r1", "b")
	next.Labels[mlremediate.LabelRestartAttempt] = "1"
	next.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
	if _, err := kube.CoreV1().Pods("research").Create(ctx, next, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := e.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := reportsOf(e, TransitionApplied)[mlremediate.DoResume]; !ok {
		t.Fatalf("resume not applied: %v", e.History())
	}
	js, _ := dyn.Resource(gvrJobSet).Namespace("research").Get(ctx, "train", metav1.GetOptions{})
	if got := js.GetAnnotations()[mlremediate.AnnotationRemediation]; got != restart.Action.ID {
		t.Errorf("JobSet mark = %q, want the restart id %s", got, restart.Action.ID)
	}
	before, n0 := len(kube.Actions()), len(e.History())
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

// restart_workers deletes only the pods the plan saw, by UID: a pod that is
// already the next attempt, one recreated under a planned name (a new UID),
// and a pod of another run are left alone.
func TestAct_RestartWorkersDeletesOnlyThePlannedPods(t *testing.T) {
	ctx := context.Background()
	e, kube, _ := newActExecutor(t, &stubCP{}, nil, gpuNode("a", false), runPod("w-0", "a"))
	moved := runPod("w-1", "a")
	moved.Labels[mlremediate.LabelRestartAttempt] = "1"
	recreated := runPod("w-2", "a")
	recreated.UID = "pod-w-2-recreated"
	other := runPod("w-3", "a")
	other.Labels[mlremediate.LabelJobSetUID] = "another-run"
	for _, p := range []*corev1.Pod{moved, recreated, other} {
		if _, err := kube.CoreV1().Pods("research").Create(ctx, p, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	refs := []mlremediate.PodRef{{Name: "w-0", UID: "pod-w-0"}, {Name: "w-1", UID: "pod-w-1"}, {Name: "w-2", UID: "pod-w-2"}, {Name: "w-3", UID: "pod-w-3"}}
	a := mlremediate.Action{ID: "x", Do: mlremediate.DoRestartWorkers, Pods: []string{"w-0", "w-1", "w-2", "w-3"}, PodRefs: refs,
		Run: &mlremediate.Run{UID: "js-uid", Name: "train", Namespace: "research", Kind: "JobSet", Attempt: 0}}
	if err := e.restartWorkers(ctx, a); err != nil {
		t.Fatal(err)
	}
	if _, err := kube.CoreV1().Pods("research").Get(ctx, "w-0", metav1.GetOptions{}); err == nil {
		t.Error("left the hung attempt's pod")
	}
	for _, kept := range []string{"w-1", "w-2", "w-3"} {
		if _, err := kube.CoreV1().Pods("research").Get(ctx, kept, metav1.GetOptions{}); err != nil {
			t.Errorf("deleted %s, which is not a pod the plan saw", kept)
		}
	}
	// A plain Job's pod of another owner is left alone too.
	job := runPod("j-0", "a")
	job.Labels = nil
	job.OwnerReferences = []metav1.OwnerReference{{Kind: "Job", Name: "other", UID: "job-other"}}
	if _, err := kube.CoreV1().Pods("research").Create(ctx, job, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	ja := mlremediate.Action{ID: "y", Do: mlremediate.DoRestartWorkers, Pods: []string{"j-0"}, PodRefs: []mlremediate.PodRef{{Name: "j-0", UID: "pod-j-0"}},
		Run: &mlremediate.Run{UID: "job-1", Name: "train", Namespace: "research", Kind: "Job"}}
	if err := e.restartWorkers(ctx, ja); err != nil {
		t.Fatal(err)
	}
	if _, err := kube.CoreV1().Pods("research").Get(ctx, "j-0", metav1.GetOptions{}); err != nil {
		t.Error("deleted another Job's pod")
	}
	// Without the planned UIDs nothing is deleted.
	if err := e.restartWorkers(ctx, mlremediate.Action{ID: "z", Do: mlremediate.DoRestartWorkers, Pods: []string{"w-1"}, Run: a.Run}); err == nil {
		t.Error("restart_workers without PodRefs did not refuse")
	}
}

// [B2] A hang's restart_workers keeps its pending resume when the resume's
// approval arrives after the restart's pods are gone from the planner's
// input, and across a restart of the executor (replay).
func TestAct_RestartWorkersResumeSurvivesDelayedApprovalAndRestart(t *testing.T) {
	ctx := context.Background()
	ns := "forge-ml-remediation"
	hang := func(p *mlremediate.Policy) {
		p.Rules = []mlremediate.Rule{{On: mlremediate.TriggerHang, Do: []string{mlremediate.DoRestartWorkers, mlremediate.DoResume}, Approve: true}}
	}
	objs := []runtime.Object{gpuNode("a", false), runPod("w-0", "a")}
	e, kube, dyn := newActExecutor(t, &stubCP{}, hang, objs...)
	e.recorder.Namespace = ns
	sig := Signal{FindingID: "f1", RuleID: mlremediate.RuleRunStalled, RunUID: "js-uid", ObservedAt: e.now()}
	withSignals(e, sig)
	if err := e.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	proposed := reportsOf(e, TransitionProposed)
	restartID, resumeID := proposed[mlremediate.DoRestartWorkers].Action.ID, proposed[mlremediate.DoResume].Action.ID
	if restartID == "" || resumeID == "" {
		t.Fatalf("not both await approval: %v", e.History())
	}
	ok := func(id string) Approval {
		return Approval{ActionID: id, PolicyDigest: e.Policy.Digest(), ExpiresAt: e.now().Add(time.Hour)}
	}
	e.work = Work{Approved: []Approval{ok(restartID)}}
	if err := e.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if _, applied := reportsOf(e, TransitionApplied)[mlremediate.DoRestartWorkers]; !applied {
		t.Fatalf("the approved restart was not applied: %v", e.History())
	}
	// The planner no longer sees the hung attempt's pods.
	e.Reader = fake.NewClientBuilder().WithScheme(clientgoscheme.Scheme).WithRuntimeObjects(gpuNode("a", false)).Build()
	if _, pending := e.resumes[resumeID]; !pending {
		t.Fatalf("no pending resume after the restart was applied: %v", e.resumes)
	}

	// The executor restarts before the resume is approved: the next
	// leader rebuilds it from the record.
	next, _, _ := newActExecutor(t, &stubCP{}, hang, gpuNode("a", false))
	next.Kube, next.Dynamic, next.recorder = kube, dyn, Recorder{Kube: kube, Namespace: ns}
	next.replay(ctx)
	if _, pending := next.resumes[resumeID]; !pending {
		t.Fatalf("the restart's pending resume was lost across a restart: %v", next.resumes)
	}
	attempt1 := runPod("w-0-r1", "a")
	attempt1.Labels[mlremediate.LabelRestartAttempt] = "1"
	attempt1.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
	if _, err := kube.CoreV1().Pods("research").Create(ctx, attempt1, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	// Ready, but unapproved: it waits.
	if err := next.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if _, applied := reportsOf(next, TransitionApplied)[mlremediate.DoResume]; applied {
		t.Fatal("an unapproved resume completed")
	}
	next.work = Work{Approved: []Approval{ok(restartID), ok(resumeID)}}
	if err := next.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if _, applied := reportsOf(next, TransitionApplied)[mlremediate.DoResume]; !applied {
		t.Fatalf("the delayed approval did not complete the resume: %v", next.History())
	}
	js, _ := dyn.Resource(gvrJobSet).Namespace("research").Get(ctx, "train", metav1.GetOptions{})
	if got := js.GetAnnotations()[mlremediate.AnnotationRemediation]; got != restartID {
		t.Errorf("JobSet marked %q, want the restart %s", got, restartID)
	}
}

// A straggler-rank signal: the rank's node is cordoned (the planner cordons
// before a replace even when the rule lists no cordon_node), its pod
// deleted, the other rank's pod kept.
func TestAct_StragglerCordonsAndReplaces(t *testing.T) {
	objs := []runtime.Object{gpuNode("a", false), gpuNode("b", false), gpuNode("c", false), runPod("w-0", "a"), runPod("w-1", "b")}
	e, kube, _ := newActExecutor(t, &stubCP{}, func(p *mlremediate.Policy) {
		p.Rules = []mlremediate.Rule{{On: mlremediate.TriggerStraggler, Do: []string{mlremediate.DoReplace, mlremediate.DoResume}}}
	}, objs...)
	ctx := context.Background()
	withSignals(e, Signal{FindingID: "s1", RuleID: mlremediate.RuleStragglerRank, RunUID: "js-uid", Rank: 1, Pod: "w-1", Node: "b",
		ObservedAt: e.now(), Since: e.now().Add(-time.Minute)})
	if err := e.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	replace := reportsOf(e, TransitionApplied)[mlremediate.DoReplace]
	if replace.Action.Subject.Name != "b" || !strings.Contains(replace.Action.Reason, "straggler") {
		t.Fatalf("replace = %+v", replace.Action)
	}
	n, _ := kube.CoreV1().Nodes().Get(ctx, "b", metav1.GetOptions{})
	cordon := reportsOf(e, TransitionApplied)[mlremediate.DoCordonNode]
	if !n.Spec.Unschedulable || cordon.Action.ID == "" || n.Annotations[mlremediate.AnnotationRemediation] != cordon.Action.ID {
		t.Errorf("node b not cordoned: %v %v", n.Spec.Unschedulable, n.Annotations)
	}
	if _, err := kube.CoreV1().Pods("research").Get(ctx, "w-1", metav1.GetOptions{}); err == nil {
		t.Error("the straggler's pod was not deleted")
	}
	if _, err := kube.CoreV1().Pods("research").Get(ctx, "w-0", metav1.GetOptions{}); err != nil {
		t.Error("deleted the healthy rank's pod")
	}
}
