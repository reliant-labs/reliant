package release

import (
	"encoding/json"
	"strings"
	"testing"
)

// IdentityEmail.sender on a hosted forge.Email: the shape names the sender
// and its declared domain, a hosted instance alone carries one, it excludes
// smtp and delivery "none", and a control plane that predates it is sent the
// identity without one (it then sends from the platform's domain, which a
// sender whose domain is not yet verified falls back to anyway).
func TestShapeIdentity_EmailSender(t *testing.T) {
	base := func() ShapeIdentity {
		return ShapeIdentity{Name: "identity", Runtime: IdentityRuntimeHosted, Login: ShapeIdentityLogin{Mode: IdentityLoginNative},
			Email: &ShapeIdentityEmail{Delivery: IdentityMailPlatform, FromLocal: "hello",
				Sender: &ShapeIdentityEmailSender{Name: "mail", Domain: "mail.acme.com"}}}
	}
	ok := base()
	if err := ok.validate(nil); err != nil {
		t.Fatalf("a hosted sender: %v", err)
	}
	noDomain := base()
	noDomain.Email.Sender.Domain = ""
	if err := noDomain.validate(nil); err != nil {
		t.Fatalf("a hosted sender with no domain (the platform fallback): %v", err)
	}
	for name, c := range map[string]struct {
		mutate func(*ShapeIdentity)
		want   string
	}{
		"bad name":     {func(i *ShapeIdentity) { i.Email.Sender.Name = "Mail" }, "must be the name of a forge.Email"},
		"long name":    {func(i *ShapeIdentity) { i.Email.Sender.Name = strings.Repeat("m", MaxIdentityEmailSenderNameLength+1) }, "must be the name of a forge.Email"},
		"bad domain":   {func(i *ShapeIdentity) { i.Email.Sender.Domain = "https://mail.acme.com" }, "is not a lower-case DNS name"},
		"host runtime": {func(i *ShapeIdentity) { i.Runtime = IdentityRuntimeHost }, "only a hosted instance uses"},
		"with smtp": {func(i *ShapeIdentity) {
			i.SMTP = &ShapeIdentitySMTP{Host: "smtp.acme.test", Port: 587, Sender: "a@acme.test", PasswordSecret: "P"}
			i.Email.FromLocal = ""
		}, "set with smtp"},
		"delivery none": {func(i *ShapeIdentity) { i.Email.Delivery = IdentityMailNone }, "which sends nothing"},
	} {
		id := base()
		c.mutate(&id)
		if err := id.validate(nil); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: validate = %v, want %q", name, err, c.want)
		}
	}

	// The key is emitted only when set, so an identity without a sender
	// encodes as it did before the field.
	plain := base()
	plain.Email.Sender = nil
	b, _ := json.Marshal(plain.Email)
	if strings.Contains(string(b), "sender") {
		t.Errorf("an identity without a sender encodes a sender key: %s", b)
	}
	b, _ = json.Marshal(ok.Email)
	if !strings.Contains(string(b), `"sender":{"name":"mail","domain":"mail.acme.com"}`) {
		t.Errorf("sender encoding = %s", b)
	}

	s := Shape{Identity: &ok}
	old := (&BundleReader{Features: []string{BundleFeatureIdentitySignIn}}).LimitShape(s)
	if old.Identity.Email == nil || old.Identity.Email.Sender != nil || old.Identity.Email.FromLocal != "hello" {
		t.Errorf("limit for an older reader: %+v", old.Identity.Email)
	}
	if s.Identity.Email.Sender == nil {
		t.Error("LimitShape modified the declaration")
	}
	cur := (&BundleReader{Features: []string{BundleFeatureIdentitySignIn, BundleFeatureIdentityEmailSender}}).LimitShape(s)
	if cur.Identity.Email.Sender == nil || cur.Identity.Email.Sender.Name != "mail" {
		t.Errorf("a reader that names the feature lost the sender: %+v", cur.Identity.Email)
	}
}
