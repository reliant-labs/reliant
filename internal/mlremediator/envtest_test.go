//go:build !windows

package mlremediator

import (
	"context"
	"testing"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/reliant-labs/forge/pkg/controller/controllertest"
	"github.com/reliant-labs/forge/pkg/mlremediate"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// startEnv runs kube-apiserver and etcd with the JobSet and Kueue Workload
// CRDs, and an executor (recommend, the default policy) under a leader-
// elected manager reporting to cp. It returns the executor and a clientset.
func startEnv(t *testing.T, cp *stubCP, policy mlremediate.Policy) (*Executor, kubernetes.Interface) {
	t.Helper()
	if testing.Short() {
		t.Skip("starts kube-apiserver and etcd; runs in task test")
	}
	testkit.Slow(t, "starts kube-apiserver and etcd and a leader-elected manager")
	env := controllertest.New(t, controllertest.WithCRDs("testdata/crds"))
	cfg, err := env.Start()
	if err != nil {
		t.Fatalf("envtest start: %v", err)
	}
	t.Cleanup(func() { _ = env.Stop() })
	kube := kubernetes.NewForConfigOrDie(cfg)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if _, err := kube.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "forge-ml-remediation"}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	mgr, err := ctrl.NewManager(cfg, ctrl.Options{Scheme: clientgoscheme.Scheme, Metrics: metricsserver.Options{BindAddress: "0"},
		LeaderElection: true, LeaderElectionID: "forge-ml-remediator", LeaderElectionNamespace: "forge-ml-remediation"})
	if err != nil {
		t.Fatal(err)
	}
	base, _ := newTestExecutor(t, cp)
	e := &Executor{Policy: policy, Version: "v-test", Identity: "pod-a", Namespace: "forge-ml-remediation",
		Cache: mgr.GetCache(), Reader: mgr.GetCache(), Kube: kube, Discovery: kube.Discovery(), CP: base.CP,
		Log: logr.Discard(), Debounce: 100 * time.Millisecond, PullBackoff: 200 * time.Millisecond}
	if err := e.Init(ctx); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Add(e); err != nil {
		t.Fatal(err)
	}
	go func() { _ = mgr.Start(ctx) }()
	return e, kube
}

func createNode(t *testing.T, kube kubernetes.Interface, name string, conds ...corev1.NodeCondition) {
	t.Helper()
	ctx := context.Background()
	n, err := kube.CoreV1().Nodes().Create(ctx, &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	n.Status.Conditions = append([]corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue, LastTransitionTime: metav1.Now()}}, conds...)
	if _, err := kube.CoreV1().Nodes().UpdateStatus(ctx, n, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	testkit.Eventually(t, what, cond)
}

// The executor in recommend, against a real API server: it discovers the
// JobSet and Workload CRDs (and skips TrainJob, not installed), plans from
// its informers when a GPU condition is planted, reports the planner's
// proposals with the pulled self-check, records Events, and changes nothing
// on the cluster.
func TestEnvtest_RecommendProposesFromLiveSignals(t *testing.T) {
	cp := &stubCP{}
	e, kube := startEnv(t, cp, mlremediate.DefaultPolicy("envtest"))
	ctx := context.Background()
	createNode(t, kube, "gpu-a")
	createNode(t, kube, "gpu-b")
	if _, err := kube.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "research"}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	pod := runPod("w-0", "gpu-a")
	pod.UID = ""
	pod.Spec.Containers = []corev1.Container{{Name: "c", Image: "busybox"}}
	if _, err := kube.CoreV1().Pods("research").Create(ctx, pod, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}

	waitFor(t, "a pull with the self-check", func() bool {
		cp.mu.Lock()
		defer cp.mu.Unlock()
		return len(cp.pulls) > 0
	})
	cp.mu.Lock()
	p := cp.pulls[0]
	cp.mu.Unlock()
	if p.Executor.Mode != "recommend" || p.Executor.PolicyDigest != e.Policy.Digest() || len(p.Executor.Permissions) == 0 {
		t.Errorf("pull executor = %+v", p.Executor)
	}
	watched := map[string]bool{}
	for _, g := range e.Watched() {
		watched[g.Kind] = true
	}
	if !watched["JobSet"] || !watched["Workload"] || watched["TrainJob"] {
		t.Errorf("watched = %v, want JobSet and Workload, not TrainJob", e.Watched())
	}

	// Plant the fault.
	n, _ := kube.CoreV1().Nodes().Get(ctx, "gpu-a", metav1.GetOptions{})
	n.Status.Conditions = append(n.Status.Conditions, corev1.NodeCondition{Type: "GPUProblem", Status: corev1.ConditionTrue, Reason: "Xid79", LastTransitionTime: metav1.Now()})
	if _, err := kube.CoreV1().Nodes().UpdateStatus(ctx, n, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{mlremediate.DoCordonNode: false, mlremediate.DoReplace: false, mlremediate.DoResume: false}
	waitFor(t, "proposed cordon, replace and resume", func() bool {
		cp.mu.Lock()
		defer cp.mu.Unlock()
		for _, r := range cp.reports {
			if r.Transition == TransitionProposed && r.Action.Subject.Name == "gpu-a" {
				want[r.Action.Do] = true
			}
		}
		return want[mlremediate.DoCordonNode] && want[mlremediate.DoReplace] && want[mlremediate.DoResume]
	})

	// The report carries the planner's id for this situation.
	in, err := e.Input(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, a := range mlremediate.Plan(in).Actions {
		ids[a.ID] = true
	}
	cp.mu.Lock()
	for _, r := range cp.reports {
		if !ids[r.Action.ID] {
			t.Errorf("reported %s %s, not in the planner's result", r.Action.Do, r.Action.ID)
		}
	}
	cp.mu.Unlock()

	// Nothing changed on the cluster: the node is schedulable and
	// unannotated, the pod is there; only Events were written.
	n, _ = kube.CoreV1().Nodes().Get(ctx, "gpu-a", metav1.GetOptions{})
	if n.Spec.Unschedulable || n.Annotations[mlremediate.AnnotationRemediation] != "" {
		t.Errorf("recommend changed the node: unschedulable=%v annotations=%v", n.Spec.Unschedulable, n.Annotations)
	}
	if _, err := kube.CoreV1().Pods("research").Get(ctx, "w-0", metav1.GetOptions{}); err != nil {
		t.Errorf("the run's pod is gone: %v", err)
	}
	evs, _ := kube.CoreV1().Events("default").List(ctx, metav1.ListOptions{})
	found := 0
	for _, ev := range evs.Items {
		if ev.Reason == EventReason && ev.InvolvedObject.Name == "gpu-a" {
			found++
		}
	}
	if found < 3 {
		t.Errorf("ForgeRemediation events on gpu-a = %d, want 3", found)
	}
}
