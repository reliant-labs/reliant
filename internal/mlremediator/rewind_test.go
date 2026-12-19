package mlremediator

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	k8stesting "k8s.io/client-go/testing"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/reliant-labs/forge/pkg/mlremediate"
)

// fakeLedger is the training-run ledger with the fence a rewind writes (err
// refuses the rewind): a
// rewind raises fencedBelow, and publishes are judged against it.
type fakeLedger struct {
	mu          sync.Mutex
	cps         []LedgerCheckpoint
	rewinds     []RewindRequest
	fencedBelow int
	err         error
	// order records the calls, to prove the fence precedes the restart.
	order *[]string
	// replies is each action id's first answer: the ledger is idempotent
	// on it, so a retry is answered with the rewind first recorded.
	replies map[string]Rewound
}

func (f *fakeLedger) Checkpoints(_ context.Context, _ string) ([]LedgerCheckpoint, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cps, nil
}

func (f *fakeLedger) Rewind(_ context.Context, r RewindRequest) (Rewound, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return Rewound{}, f.err
	}
	f.rewinds = append(f.rewinds, r)
	if f.order != nil {
		*f.order = append(*f.order, "ledger.rewind")
	}
	if got, ok := f.replies[r.ActionID]; ok {
		return got, nil
	}
	f.fencedBelow = r.FromAttempt + 1
	var cp LedgerCheckpoint
	for _, c := range f.cps {
		if c.CheckpointID == r.CheckpointID {
			cp = c
		}
	}
	got := Rewound{Attempt: r.FromAttempt + 1, RewoundToStep: cp.Step, Checkpoint: cp, FencedBelow: r.FromAttempt + 1}
	if f.replies == nil {
		f.replies = map[string]Rewound{}
	}
	f.replies[r.ActionID] = got
	return got, nil
}

// publish is a checkpoint write of an attempt: refused once it is fenced.
func (f *fakeLedger) publish(attempt int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if attempt < f.fencedBelow {
		return errors.New("attempt_fenced")
	}
	return nil
}

func lossSpikeRule(approve bool) func(*mlremediate.Policy) {
	return func(p *mlremediate.Policy) {
		p.Rules = []mlremediate.Rule{{On: mlremediate.TriggerLossSpike, Do: []string{mlremediate.DoRewind}, SkipData: true, Approve: approve}}
	}
}

// newRewindExecutor is newActExecutor with a field-managed clientset (it
// serves server-side apply), the run's two pods of restart attempt 0, a
// loss-spike signal at step 250 and a ledger holding steps 100, 200, 300.
func newRewindExecutor(t *testing.T, approve bool) (*Executor, *kubefake.Clientset, *fakeLedger, *[]string) {
	t.Helper()
	objs := []runtime.Object{gpuNode("a", false), gpuNode("b", false), runPod("w-0", "a"), runPod("w-1", "b")}
	e, _, _ := newActExecutor(t, &stubCP{}, lossSpikeRule(approve), objs...)
	lease := &coordinationv1.Lease{ObjectMeta: metav1.ObjectMeta{Name: LeaseName, Namespace: "forge-ml-remediation"}}
	kube := kubefake.NewClientset(append(append([]runtime.Object{}, objs...), lease)...)
	order := &[]string{}
	kube.PrependReactor("delete", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
		*order = append(*order, "delete "+a.(k8stesting.DeleteAction).GetName())
		return false, nil, nil
	})
	e.Kube, e.recorder = kube, Recorder{Kube: kube}
	e.Dynamic = dynfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{gvrJobSet: "JobSetList"}, jobSet("js-uid"))
	ledger := &fakeLedger{order: order, cps: []LedgerCheckpoint{
		{CheckpointID: "1", PhaseKey: "train", Step: 100, Attempt: 1, URI: "file:///ckpt/train/attempt-1/step-100/manifest.json"},
		{CheckpointID: "2", PhaseKey: "train", Step: 200, Attempt: 1, URI: "file:///ckpt/train/attempt-1/step-200/manifest.json"},
		{CheckpointID: "3", PhaseKey: "train", Step: 300, Attempt: 1, URI: "file:///ckpt/train/attempt-1/step-300/manifest.json"},
	}}
	e.Ledger = ledger
	e.signals = []Signal{{FindingID: "f-1", RuleID: mlremediate.RuleLossSpike, RunUID: "js-uid", RunName: "train",
		RunNamespace: "research", Step: 250, ObservedAt: e.now().Add(-time.Minute)}}
	return e, kube, ledger, order
}

// A loss spike with approve = False: the ledger records and fences the
// rewind first, then the ConfigMap carries FORGE_RESUME_FROM = the fenced
// checkpoint before the spike (step 200, not 300), and the run's pods are
// deleted so JobSet restarts it. The old attempt's write is refused from
// then on. A replan repeats nothing.
func TestAct_RewindFencesThenRestartsFromTheFencedCheckpoint(t *testing.T) {
	e, kube, ledger, order := newRewindExecutor(t, false)
	ctx := context.Background()
	if err := ledger.publish(1); err != nil {
		t.Fatalf("attempt 1 is fenced before the rewind: %v", err)
	}
	if err := e.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	applied := reportsOf(e, TransitionApplied)[mlremediate.DoRewind]
	if applied.Action.ID == "" {
		t.Fatalf("rewind not applied: %+v", e.History())
	}
	if len(ledger.rewinds) != 1 {
		t.Fatalf("ledger rewinds = %+v", ledger.rewinds)
	}
	r := ledger.rewinds[0]
	if r.ActionID != applied.Action.ID || r.RunID != "js-uid" || r.FromAttempt != 1 || r.CheckpointID != "2" || r.SpikeStep != 250 || !r.SkipData {
		t.Fatalf("rewind request = %+v", r)
	}
	if strings.Join(*order, ",") != "ledger.rewind,delete w-0,delete w-1" {
		t.Fatalf("order = %v, want the ledger's fence before any restart", *order)
	}
	if err := ledger.publish(1); err == nil {
		t.Fatal("a stale write of the rewound attempt was accepted")
	}
	if err := ledger.publish(2); err != nil {
		t.Fatalf("the rewound attempt's write refused: %v", err)
	}
	cm, err := kube.CoreV1().ConfigMaps("research").Get(ctx, "forge-rewind-train", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		mlremediate.EnvResumeFrom: "/ckpt/train/attempt-1/step-200/manifest.json", mlremediate.EnvResumeAttempt: "2",
		mlremediate.EnvSkipData: "200:250", mlremediate.EnvRewindAction: applied.Action.ID,
	}
	for k, v := range want {
		if cm.Data[k] != v {
			t.Errorf("ConfigMap %s = %q, want %q", k, cm.Data[k], v)
		}
	}
	if cm.Labels[mlremediate.LabelComponent] != mlremediate.ComponentRewind || len(cm.OwnerReferences) != 1 || cm.OwnerReferences[0].UID != "js-uid" {
		t.Errorf("ConfigMap meta = %+v", cm.ObjectMeta)
	}
	pods, _ := kube.CoreV1().Pods("research").List(ctx, metav1.ListOptions{})
	if len(pods.Items) != 0 {
		t.Errorf("pods left: %d", len(pods.Items))
	}
	// A replan (the reader still sees the old pods) repeats nothing.
	if err := e.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if len(ledger.rewinds) != 1 || len(*order) != 3 {
		t.Fatalf("replan repeated the rewind: %v %v", ledger.rewinds, *order)
	}
}

// A rewind whose pod deletion partly failed is retried after JobSet turned
// the partial restart into its next attempt (restart-attempt 1, the same
// pod names under new UIDs). The plan now names that attempt, but the
// ledger answers the retried action id with the rewind it recorded (attempt
// 1 rewound, attempt 2 opened): the executor deletes nothing of restart
// attempt 1, which is the attempt the rewind started, and the ConfigMap
// still resumes attempt 2 from step 200.
func TestAct_RewindRetryAfterPartialRestartSparesTheNewAttempt(t *testing.T) {
	e, kube, ledger, order := newRewindExecutor(t, false)
	ctx := context.Background()
	failOnce := true
	kube.PrependReactor("delete", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if a.(k8stesting.DeleteAction).GetName() == "w-1" && failOnce {
			failOnce = false
			return true, nil, errors.New("the API server is unavailable")
		}
		return false, nil, nil
	})
	if err := e.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if f := reportsOf(e, TransitionFailed)[mlremediate.DoRewind]; !strings.Contains(f.Reason, "unavailable") {
		t.Fatalf("failed = %+v, want the partial deletion's error", f)
	}
	if strings.Join(*order, ",") != "ledger.rewind,delete w-0" {
		t.Fatalf("order = %v", *order)
	}

	// JobSet restarts the gang as restart-attempt 1: the old w-1 goes, both
	// workers come back under their names with new UIDs.
	if err := kube.Tracker().Delete(corev1.SchemeGroupVersion.WithResource("pods"), "research", "w-1"); err != nil {
		t.Fatal(err)
	}
	objs := []runtime.Object{gpuNode("a", false), gpuNode("b", false)}
	for _, p := range []*corev1.Pod{jsPod("w-0", "a", "train", "js-uid", 1), jsPod("w-1", "b", "train", "js-uid", 1)} {
		p.UID = typesUID("pod-" + p.Name + "-attempt-1")
		if _, err := kube.CoreV1().Pods("research").Create(ctx, p, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		objs = append(objs, p)
	}
	e.Reader = fake.NewClientBuilder().WithScheme(clientgoscheme.Scheme).WithRuntimeObjects(objs...).Build()

	if err := e.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	applied := reportsOf(e, TransitionApplied)[mlremediate.DoRewind]
	if applied.Action.ID == "" {
		t.Fatalf("the retried rewind was not applied: %+v", e.History())
	}
	if len(ledger.rewinds) != 2 || ledger.rewinds[1].ActionID != ledger.rewinds[0].ActionID || ledger.rewinds[1].FromAttempt != 2 {
		t.Fatalf("ledger rewinds = %+v, want the same action id replanned against attempt 2", ledger.rewinds)
	}
	if strings.Join(*order, ",") != "ledger.rewind,delete w-0,ledger.rewind" {
		t.Fatalf("order = %v, want no pod of the newer attempt deleted", *order)
	}
	pods, _ := kube.CoreV1().Pods("research").List(ctx, metav1.ListOptions{})
	if len(pods.Items) != 2 {
		t.Fatalf("pods = %d, want both workers of restart attempt 1", len(pods.Items))
	}
	for _, p := range pods.Items {
		if p.Labels[mlremediate.LabelRestartAttempt] != "1" {
			t.Errorf("pod %s at restart attempt %s", p.Name, p.Labels[mlremediate.LabelRestartAttempt])
		}
	}
	cm, err := kube.CoreV1().ConfigMaps("research").Get(ctx, "forge-rewind-train", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if cm.Data[mlremediate.EnvResumeAttempt] != "2" || cm.Data[mlremediate.EnvResumeFrom] != "/ckpt/train/attempt-1/step-200/manifest.json" {
		t.Fatalf("ConfigMap = %v, want attempt 2 resuming from step 200 as the ledger recorded", cm.Data)
	}
}

// The same retry, called with the action as replanned (run at restart
// attempt 1, FromAttempt 2) while a pod of the original attempt is left:
// that pod is deleted, the newer attempt's never.
func TestAct_RewindRetryDoesNotDeleteNewerAttempt(t *testing.T) {
	e, kube, ledger, _ := newRewindExecutor(t, false)
	ctx := context.Background()
	kube.PrependReactor("delete", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if a.(k8stesting.DeleteAction).GetName() == "w-1" {
			return true, nil, errors.New("temporary deletion failure")
		}
		return false, nil, nil
	})
	if err := e.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	a := reportsOf(e, TransitionFailed)[mlremediate.DoRewind].Action
	if a.ID == "" || len(ledger.rewinds) != 1 {
		t.Fatalf("expected a partially applied rewind: %+v", e.History())
	}
	if _, err := kube.CoreV1().Pods("research").Get(ctx, "w-0", metav1.GetOptions{}); err == nil {
		t.Fatal("first pod was not deleted")
	}
	// JobSet has advanced while the executor has not recorded Applied.
	pod := runPod("new-worker", "a")
	pod.Labels[mlremediate.LabelRestartAttempt] = "1"
	if _, err := kube.CoreV1().Pods("research").Create(ctx, pod, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	run := *a.Run
	run.Attempt = 1
	a.Run = &run
	rw := *a.Rewind
	rw.FromAttempt = 2
	a.Rewind = &rw
	// Allow the remaining old pod to be deleted on retry.
	kube.PrependReactor("delete", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, kube.Tracker().Delete(schema.GroupVersionResource{Version: "v1", Resource: "pods"}, "research", a.(k8stesting.DeleteAction).GetName())
	})
	if err := e.rewind(ctx, a); err != nil {
		t.Fatal(err)
	}
	pods, err := kube.CoreV1().Pods("research").List(ctx, metav1.ListOptions{})
	if err != nil || len(pods.Items) != 1 || pods.Items[0].Name != "new-worker" {
		t.Fatalf("retry must delete only the original attempt: %+v, %v", pods, err)
	}
	cm, err := kube.CoreV1().ConfigMaps("research").Get(ctx, "forge-rewind-train", metav1.GetOptions{})
	if err != nil || cm.Data[mlremediate.EnvResumeAttempt] != "2" || len(ledger.rewinds) != 2 {
		t.Fatalf("retry changed the original rewind: %+v, %v", cm, err)
	}
}

// A rewind defaults to approve = True (KCL): it waits for a person and
// changes nothing; a ledger refusal fails it before any restart.
func TestAct_RewindWaitsForApprovalAndFailsClosed(t *testing.T) {
	e, kube, ledger, order := newRewindExecutor(t, true)
	ctx := context.Background()
	if err := e.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if p := reportsOf(e, TransitionProposed)[mlremediate.DoRewind]; p.Reason != ReasonAwaitApproval {
		t.Fatalf("proposed = %+v", p)
	}
	if len(ledger.rewinds) != 0 || len(*order) != 0 {
		t.Fatalf("acted before approval: %v %v", ledger.rewinds, *order)
	}

	e2, kube2, ledger2, order2 := newRewindExecutor(t, false)
	ledger2.err = &ConnectError{Procedure: procRewind, Status: 400, Code: "failed_precondition", Message: "attempt_superseded"}
	if err := e2.PlanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if f := reportsOf(e2, TransitionFailed)[mlremediate.DoRewind]; !strings.Contains(f.Reason, "attempt_superseded") {
		t.Fatalf("failed = %+v", f)
	}
	if len(*order2) != 0 {
		t.Fatalf("restarted without the ledger's fence: %v", *order2)
	}
	if _, err := kube2.CoreV1().ConfigMaps("research").Get(ctx, "forge-rewind-train", metav1.GetOptions{}); err == nil {
		t.Fatal("wrote the ConfigMap without the ledger's fence")
	}
	_ = kube
}

// The client speaks proto3 JSON: int64 as strings, ids from the client.
func TestClientRewindRPCs(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch {
		case strings.HasSuffix(r.URL.Path, procExchange):
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "rlat_x", "expiresAt": time.Now().Add(time.Hour)})
		case strings.HasSuffix(r.URL.Path, procCheckpoints):
			_, _ = w.Write([]byte(`{"checkpoints":[{"checkpointId":"7","phaseKey":"train","step":"200","attempt":1,"uri":"file:///c/m.json"}]}`))
		case strings.HasSuffix(r.URL.Path, procRewind):
			_ = json.Unmarshal(body, &got)
			_, _ = w.Write([]byte(`{"attempt":3,"rewoundToStep":"200","skipDataFromStep":"200","skipDataToStep":"250","checkpoint":{"checkpointId":"7","step":"200"},"fencedBelow":3}`))
		}
	}))
	defer srv.Close()
	tok := filepath.Join(t.TempDir(), "token")
	_ = os.WriteFile(tok, []byte("jwt"), 0o600)
	c := &Client{BaseURL: srv.URL, OrgID: "org", ClusterID: "c1", TokenPath: tok}
	cps, err := c.Checkpoints(context.Background(), "js-uid")
	if err != nil || len(cps) != 1 || cps[0].Step != 200 || cps[0].Checkpoint().ID != "7" {
		t.Fatalf("checkpoints = %+v, %v", cps, err)
	}
	rw, err := c.Rewind(context.Background(), RewindRequest{ActionID: "a", RunID: "js-uid", PhaseKey: "train", FromAttempt: 2, CheckpointID: "7", SpikeStep: 250, SkipData: true})
	if err != nil || rw.Attempt != 3 || *rw.SkipDataToStep != 250 || rw.FencedBelow != 3 {
		t.Fatalf("rewound = %+v, %v", rw, err)
	}
	if got["orgId"] != "org" || got["clusterId"] != "c1" || got["spikeStep"] != "250" || got["fromAttempt"] != float64(2) {
		t.Fatalf("request = %v", got)
	}
}
