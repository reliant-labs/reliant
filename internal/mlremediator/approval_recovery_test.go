package mlremediator

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	k8stesting "k8s.io/client-go/testing"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/reliant-labs/forge/pkg/mlremediate"
)

func TestAct_ReplayFailureRefusesStartup(t *testing.T) {
	e, kube, dyn := newActExecutor(t, &stubCP{}, nil)
	e.recorder.Namespace = e.Namespace
	kube.PrependReactor("list", "events", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, fmt.Errorf("record unavailable")
	})
	e.CP = &Client{}
	e.Debounce = time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := e.Start(ctx); err == nil || !strings.Contains(err.Error(), "record unavailable") {
		t.Fatalf("Start = %v, want replay error", err)
	}
	for _, a := range kube.Actions() {
		if a.GetVerb() != "get" && a.GetVerb() != "list" {
			t.Errorf("startup wrote %s %s", a.GetVerb(), a.GetResource().Resource)
		}
	}
	if len(dyn.Actions()) != 0 {
		t.Fatal("startup touched JobSets")
	}
}

func TestAct_ApprovalRequiresFutureExpiry(t *testing.T) {
	for _, expiry := range []string{"missing", "equal"} {
		t.Run(expiry, func(t *testing.T) {
			e, kube, dyn := newActExecutor(t, &stubCP{}, func(p *mlremediate.Policy) {
				for i := range p.Rules {
					p.Rules[i].Approve = true
				}
			})
			ctx := context.Background()
			if err := e.PlanOnce(ctx); err != nil {
				t.Fatal(err)
			}
			at := time.Time{}
			if expiry == "equal" {
				at = e.now()
			}
			for _, r := range reportsOf(e, TransitionProposed) {
				e.work.Approved = append(e.work.Approved, Approval{ActionID: r.Action.ID, PolicyDigest: e.Policy.Digest(), ExpiresAt: at})
			}
			if err := e.PlanOnce(ctx); err != nil {
				t.Fatal(err)
			}
			if len(writes(kube)) != 0 || len(reportsOf(e, TransitionApplied)) != 0 || len(dyn.Actions()) != 0 {
				t.Fatal("acted with an approval lacking a future expiry")
			}
			if reportsOf(e, TransitionFailed)[mlremediate.DoCordonNode].Reason != ReasonStale {
				t.Fatal("missing stale denial")
			}
		})
	}
}

// Once replace deletes the old pods, the cache no longer yields a resume
// action. Its own delayed approval must still authorize recovery and marking.
func TestAct_DelayedResumeApprovalAfterPodsDisappear(t *testing.T) {
	for _, expiry := range []string{"future", "missing", "equal"} {
		t.Run(expiry, func(t *testing.T) {
			e, kube, dyn := newActExecutor(t, &stubCP{}, func(p *mlremediate.Policy) {
				for i := range p.Rules {
					p.Rules[i].Approve = true
				}
			})
			ctx := context.Background()
			if err := e.PlanOnce(ctx); err != nil {
				t.Fatal(err)
			}
			proposed := reportsOf(e, TransitionProposed)
			for _, do := range []string{mlremediate.DoCordonNode, mlremediate.DoReplace} {
				e.work.Approved = append(e.work.Approved, Approval{ActionID: proposed[do].Action.ID,
					PolicyDigest: e.Policy.Digest(), ExpiresAt: e.now().Add(time.Hour)})
			}
			if err := e.PlanOnce(ctx); err != nil {
				t.Fatal(err)
			}
			if _, ok := reportsOf(e, TransitionApplied)[mlremediate.DoReplace]; !ok {
				t.Fatal("replace was not applied")
			}
			if len(e.resumes) != 1 {
				t.Fatal("unapproved resume was not retained")
			}
			next := runPod("w-0-r1", "b")
			next.Labels[mlremediate.LabelRestartAttempt] = "1"
			next.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
			if _, err := kube.CoreV1().Pods("research").Create(ctx, next, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
			a, err := kube.CoreV1().Nodes().Get(ctx, "a", metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			e.Reader = fake.NewClientBuilder().WithScheme(clientgoscheme.Scheme).WithRuntimeObjects(a, gpuNode("b", false), next).Build()
			if err := e.PlanOnce(ctx); err != nil {
				t.Fatal(err)
			}
			if _, ok := reportsOf(e, TransitionApplied)[mlremediate.DoResume]; ok {
				t.Fatal("resume completed before approval")
			}
			at := time.Time{}
			switch expiry {
			case "future":
				at = e.now().Add(time.Hour)
			case "equal":
				at = e.now()
			}
			e.work = Work{Approved: []Approval{{ActionID: proposed[mlremediate.DoResume].Action.ID,
				PolicyDigest: e.Policy.Digest(), ExpiresAt: at}}}
			before := len(kube.Actions())
			if err := e.PlanOnce(ctx); err != nil {
				t.Fatal(err)
			}
			_, completed := reportsOf(e, TransitionApplied)[mlremediate.DoResume]
			if completed != (expiry == "future") {
				t.Fatalf("resume completed = %v with %s expiry", completed, expiry)
			}
			for _, a := range kube.Actions()[before:] {
				if a.GetVerb() == "patch" || a.GetVerb() == "delete" {
					t.Errorf("delayed approval caused %s %s", a.GetVerb(), a.GetResource().Resource)
				}
			}
			js, err := dyn.Resource(gvrJobSet).Namespace("research").Get(ctx, "train", metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			mark := js.GetAnnotations()[mlremediate.AnnotationRemediation]
			if expiry == "future" {
				if mark != proposed[mlremediate.DoReplace].Action.ID {
					t.Fatalf("completion mark = %q, want replace id", mark)
				}
			} else if mark != "" {
				t.Fatal("invalid expiry authorized a JobSet completion mark")
			}
		})
	}
}
