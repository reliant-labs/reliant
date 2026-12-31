package v1alpha1

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ManagedEmailSpec is a mail sender the hosted platform delivers for one
// environment: a forge.Email bound to forge.OnHosted.
//
// The control plane's managedemail operator owns everything behind it — the
// sender, a submission credential scoped to that sender alone, and the Secret
// EmailCredentialSecretName(name) in the environment's namespace that an
// emailRef env var reads. Whether the domain may be sent from is the
// platform's verdict (the org's verified sending domains), RECORDED in status,
// never declared: a domain is proven by DNS, not by saying so.
//
// SCALARS ONLY. There is no provider choice, no IP pool, no tracking switch
// and no template: a field the platform would have to REJECT is a field it
// does not declare.
type ManagedEmailSpec struct {
	// Domain is the From domain, one of the org's sending domains. Empty is
	// allowed only for identity mail, which then goes out from the
	// platform's fallback domain; app mail needs a domain, so forge refuses
	// an emailRef to a ManagedEmail without one.
	// +optional
	// +kubebuilder:validation:MaxLength=253
	Domain string `json:"domain,omitempty"`

	// FromName is the default From display name. Empty = no display name.
	// +optional
	// +kubebuilder:validation:MaxLength=64
	FromName string `json:"fromName,omitempty"`

	// FromLocal is the default From local part: the From address is
	// <fromLocal>@<domain>. Default no-reply.
	// +optional
	// +kubebuilder:default=no-reply
	// +kubebuilder:validation:Pattern=`^[a-z0-9][a-z0-9._-]{0,63}$`
	FromLocal string `json:"fromLocal,omitempty"`

	// ReplyTo is where replies go by default. Empty = the From address.
	// +optional
	// +kubebuilder:validation:MaxLength=254
	ReplyTo string `json:"replyTo,omitempty"`
}

// DefaultEmailFromLocal is ManagedEmailSpec.FromLocal when unset, the same
// default as kcl/schema.k Email.from_local.
const DefaultEmailFromLocal = "no-reply"

var (
	// emailDomainRE is kcl/schema.k Email.domain's rule (_IDN_DNS_RE): a DNS
	// name in lower case, no wildcard or trailing dot.
	emailDomainRE = regexp.MustCompile(`^([a-z0-9]([-a-z0-9]*[a-z0-9])?\.)+[a-z]{2,}$`)
	// emailFromLocalRE is Email.from_local's rule.
	emailFromLocalRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	// emailAddressRE is Email.reply_to's rule (_IDN_EMAIL_RE).
	emailAddressRE = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)
)

// MaxEmailFromNameLength is the longest ManagedEmailSpec.FromName.
const MaxEmailFromNameLength = 64

// WithDefaults fills every unset field.
func (s ManagedEmailSpec) WithDefaults() ManagedEmailSpec {
	if s.FromLocal == "" {
		s.FromLocal = DefaultEmailFromLocal
	}
	return s
}

// Validate checks a ManagedEmail spec: the rules kcl/schema.k Email states,
// so a spec that reached the control plane by another path is held to them.
func (s ManagedEmailSpec) Validate() error {
	var errs []error
	d := s.WithDefaults()
	if d.Domain != "" && (len(d.Domain) > 253 || !emailDomainRE.MatchString(d.Domain)) {
		errs = append(errs, fmt.Errorf("domain %q must be a DNS name in lower case, like mail.acme.com (no scheme, wildcard or trailing dot)", s.Domain))
	}
	if !emailFromLocalRE.MatchString(d.FromLocal) {
		errs = append(errs, fmt.Errorf("fromLocal %q must match %s (the local part of the From address)", s.FromLocal, emailFromLocalRE))
	}
	if len(d.FromName) > MaxEmailFromNameLength || strings.ContainsAny(d.FromName, "\r\n<>\"\\") {
		errs = append(errs, fmt.Errorf("fromName must be at most %d characters with no CR, LF, '<', '>', '\"' or '\\' (it is the display name of a mail header)", MaxEmailFromNameLength))
	}
	if d.ReplyTo != "" && (len(d.ReplyTo) > 254 || !emailAddressRE.MatchString(d.ReplyTo)) {
		errs = append(errs, fmt.Errorf("replyTo %q must be an email address", s.ReplyTo))
	}
	return errors.Join(errs...)
}

// MaxEmailNameLength is the longest ManagedEmail metadata.name, the
// kcl/schema.k Email.name ceiling. The credential Secret is
// "forge-email-<name>", well inside a Secret name's 253.
const MaxEmailNameLength = 40

// emailNameRE is a ManagedEmail's name: an RFC-1123 label (kcl/schema.k
// Email.name).
var emailNameRE = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

// ValidateEmailName checks a ManagedEmail's metadata.name: an RFC-1123 label
// of at most MaxEmailNameLength characters.
func ValidateEmailName(name string) error {
	if name == "" || len(name) > MaxEmailNameLength || !emailNameRE.MatchString(name) {
		return fmt.Errorf("email name %q must be an RFC-1123 label of at most %d characters (lowercase letters, digits and hyphens, starting and ending with a letter or digit)", name, MaxEmailNameLength)
	}
	return nil
}

// EmailCredentialKey selects one connection fact of a ManagedEmail: exactly
// the keys of the Secret EmailCredentialSecretName names, and of
// kcl/workload.k EMAIL_REF_KEYS. A key is only ever added: the variable names
// forge.email_env makes from them are what an app reads in every env.
//
// +kubebuilder:validation:Enum=smtp_host;smtp_port;smtp_tls;smtp_username;smtp_password;from;from_domain;api_url
type EmailCredentialKey string

const (
	// EmailKeySMTPHost is the SMTP submission host.
	EmailKeySMTPHost EmailCredentialKey = "smtp_host"
	// EmailKeySMTPPort is the submission port (587 or 465).
	EmailKeySMTPPort EmailCredentialKey = "smtp_port"
	// EmailKeySMTPTLS is how the connection is secured: starttls, implicit
	// or none.
	EmailKeySMTPTLS EmailCredentialKey = "smtp_tls"
	// EmailKeySMTPUsername is the submission username.
	EmailKeySMTPUsername EmailCredentialKey = "smtp_username"
	// EmailKeySMTPPassword is the submission password: the secret half of
	// the sender's credential.
	EmailKeySMTPPassword EmailCredentialKey = "smtp_password"
	// EmailKeyFrom is the default From, `Name <local@domain>`.
	EmailKeyFrom EmailCredentialKey = "from"
	// EmailKeyFromDomain is the From domain.
	EmailKeyFromDomain EmailCredentialKey = "from_domain"
	// EmailKeyAPIURL is the base URL of the platform's HTTP send API.
	EmailKeyAPIURL EmailCredentialKey = "api_url"
)

// EmailCredentialKeys is every EmailCredentialKey, in the order
// forge.email_env emits them. The Secret the platform writes carries all of
// them.
var EmailCredentialKeys = []EmailCredentialKey{
	EmailKeySMTPHost, EmailKeySMTPPort, EmailKeySMTPTLS, EmailKeySMTPUsername,
	EmailKeySMTPPassword, EmailKeyFrom, EmailKeyFromDomain, EmailKeyAPIURL,
}

// Valid reports whether k is one of EmailCredentialKeys.
func (k EmailCredentialKey) Valid() bool {
	for _, v := range EmailCredentialKeys {
		if k == v {
			return true
		}
	}
	return false
}

// EmailRef names a ManagedEmail, in the workload's own namespace, and one
// connection fact of it to project. Like BucketRef it NAMES A SENDER, NEVER A
// SECRET, so what it can resolve to is closed by construction.
type EmailRef struct {
	// Name is the ManagedEmail's name.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=40
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	Name string `json:"name"`
	// Key is the connection fact. Required: no one fact of a sender is the
	// obvious default.
	Key EmailCredentialKey `json:"key"`
}

// Validate checks an email reference.
func (r EmailRef) Validate() error {
	var errs []error
	if err := ValidateEmailName(r.Name); err != nil {
		errs = append(errs, fmt.Errorf("emailRef.name: %w", err))
	}
	if !r.Key.Valid() {
		errs = append(errs, fmt.Errorf("emailRef.key %q must be one of smtp_host, smtp_port, smtp_tls, smtp_username, smtp_password, from, from_domain, api_url", r.Key))
	}
	return errors.Join(errs...)
}

// The condition types a ManagedEmail's status carries.
const (
	// EmailConditionReady is True once the sender, its credential and the
	// Secret have all existed together.
	EmailConditionReady = "Ready"
	// EmailConditionDomainNotVerified is True while the declared domain is
	// not an active sending domain of the org: app mail is refused, and
	// identity mail goes out from the platform's fallback domain.
	EmailConditionDomainNotVerified = "DomainNotVerified"
	// EmailConditionPaused is True while sending is paused for the env (by
	// its owner, or by the platform's abuse controls).
	EmailConditionPaused = "Paused"
	// EmailConditionCaptureOnly is True while the platform captures, rather
	// than delivers, what the sender sends (an unclaimed org).
	EmailConditionCaptureOnly = "CaptureOnly"
)

// ManagedEmailStatus is the observed state of a ManagedEmail.
type ManagedEmailStatus struct {
	// +optional
	Phase Phase `json:"phase,omitempty"`
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// SenderID is the platform's id of the sender: the submission username.
	// +optional
	SenderID string `json:"senderID,omitempty"`

	// CredentialID is the id of the key the Secret currently carries (its
	// prefix; not secret). A rotation mints a second key, moves the Secret
	// to it, and only then retires this one.
	// +optional
	CredentialID string `json:"credentialID,omitempty"`

	// SecretName is the credential Secret, in the resource's namespace.
	// +optional
	SecretName string `json:"secretName,omitempty"`

	// DomainState is the sending domain's state for the org (pending,
	// verifying, active, degraded), as last observed.
	// +optional
	DomainState string `json:"domainState,omitempty"`

	// ReadyAt is nil until the sender, its credential and the Secret have all
	// existed together at least once.
	// +optional
	ReadyAt *metav1.Time `json:"readyAt,omitempty"`

	// +optional
	Message string `json:"message,omitempty"`

	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// ManagedEmail is a mail sender the hosted platform delivers.
//
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=mem,categories=forge
// +kubebuilder:printcolumn:name="Domain",type=string,JSONPath=`.spec.domain`
// +kubebuilder:printcolumn:name="Domain State",type=string,JSONPath=`.status.domainState`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
type ManagedEmail struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ManagedEmailSpec   `json:"spec,omitempty"`
	Status ManagedEmailStatus `json:"status,omitempty"`
}

// ManagedEmailList contains a list of ManagedEmail.
//
// +kubebuilder:object:root=true
type ManagedEmailList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ManagedEmail `json:"items"`
}
