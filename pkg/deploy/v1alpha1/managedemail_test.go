package v1alpha1

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

func TestManagedEmailValidateAndDefaults(t *testing.T) {
	d := ManagedEmailSpec{}.WithDefaults()
	if d.FromLocal != DefaultEmailFromLocal || d.Domain != "" {
		t.Fatalf("defaults = %+v; fromLocal MUST default to no-reply and the domain stay unset", d)
	}
	// No domain is legal: identity mail then goes out from the platform's
	// fallback domain (forge refuses an emailRef to such a sender).
	if err := (ManagedEmailSpec{}).Validate(); err != nil {
		t.Fatalf("an empty spec must validate via defaults: %v", err)
	}
	if err := (ManagedEmailSpec{Domain: "mail.acme.com", FromName: "Acme, Inc.", FromLocal: "hello", ReplyTo: "support@acme.com"}).Validate(); err != nil {
		t.Fatal(err)
	}
	mustFail(t, ManagedEmailSpec{Domain: "Mail.Acme.com"}.Validate(), "domain")
	mustFail(t, ManagedEmailSpec{Domain: "https://mail.acme.com"}.Validate(), "domain")
	mustFail(t, ManagedEmailSpec{Domain: "*.acme.com"}.Validate(), "domain")
	mustFail(t, ManagedEmailSpec{FromLocal: "Hello"}.Validate(), "fromLocal")
	mustFail(t, ManagedEmailSpec{FromName: "Acme\r\nBcc: x@evil.com"}.Validate(), "fromName")
	mustFail(t, ManagedEmailSpec{FromName: "<script>"}.Validate(), "fromName")
	mustFail(t, ManagedEmailSpec{FromName: strings.Repeat("a", MaxEmailFromNameLength+1)}.Validate(), "fromName")
	mustFail(t, ManagedEmailSpec{ReplyTo: "support"}.Validate(), "replyTo")
}

func TestValidateEmailName(t *testing.T) {
	for _, ok := range []string{"mail", "m", "a-1", strings.Repeat("a", MaxEmailNameLength)} {
		if err := ValidateEmailName(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "Mail", "-m", "m-", "m.l", "m_l", strings.Repeat("a", MaxEmailNameLength+1)} {
		mustFail(t, ValidateEmailName(bad), "email name")
	}
}

// The keys are the contract forge.email_env names variables from: the same
// eight, in the same order, as kcl/workload.k EMAIL_REF_KEYS.
func TestEmailCredentialKeysMatchEmailRefKeys(t *testing.T) {
	want := []EmailCredentialKey{"smtp_host", "smtp_port", "smtp_tls", "smtp_username", "smtp_password", "from", "from_domain", "api_url"}
	if !reflect.DeepEqual(EmailCredentialKeys, want) {
		t.Fatalf("EmailCredentialKeys = %v, want %v (kcl/workload.k EMAIL_REF_KEYS)", EmailCredentialKeys, want)
	}
}

// TestEnvVarEmailRef: emailRef is a channel of its own — validated, counted
// against "one channel per entry", and allowed on the restricted profile.
func TestEnvVarEmailRef(t *testing.T) {
	ok := EnvVar{Name: "MAIL_SMTP_PASSWORD", EmailRef: &EmailRef{Name: "mail", Key: EmailKeySMTPPassword}}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, k := range EmailCredentialKeys {
		if err := (EnvVar{Name: "X", EmailRef: &EmailRef{Name: "mail", Key: k}}).Validate(); err != nil {
			t.Errorf("key %s: %v", k, err)
		}
	}
	mustFail(t, EnvVar{Name: "X", EmailRef: &EmailRef{Name: "mail"}}.Validate(), "emailRef.key")
	mustFail(t, EnvVar{Name: "X", EmailRef: &EmailRef{Name: "mail", Key: "uri"}}.Validate(), "emailRef.key")
	mustFail(t, EnvVar{Name: "X", EmailRef: &EmailRef{Name: "Mail", Key: EmailKeyFrom}}.Validate(), "emailRef.name")
	mustFail(t, EnvVar{Name: "X", Value: "v", EmailRef: &EmailRef{Name: "mail", Key: EmailKeyFrom}}.Validate(), "more than one")

	w := WorkloadSpec{Kind: KindService, Image: "ghcr.io/acme/api:v1", Env: []EnvVar{ok}}
	if err := w.Validate(ProfileRestricted); err != nil {
		t.Fatalf("an emailRef must be admissible on the hosted (restricted) profile: %v", err)
	}
}

func fullEmail() *ManagedEmail {
	return &ManagedEmail{
		TypeMeta:   metav1.TypeMeta{APIVersion: GroupVersion.String(), Kind: "ManagedEmail"},
		ObjectMeta: metav1.ObjectMeta{Name: "mail"},
		Spec:       ManagedEmailSpec{Domain: "mail.acme.com", FromName: "Acme", FromLocal: "hello", ReplyTo: "support@acme.com"},
		Status: ManagedEmailStatus{Phase: PhaseReady, ObservedGeneration: 1, SenderID: "snd_1a2b", CredentialID: "rlem_1a2b",
			SecretName: "forge-email-mail", DomainState: "active", ReadyAt: ptr(metav1.Unix(1700000000, 0)), Message: "ready",
			Conditions: []metav1.Condition{{Type: EmailConditionReady, Status: metav1.ConditionTrue, Reason: "Ready", LastTransitionTime: metav1.Unix(1700000000, 0)}}},
	}
}

// The ManagedEmail kind round-trips, is registered, carries no hosted
// identity in spec, and deep-copies independently: the guards types_test.go
// runs for the other kinds.
func TestManagedEmailKind(t *testing.T) {
	obj := fullEmail()
	b, err := json.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	var fresh ManagedEmail
	if err := json.Unmarshal(b, &fresh); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(obj, &fresh) {
		t.Fatalf("round-trip changed the object:\nbefore %+v\nafter  %+v", obj, fresh)
	}

	s := runtime.NewScheme()
	if err := AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"ManagedEmail", "ManagedEmailList"} {
		if !s.Recognizes(GroupVersion.WithKind(k)) {
			t.Errorf("%s not registered under %s", k, GroupVersion)
		}
	}

	typ := reflect.TypeOf(ManagedEmailSpec{})
	for i := 0; i < typ.NumField(); i++ {
		if n := strings.ToLower(typ.Field(i).Name); strings.HasPrefix(n, "org") || strings.HasPrefix(n, "namespace") || strings.HasPrefix(n, "environment") {
			t.Errorf("ManagedEmailSpec.%s: hosted identity is not spec", typ.Field(i).Name)
		}
	}

	c := obj.DeepCopy()
	c.Status.Conditions[0].Reason = "changed"
	c.Status.ReadyAt.Time = c.Status.ReadyAt.Add(1)
	if obj.Status.Conditions[0].Reason != "Ready" || !obj.Status.ReadyAt.Equal(ptr(metav1.Unix(1700000000, 0))) {
		t.Fatal("mutating a deep copy reached the original")
	}
}
