package deploytarget

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
	"github.com/reliant-labs/forge/pkg/release"
)

func deployHostedJob(cp *autoscaleCP, limit *int32) (recorded bool, err error) {
	g := hostedGroup("v1", map[string]string{"api": digestA}, v1alpha1.Resources{})
	job := g.Services[0].Hosted.Workload
	job.Kind, job.BackoffLimit = v1alpha1.KindJob, limit
	job.Ports, job.Probes = nil, nil // a job has none
	p := HostedProvider{Client: cp, PollInterval: time.Millisecond,
		RecordBundle: func(context.Context, string) (string, error) { recorded = true; return "", nil }}
	err = p.Deploy(context.Background(), g)
	return recorded, err
}

// A control plane that predates backoffLimit records the release and then
// refuses to converge the whole env. forge refuses before anything is written.
func TestHostedDeployRefusesABackoffLimitTheControlPlaneDoesNotTake(t *testing.T) {
	for name, features := range map[string][]string{
		"predates it":                      nil,
		"a pin bump: every decode feature": release.BundleDocFeatures(),
	} {
		t.Run(name, func(t *testing.T) {
			cp := &autoscaleCP{fakeCP: &fakeCP{status: readyStatus(digestA)}, features: features}
			// 0 is a declaration too: exactly one attempt.
			recorded, err := deployHostedJob(cp, new(int32(0)))
			want := `job "api" declares backoffLimit, but this control plane does not take it for hosted jobs yet (it does not advertise "job-backoff-limit"); remove backoffLimit until it is upgraded`
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("Deploy = %v, want it to contain %q", err, want)
			}
			if got := cp.procs(); !slices.Equal(got, []string{"GetCapabilities"}) {
				t.Errorf("refused, but the calls were %v; want only GetCapabilities", got)
			}
			if recorded {
				t.Error("refused, but the bundle was recorded")
			}
		})
	}
}

// One that takes it gets the deploy, and a job that declares none asks nothing.
func TestHostedDeployOfAJobWithATakenOrNoBackoffLimit(t *testing.T) {
	for name, tc := range map[string]struct {
		limit    *int32
		features []string
		asks     bool
	}{
		"taken":         {new(int32(2)), []string{release.CapabilityJobBackoffLimit}, true},
		"declares none": {nil, nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			cp := &autoscaleCP{fakeCP: &fakeCP{status: readyStatus(digestA)}, features: tc.features}
			if recorded, err := deployHostedJob(cp, tc.limit); err != nil || !recorded {
				t.Fatalf("Deploy: recorded %v, %v", recorded, err)
			}
			if got := slices.Contains(cp.procs(), "GetCapabilities"); got != tc.asks {
				t.Errorf("asked the control plane = %v, want %v (calls %v)", got, tc.asks, cp.procs())
			}
		})
	}
}
