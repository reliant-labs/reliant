package release

import (
	"strings"
	"testing"
)

func signingShape(mode DeliveryMode, key string) Shape {
	return Shape{DeliveryPolicy: &ShapeDeliveryPolicy{Signing: ShapeSigning{Mode: mode, Key: key, PublicKey: "-----BEGIN PUBLIC KEY-----\nMFkw\n-----END PUBLIC KEY-----\n", ControlPlaneVerifies: true}}}
}

// THE SAFETY PROPERTY. A control plane that does not verify image signatures
// would record an enforcing customer-key or keyless control and admit every
// promotion it refuses: refused, naming the capability. Decoding the shape is
// not judging it, so a pin bump alone does not admit it.
func TestCheckImageSigning(t *testing.T) {
	for _, key := range []string{SigningKeyCustomer, SigningKeyKeyless} {
		for name, r := range map[string]*BundleReader{
			"predates it":  {},
			"decodes only": {Features: BundleDocFeatures()},
		} {
			if err := r.CheckImageSigning(signingShape(DeliveryEnforce, key)); err == nil || !strings.Contains(err.Error(), CapabilityEnforcesImageSigning) {
				t.Errorf("%s, %s: CheckImageSigning = %v, want a refusal naming %s", key, name, err, CapabilityEnforcesImageSigning)
			}
		}
		// A control plane that advertises the capability but does not
		// decode the opt-in (built against a forge that predates it)
		// would be sent the control without it: refused too.
		capabilityOnly := &BundleReader{Features: []string{CapabilityEnforcesImageSigning}}
		if err := capabilityOnly.CheckImageSigning(signingShape(DeliveryEnforce, key)); err == nil {
			t.Errorf("%s: a reader that cannot decode control_plane_verifies was sent it", key)
		}
		judges := &BundleReader{Features: append(BundleDocFeatures(), CapabilityEnforcesImageSigning)}
		var machine *BundleReader
		for name, r := range map[string]*BundleReader{"judges it": judges, "machine ledger": machine} {
			if err := r.CheckImageSigning(signingShape(DeliveryEnforce, key)); err != nil {
				t.Errorf("%s, %s: %v", key, name, err)
			}
		}
		// audit and off record and admit, as they always have.
		for _, mode := range []DeliveryMode{DeliveryAudit, DeliveryOff} {
			if err := (&BundleReader{}).CheckImageSigning(signingShape(mode, key)); err != nil {
				t.Errorf("%s %s refused: %v", key, mode, err)
			}
		}
	}
	// org_kms is the control plane's own bundle key.
	if err := (&BundleReader{}).CheckImageSigning(signingShape(DeliveryEnforce, SigningKeyOrgKMS)); err != nil {
		t.Errorf("org_kms refused: %v", err)
	}
	if err := (&BundleReader{}).CheckImageSigning(Shape{}); err != nil {
		t.Errorf("no policy refused: %v", err)
	}
}

// A reader that does not decode the public key is sent the signing control
// without it; one that does is sent it as declared.
func TestLimitShapeSigningPublicKey(t *testing.T) {
	s := signingShape(DeliveryAudit, SigningKeyCustomer)
	got := (&BundleReader{}).LimitShape(s)
	if got.DeliveryPolicy == nil || got.DeliveryPolicy.Signing.PublicKey != "" || got.DeliveryPolicy.Signing.Key != SigningKeyCustomer {
		t.Fatalf("old reader sent %+v", got.DeliveryPolicy)
	}
	if s.DeliveryPolicy.Signing.PublicKey == "" {
		t.Fatal("LimitShape modified its input")
	}
	got = (&BundleReader{Features: []string{BundleFeatureSigningPublicKey}}).LimitShape(s)
	if got.DeliveryPolicy.Signing.PublicKey != s.DeliveryPolicy.Signing.PublicKey {
		t.Fatalf("reader that decodes it sent %+v", got.DeliveryPolicy.Signing)
	}
}

// COMPATIBILITY. A signing control that does not opt in to the control
// plane's verification (control_plane_verifies) is the declaration main
// accepted: a control plane recorded it and judged nothing. It is declared
// to every control plane exactly as before, enforcing or not, public key or
// not.
func TestCheckImageSigningAdmitsADeclarationThatDoesNotOptIn(t *testing.T) {
	for _, key := range []string{SigningKeyCustomer, SigningKeyKeyless} {
		s := signingShape(DeliveryEnforce, key)
		s.DeliveryPolicy.Signing.PublicKey, s.DeliveryPolicy.Signing.ControlPlaneVerifies = "", false
		for name, r := range map[string]*BundleReader{"predates it": {}, "decodes only": {Features: BundleDocFeatures()}} {
			if err := r.CheckImageSigning(s); err != nil {
				t.Errorf("%s, %s: a declaration main accepted is refused: %v", key, name, err)
			}
		}
	}
}

// A reader that does not decode the opt-in is sent the control without it,
// which is what it recorded before the opt-in existed.
func TestLimitShapeSigningControlPlaneVerifies(t *testing.T) {
	s := signingShape(DeliveryAudit, SigningKeyKeyless)
	got := (&BundleReader{}).LimitShape(s)
	if got.DeliveryPolicy.Signing.ControlPlaneVerifies || !s.DeliveryPolicy.Signing.ControlPlaneVerifies {
		t.Fatalf("old reader sent %+v (input %+v)", got.DeliveryPolicy.Signing, s.DeliveryPolicy.Signing)
	}
	got = (&BundleReader{Features: []string{BundleFeatureSigningControlPlaneVerifies}}).LimitShape(s)
	if !got.DeliveryPolicy.Signing.ControlPlaneVerifies {
		t.Fatalf("reader that decodes it sent %+v", got.DeliveryPolicy.Signing)
	}
}
