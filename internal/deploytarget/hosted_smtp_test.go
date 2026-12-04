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

func smtpSendingGroup() ServiceGroup {
	g := hostedGroup("v1", map[string]string{"api": digestA}, v1alpha1.Resources{})
	g.Services[0].Hosted.Workload.SMTPServers = []v1alpha1.SMTPServer{{Host: "smtp.postmarkapp.com", Port: 587}}
	return g
}

// THE SAFETY PROPERTY. A control plane that does not open SMTP egress would
// prune smtpServers and start the workload with no route to its mail server,
// the deploy green and every send failing. forge refuses before ensuring the
// environment or recording the bundle, naming the workload and the
// capability.
func TestHostedDeployRefusesSMTPEgressTheControlPlaneDoesNotOpen(t *testing.T) {
	for name, features := range map[string][]string{
		"predates it":                      nil,
		"a pin bump: every decode feature": release.BundleDocFeatures(),
		"delivers hosted email only":       {release.CapabilityManagesEmail},
	} {
		t.Run(name, func(t *testing.T) {
			cp := &autoscaleCP{fakeCP: &fakeCP{status: readyStatus(digestA)}, features: features}
			recorded := false
			p := HostedProvider{Client: cp, PollInterval: time.Millisecond,
				RecordBundle: func(context.Context, string) (string, error) { recorded = true; return "", nil }}
			err := p.Deploy(context.Background(), smtpSendingGroup())
			want := `does not open SMTP egress for a hosted workload yet (it does not advertise "opens-smtp-submission-egress")`
			if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "workload api") {
				t.Fatalf("Deploy = %v, want it to name the workload and contain %q", err, want)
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

// A control plane that advertises the capability takes the deploy as usual,
// and a workload with no SMTP server never asks.
func TestHostedDeployAcceptsSMTPEgressTheControlPlaneOpens(t *testing.T) {
	cp := &autoscaleCP{fakeCP: &fakeCP{status: readyStatus(digestA)}, features: []string{release.CapabilityOpensSMTPSubmissionEgress}}
	p := HostedProvider{Client: cp, PollInterval: time.Millisecond,
		RecordBundle: func(context.Context, string) (string, error) { return "", nil }}
	if err := p.Deploy(context.Background(), smtpSendingGroup()); err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	if got, want := cp.procs(), []string{"GetCapabilities", "EnsureEnvironment", "GetStatus"}; !slices.Equal(got, want) {
		t.Errorf("calls = %v, want %v", got, want)
	}

	plain := &autoscaleCP{fakeCP: &fakeCP{status: readyStatus(digestA)}}
	p.Client = plain
	if err := p.Deploy(context.Background(), hostedGroup("v1", map[string]string{"api": digestA}, v1alpha1.Resources{})); err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	if slices.Contains(plain.procs(), "GetCapabilities") {
		t.Error("a deploy with no SMTP server asked the control plane for its capabilities")
	}
}
