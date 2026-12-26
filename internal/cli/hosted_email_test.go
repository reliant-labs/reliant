package cli

import (
	"testing"

	"github.com/reliant-labs/forge/internal/deploytarget"
	deployv1alpha1 "github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
)

// output.emails (kcl/render.k _render_email, pinned by the email-hosted
// render-contract golden) decodes into the env's hosted senders, and the
// hosted group publishes each as an email-tier item carrying its
// ManagedEmail spec beside the workload whose emailRef reads it.
func TestHostedEmailsDecodeAndPublish(t *testing.T) {
	e, _ := loadContract(t, "email-hosted")
	if len(e.Emails) != 1 || !e.Emails[0].Hosted() {
		t.Fatalf("emails = %+v, want one hosted sender", e.Emails)
	}
	if !e.HasHosted() {
		t.Error("an env with a hosted Email is hosted")
	}
	group, err := buildHostedGroup("prod", e)
	if err != nil || group == nil {
		t.Fatalf("buildHostedGroup: %v (group %v)", err, group)
	}
	var sender *deploytarget.ResolvedService
	for i, s := range group.Services {
		if s.Name == "mail" {
			sender = &group.Services[i]
		}
	}
	if sender == nil || sender.Hosted == nil || sender.Hosted.Tier != deploytarget.HostedTierEmail || sender.Hosted.Email == nil {
		t.Fatalf("services = %+v, want an email-tier mail", group.Services)
	}
	want := deployv1alpha1.ManagedEmailSpec{Domain: "mail.acme.com", FromName: "Acme", FromLocal: "hello", ReplyTo: "support@acme.com"}
	if got := *sender.Hosted.Email; got != want {
		t.Errorf("email spec = %+v, want %+v", got, want)
	}
	var refs int
	for _, s := range group.Services {
		if s.Hosted == nil || s.Hosted.Workload == nil {
			continue
		}
		for _, v := range s.Hosted.Workload.Env {
			if v.EmailRef != nil && v.EmailRef.Name == "mail" {
				refs++
			}
		}
	}
	if refs != len(deployv1alpha1.EmailCredentialKeys) {
		t.Errorf("the api reads %d emailRef facts, want all %d", refs, len(deployv1alpha1.EmailCredentialKeys))
	}
	if _, err := deploytarget.PreflightHosted(*group); err != nil {
		t.Errorf("a hosted env with a sender and its reader must be admissible: %v", err)
	}
}
