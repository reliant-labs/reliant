package deploytarget

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/cluster"
	"github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
	"github.com/reliant-labs/forge/pkg/release"
)

// emailGroup is hostedGroup plus a hosted mail sender "mail" that the api
// reads through emailRef.
func emailGroup() ServiceGroup {
	g := hostedGroup("v1", map[string]string{"api": digestA}, v1alpha1.Resources{})
	api := g.Services[0].Hosted.Workload
	api.Env = append(api.Env,
		v1alpha1.EnvVar{Name: "MAIL_SMTP_HOST", EmailRef: &v1alpha1.EmailRef{Name: "mail", Key: v1alpha1.EmailKeySMTPHost}},
		v1alpha1.EnvVar{Name: "MAIL_SMTP_PASSWORD", EmailRef: &v1alpha1.EmailRef{Name: "mail", Key: v1alpha1.EmailKeySMTPPassword}},
	)
	g.Services = append(g.Services, ResolvedService{Name: "mail", Hosted: &HostedWorkload{Tier: HostedTierEmail,
		Email: &v1alpha1.ManagedEmailSpec{Domain: "mail.acme.com", FromName: "Acme"}}})
	return g
}

// A hosted Email rides the bundle as a forge.dev ManagedEmail: its spec with
// the defaults filled (fromLocal no-reply), and like every record no
// namespace, no identity and no status.
func TestHostedRecordsPublishAManagedEmail(t *testing.T) {
	recs, err := HostedRecords(emailGroup())
	if err != nil {
		t.Fatal(err)
	}
	var doc string
	for _, r := range recs {
		if r.Name == "mail" {
			if r.Kind != "ManagedEmail" {
				t.Fatalf("mail record kind = %q, want ManagedEmail", r.Kind)
			}
			doc = string(r.YAML)
		}
	}
	if doc == "" {
		t.Fatalf("no ManagedEmail record among %d", len(recs))
	}
	for _, want := range []string{"apiVersion: forge.dev/v1alpha1", "kind: ManagedEmail", "domain: mail.acme.com", "fromName: Acme", "fromLocal: no-reply"} {
		if !strings.Contains(doc, want) {
			t.Errorf("ManagedEmail record lacks %q:\n%s", want, doc)
		}
	}
	for _, forbidden := range []string{"namespace:", "status:", "forge.dev/org-id"} {
		if strings.Contains(doc, forbidden) {
			t.Errorf("ManagedEmail record carries %q:\n%s", forbidden, doc)
		}
	}
}

// An emailRef naming no ManagedEmail reads a Secret nothing will ever write,
// and one naming a sender with no domain has no From for app mail: the plan
// refuses both before anything is published.
func TestHostedRefusesAnEmailRefItCannotSatisfy(t *testing.T) {
	g := emailGroup()
	g.Services = g.Services[:2] // drop the sender
	_, err := planHosted(g)
	if err == nil || !strings.Contains(err.Error(), `references a mail sender the env does not declare (emailRef "mail"`) ||
		!strings.Contains(err.Error(), "forge-email-mail") {
		t.Fatalf("planHosted = %v, want the dangling emailRef refused", err)
	}
	if _, err := PreflightHosted(g); err == nil || !strings.Contains(err.Error(), "references a mail sender the env does not declare") {
		t.Fatalf("PreflightHosted = %v, want the same refusal", err)
	}

	g = emailGroup()
	g.Services[2].Hosted.Email.Domain = ""
	if _, err := planHosted(g); err == nil || !strings.Contains(err.Error(), `reads emailRef "mail", a ManagedEmail with no domain`) {
		t.Fatalf("planHosted = %v, want app mail without a domain refused", err)
	}
	// With no reader, a sender with no domain is admissible (identity mail
	// goes out from the platform's fallback domain).
	g.Services[0].Hosted.Workload.Env = nil
	if _, err := planHosted(g); err != nil {
		t.Fatalf("planHosted = %v, want a domain-less sender no workload reads admitted", err)
	}
}

// The plan validates the sender like every other spec: an invalid one is
// refused before any RPC.
func TestHostedRefusesAnInvalidEmail(t *testing.T) {
	for name, mutate := range map[string]func(*ServiceGroup){
		"header injection": func(g *ServiceGroup) { g.Services[2].Hosted.Email.FromName = "Acme\r\nBcc: x@evil.com" },
		"domain":           func(g *ServiceGroup) { g.Services[2].Hosted.Email.Domain = "https://mail.acme.com" },
		"name too long":    func(g *ServiceGroup) { g.Services[2].Name = strings.Repeat("m", v1alpha1.MaxEmailNameLength+1) },
		"no spec":          func(g *ServiceGroup) { g.Services[2].Hosted.Email = nil },
	} {
		t.Run(name, func(t *testing.T) {
			g := emailGroup()
			mutate(&g)
			if _, err := planHosted(g); err == nil || !strings.Contains(err.Error(), "refusing to publish anything") {
				t.Fatalf("planHosted = %v, want a refusal", err)
			}
		})
	}
}

// A sender is never release-bound.
func TestHostedEmailIsNotReleaseBound(t *testing.T) {
	m := &HostedWorkload{Tier: HostedTierEmail, Artifact: "mail", Email: &v1alpha1.ManagedEmailSpec{}}
	if got := hostedArtifactOf("mail", m); got != "" {
		t.Errorf("hostedArtifactOf(email) = %q, want \"\" (never release-bound)", got)
	}
	g := ServiceGroup{Services: []ResolvedService{{Name: "mail", Hosted: m}}}
	if hostedGroupHasPinnedArtifact(g) {
		t.Error("an email-only group must need no release")
	}
}

// THE SAFETY PROPERTY. A control plane that does not deliver hosted mail
// would refuse the ManagedEmail kind, or prune emailRef and start the api
// with its mail settings empty. forge refuses before ensuring the
// environment or recording the bundle, naming the sender and the capability.
//
// MUTATIONS VERIFIED RED:
//   - dropping the checkManagedEmailsDelivered call from Deploy → the deploy
//     ensures the environment and succeeds;
//   - moving it after ensureHostedEnvironment → EnsureEnvironment appears in
//     the call log.
func TestHostedDeployRefusesEmailTheControlPlaneDoesNotDeliver(t *testing.T) {
	for name, features := range map[string][]string{
		"predates it":                      nil,
		"a pin bump: every decode feature": release.BundleDocFeatures(),
	} {
		t.Run(name, func(t *testing.T) {
			cp := &autoscaleCP{fakeCP: &fakeCP{status: readyStatus(digestA)}, features: features}
			recorded := false
			p := HostedProvider{Client: cp, PollInterval: time.Millisecond,
				RecordBundle: func(context.Context, string) (string, error) { recorded = true; return "", nil }}
			err := p.Deploy(context.Background(), emailGroup())
			if err == nil || !strings.Contains(err.Error(), `forge.Email mail is on forge.OnHosted`) || !strings.Contains(err.Error(), `"manages-email"`) {
				t.Fatalf("Deploy = %v, want the hosted Email refused naming the capability", err)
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

// A control plane that delivers hosted mail takes the deploy. It keeps no
// deployment row for a ManagedEmail, so the readiness wait observes only the
// workloads and the sender is reported not_waited, never silently absent.
func TestHostedDeployPublishesEmailAndDoesNotWaitOnIt(t *testing.T) {
	cp := &autoscaleCP{fakeCP: &fakeCP{status: readyStatus(digestA)}, features: []string{release.CapabilityManagesEmail}}
	var outcomes []cluster.RolloutObservation
	p := HostedProvider{Client: cp, PollInterval: time.Millisecond,
		RecordBundle: func(context.Context, string) (string, error) { return "", nil },
		OnRollout:    func(o cluster.RolloutObservation) { outcomes = append(outcomes, o) }}
	if err := p.Deploy(context.Background(), emailGroup()); err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	if got := cp.procs(); len(got) == 0 || got[0] != "GetCapabilities" {
		t.Errorf("calls = %v, want GetCapabilities first", got)
	}
	if len(outcomes) != 3 {
		t.Fatalf("rollout outcomes = %+v, want the api and orders ready and the sender not waited", outcomes)
	}
	for _, o := range outcomes {
		want := cluster.RolloutStateReady
		if o.Name == "mail" {
			want = cluster.RolloutStateNotWaited
			if o.Kind != "ManagedEmail" {
				t.Errorf("sender outcome %+v, want kind ManagedEmail", o)
			}
		}
		if o.State != want {
			t.Errorf("outcome %+v, want %v", o, want)
		}
	}
}

// An env with no hosted Email never asks the control plane about mail.
func TestHostedDeployWithoutEmailAsksNothing(t *testing.T) {
	cp := &fakeCP{status: readyStatus(digestA)}
	if err := checkManagedEmailsDelivered(context.Background(), cp, nil); err != nil {
		t.Fatal(err)
	}
	if len(cp.calls) != 0 {
		t.Errorf("calls = %v, want none", cp.procs())
	}
}
