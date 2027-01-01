//go:build !windows

// envtest's process package does not compile for windows (see
// eso_vap_envtest_test.go); the same tag applies here.

package cluster

// The pull probe's pod against a real kube-apiserver: it must be admitted even
// where the namespace enforces the "restricted" Pod Security Standard. envtest
// runs no kubelet, so the outcome is "unknown" and the pod is deleted.

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestPullProbePodIsAdmittedAndDeleted(t *testing.T) {
	e := startOwnershipEnvtest(t)
	e.kubectl("", "label", "namespace", ownershipNS, "pod-security.kubernetes.io/enforce=restricted")
	// No controller manager in envtest: the pod's default ServiceAccount is
	// made by hand.
	e.kubectl("", "create", "serviceaccount", "default", "-n", ownershipNS)

	poll, timeout := pullProbePoll, pullProbeTimeout
	pullProbePoll, pullProbeTimeout = 100*time.Millisecond, time.Second
	t.Cleanup(func() { pullProbePoll, pullProbeTimeout = poll, timeout })

	got, err := KubectlPullProber{}.ProbePulls(context.Background(),
		PullSite{Context: e.kctx, Namespace: ownershipNS, PullSecrets: []string{"ghcr"}}, []string{"ghcr.io/acme/api:v1"})
	if err != nil {
		t.Fatal(err)
	}
	if got["ghcr.io/acme/api:v1"].State != PullUnknown {
		t.Errorf("outcome = %+v", got)
	}
	// Unscheduled, so --wait=false removes it at once.
	if left := e.kubectl("", "get", "pods", "-n", ownershipNS, "-o", "name"); strings.TrimSpace(left) != "" {
		t.Errorf("probe pods left behind: %s", left)
	}
}
