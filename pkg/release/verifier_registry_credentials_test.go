package release

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// credentialList is creds as ShapeSigning.RegistryCredentials holds them:
// nil for none (no argument), else a pointer to them.
func credentialList(creds ...ShapeRegistryCredential) *ShapeRegistryCredentials {
	if creds == nil {
		return nil
	}
	list := ShapeRegistryCredentials(creds)
	return &list
}

func registryCredentialsPolicy(creds ...ShapeRegistryCredential) *ShapeDeliveryPolicy {
	p := DefaultDeliveryPolicy()
	p.Signing = ShapeSigning{Mode: DeliveryEnforce, Key: SigningKeyKeyless,
		OIDCIssuer: "https://token.actions.githubusercontent.com", OIDCSubject: "https://github.com/acme/api/.*",
		RegistryCredentials: credentialList(creds...)}
	return &p
}

var (
	ghcrCredential    = ShapeRegistryCredential{Registry: "ghcr.io", Username: "acme-bot", Secret: "GHCR_VERIFY_TOKEN"}
	privateCredential = ShapeRegistryCredential{Registry: "registry.example.com:5000", Username: "verifier", Secret: "EXAMPLE_VERIFY_TOKEN"}
)

func signingWire(t *testing.T, p *ShapeDeliveryPolicy) string {
	t.Helper()
	b, err := Shape{Kind: EnvSelfManaged, DeliveryPolicy: p}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		DeliveryPolicy struct {
			Signing json.RawMessage `json:"signing"`
		} `json:"delivery_policy"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	return string(doc.DeliveryPolicy.Signing)
}

// The wire form is the contract with the control plane: sorted by registry
// host, three keys each, and no key at all when none are declared (nil or
// empty), so a policy without them encodes as it did before the field.
func TestShape_SigningRegistryCredentialsWire(t *testing.T) {
	const without = `{"mode":"enforce","key":"keyless","oidc_issuer":"https://token.actions.githubusercontent.com","oidc_subject":"https://github.com/acme/api/.*"}`
	for name, p := range map[string]*ShapeDeliveryPolicy{
		"nil":   registryCredentialsPolicy(),
		"empty": registryCredentialsPolicy([]ShapeRegistryCredential{}...),
	} {
		if got := signingWire(t, p); got != without {
			t.Errorf("%s: signing encodes as\n got  %s\n want %s", name, got, without)
		}
	}
	const want = `{"mode":"enforce","key":"keyless","oidc_issuer":"https://token.actions.githubusercontent.com","oidc_subject":"https://github.com/acme/api/.*",` +
		`"registry_credentials":[{"registry":"ghcr.io","username":"acme-bot","secret":"GHCR_VERIFY_TOKEN"},` +
		`{"registry":"registry.example.com:5000","username":"verifier","secret":"EXAMPLE_VERIFY_TOKEN"}]}`
	if got := signingWire(t, registryCredentialsPolicy(privateCredential, ghcrCredential)); got != want {
		t.Errorf("signing encodes as\n got  %s\n want %s", got, want)
	}
}

func TestShape_SigningRegistryCredentialsRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		p    *ShapeDeliveryPolicy
		want string
	}{
		"org_kms": {func() *ShapeDeliveryPolicy {
			p := DefaultDeliveryPolicy()
			p.Signing.RegistryCredentials = credentialList(ghcrCredential)
			return &p
		}(), "org_kms verifies no image"},
		"scheme":    {registryCredentialsPolicy(ShapeRegistryCredential{Registry: "https://ghcr.io", Username: "u", Secret: "S"}), "not a lower-case registry host"},
		"path":      {registryCredentialsPolicy(ShapeRegistryCredential{Registry: "ghcr.io/acme", Username: "u", Secret: "S"}), "not a lower-case registry host"},
		"userinfo":  {registryCredentialsPolicy(ShapeRegistryCredential{Registry: "u@ghcr.io", Username: "u", Secret: "S"}), "not a lower-case registry host"},
		"uppercase": {registryCredentialsPolicy(ShapeRegistryCredential{Registry: "GHCR.io", Username: "u", Secret: "S"}), "not a lower-case registry host"},
		"twice":     {registryCredentialsPolicy(ghcrCredential, ghcrCredential), `"ghcr.io" twice`},
		"no user":   {registryCredentialsPolicy(ShapeRegistryCredential{Registry: "ghcr.io", Username: " ", Secret: "S"}), "has no username"},
		"value":     {registryCredentialsPolicy(ShapeRegistryCredential{Registry: "ghcr.io", Username: "u", Secret: "ghp_abc-123"}), "must name a value in the env's secret store"},
	} {
		err := (Shape{Kind: EnvSelfManaged, DeliveryPolicy: tc.p}).Canonical().Validate()
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: Validate = %v, want ErrInvalid naming %q", name, err, tc.want)
		}
	}
	if err := (Shape{Kind: EnvSelfManaged, DeliveryPolicy: registryCredentialsPolicy(ghcrCredential, privateCredential)}).Canonical().Validate(); err != nil {
		t.Errorf("valid credentials refused: %v", err)
	}
}

// THE SAFETY PROPERTY. A control plane whose verifier does not read registry
// credentials would record them and read the registry anonymously: refused,
// naming the capability. Decoding the field is not reading it, so a pin bump
// alone does not admit it.
func TestCheckVerifierRegistryCredentials(t *testing.T) {
	s := Shape{DeliveryPolicy: registryCredentialsPolicy(ghcrCredential)}
	for name, r := range map[string]*BundleReader{
		"predates it":  {},
		"decodes only": {Features: BundleDocFeatures()},
	} {
		err := r.CheckVerifierRegistryCredentials(s)
		if err == nil || !strings.Contains(err.Error(), CapabilityReadsVerifierRegistryCredentials) || !strings.Contains(err.Error(), "ghcr.io") {
			t.Errorf("%s: CheckVerifierRegistryCredentials = %v, want a refusal naming %s and the registry", name, err, CapabilityReadsVerifierRegistryCredentials)
		}
	}
	// The capability by hand, without a forge pin that decodes the field: the
	// strict decoder would refuse the shape, so the feature is what is named.
	if err := (&BundleReader{Features: []string{CapabilityReadsVerifierRegistryCredentials}}).CheckVerifierRegistryCredentials(s); err == nil ||
		!strings.Contains(err.Error(), BundleFeatureSigningRegistryCredentials) {
		t.Errorf("capability without the feature: %v", err)
	}
	reads := &BundleReader{Features: append(BundleDocFeatures(), CapabilityReadsVerifierRegistryCredentials)}
	var machine *BundleReader // a self-hosted env: forge's promote uses the machine's docker credentials
	for name, r := range map[string]*BundleReader{"reads them": reads, "machine ledger": machine} {
		if err := r.CheckVerifierRegistryCredentials(s); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, s := range map[string]Shape{"no policy": {}, "none declared": {DeliveryPolicy: registryCredentialsPolicy()}} {
		if err := (&BundleReader{}).CheckVerifierRegistryCredentials(s); err != nil {
			t.Errorf("%s refused: %v", name, err)
		}
	}
}

// A reader that does not decode them is sent the signing control without
// them (only reachable once the check passed, i.e. never with any declared,
// but it keeps HasOptionalParts honest); one that does is sent them.
func TestLimitShapeSigningRegistryCredentials(t *testing.T) {
	s := Shape{DeliveryPolicy: registryCredentialsPolicy(ghcrCredential)}
	if !s.HasOptionalParts() {
		t.Fatal("a shape with registry credentials reports no optional parts: the declaration would skip the capability check")
	}
	got := (&BundleReader{}).LimitShape(s)
	if got.DeliveryPolicy == nil || got.DeliveryPolicy.Signing.RegistryCredentials != nil || got.DeliveryPolicy.Signing.Key != SigningKeyKeyless {
		t.Fatalf("old reader sent %+v", got.DeliveryPolicy)
	}
	if len(s.DeliveryPolicy.Signing.Registries()) != 1 {
		t.Fatal("LimitShape modified its input")
	}
	got = (&BundleReader{Features: []string{BundleFeatureSigningRegistryCredentials}}).LimitShape(s)
	if len(got.DeliveryPolicy.Signing.Registries()) != 1 {
		t.Fatalf("reader that decodes them sent %+v", got.DeliveryPolicy.Signing)
	}
}

// ShapeSigning is compared with == (it was comparable before the field, and a
// caller outside forge may rely on it): RegistryCredentials is a pointer so
// that still compiles, and a signing without credentials compares as before.
func TestShapeSigningStaysComparable(t *testing.T) {
	a := ShapeSigning{Mode: DeliveryEnforce, Key: SigningKeyKeyless, OIDCIssuer: "i", OIDCSubject: "s"}
	b := a
	if a != b {
		t.Fatal("two equal signings without registry credentials compare unequal")
	}
	b.RegistryCredentials = credentialList(ghcrCredential)
	if a == b {
		t.Fatal("a signing with registry credentials compares equal to one without")
	}
	if got := b.Registries(); len(got) != 1 || got[0] != ghcrCredential {
		t.Fatalf("Registries() = %+v", got)
	}
	if got := a.Registries(); got != nil {
		t.Fatalf("Registries() of none = %+v, want nil", got)
	}
}
