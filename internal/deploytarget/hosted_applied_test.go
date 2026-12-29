package deploytarget

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/cluster"
	"github.com/reliant-labs/forge/internal/phasehook"
	"github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
)

const (
	oldBundle = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	newBundle = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
)

// appliedCP reports the platform's applied revision per ListConvergences poll
// and serves a workload status that is bad until the new revision applies.
type appliedCP struct {
	fakeCP
	mu2 sync.Mutex
	// revisions[n] is the applied revision on the nth ListConvergences poll
	// (the last repeats).
	revisions []string
	nConv     int
	// failedReason, when set, makes every poll's newest row a FAILED apply of
	// promo-1 carrying this message (revision stays the old one).
	failedReason string
	// statusAfterApply is the GetStatus body once the new bundle is applied.
	statusAfterApply string
	// staleStatus is the previous revision's workload errors.
	staleStatus string
}

func (f *appliedCP) Call(ctx context.Context, proc string, req, out any) error {
	if strings.HasSuffix(proc, "/ListConvergences") {
		f.mu2.Lock()
		i := f.nConv
		if i >= len(f.revisions) {
			i = len(f.revisions) - 1
		}
		f.nConv++
		rev := f.revisions[i]
		f.mu2.Unlock()
		reply := `{"convergences":[]}`
		if f.failedReason != "" {
			reply = fmt.Sprintf(`{"convergences":[{"promotionId":"promo-1","revision":"%s","state":"failed","reason":"BuildFailed","message":%q}]}`, rev, f.failedReason)
		} else if rev != "" {
			reply = fmt.Sprintf(`{"convergences":[{"revision":"%s","state":"converged"}]}`, rev)
		}
		return jsonInto(reply, out)
	}
	if strings.HasSuffix(proc, "/GetStatus") {
		f.mu2.Lock()
		applied := f.nConv > 0 && f.revisions[min(f.nConv-1, len(f.revisions)-1)] == newBundle
		f.mu2.Unlock()
		body := f.staleStatus
		if applied {
			body = f.statusAfterApply
		}
		return jsonInto(body, out)
	}
	return f.fakeCP.Call(ctx, proc, req, out)
}

func jsonInto(reply string, out any) error {
	if out == nil {
		return nil
	}
	return json.Unmarshal([]byte(reply), out)
}

const imageRejectedStatus = `{"environmentVerdict":"DEPLOY_VERDICT_DIVERGED","deployments":[
 {"deployment":{"id":"dep-api","name":"api","observed":{"state":"DEPLOY_OBSERVED_STATE_DEGRADED","lastError":"ImageRejected: double-qualified ref"}},"verdict":"DEPLOY_VERDICT_DIVERGED"},
 {"deployment":{"id":"dep-orders","name":"orders","observed":{"state":"DEPLOY_OBSERVED_STATE_READY"}},"verdict":"DEPLOY_VERDICT_CONVERGED"}]}`

func deployApplied(t *testing.T, cp *appliedCP, timeout time.Duration) (string, error) {
	t.Helper()
	cp.fakeCP.status = readyStatus(digestA)
	r, w, _ := os.Pipe()
	old := os.Stdout
	os.Stdout = w
	p := HostedProvider{Client: cp, PollInterval: time.Millisecond, ApplyBudget: timeout,
		Rollout:      cluster.RolloutPolicy{Mode: cluster.RolloutWait, Timeout: timeout},
		RecordBundle: func(context.Context, string) (string, error) { return newBundle, nil }}
	err := p.Deploy(context.Background(), hostedGroup("v1", map[string]string{"api": digestA}, v1alpha1.Resources{}))
	w.Close()
	os.Stdout = old
	b, _ := io.ReadAll(r)
	return string(b), err
}

func TestHostedWaitJudgesWorkloadsOnlyAfterThePromotedBundleIsApplied(t *testing.T) {
	cp := &appliedCP{
		revisions:        []string{oldBundle, oldBundle, oldBundle, newBundle},
		staleStatus:      imageRejectedStatus,
		statusAfterApply: readyStatus(digestA)(0),
	}
	out, err := deployApplied(t, cp, 5*time.Second)
	if err != nil {
		t.Fatalf("deploy: %v\n%s", err, out)
	}
	if strings.Contains(out, "ImageRejected") {
		t.Errorf("the previous revision's errors leaked into the output:\n%s", out)
	}
	if !strings.Contains(out, "waiting for the platform to apply") {
		t.Errorf("no apply-wait line:\n%s", out)
	}
}

func TestHostedWaitTimeoutNamesTheMissingApplyNotTheOldRevisionsErrors(t *testing.T) {
	cp := &appliedCP{revisions: []string{oldBundle}, staleStatus: imageRejectedStatus}
	_, err := deployApplied(t, cp, 150*time.Millisecond)
	if err == nil {
		t.Fatal("deploy succeeded though the platform never applied the bundle")
	}
	var pending *ApplyPendingError
	if strings.Contains(err.Error(), "ImageRejected") || !errors.As(err, &pending) || !strings.Contains(err.Error(), "still applying") {
		t.Errorf("err = %v, want a still-applying outcome, not the old revision's errors", err)
	}
}

// A deploy that waited on a promotion and ran out of apply budget hands back
// a watch command pinned to THAT promotion: a newer deploy moving the env in
// the meantime must not let `env status --wait` succeed on its release.
func TestHostedWaitStillApplyingPinsTheWatchToThisPromotion(t *testing.T) {
	cp := &appliedCP{revisions: []string{oldBundle}, staleStatus: imageRejectedStatus}
	p := HostedProvider{Client: cp, PollInterval: time.Millisecond, ApplyBudget: 100 * time.Millisecond,
		Rollout:      cluster.RolloutPolicy{Mode: cluster.RolloutWait, Timeout: 100 * time.Millisecond},
		RecordBundle: func(context.Context, string) (string, error) { return newBundle, nil }}
	group := hostedGroup("v1", map[string]string{"api": digestA}, v1alpha1.Resources{})
	group.Hosted.PromotionID = "promo-1"
	var err error
	_ = captureStdout(t, func() { err = p.Deploy(context.Background(), group) })
	var pending *ApplyPendingError
	if !errors.As(err, &pending) {
		t.Fatalf("err = %v, want still applying", err)
	}
	if pending.PromotionID != "promo-1" || !strings.Contains(err.Error(), "forge env status prod --wait --promotion promo-1") {
		t.Errorf("err = %q (promotion %q), want the watch pinned to promo-1", err, pending.PromotionID)
	}
}

// The apply wait is at least ApplyBudget even when the readiness timeout is
// shorter: a platform that applies after the readiness budget, but inside the
// apply budget, is a successful deploy.
func TestHostedWaitApplyBudgetOutlastsAShortReadinessTimeout(t *testing.T) {
	// Twenty unapplied polls at 10ms land the bundle about 200ms in, well
	// past the 30ms readiness timeout.
	revisions := make([]string, 20, 21)
	for i := range revisions {
		revisions[i] = oldBundle
	}
	cp := &appliedCP{
		revisions:        append(revisions, newBundle),
		staleStatus:      imageRejectedStatus,
		statusAfterApply: readyStatus(digestA)(0),
	}
	cp.fakeCP.status = readyStatus(digestA)
	p := HostedProvider{Client: cp, PollInterval: 10 * time.Millisecond, ApplyBudget: 5 * time.Second,
		Rollout:      cluster.RolloutPolicy{Mode: cluster.RolloutWait, Timeout: 30 * time.Millisecond},
		RecordBundle: func(context.Context, string) (string, error) { return newBundle, nil }}
	var err error
	out := captureStdout(t, func() {
		err = p.Deploy(context.Background(), hostedGroup("v1", map[string]string{"api": digestA}, v1alpha1.Resources{}))
	})
	if err != nil {
		t.Fatalf("deploy: %v\n%s", err, out)
	}
}

func TestHostedWaitReportsARealErrorOnThePromotedRevision(t *testing.T) {
	cp := &appliedCP{
		revisions:        []string{oldBundle, newBundle},
		staleStatus:      imageRejectedStatus,
		statusAfterApply: strings.ReplaceAll(imageRejectedStatus, "double-qualified ref", "CrashLoopBackOff"),
	}
	_, err := deployApplied(t, cp, 150*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "CrashLoopBackOff") {
		t.Fatalf("err = %v, want the promoted revision's error reported", err)
	}
}

// A failed Flux apply leaves the convergence row's revision at the OLD one, so
// it must not read as "not applied yet": the reconciler's reason is the answer.
func TestHostedWaitReportsAFailedApplyNotJustNotAppliedYet(t *testing.T) {
	cp := &appliedCP{revisions: []string{oldBundle}, staleStatus: imageRejectedStatus,
		failedReason: "kustomize build failed: accumulating resources: no such file"}
	out, err := deployApplied(t, cp, 150*time.Millisecond)
	if err == nil {
		t.Fatal("deploy succeeded though the apply failed")
	}
	for _, want := range []string{"BuildFailed", "kustomize build failed"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want the reconciler's %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "has not applied this release yet") || strings.Contains(err.Error(), "ImageRejected") {
		t.Errorf("a failed apply was reported as not-yet-applied / old workload errors: %v", err)
	}
	if !strings.Contains(out, "apply of") || !strings.Contains(out, "failed") {
		t.Errorf("failure not surfaced while waiting:\n%s", out)
	}
}

// A failed row for a DIFFERENT promotion is not this deploy's failure.
func TestHostedWaitIgnoresAFailedRowForAnotherPromotion(t *testing.T) {
	st, err := pollBundleApplied(context.Background(), failedRowCP{}, "env-1", "promo-2", newBundle)
	if err != nil || st.failure != "" {
		t.Fatalf("state = %+v err = %v, want no failure for another promotion's row", st, err)
	}
}

type failedRowCP struct{}

func (failedRowCP) Call(_ context.Context, _ string, _, out any) error {
	return json.Unmarshal([]byte(`{"convergences":[{"promotionId":"promo-1","revision":"`+oldBundle+`","state":"failed","reason":"x"}]}`), out)
}

const managedSecretFailedStatus = `{"environmentVerdict":"DEPLOY_VERDICT_DIVERGED","deployments":[
 {"deployment":{"id":"dep-api","name":"api","observed":{"state":"DEPLOY_OBSERVED_STATE_DEGRADED","lastError":"ManagedSecretFailed: env var DATABASE_URL: tenantsecret: not found: DATABASE_URL"}},"verdict":"DEPLOY_VERDICT_DIVERGED"}]}`

// A FIRST deploy (the platform has applied no revision of the env, so there is
// no previous revision for workload status to describe) whose workload keeps
// reporting why it cannot start fails with that message once the grace runs
// out, instead of sitting out the apply budget as "still applying".
func TestHostedWaitFailsAFirstDeployWhoseWorkloadKeepsFailing(t *testing.T) {
	cp := &appliedCP{revisions: []string{""}, staleStatus: managedSecretFailedStatus}
	cp.fakeCP.status = readyStatus(digestA)
	p := HostedProvider{Client: cp, PollInterval: time.Millisecond, ApplyBudget: 10 * time.Second,
		FirstDeployFailureGrace: 30 * time.Millisecond,
		Rollout:                 cluster.RolloutPolicy{Mode: cluster.RolloutWait, Timeout: 10 * time.Second},
		RecordBundle:            func(context.Context, string) (string, error) { return newBundle, nil }}
	var err error
	start := time.Now()
	out := captureStdout(t, func() {
		err = p.Deploy(context.Background(), hostedGroup("v1", map[string]string{"api": digestA}, v1alpha1.Resources{}))
	})
	var failed *FirstDeployFailedError
	if !errors.As(err, &failed) {
		t.Fatalf("err = %v, want a FirstDeployFailedError\n%s", err, out)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("took %s: the wait sat out the apply budget instead of the grace", elapsed)
	}
	var pending *ApplyPendingError
	if errors.As(err, &pending) || strings.Contains(err.Error(), "still applying") {
		t.Errorf("err = %v, reported as still applying", err)
	}
	for _, want := range []string{"api", "ManagedSecretFailed", "DATABASE_URL", "FAILED"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want %q", err, want)
		}
	}
	if n := strings.Count(out, "workload api reports: ManagedSecretFailed"); n != 1 {
		t.Errorf("failure printed %d times, want once:\n%s", n, out)
	}
}

// A first deploy whose workload fails briefly (the platform mints identity
// secrets moments after an env's first deploy) and then applies is a success.
func TestHostedWaitToleratesATransientFirstDeployFailure(t *testing.T) {
	cp := &appliedCP{
		revisions:        []string{"", "", "", newBundle},
		staleStatus:      managedSecretFailedStatus,
		statusAfterApply: readyStatus(digestA)(0),
	}
	cp.fakeCP.status = readyStatus(digestA)
	p := HostedProvider{Client: cp, PollInterval: time.Millisecond, ApplyBudget: 10 * time.Second,
		FirstDeployFailureGrace: 5 * time.Second,
		Rollout:                 cluster.RolloutPolicy{Mode: cluster.RolloutWait, Timeout: 10 * time.Second},
		RecordBundle:            func(context.Context, string) (string, error) { return newBundle, nil }}
	var err error
	out := captureStdout(t, func() {
		err = p.Deploy(context.Background(), hostedGroup("v1", map[string]string{"api": digestA}, v1alpha1.Resources{}))
	})
	if err != nil {
		t.Fatalf("deploy: %v\n%s", err, out)
	}
}

// A REDEPLOY is never judged on workload status before the apply lands: it
// may describe the previous revision.
func TestHostedWaitDoesNotJudgeARedeployOnTheOldRevisionsFailure(t *testing.T) {
	cp := &appliedCP{revisions: []string{oldBundle}, staleStatus: managedSecretFailedStatus}
	cp.fakeCP.status = readyStatus(digestA)
	p := HostedProvider{Client: cp, PollInterval: time.Millisecond, ApplyBudget: 100 * time.Millisecond,
		FirstDeployFailureGrace: time.Millisecond,
		Rollout:                 cluster.RolloutPolicy{Mode: cluster.RolloutWait, Timeout: 100 * time.Millisecond},
		RecordBundle:            func(context.Context, string) (string, error) { return newBundle, nil }}
	var err error
	out := captureStdout(t, func() {
		err = p.Deploy(context.Background(), hostedGroup("v1", map[string]string{"api": digestA}, v1alpha1.Resources{}))
	})
	var pending *ApplyPendingError
	if !errors.As(err, &pending) {
		t.Fatalf("err = %v, want still applying", err)
	}
	if strings.Contains(out, "ManagedSecretFailed") {
		t.Errorf("the previous revision's failure leaked into the output:\n%s", out)
	}
}

// A hosted wait is two phases: the platform applying the recorded bundle,
// then the workloads becoming ready, each timed (phasehook).
func TestHostedWaitTimesApplyThenReadiness(t *testing.T) {
	cp := &appliedCP{
		revisions:        []string{oldBundle, newBundle},
		staleStatus:      imageRejectedStatus,
		statusAfterApply: readyStatus(digestA)(0),
	}
	cp.fakeCP.status = readyStatus(digestA)
	var rec phasehook.Recorder
	p := HostedProvider{Client: cp, PollInterval: time.Millisecond, ApplyBudget: 5 * time.Second,
		Rollout:      cluster.RolloutPolicy{Mode: cluster.RolloutWait, Timeout: 5 * time.Second},
		RecordBundle: func(context.Context, string) (string, error) { return newBundle, nil }}
	var err error
	_ = captureStdout(t, func() {
		err = p.Deploy(phasehook.With(context.Background(), rec.Start), hostedGroup("v1", map[string]string{"api": digestA}, v1alpha1.Resources{}))
	})
	if err != nil {
		t.Fatal(err)
	}
	spans := rec.Spans()
	if len(spans) != 3 || spans[0].Name != "publish" || spans[1].Name != "platform-apply" || spans[2].Name != "readiness" {
		t.Fatalf("spans = %+v, want publish, platform-apply then readiness", spans)
	}
	for _, s := range spans {
		if !s.Ended || s.Err != nil {
			t.Errorf("span %+v: want ended ok", s)
		}
	}
}
