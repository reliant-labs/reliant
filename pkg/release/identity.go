package release

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Managed identity: the part of an env's declaration (forge.ManagedIdentity)
// the control plane converges. Everything here is a NAME, a destination or a
// literal the author wrote; an issued client id, a broker token or a signing
// key is an OUTPUT the control plane delivers, and no shape can carry one.

// Where a managed identity runs ([ShapeIdentity.Runtime]).
const (
	// IdentityRuntimeHosted is an instance on the control plane's shared
	// identity deployment.
	IdentityRuntimeHosted = "hosted"
	// IdentityRuntimeHost is the env's own host-run IdP (forge.HostInfra,
	// engine zitadel): `forge env up`'s dev loop.
	IdentityRuntimeHost = "host"
)

// Login modes ([ShapeIdentityLogin.Mode]).
const (
	// IdentityLoginNative is the app's own sign-in form, with the server-side
	// broker. The default.
	IdentityLoginNative = "native"
	// IdentityLoginHosted is the identity provider's hosted login pages.
	// Accepted by the schema and recorded, but phase 2: nothing converges it
	// yet.
	IdentityLoginHosted = "hosted"
)

// Application kinds ([ShapeIdentityApplication.Kind]).
const (
	IdentityAppNativeBroker = "native_broker"
	IdentityAppOIDCWeb      = "oidc_web"
)

// Where a role's members are managed ([ShapeIdentityRole.MembersFrom]).
const (
	// IdentityMembersConsole: members are managed in the console and never
	// touched by a reconcile. The default.
	IdentityMembersConsole = "console"
	// IdentityMembersDeclared: members are a set converged from the
	// declaration, read-only in the console.
	IdentityMembersDeclared = "declared"
)

// Who may create an account from the sign-in screen ([ShapeIdentitySignup.Mode]).
const (
	// IdentitySignupInvite: only owners, declared members and invitations.
	// The default, and the pre-v2 behaviour.
	IdentitySignupInvite = "invite"
	// IdentitySignupOpen: anyone, once the address is verified.
	IdentitySignupOpen = "open"
	// IdentitySignupDomain: anyone whose VERIFIED address is in
	// [ShapeIdentitySignup.Domains].
	IdentitySignupDomain = "domain"
)

// First-factor sign-in methods ([ShapeIdentity.Methods]).
const (
	IdentityMethodPassword  = "password"
	IdentityMethodPasskey   = "passkey"
	IdentityMethodMagicLink = "magic_link"
)

// Social identity providers ([ShapeIdentitySocial.Type]).
const (
	IdentitySocialGoogle = "google"
	IdentitySocialGitHub = "github"
	IdentitySocialApple  = "apple"
)

// How a hosted instance's mail is delivered when no smtp is declared
// ([ShapeIdentityEmail.Delivery]).
const (
	// IdentityMailPlatform is the control plane's identity mail relay. The
	// default: a nil [ShapeIdentity.Email] means this.
	IdentityMailPlatform = "platform"
	// IdentityMailNone sends nothing: the pre-v2 behaviour.
	IdentityMailNone = "none"
)

// IdentityLoginPolicyKey is the key the control plane delivers the versioned
// LOGIN_POLICY document under: in the forge-identity-<name> Secret, and as
// RELIANT_IDENTITY_<NAME>_LOGIN_POLICY for a hosted consumer. It is the
// `login_policy` output, which forge projects (always optional) into a native
// broker's config field idp_login_policy, and only for a declaration that
// [ShapeIdentity.DeclaresLoginPolicy].
const IdentityLoginPolicyKey = "LOGIN_POLICY"

// The names a managed identity reserves. A consumer reads its outputs from a
// Secret or a managed secret whose name starts with one of these, and the
// control plane is the only writer, so neither prefix is an env's own secret,
// except IdentityInputSecretPrefix inside the managed one: the hosted
// identity's inputs, which the author sets and the control plane only reads.
const (
	// IdentityDomain is the registrable domain every managed instance's
	// issuer lives under: https://<slug>.reliantidentity.com.
	IdentityDomain = "reliantidentity.com"
	// IdentitySecretPrefix starts the name of every Kubernetes Secret the
	// control plane delivers an identity's outputs in:
	// forge-identity-<name> (+ -jwks for the signing-key snapshot).
	IdentitySecretPrefix = "forge-identity-"
	// IdentityManagedSecretPrefix starts the name of every managed secret a
	// HOSTED consumer reads an identity output from.
	IdentityManagedSecretPrefix = "RELIANT_IDENTITY_"
	// IdentityInputSecretPrefix is where a HOSTED identity's inputs live:
	// the managed secrets the env's author sets and only the control plane's
	// identity reconciler reads ([ShapeIdentity.InputSecrets]: a social
	// provider's client secret and secret client id, the smtp password). On
	// Reliant Cloud the reconciler may read only names under
	// [IdentityManagedSecretPrefix], and it writes each identity's outputs under
	// RELIANT_IDENTITY_<token>_, so INPUT_ is the part of that space no
	// output of a well-named identity reaches. A name elsewhere under
	// RELIANT_IDENTITY_ is read too and still accepted, with a warning
	// ([IdentityInputWarnings]); any other name is unreadable there, so KCL
	// refuses it at render. Another control plane's secret policy is its
	// operator's, so there it is a warning. Host-run identities read the env's
	// own store and accept any name.
	IdentityInputSecretPrefix = "RELIANT_IDENTITY_INPUT_"
	// DefaultIdentityName is ManagedIdentity.name when a declaration names
	// none: the instance every env had before an env could declare several,
	// whose slug and Secrets never carry a name ([IdentitySlugFor]).
	DefaultIdentityName = "identity"
)

// IdentityOutputs is the closed set of outputs a consumer's config can be
// filled from, and the keys of [ShapeIdentityConsumer.Fields].
var IdentityOutputs = []string{
	"audience", "broker_token", "client_id", "idp_base", "issuer",
	"jwks", "login_policy", "login_uri", "redirect_uri", "roles_claim", "scopes",
}

// IdentityOmittableOutputs are the outputs a consumer may decline to have
// projected ([ShapeIdentityConsumer.Omit]). The rest define the identity.
var IdentityOmittableOutputs = []string{"jwks", "login_policy", "login_uri", "roles_claim", "scopes"}

var (
	identityNameRE      = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
	identityRoleRE      = regexp.MustCompile(`^[a-z][a-z0-9_.:-]{0,63}$`)
	identityFieldRE     = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	identityEmailRE     = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)
	identityDomainRE    = regexp.MustCompile(`^([a-z0-9]([-a-z0-9]*[a-z0-9])?\.)+[a-z]{2,}$`)
	identityFromLocalRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	managedSecretRE     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	slugLabelRunRE      = regexp.MustCompile(`[^a-z0-9]+`)
)

// ShapeIdentity is the env's managed identity as DECLARED (forge.ManagedIdentity):
// what the control plane's identity reconciler converges an instance to. It
// records names only — a SMTP password, a seed user's password and a machine
// user's key are secret NAMES, and every issued value is delivered, never
// recorded.
//
// Shape.Identity is nil when the env declares no identity, so every shape
// recorded before the field encodes and hashes exactly as it did.
type ShapeIdentity struct {
	// Name names the outputs (forge-identity-<name>) and the declaration.
	Name string `json:"name"`
	// Runtime is where the instance runs: [IdentityRuntimeHosted] or
	// [IdentityRuntimeHost].
	Runtime string `json:"runtime"`
	// ShareWith is the env of the SAME project that owns the instance this
	// env's applications live in. Empty when this env owns its instance.
	ShareWith string `json:"share_with,omitempty"`
	// ProjectName is the identity project's name. Empty means the env's
	// project; an adopted instance keeps its legacy name here.
	ProjectName string             `json:"project_name,omitempty"`
	Login       ShapeIdentityLogin `json:"login"`
	// Public is the declaration's own claim that the instance needs a public
	// route (hosted login, an explicit public = True). The control plane also
	// raises it for a consumer outside the platform network, which only it
	// can see.
	Public bool `json:"public,omitempty"`
	// Domain is a custom issuer domain (login.acme.com), instead of the
	// assigned <slug>.reliantidentity.com.
	Domain       string                     `json:"domain,omitempty"`
	Roles        []ShapeIdentityRole        `json:"roles,omitempty"`
	Applications []ShapeIdentityApplication `json:"applications,omitempty"`
	Consumers    []ShapeIdentityConsumer    `json:"consumers,omitempty"`
	MachineUsers []ShapeIdentityMachineUser `json:"machine_users,omitempty"`
	SMTP         *ShapeIdentitySMTP         `json:"smtp,omitempty"`
	SeedUsers    []ShapeIdentitySeedUser    `json:"seed_users,omitempty"`
	// Deliveries are the Secrets the control plane writes this identity's
	// outputs into on a connected cluster. Each is ALSO an entry of
	// Shape.ControlPlaneSecrets, which is how the existing delivery path sees
	// it; this list says which of those entries are the identity's.
	Deliveries []ShapeIdentityDelivery `json:"deliveries,omitempty"`
	// ManagedSecrets are the reserved managed-secret names the control plane
	// writes the outputs under for HOSTED consumers. They are not the env's
	// secrets: nobody sets them.
	ManagedSecrets []string `json:"managed_secrets,omitempty"`

	// ClientApps are the mobile apps (forge.ClientApp) whose sign-in this
	// identity's broker hands sessions to, with the redirects forge resolved
	// for each. Only a HOSTED identity carries them. Nothing is registered at
	// the identity provider for one: the allowlist is the broker's own
	// (handoff_redirects, which forge delivers as workload env), so this list
	// is what the control plane RECORDS and REPORTS through GetIdentityStatus.
	// Sorted by name. A [BundleFeatureIdentityClientApps] part, honoured only
	// by a control plane that advertises [CapabilityConvergesIdentityClientApps]
	// ([BundleReader.CheckIdentityClientApps]).
	ClientApps []ShapeIdentityClientApp `json:"client_apps,omitempty"`

	// The v2 sign-in fields below are all omitempty and nil or empty by
	// default, so every shape recorded before them encodes and hashes exactly
	// as it did.

	// Owners are seeded on every pass (created email-verified, granted
	// OwnerRole, invited while credential-less). ADDITIVE AND STICKY: an
	// address removed here is never revoked. Lower-cased.
	Owners []string `json:"owners,omitempty"`
	// OwnerRole is set only when Owners is non-empty.
	OwnerRole string `json:"owner_role,omitempty"`
	// Signup is who may create an account. Nil = [IdentitySignupInvite].
	Signup *ShapeIdentitySignup `json:"signup,omitempty"`
	// Methods are the first-factor methods offered ([IdentityMethodPassword],
	// ...). When the declaration does not [ShapeIdentity.DeclaresLoginPolicy]
	// it is nil, meaning [password] and "leave the login policy alone". When
	// it does, the render always lists them, so nil there means none (social
	// sign-in only). Read it through [ShapeIdentity.SignInMethods].
	Methods []string `json:"methods,omitempty"`
	// PasskeyRPID is the WebAuthn relying-party id. Empty = the host of the
	// app's sign-in origin.
	PasskeyRPID string                `json:"passkey_rp_id,omitempty"`
	Social      []ShapeIdentitySocial `json:"social,omitempty"`
	// Email is how the instance's mail is addressed. Nil = {delivery:
	// platform}.
	Email *ShapeIdentityEmail `json:"email,omitempty"`
	// DevMail is the mailpit HostInfra a host-run instance's mail goes to.
	// Host runtime only.
	DevMail string `json:"dev_mail,omitempty"`

	// CodeLifetime is how long a password-set code stays redeemable (a reset
	// link's, and the one invite/reset --return-code hands back), as a Go
	// duration ("24h0m0s"). Empty is the provider's default,
	// [DefaultIdentityCodeLifetime]. Read it through
	// [ShapeIdentity.PasswordCodeLifetime].
	CodeLifetime string `json:"code_lifetime,omitempty"`

	// UserIDFormat is the id an account created on the instance gets:
	// empty lets the provider choose, [IdentityUserIDFormatUUID] gives every
	// account the login broker, an invitation or an owner seed creates a
	// random UUIDv4. Carried to the broker in the login policy, so it is
	// declared only beside a sign-in declaration
	// ([ShapeIdentity.DeclaresLoginPolicy]). A
	// [BundleFeatureIdentityUserIDFormat] part, honoured only by a control
	// plane that advertises [CapabilityConvergesIdentityUserIDFormat]
	// ([BundleReader.CheckIdentityUserIDFormat]).
	UserIDFormat string `json:"user_id_format,omitempty"`
}

// IdentityUserIDFormatUUID is ShapeIdentity.UserIDFormat for accounts created
// with a random UUIDv4 id.
const IdentityUserIDFormatUUID = "uuid"

const (
	// DefaultIdentityCodeLifetime is the lifetime of a password-set code on
	// an instance that declares none: Zitadel's default.
	DefaultIdentityCodeLifetime = time.Hour
	// MinIdentityCodeLifetime and MaxIdentityCodeLifetime bound a declared
	// one: the code works like a password.
	MinIdentityCodeLifetime = 5 * time.Minute
	// MaxIdentityCodeLifetime is the longest lifetime a declaration may give a
	// password-set code.
	MaxIdentityCodeLifetime = 7 * 24 * time.Hour
)

// PasswordCodeLifetime is the declared password-set code lifetime, else
// [DefaultIdentityCodeLifetime].
func (i ShapeIdentity) PasswordCodeLifetime() time.Duration {
	if d, err := time.ParseDuration(i.CodeLifetime); err == nil && d > 0 {
		return d
	}
	return DefaultIdentityCodeLifetime
}

// ShapeIdentitySignup is who may create an account from the sign-in screen.
type ShapeIdentitySignup struct {
	// Mode is [IdentitySignupInvite], [IdentitySignupOpen] or
	// [IdentitySignupDomain].
	Mode string `json:"mode"`
	// Domains are the lower-case DNS names a domain-mode signup's VERIFIED
	// address must be in. A subdomain matches only if listed itself.
	Domains []string `json:"domains,omitempty"`
	// Role is granted to a self-signed-up account once verified. Empty =
	// none.
	Role string `json:"role,omitempty"`
}

// appleIDRE is an Apple Developer team id or key id.
var appleIDRE = regexp.MustCompile(`^[A-Z0-9]{10}$`)

// ShapeIdentitySocial is one social identity provider, with the app's own
// OAuth client. The client secret (and a secret client id) are managed-secret
// NAMES: only the identity reconciler reads them, and no workload is handed
// them.
type ShapeIdentitySocial struct {
	// Type is [IdentitySocialGoogle], [IdentitySocialGitHub] or
	// [IdentitySocialApple].
	Type string `json:"type"`
	// ClientID is the literal client id, OR ClientIDSecret names it.
	ClientID       string `json:"client_id,omitempty"`
	ClientIDSecret string `json:"client_id_secret,omitempty"`
	// ClientSecretSecret names the client secret, always. Apple's is the
	// private key (.p8) the issuer signs its own client secrets with.
	ClientSecretSecret string   `json:"client_secret_secret"`
	Scopes             []string `json:"scopes"`
	// PassTokens hands the provider's tokens from each sign-in to the app's
	// login-broker hook, server-side (KCL `pass_tokens`). Omitted when
	// false, so a shape recorded before it encodes and hashes as it did.
	PassTokens bool `json:"pass_tokens,omitempty"`
	// TeamID and KeyID are Apple's: the developer team and the id of the key
	// ClientSecretSecret names. Set for [IdentitySocialApple] and no other
	// type. An Apple provider is a [BundleFeatureIdentitySocialApple] part,
	// honoured only by a control plane that advertises
	// [CapabilityConvergesIdentitySocialApple]
	// ([BundleReader.CheckIdentitySocialApple]).
	TeamID string `json:"team_id,omitempty"`
	KeyID  string `json:"key_id,omitempty"`
}

// ShapeIdentityEmail is how the instance's mail is addressed.
type ShapeIdentityEmail struct {
	// Delivery is [IdentityMailPlatform] or [IdentityMailNone]. Ignored when
	// smtp is declared.
	Delivery string `json:"delivery"`
	// FromName is the From display name. Empty = the project.
	FromName string `json:"from_name,omitempty"`
	// FromLocal is the From local part; the domain is assigned by the
	// platform. Empty with smtp, whose sender is the From.
	FromLocal string `json:"from_local,omitempty"`
	ReplyTo   string `json:"reply_to,omitempty"`
	// Sender is the hosted forge.Email (KCL IdentityEmail.sender on
	// forge.OnHosted) the platform sends the instance's mail as: from its
	// domain once that is a verified sending domain of the org, from the
	// platform's domain until then. Nil = the platform's domain. A sender
	// on an SMTP server is lowered to [ShapeIdentity.SMTP] instead, and one
	// on the env's Mailpit to [ShapeIdentity.DevMail], so only a hosted
	// instance carries one.
	Sender *ShapeIdentityEmailSender `json:"sender,omitempty"`
}

// ShapeIdentityEmailSender names the hosted mail sender (a ManagedEmail of
// the same env) an identity's mail is sent as.
type ShapeIdentityEmailSender struct {
	// Name is the forge.Email's name: the ManagedEmail the control plane
	// resolves in the same env.
	Name string `json:"name"`
	// Domain is the From domain it declares. Empty = it declares none, and
	// the mail goes out from the platform's domain.
	Domain string `json:"domain,omitempty"`
}

// MaxIdentityEmailSenderNameLength is the longest
// [ShapeIdentityEmailSender.Name], kcl/schema.k Email.name's ceiling.
const MaxIdentityEmailSenderNameLength = 40

// DeclaresLoginPolicy reports whether the declaration takes over the
// instance's login policy: Methods, Signup or Social is set. When it does not,
// the policy is left alone and no login_policy output is projected or
// delivered, which keeps an adopted instance and a pre-v2 broker as they were.
func (i ShapeIdentity) DeclaresLoginPolicy() bool {
	return i.Methods != nil || i.Signup != nil || len(i.Social) > 0
}

// SignInMethods is the first-factor methods the declaration offers: Methods
// when it [ShapeIdentity.DeclaresLoginPolicy] (possibly none: social only),
// else [IdentityMethodPassword].
func (i ShapeIdentity) SignInMethods() []string {
	if i.DeclaresLoginPolicy() {
		return i.Methods
	}
	return []string{IdentityMethodPassword}
}

// SignupMode is [ShapeIdentitySignup.Mode], or [IdentitySignupInvite] when
// Signup is nil.
func (i ShapeIdentity) SignupMode() string {
	if i.Signup == nil {
		return IdentitySignupInvite
	}
	return i.Signup.Mode
}

// MailAvailable reports whether the instance can send mail at all: smtp is
// declared, it is hosted with a delivery other than [IdentityMailNone], or it
// is host-run with a mailpit (DevMail).
func (i ShapeIdentity) MailAvailable() bool {
	switch {
	case i.SMTP != nil:
		return true
	case i.Runtime == IdentityRuntimeHosted:
		return i.Email == nil || i.Email.Delivery != IdentityMailNone
	default:
		return i.DevMail != ""
	}
}

// ShapeIdentityLogin is how users sign in.
type ShapeIdentityLogin struct {
	Mode string `json:"mode"`
}

// ShapeIdentityRole is one role of the identity project.
type ShapeIdentityRole struct {
	Key         string `json:"key"`
	DisplayName string `json:"display_name,omitempty"`
	Group       string `json:"group,omitempty"`
	// MembersFrom is [IdentityMembersConsole] or [IdentityMembersDeclared].
	MembersFrom string `json:"members_from"`
	// Members are the declared members' emails. Only with MembersFrom
	// declared.
	Members []string `json:"members,omitempty"`
}

// ShapeIdentityApplication is one OIDC application registered in the
// instance.
type ShapeIdentityApplication struct {
	Name string `json:"name"`
	// Workload is the broker: the workload that runs the sign-in endpoint.
	Workload     string   `json:"workload"`
	Kind         string   `json:"kind"`
	RedirectURIs []string `json:"redirect_uris,omitempty"`
	LogoutURIs   []string `json:"logout_uris,omitempty"`
	// LoginURI is the declared literal override. Empty means the control plane
	// derives it from the env's frontend.
	LoginURI string `json:"login_uri,omitempty"`
	// LoginOriginWorkload names the HOSTED workload whose public origin is
	// the sign-in origin, when the env has no web frontend to derive one from
	// and no LoginURI is declared: the broker serves its own sign-in pages
	// (a mobile-only env), so the origin is the broker's. The control plane
	// resolves it, because only it knows the hostname it allocated. It is
	// never a workload env reference: a workload that names its own URL waits
	// for a hostname that is allocated only after its first apply. Empty for
	// every other application. A [BundleFeatureIdentityClientApps] part.
	LoginOriginWorkload string `json:"login_origin_workload,omitempty"`
}

// ShapeIdentityClientApp is one mobile app a hosted identity's broker signs
// in, as forge resolved it from the forge.ClientApp.
type ShapeIdentityClientApp struct {
	// Name is the forge.ClientApp's name.
	Name string `json:"name"`
	// Frontend is the `rn` frontend the app is built from, when it names one.
	Frontend string `json:"frontend,omitempty"`
	// Redirects are the private-use redirects the app hands the broker's
	// one-time code to (`com.acme.app:/auth/handoff/callback`): each exact,
	// with a reverse-domain scheme.
	Redirects []string `json:"redirects,omitempty"`
	// NativeRedirects are the https universal links or App Links the app
	// claims, each exact.
	NativeRedirects []string `json:"native_redirects,omitempty"`
}

var (
	identityClientAppNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,62}$`)
	// A private-use redirect: <reverse-domain scheme>:/<path>, no query,
	// fragment, wildcard or whitespace (pkg/devidp's rule, which this package
	// cannot import).
	identityClientRedirectRE = regexp.MustCompile(`^[a-z][a-z0-9+.-]*\.[a-z0-9+.-]+:/[^/?#*\s][^?#*\s]*$`)
	// A universal link: an exact https URL.
	identityClientLinkRE = regexp.MustCompile(`^https://[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?(:[0-9]{1,5})?(/[^?#*\s@]*)?$`)
)

// ShapeIdentityConsumer is one workload whose typed config the identity's
// outputs fill.
type ShapeIdentityConsumer struct {
	Workload string `json:"workload"`
	// Application is the application this consumer brokers for. Empty for a
	// consumer that only validates tokens.
	Application string `json:"application,omitempty"`
	// Fields maps an output ([IdentityOutputs]) to the config field it fills
	// when that is not the standard one (the 20%: an app that validates two
	// issuers).
	Fields map[string]string `json:"fields,omitempty"`
	// DeliverOnly says the control plane delivers this consumer's Secrets but
	// forge projects nothing into the workload: it still reads its own config.
	DeliverOnly bool `json:"deliver_only,omitempty"`
	// Omit lists outputs ([IdentityOmittableOutputs]) forge does not project
	// into the workload, for an app whose config has no field for them. The
	// Secrets still carry them.
	Omit []string `json:"omit,omitempty"`
}

// ShapeIdentityMachineUser is a non-human account whose key is delivered.
type ShapeIdentityMachineUser struct {
	Name  string   `json:"name"`
	Roles []string `json:"roles,omitempty"`
	// KeySecret is where its key is delivered. Required for a hosted
	// instance; a host-run one keeps the key in the env's secret store.
	KeySecret *ShapeIdentityKeySecret `json:"key_secret,omitempty"`
}

// ShapeIdentityKeySecret is a delivery destination: a Secret on a connected
// cluster.
type ShapeIdentityKeySecret struct {
	Name             string `json:"name"`
	Namespace        string `json:"namespace"`
	Cluster          string `json:"cluster"`
	ConnectedCluster string `json:"connected_cluster"`
}

// ShapeIdentitySMTP is a bring-your-own mail relay. PasswordSecret is a
// managed-secret NAME.
type ShapeIdentitySMTP struct {
	Host           string `json:"host"`
	Port           int    `json:"port"`
	User           string `json:"user,omitempty"`
	Sender         string `json:"sender"`
	PasswordSecret string `json:"password_secret"`
}

// ShapeIdentitySeedUser is a user created in a local or ephemeral env.
// PasswordSecret is a secret NAME.
type ShapeIdentitySeedUser struct {
	Email          string   `json:"email"`
	Roles          []string `json:"roles,omitempty"`
	PasswordSecret string   `json:"password_secret,omitempty"`
}

// ShapeIdentityDelivery names one Secret of Shape.ControlPlaneSecrets as
// belonging to the identity.
type ShapeIdentityDelivery struct {
	Kind             string `json:"kind"`
	Name             string `json:"name"`
	Namespace        string `json:"namespace"`
	Cluster          string `json:"cluster"`
	ConnectedCluster string `json:"connected_cluster"`
}

func (d ShapeIdentityDelivery) key() string {
	return d.Cluster + "/" + d.Namespace + "/" + d.Name
}

// IsIdentityKind reports whether a control-plane secret kind is one a managed
// identity derives.
func IsIdentityKind(kind string) bool {
	switch kind {
	case ControlPlaneSecretIdentity, ControlPlaneSecretIdentityMachineKey, ControlPlaneSecretIdentityJWKS:
		return true
	}
	return false
}

// identityListNameRE is the name rule of an entry of Shape.Identities (KCL
// Bundle.identities): the name is part of the instance's issuer slug
// ([IdentitySlugFor]) and of its delivered Secrets' names.
var identityListNameRE = regexp.MustCompile(`^[a-z][a-z0-9-]{0,23}$`)

// identityManagedToken is the part of an identity's name its hosted managed
// secrets carry, RELIANT_IDENTITY_<token>_<output>: the name upper-cased,
// each run of other characters one "_" (KCL render.k _idn_tok). Distinct
// names can share one ("a-b" and "a--b" are both A_B), so validateIdentities
// refuses two that do.
func identityManagedToken(name string) string {
	return identityTokenRunRE.ReplaceAllString(strings.ToUpper(name), "_")
}

var identityTokenRunRE = regexp.MustCompile(`[^A-Z0-9]+`)

// identityOutputPrefix is the managed-secret prefix a hosted identity writes
// its outputs under, RELIANT_IDENTITY_<token>_. The control plane deletes
// everything under it when the identity is removed.
func identityOutputPrefix(name string) string {
	return IdentityManagedSecretPrefix + identityManagedToken(name) + "_"
}

// ShapeIdentityInput is one managed secret an identity READS: a value the
// env's author sets, which only the identity reconciler sees.
type ShapeIdentityInput struct {
	// Field is where the declaration names it: "social google
	// client_secret", "social github client_id" or "smtp password".
	Field string
	// Name is the managed secret's name.
	Name string
}

// InputSecrets is every managed secret the identity reads as an input, in
// declaration order: each social provider's client id (when it is a secret)
// and client secret, then the smtp password (an email.sender on an SMTP
// server is lowered to smtp, so its password is here too). A seed user's
// password is not one: seed users exist only in a local or ephemeral env,
// and the hosted reconciler never reads them.
func (i ShapeIdentity) InputSecrets() []ShapeIdentityInput {
	var out []ShapeIdentityInput
	for _, s := range i.Social {
		if s.ClientIDSecret != "" {
			out = append(out, ShapeIdentityInput{Field: "social " + s.Type + " client_id", Name: s.ClientIDSecret})
		}
		if s.ClientSecretSecret != "" {
			out = append(out, ShapeIdentityInput{Field: "social " + s.Type + " client_secret", Name: s.ClientSecretSecret})
		}
	}
	if i.SMTP != nil && i.SMTP.PasswordSecret != "" {
		out = append(out, ShapeIdentityInput{Field: "smtp password", Name: i.SMTP.PasswordSecret})
	}
	return out
}

// IdentityInputSecretName is the reserved name of a hosted identity input
// now named name: name itself when it is under [IdentityInputSecretPrefix],
// else that prefix before name with any [IdentityManagedSecretPrefix]
// dropped (GOOGLE_CLIENT_SECRET and RELIANT_IDENTITY_GOOGLE_CLIENT_SECRET
// both become RELIANT_IDENTITY_INPUT_GOOGLE_CLIENT_SECRET). KCL's
// _idn_input_name is the same function.
func IdentityInputSecretName(name string) string {
	if strings.HasPrefix(name, IdentityInputSecretPrefix) {
		return name
	}
	return IdentityInputSecretPrefix + strings.TrimPrefix(name, IdentityManagedSecretPrefix)
}

// IdentityInputWarnings are the warnings for the inputs of the HOSTED
// identities among ids (every identity of one env, [Shape.AllIdentities]),
// at most one per input, each naming the fix: an input inside a hosted
// identity's own output names (RELIANT_IDENTITY_<token>_*), which the control
// plane writes and, when that identity is removed, deletes; an input outside
// [IdentityManagedSecretPrefix], which Reliant Cloud cannot read and another
// control plane reads only if its secret policy allows it; and an input
// elsewhere under it than [IdentityInputSecretPrefix], which is read today but
// which belongs under the reserved prefix.
//
// They are warnings, never a validation error: a shape is stored forever and
// re-validated by every later reader, and a legacy name under
// RELIANT_IDENTITY_ converges today. For an env on Reliant Cloud KCL refuses
// at render the cases that cannot work: a name outside RELIANT_IDENTITY_, and
// a name under RELIANT_IDENTITY_INPUT_ inside an identity's outputs.
func IdentityInputWarnings(ids []ShapeIdentity) []string {
	var hosted []ShapeIdentity
	for _, i := range ids {
		if i.Runtime == IdentityRuntimeHosted {
			hosted = append(hosted, i)
		}
	}
	var out []string
	for _, i := range hosted {
		for _, in := range i.InputSecrets() {
			what := fmt.Sprintf("identity %q %s %s", i.Name, in.Field, in.Name)
			want := IdentityInputSecretName(in.Name)
			if owner, ok := identityOutputOwner(hosted, in.Name); ok {
				fix := "Store it as " + want + " and name that in the declaration"
				if want == in.Name {
					fix = fmt.Sprintf("Rename identity %q, whose name puts its outputs under %s", owner, IdentityInputSecretPrefix)
				}
				out = append(out, fmt.Sprintf("%s is inside identity %q's output names (%s*): the control plane writes that identity's outputs there and deletes them all when it is removed, this input included. %s",
					what, owner, identityOutputPrefix(owner), fix))
				continue
			}
			switch {
			case strings.HasPrefix(in.Name, IdentityInputSecretPrefix):
			case !strings.HasPrefix(in.Name, IdentityManagedSecretPrefix):
				out = append(out, fmt.Sprintf("%s is outside %s, the only names Reliant Cloud reads a hosted identity's inputs under; a control plane you run reads it only if its secret policy allows it. Store it as %s and name that in the declaration",
					what, IdentityManagedSecretPrefix, want))
			default:
				out = append(out, fmt.Sprintf("%s is read, but a hosted identity's inputs belong under the reserved %s. Store it as %s and name that in the declaration",
					what, IdentityInputSecretPrefix, want))
			}
		}
	}
	return out
}

// identityOutputOwner is the identity among ids whose output names
// ([identityOutputPrefix]) cover the managed secret name.
func identityOutputOwner(ids []ShapeIdentity, name string) (string, bool) {
	for _, i := range ids {
		if strings.HasPrefix(name, identityOutputPrefix(i.Name)) {
			return i.Name, true
		}
	}
	return "", false
}

// AllIdentities is every managed identity the shape declares, keyed by
// ShapeIdentity.Name: Shape.Identities when the env declares several, else
// Shape.Identity alone, else none. Every reader of a shape's identities reads
// them through this, so it never cares which key carried them.
func (s Shape) AllIdentities() []ShapeIdentity {
	if len(s.Identities) > 0 {
		return s.Identities
	}
	if s.Identity != nil {
		return []ShapeIdentity{*s.Identity}
	}
	return nil
}

// IdentityNamed is the shape's identity of that name, and whether it has one.
func (s Shape) IdentityNamed(name string) (ShapeIdentity, bool) {
	for _, i := range s.AllIdentities() {
		if i.Name == name {
			return i, true
		}
	}
	return ShapeIdentity{}, false
}

// validateIdentities re-checks the shape's identities: each one's own
// declaration, their names, and that no Secret is delivered for two of them.
func (s Shape) validateIdentities() error {
	if s.Identity != nil && len(s.Identities) > 0 {
		// Both keys say the same thing only when Identity is the Identities
		// entry of its name (a writer serving a reader of each key). Anything
		// else would converge differently depending on which key was read.
		same, ok := s.IdentityNamed(s.Identity.Name)
		if !ok || !reflect.DeepEqual(same.canonical(), s.Identity.canonical()) {
			return fmt.Errorf("%w: shape sets identity %q and identities, and identities has no identical entry of that name: one key or the other", ErrInvalid, s.Identity.Name)
		}
	}
	ids := s.AllIdentities()
	if len(ids) == 0 {
		for _, c := range s.ControlPlaneSecrets {
			if IsIdentityKind(c.Kind) {
				return fmt.Errorf("%w: shape control-plane secret %s has the identity kind %q, and the shape declares no identity", ErrInvalid, c.Key(), c.Kind)
			}
		}
		return nil
	}
	names := map[string]bool{}
	tokens := map[string]string{}
	deliveredBy := map[string]string{}
	for _, i := range ids {
		if len(s.Identities) > 0 && !identityListNameRE.MatchString(i.Name) {
			return fmt.Errorf("%w: shape identities name %q must match %s", ErrInvalid, i.Name, identityListNameRE)
		}
		if names[i.Name] {
			return fmt.Errorf("%w: shape declares identity %q twice: the name is the instance's key", ErrInvalid, i.Name)
		}
		names[i.Name] = true
		tok := identityManagedToken(i.Name)
		if other, dup := tokens[tok]; dup {
			return fmt.Errorf("%w: shape identities %q and %q both name their hosted managed secrets %s%s_*: one identity would read the other's issuer and keys; rename one", ErrInvalid, other, i.Name, IdentityManagedSecretPrefix, tok)
		}
		tokens[tok] = i.Name
		if err := i.validate(s.ControlPlaneSecrets); err != nil {
			return err
		}
		for _, d := range i.Deliveries {
			if other, dup := deliveredBy[d.key()]; dup {
				return fmt.Errorf("%w: shape identities %q and %q both deliver %s: one Secret has one identity", ErrInvalid, other, i.Name, d.key())
			}
			deliveredBy[d.key()] = i.Name
		}
	}
	return nil
}

// canonicalIdentities is each identity canonical, sorted by name.
func canonicalIdentities(in []ShapeIdentity) []ShapeIdentity {
	if len(in) == 0 {
		return nil
	}
	out := make([]ShapeIdentity, len(in))
	for n, i := range in {
		out[n] = i.canonical()
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Name < out[b].Name })
	return out
}

// canonical returns the identity with every list sorted and every empty list
// nil, so two projections of the same declaration encode to the same bytes.
func (i ShapeIdentity) canonical() ShapeIdentity {
	out := i
	if len(i.Roles) > 0 {
		out.Roles = make([]ShapeIdentityRole, len(i.Roles))
		for n, r := range i.Roles {
			r.Members = sortedNonEmpty(r.Members)
			out.Roles[n] = r
		}
		sort.Slice(out.Roles, func(a, b int) bool { return out.Roles[a].Key < out.Roles[b].Key })
	} else {
		out.Roles = nil
	}
	if len(i.Applications) > 0 {
		out.Applications = make([]ShapeIdentityApplication, len(i.Applications))
		for n, a := range i.Applications {
			a.RedirectURIs = sortedNonEmpty(a.RedirectURIs)
			a.LogoutURIs = sortedNonEmpty(a.LogoutURIs)
			out.Applications[n] = a
		}
		sort.Slice(out.Applications, func(a, b int) bool { return out.Applications[a].Name < out.Applications[b].Name })
	} else {
		out.Applications = nil
	}
	if len(i.Consumers) > 0 {
		out.Consumers = make([]ShapeIdentityConsumer, len(i.Consumers))
		for n, c := range i.Consumers {
			if len(c.Fields) == 0 {
				c.Fields = nil
			}
			c.Omit = sortedNonEmpty(c.Omit)
			out.Consumers[n] = c
		}
		sort.Slice(out.Consumers, func(a, b int) bool {
			x, y := out.Consumers[a], out.Consumers[b]
			if x.Workload != y.Workload {
				return x.Workload < y.Workload
			}
			return x.Application < y.Application
		})
	} else {
		out.Consumers = nil
	}
	if len(i.MachineUsers) > 0 {
		out.MachineUsers = make([]ShapeIdentityMachineUser, len(i.MachineUsers))
		for n, m := range i.MachineUsers {
			m.Roles = sortedNonEmpty(m.Roles)
			out.MachineUsers[n] = m
		}
		sort.Slice(out.MachineUsers, func(a, b int) bool { return out.MachineUsers[a].Name < out.MachineUsers[b].Name })
	} else {
		out.MachineUsers = nil
	}
	if len(i.SeedUsers) > 0 {
		out.SeedUsers = make([]ShapeIdentitySeedUser, len(i.SeedUsers))
		for n, u := range i.SeedUsers {
			u.Roles = sortedNonEmpty(u.Roles)
			out.SeedUsers[n] = u
		}
		sort.Slice(out.SeedUsers, func(a, b int) bool { return out.SeedUsers[a].Email < out.SeedUsers[b].Email })
	} else {
		out.SeedUsers = nil
	}
	if len(i.Deliveries) > 0 {
		out.Deliveries = append([]ShapeIdentityDelivery(nil), i.Deliveries...)
		sort.Slice(out.Deliveries, func(a, b int) bool {
			x, y := out.Deliveries[a], out.Deliveries[b]
			if x.key() != y.key() {
				return x.key() < y.key()
			}
			return x.Kind < y.Kind
		})
	} else {
		out.Deliveries = nil
	}
	out.ManagedSecrets = sortedNonEmpty(i.ManagedSecrets)
	out.ClientApps = canonicalClientApps(i.ClientApps)
	if len(i.Owners) > 0 {
		lower := make([]string, len(i.Owners))
		for n, o := range i.Owners {
			lower[n] = strings.ToLower(o)
		}
		out.Owners = sortedStrings(lower)
	} else {
		out.Owners = nil
	}
	if i.Signup != nil {
		s := *i.Signup
		s.Domains = sortedNonEmpty(s.Domains)
		out.Signup = &s
	}
	out.Methods = sortedNonEmpty(i.Methods)
	if len(i.Social) > 0 {
		out.Social = make([]ShapeIdentitySocial, len(i.Social))
		for n, s := range i.Social {
			s.Scopes = sortedStrings(s.Scopes)
			out.Social[n] = s
		}
		sort.Slice(out.Social, func(a, b int) bool { return out.Social[a].Type < out.Social[b].Type })
	} else {
		out.Social = nil
	}
	if i.Email != nil {
		e := *i.Email
		out.Email = &e
	}
	return out
}

// validateClientApps re-checks the mobile apps structurally. KCL refuses the
// same cases at render, and says how to fix each.
func (i ShapeIdentity) validateClientApps() error {
	bad := func(format string, args ...any) error {
		return fmt.Errorf("%w: shape identity %q: %s", ErrInvalid, i.Name, fmt.Sprintf(format, args...))
	}
	if len(i.ClientApps) == 0 {
		return nil
	}
	if i.Runtime != IdentityRuntimeHosted {
		return bad("client_apps belong to a hosted identity: a host-run one (the dev loop) reads its apps from the env's forge.ClientApps")
	}
	seen := map[string]bool{}
	for _, a := range i.ClientApps {
		switch {
		case !identityClientAppNameRE.MatchString(a.Name):
			return bad("client app name %q must be 1..63 lowercase letters, digits, '_', '.' or '-'", a.Name)
		case seen[a.Name]:
			return bad("client app %q declared twice", a.Name)
		case len(a.Redirects)+len(a.NativeRedirects) == 0:
			return bad("client app %q has no redirect: an app that signs in hands the broker's code to one", a.Name)
		case a.Frontend != "" && !identityClientAppNameRE.MatchString(a.Frontend):
			return bad("client app %q: frontend %q must name a frontend", a.Name, a.Frontend)
		}
		seen[a.Name] = true
		for _, r := range a.Redirects {
			if len(r) > 2048 || !identityClientRedirectRE.MatchString(r) {
				return bad("client app %q: redirect %q must be an exact private-use redirect with a reverse-domain scheme (com.acme.app:/auth/handoff/callback)", a.Name, r)
			}
		}
		for _, l := range a.NativeRedirects {
			if len(l) > 2048 || !identityClientLinkRE.MatchString(l) {
				return bad("client app %q: native redirect %q must be an exact https URL (no query, fragment, wildcard or user info)", a.Name, l)
			}
		}
	}
	return nil
}

// canonicalClientApps sorts the apps by name and each app's lists.
func canonicalClientApps(in []ShapeIdentityClientApp) []ShapeIdentityClientApp {
	if len(in) == 0 {
		return nil
	}
	out := make([]ShapeIdentityClientApp, len(in))
	for n, a := range in {
		a.Redirects = sortedNonEmpty(a.Redirects)
		a.NativeRedirects = sortedNonEmpty(a.NativeRedirects)
		out[n] = a
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Name < out[b].Name })
	return out
}

// sortedNonEmpty is [sortedStrings] that returns nil for an empty list, so a
// field tagged omitempty omits it and a round trip compares equal.
func sortedNonEmpty(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	return sortedStrings(in)
}

// validate re-checks the declaration structurally. KCL refuses the same cases
// at render; the shape re-checks because it is stored forever and read by a
// different program than the one that wrote it. controlPlaneSecrets is the
// shape's own list, which every delivery must appear in.
func (i ShapeIdentity) validate(controlPlaneSecrets []ShapeControlPlaneSecret) error {
	bad := func(format string, args ...any) error {
		return fmt.Errorf("%w: shape identity %q: %s", ErrInvalid, i.Name, fmt.Sprintf(format, args...))
	}
	if !identityNameRE.MatchString(i.Name) || len(i.Name) > 40 {
		return fmt.Errorf("%w: shape identity name %q must be an RFC-1123 label of at most 40 characters", ErrInvalid, i.Name)
	}
	if i.Runtime != IdentityRuntimeHosted && i.Runtime != IdentityRuntimeHost {
		return bad("runtime %q (expected %s or %s)", i.Runtime, IdentityRuntimeHosted, IdentityRuntimeHost)
	}
	if i.Login.Mode != IdentityLoginNative && i.Login.Mode != IdentityLoginHosted {
		return bad("login mode %q (expected %s or %s)", i.Login.Mode, IdentityLoginNative, IdentityLoginHosted)
	}
	if i.Domain != "" {
		if !identityDomainRE.MatchString(i.Domain) {
			return bad("domain %q is not a DNS name", i.Domain)
		}
		if !i.Public && i.Login.Mode != IdentityLoginHosted {
			return bad("a custom domain needs a public instance (public, or hosted login)")
		}
	}

	roles := map[string]ShapeIdentityRole{}
	for _, r := range i.Roles {
		if !identityRoleRE.MatchString(r.Key) {
			return bad("role key %q must match %s", r.Key, identityRoleRE)
		}
		if _, dup := roles[r.Key]; dup {
			return bad("role %q declared twice", r.Key)
		}
		roles[r.Key] = r
		switch r.MembersFrom {
		case IdentityMembersConsole:
			if len(r.Members) > 0 {
				return bad("role %q lists members but takes them from the %s", r.Key, IdentityMembersConsole)
			}
		case IdentityMembersDeclared:
			seen := map[string]bool{}
			for _, m := range r.Members {
				if !identityEmailRE.MatchString(m) {
					return bad("role %q: member %q is not an email address", r.Key, m)
				}
				if seen[m] {
					return bad("role %q: member %q listed twice", r.Key, m)
				}
				seen[m] = true
			}
		default:
			return bad("role %q: members_from %q (expected %s or %s)", r.Key, r.MembersFrom, IdentityMembersConsole, IdentityMembersDeclared)
		}
	}
	knownRole := func(what, who string, in []string) error {
		for _, role := range in {
			if _, ok := roles[role]; !ok {
				return bad("%s %q holds role %q, which is not declared", what, who, role)
			}
		}
		return nil
	}

	apps := map[string]bool{}
	for _, a := range i.Applications {
		if strings.TrimSpace(a.Name) == "" || strings.TrimSpace(a.Workload) == "" {
			return bad("an application needs a name and a workload")
		}
		if a.Kind != IdentityAppNativeBroker && a.Kind != IdentityAppOIDCWeb {
			return bad("application %q: kind %q (expected %s or %s)", a.Name, a.Kind, IdentityAppNativeBroker, IdentityAppOIDCWeb)
		}
		if apps[a.Name] {
			return bad("application %q declared twice", a.Name)
		}
		apps[a.Name] = true
		if a.LoginOriginWorkload != "" {
			if a.Kind != IdentityAppNativeBroker {
				return bad("application %q: login_origin_workload applies only to a %s application", a.Name, IdentityAppNativeBroker)
			}
			if a.LoginURI != "" {
				return bad("application %q: login_origin_workload and login_uri both name the sign-in origin: one or the other", a.Name)
			}
		}
	}
	if err := i.validateClientApps(); err != nil {
		return err
	}

	consumers := map[string]bool{}
	for _, c := range i.Consumers {
		if strings.TrimSpace(c.Workload) == "" {
			return bad("a consumer needs a workload")
		}
		if c.Application != "" && !apps[c.Application] {
			return bad("consumer %q names application %q, which is not declared", c.Workload, c.Application)
		}
		k := c.Workload + "\x00" + c.Application
		if consumers[k] {
			return bad("consumer %q declared twice", c.Workload)
		}
		consumers[k] = true
		for output, field := range c.Fields {
			if !containsString(IdentityOutputs, output) {
				return bad("consumer %q maps output %q (expected one of %s)", c.Workload, output, strings.Join(IdentityOutputs, ", "))
			}
			if !identityFieldRE.MatchString(field) {
				return bad("consumer %q maps %q to %q, which is not a config field name", c.Workload, output, field)
			}
		}
		omitted := map[string]bool{}
		for _, output := range c.Omit {
			if !containsString(IdentityOmittableOutputs, output) {
				return bad("consumer %q omits output %q (only %s may be omitted; deliver_only projects nothing)", c.Workload, output, strings.Join(IdentityOmittableOutputs, ", "))
			}
			if omitted[output] {
				return bad("consumer %q omits output %q twice", c.Workload, output)
			}
			omitted[output] = true
			if _, mapped := c.Fields[output]; mapped {
				return bad("consumer %q both maps and omits output %q", c.Workload, output)
			}
		}
	}

	machines := map[string]bool{}
	for _, m := range i.MachineUsers {
		if strings.TrimSpace(m.Name) == "" {
			return bad("a machine user needs a name")
		}
		if machines[m.Name] {
			return bad("machine user %q declared twice", m.Name)
		}
		machines[m.Name] = true
		if err := knownRole("machine user", m.Name, m.Roles); err != nil {
			return err
		}
		if k := m.KeySecret; k != nil {
			if strings.TrimSpace(k.Name) == "" || strings.TrimSpace(k.Namespace) == "" || strings.TrimSpace(k.Cluster) == "" || strings.TrimSpace(k.ConnectedCluster) == "" {
				return bad("machine user %q: key_secret needs a name, a namespace, a cluster and a connected cluster", m.Name)
			}
		} else if i.Runtime == IdentityRuntimeHosted {
			return bad("machine user %q: a hosted instance delivers the key to a Secret, so key_secret is required", m.Name)
		}
	}

	if s := i.SMTP; s != nil {
		switch {
		case strings.TrimSpace(s.Host) == "":
			return bad("smtp has no host")
		case s.Port < 1 || s.Port > 65535:
			return bad("smtp port %d is not 1..65535", s.Port)
		case strings.TrimSpace(s.Sender) == "":
			return bad("smtp has no sender")
		case !managedSecretRE.MatchString(s.PasswordSecret):
			return bad("smtp password_secret %q must be a managed-secret NAME, never the password", s.PasswordSecret)
		}
	}

	seeds := map[string]bool{}
	for _, u := range i.SeedUsers {
		if !identityEmailRE.MatchString(u.Email) {
			return bad("seed user %q is not an email address", u.Email)
		}
		if seeds[u.Email] {
			return bad("seed user %q declared twice", u.Email)
		}
		seeds[u.Email] = true
		if err := knownRole("seed user", u.Email, u.Roles); err != nil {
			return err
		}
		if u.PasswordSecret != "" && !managedSecretRE.MatchString(u.PasswordSecret) {
			return bad("seed user %q: password_secret %q must be a secret NAME, never the password", u.Email, u.PasswordSecret)
		}
	}

	if i.ShareWith != "" {
		switch {
		case !identityNameRE.MatchString(i.ShareWith):
			return bad("share_with %q must be the bare name of an env of the same project", i.ShareWith)
		case i.Runtime != IdentityRuntimeHosted:
			return bad("share_with needs a hosted instance to share")
		case len(i.Roles) > 0, i.SMTP != nil, len(i.SeedUsers) > 0, len(i.MachineUsers) > 0, i.Domain != "", i.ProjectName != "":
			return bad("share_with reuses %q's instance, so roles, smtp, seed_users, machine_users, domain and project_name belong to the owner and must be empty here", i.ShareWith)
		}
	}

	if err := i.validateSignIn(roles, bad); err != nil {
		return err
	}

	provided := map[string]ShapeControlPlaneSecret{}
	for _, c := range controlPlaneSecrets {
		provided[c.Key()] = c
	}
	delivered := map[string]bool{}
	for _, d := range i.Deliveries {
		if !IsIdentityKind(d.Kind) {
			return bad("delivery %s has kind %q, which is not an identity kind", d.key(), d.Kind)
		}
		if delivered[d.key()] {
			return bad("delivery %s listed twice", d.key())
		}
		delivered[d.key()] = true
		c, ok := provided[d.key()]
		if !ok || c.Kind != d.Kind {
			return bad("delivery %s (%s) is not among the shape's control-plane secrets: the delivery path would never see it", d.key(), d.Kind)
		}
	}

	if len(i.ManagedSecrets) > 0 && i.Runtime != IdentityRuntimeHosted {
		return bad("managed_secrets are what a hosted instance writes for hosted consumers; this instance runs on the %s", i.Runtime)
	}
	seenManaged := map[string]bool{}
	for _, n := range i.ManagedSecrets {
		if !managedSecretRE.MatchString(n) || !strings.HasPrefix(n, IdentityManagedSecretPrefix) {
			return bad("managed secret %q must be a name starting %s", n, IdentityManagedSecretPrefix)
		}
		if seenManaged[n] {
			return bad("managed secret %q listed twice", n)
		}
		seenManaged[n] = true
	}
	return nil
}

// validateSignIn re-checks the v2 sign-in fields: rules V1-V15 of the
// identity v2 contract, kept identical to the KCL checks (V15's "names a
// mailpit HostInfra" needs Bundle.infra and is KCL's alone; the shape records
// only the resolved name). roles is the declaration's roles by key.
func (i ShapeIdentity) validateSignIn(roles map[string]ShapeIdentityRole, bad func(string, ...any) error) error {
	consoleRole := func(key string) bool {
		r, ok := roles[key]
		return ok && r.MembersFrom == IdentityMembersConsole
	}
	methods := i.SignInMethods()

	// V7, V8: owners.
	seenOwner := map[string]bool{}
	for _, o := range i.Owners {
		if !identityEmailRE.MatchString(o) {
			return bad("owner %q is not an email address", o)
		}
		if seenOwner[strings.ToLower(o)] {
			return bad("owner %q listed twice (compared case-insensitively)", o)
		}
		seenOwner[strings.ToLower(o)] = true
	}
	switch {
	case len(i.Owners) == 0 && i.OwnerRole != "":
		return bad("owner_role %q is set without owners", i.OwnerRole)
	case len(i.Owners) > 0 && !consoleRole(i.OwnerRole):
		return bad("owner_role %q must be a declared role with members_from %s: owners are never demoted, which a declared (converged) role cannot promise", i.OwnerRole, IdentityMembersConsole)
	}

	// V1, V2, V3: signup.
	if s := i.Signup; s != nil {
		switch s.Mode {
		case IdentitySignupInvite, IdentitySignupOpen, IdentitySignupDomain:
		default:
			return bad("signup mode %q (expected %s, %s or %s)", s.Mode, IdentitySignupInvite, IdentitySignupOpen, IdentitySignupDomain)
		}
		if (s.Mode == IdentitySignupDomain) != (len(s.Domains) > 0) {
			return bad("signup mode %s needs domains, and domains need mode %s", IdentitySignupDomain, IdentitySignupDomain)
		}
		seen := map[string]bool{}
		for _, d := range s.Domains {
			if !identityDomainRE.MatchString(d) {
				return bad("signup domain %q is not a lower-case DNS name (no wildcard: a subdomain matches only if listed itself)", d)
			}
			if seen[d] {
				return bad("signup domain %q listed twice", d)
			}
			seen[d] = true
		}
		if s.Role != "" && !consoleRole(s.Role) {
			return bad("signup role %q must be a declared role with members_from %s: a declared role is a converged set, so self-signups would be revoked", s.Role, IdentityMembersConsole)
		}
	}

	// V4: methods.
	seenMethod := map[string]bool{}
	for _, m := range i.Methods {
		switch m {
		case IdentityMethodPassword, IdentityMethodPasskey, IdentityMethodMagicLink:
		default:
			return bad("method %q (expected %s, %s or %s)", m, IdentityMethodPassword, IdentityMethodPasskey, IdentityMethodMagicLink)
		}
		if seenMethod[m] {
			return bad("method %q listed twice", m)
		}
		seenMethod[m] = true
	}
	if len(methods)+len(i.Social) == 0 {
		return bad("no sign-in method and no social provider: someone must be able to sign in")
	}
	// V5, V6: what needs mail.
	if containsString(methods, IdentityMethodMagicLink) && !i.MailAvailable() {
		return bad("method %s is an email, but the instance can send no mail", IdentityMethodMagicLink)
	}
	if i.SignupMode() != IdentitySignupInvite && !i.MailAvailable() {
		return bad("signup %s verifies every new address by email, but the instance can send no mail", i.SignupMode())
	}

	// V9, V10: social.
	seenSocial := map[string]bool{}
	for _, s := range i.Social {
		if s.Type != IdentitySocialGoogle && s.Type != IdentitySocialGitHub && s.Type != IdentitySocialApple {
			return bad("social type %q (expected %s, %s or %s)", s.Type, IdentitySocialGoogle, IdentitySocialGitHub, IdentitySocialApple)
		}
		if seenSocial[s.Type] {
			return bad("social %s declared twice", s.Type)
		}
		seenSocial[s.Type] = true
		switch {
		case (strings.TrimSpace(s.ClientID) == "") == (s.ClientIDSecret == ""):
			return bad("social %s: give exactly one of client_id (a literal) and client_id_secret (a managed-secret name)", s.Type)
		case s.ClientIDSecret != "" && !managedSecretRE.MatchString(s.ClientIDSecret):
			return bad("social %s: client_id_secret %q must be a managed-secret NAME", s.Type, s.ClientIDSecret)
		case !managedSecretRE.MatchString(s.ClientSecretSecret):
			return bad("social %s: client_secret_secret %q must be a managed-secret NAME, never the secret", s.Type, s.ClientSecretSecret)
		case len(s.Scopes) == 0:
			return bad("social %s has no scopes", s.Type)
		case s.Type == IdentitySocialApple && (!appleIDRE.MatchString(s.TeamID) || !appleIDRE.MatchString(s.KeyID)):
			return bad("social %s: team_id %q and key_id %q must each be Apple's 10 upper-case letters and digits", s.Type, s.TeamID, s.KeyID)
		case s.Type != IdentitySocialApple && (s.TeamID != "" || s.KeyID != ""):
			return bad("social %s: team_id and key_id are Apple's alone", s.Type)
		}
	}

	// V11: passkey relying party.
	if i.PasskeyRPID != "" {
		if !identityDomainRE.MatchString(i.PasskeyRPID) {
			return bad("passkey_rp_id %q is not a lower-case DNS name", i.PasskeyRPID)
		}
		if !containsString(methods, IdentityMethodPasskey) {
			return bad("passkey_rp_id is set but the methods do not offer %s", IdentityMethodPasskey)
		}
	}

	// V12, V13: mail addressing.
	if e := i.Email; e != nil {
		switch {
		case e.Delivery != IdentityMailPlatform && e.Delivery != IdentityMailNone:
			return bad("email delivery %q (expected %s or %s)", e.Delivery, IdentityMailPlatform, IdentityMailNone)
		case e.FromLocal != "" && !identityFromLocalRE.MatchString(e.FromLocal):
			return bad("email from_local %q must match %s", e.FromLocal, identityFromLocalRE)
		case len(e.FromName) > 64 || strings.ContainsAny(e.FromName, "\r\n<>"):
			return bad("email from_name must be at most 64 characters with no CR, LF, '<' or '>'")
		case e.ReplyTo != "" && !identityEmailRE.MatchString(e.ReplyTo):
			return bad("email reply_to %q is not an email address", e.ReplyTo)
		case i.SMTP != nil && e.FromLocal != "":
			return bad("email from_local is set with smtp, whose sender is the From")
		}
		if s := e.Sender; s != nil {
			switch {
			case len(s.Name) > MaxIdentityEmailSenderNameLength || !identityNameRE.MatchString(s.Name):
				return bad("email sender %q must be the name of a forge.Email (an RFC-1123 label of at most %d characters)", s.Name, MaxIdentityEmailSenderNameLength)
			case s.Domain != "" && !identityDomainRE.MatchString(s.Domain):
				return bad("email sender %q domain %q is not a lower-case DNS name", s.Name, s.Domain)
			case i.Runtime != IdentityRuntimeHosted:
				return bad("email sender %q is a hosted mail sender, which only a hosted instance uses; this instance runs on the %s", s.Name, i.Runtime)
			case i.SMTP != nil:
				return bad("email sender %q is set with smtp: the two both say where the mail goes", s.Name)
			case e.Delivery != IdentityMailPlatform:
				return bad("email sender %q is set with delivery %q, which sends nothing", s.Name, e.Delivery)
			}
		}
	}

	// The password-set code lifetime.
	if i.CodeLifetime != "" {
		d, err := time.ParseDuration(i.CodeLifetime)
		switch {
		case err != nil:
			return bad("code_lifetime %q is not a duration", i.CodeLifetime)
		case d < MinIdentityCodeLifetime || d > MaxIdentityCodeLifetime:
			return bad("code_lifetime %s is outside %s..%s", d, MinIdentityCodeLifetime, MaxIdentityCodeLifetime)
		case i.ShareWith != "":
			return bad("share_with reuses %q's instance, so code_lifetime belongs to the owner", i.ShareWith)
		}
	}

	// The created accounts' id format.
	if i.UserIDFormat != "" {
		switch {
		case i.UserIDFormat != IdentityUserIDFormatUUID:
			return bad("user_id_format %q (expected %q, or empty for the provider's own ids)", i.UserIDFormat, IdentityUserIDFormatUUID)
		case i.ShareWith != "":
			return bad("share_with reuses %q's instance, so user_id_format belongs to the owner", i.ShareWith)
		case !i.DeclaresLoginPolicy():
			return bad("user_id_format is set but the identity declares no sign-in (signup, methods or social), so no login policy carries it to the login broker")
		}
	}

	// V14: a sharer's sign-in belongs to the owner.
	if i.ShareWith != "" && (len(i.Owners) > 0 || i.OwnerRole != "" || i.Signup != nil || i.Methods != nil || i.PasskeyRPID != "" || len(i.Social) > 0 || i.Email != nil) {
		return bad("share_with reuses %q's instance, so owners, signup, methods, passkey_rp_id, social and email belong to the owner and must be at their defaults here", i.ShareWith)
	}

	// V15: the dev mail server.
	if i.DevMail != "" {
		if i.Runtime != IdentityRuntimeHost {
			return bad("dev_mail names a mailpit HostInfra, which only a host-run instance uses; this instance runs on the %s", i.Runtime)
		}
		if !identityNameRE.MatchString(i.DevMail) {
			return bad("dev_mail %q must be the name of a HostInfra (an RFC-1123 label)", i.DevMail)
		}
	}
	return nil
}

// Issuer slugs.
//
// An instance's issuer is https://<slug>.reliantidentity.com, and an issuer is
// the one thing a deployed app cannot change without invalidating every token
// it has issued. So the slug is ASSIGNED ONCE, by the control plane, when the
// env's instance is first provisioned, and stored: nothing recomputes it
// afterwards, which is what makes a later env rename harmless. forge records
// the declaration, not the slug; this is the rule the control plane assigns
// by, kept here so every program that predicts or checks one agrees.
//
//	<project>-<env>-<hash>
//
// The two labels make an issuer readable in a log line. The hash makes it
// unique: the first N hex digits of sha256(envID), where envID is the control
// plane's immutable id for the env (never its name, which can be reused after
// a delete). A label is lower-case [a-z0-9] with every other run folded to one
// '-', at most 24 characters. N starts at IdentitySlugMinHash; the control
// plane's unique index decides uniqueness, and on a collision it retries with
// the next N, so uniqueness never rests on the hash's luck. The longest slug is
// 24+1+24+1+12 = 62 characters, inside the 63 of a DNS label.
const (
	identitySlugLabelMax = 24
	// IdentitySlugMinHash is the hash length an assignment starts at.
	IdentitySlugMinHash = 6
	// IdentitySlugMaxHash is the longest hash a retry reaches.
	IdentitySlugMaxHash = 12
	identitySlugMax     = 63
)

// IdentitySlug is the issuer slug for an env: <project>-<env>-<hash>. hashChars
// is clamped to [IdentitySlugMinHash, IdentitySlugMaxHash]. The result is
// always a valid DNS label ([ValidIdentitySlug]).
func IdentitySlug(envID, project, env string, hashChars int) string {
	hashChars = max(IdentitySlugMinHash, min(hashChars, IdentitySlugMaxHash))
	sum := sha256.Sum256([]byte(envID))
	return slugLabel(project) + "-" + slugLabel(env) + "-" + hex.EncodeToString(sum[:])[:hashChars]
}

// IdentitySlugFor is [IdentitySlug] for a NAMED instance of an env that
// declares several (Shape.Identities): <project>-<env>-<name>-<hash>. The
// name [DefaultIdentityName] returns IdentitySlug's value, so the instance
// every env had before names existed keeps its slug, and with it its issuer.
//
// The hash is the same function of envID, so two instances of one env differ
// by name, and the control plane's unique index still decides uniqueness. To
// stay a DNS label with the name inside it, the project and env labels share
// what the name and the longest hash ([IdentitySlugMaxHash]) leave of 63
// characters: at least 12 each, for a name of at most 24 (the KCL rule for
// Bundle.identities). The budget does not depend on hashChars, so a retry
// with a longer hash only extends the slug, as IdentitySlug's does.
func IdentitySlugFor(envID, project, env, name string, hashChars int) string {
	if name == DefaultIdentityName || name == "" {
		return IdentitySlug(envID, project, env, hashChars)
	}
	hashChars = max(IdentitySlugMinHash, min(hashChars, IdentitySlugMaxHash))
	sum := sha256.Sum256([]byte(envID))
	n := slugLabel(name)
	// <project>-<env>-<name>-<hash>: three separators.
	budget := min(identitySlugLabelMax, (identitySlugMax-3-len(n)-IdentitySlugMaxHash)/2)
	return slugLabelMax(project, budget) + "-" + slugLabelMax(env, budget) + "-" + n + "-" + hex.EncodeToString(sum[:])[:hashChars]
}

func slugLabel(s string) string {
	return slugLabelMax(s, identitySlugLabelMax)
}

// slugLabelMax is slugLabel cut to at most limit characters.
func slugLabelMax(s string, limit int) string {
	s = strings.Trim(slugLabelRunRE.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if s == "" {
		return "x"
	}
	if len(s) > limit {
		s = strings.Trim(s[:limit], "-")
	}
	if s == "" {
		return "x"
	}
	return s
}

// ValidIdentitySlug reports whether s is a slug [IdentitySlug] could have
// produced: a DNS label of at most 63 characters.
func ValidIdentitySlug(s string) bool {
	return len(s) <= identitySlugMax && identityNameRE.MatchString(s)
}

// IdentityIssuer is the issuer of a slug: https://<slug>.reliantidentity.com.
func IdentityIssuer(slug string) string {
	return "https://" + slug + "." + IdentityDomain
}
