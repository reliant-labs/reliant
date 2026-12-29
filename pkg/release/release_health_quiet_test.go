package release

import (
	"bytes"
	"errors"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func quietShape(h ShapeReleaseHealth) Shape {
	return Shape{Kind: EnvSelfManaged, ReleaseHealth: &h}
}

// withoutFeature is a reader of this forge's version less the one named.
func withoutFeature(f string) *BundleReader {
	return &BundleReader{Features: slices.DeleteFunc(BundleDocFeatures(), func(have string) bool { return have == f })}
}

// A policy without quiet is judged as before the field, and a shape without
// one encodes as it did.
func TestAbsentQuietIsInconclusive(t *testing.T) {
	if got := DefaultReleaseHealth().QuietPolicy(); got != QuietInconclusive {
		t.Errorf("a shape that records no policy reads quiet = %q, want %q", got, QuietInconclusive)
	}
	h := DefaultReleaseHealth()
	if !h.IsDefault() {
		t.Error("the default policy is no longer the default")
	}
	enc, err := quietShape(h).Canonical().Encode()
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(enc, []byte("release_health")) {
		t.Errorf("a policy without quiet at its defaults was recorded: %s", enc)
	}
	h.WindowSeconds = 1800
	if enc, err = quietShape(h).Canonical().Encode(); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(enc, []byte("quiet")) {
		t.Errorf("a policy without quiet gained the key: %s", enc)
	}
}

// Both values are stated in the shape, the declared default included, so a
// reader can tell a render that declares it from one recorded before it.
func TestQuietIsRecordedAndValidated(t *testing.T) {
	for _, q := range QuietPolicies {
		h := DefaultReleaseHealth()
		h.Quiet = q
		s := quietShape(h).Canonical()
		if err := s.Validate(); err != nil {
			t.Fatalf("quiet %q: %v", q, err)
		}
		enc, err := s.Encode()
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(enc, []byte(`"quiet":"`+q+`"`)) {
			t.Errorf("quiet %q is not in the shape: %s", q, enc)
		}
	}
	h := DefaultReleaseHealth()
	h.Quiet = "pass"
	if err := h.validate(); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "quiet") {
		t.Errorf("validate(quiet pass) = %v, want a refusal naming quiet", err)
	}
}

func TestQuietIsWithheldFromAReaderThatPredatesIt(t *testing.T) {
	old := withoutFeature(BundleFeatureReleaseHealthQuiet)
	only := DefaultReleaseHealth()
	only.Quiet = DeclaredQuietDefault
	full := quietShape(only)
	if got := old.LimitShape(full).ReleaseHealth; got != nil {
		t.Errorf("an old reader was sent %+v, want no policy: all that differed from the default was quiet", got)
	}
	if !full.HasOptionalParts() {
		t.Error("a shape with quiet must be limited to its reader before it is sent")
	}
	more := only
	more.WindowSeconds = 1800
	got := old.LimitShape(quietShape(more)).ReleaseHealth
	if got == nil || got.Quiet != "" || got.WindowSeconds != 1800 {
		t.Errorf("an old reader was sent %+v, want the policy without quiet", got)
	}
	if only.Quiet != DeclaredQuietDefault || more.Quiet != DeclaredQuietDefault {
		t.Error("LimitShape modified the shape it was given")
	}
	current := &BundleReader{Features: BundleDocFeatures()}
	if got := current.LimitShape(full).ReleaseHealth; got == nil || got.Quiet != DeclaredQuietDefault {
		t.Errorf("a reader that decodes quiet was sent %+v", got)
	}
}

func TestQuietAgreesWithKCL(t *testing.T) {
	src, err := os.ReadFile("../../kcl/schema.k")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^    quiet: str = "([a-z_]+)"$`).FindSubmatch(src)
	if m == nil || string(m[1]) != DeclaredQuietDefault {
		t.Errorf("KCL ReleaseHealth.quiet default = %q, Go DeclaredQuietDefault = %q", m, DeclaredQuietDefault)
	}
	want := `quiet in ["` + strings.Join(QuietPolicies, `", "`) + `"]`
	if !bytes.Contains(src, []byte(want)) {
		t.Errorf("kcl/schema.k does not check %s", want)
	}
}

func trafficShape(mode DeliveryMode) Shape {
	p := DefaultDeliveryPolicy()
	p.HealthGate = &ShapeHealthGate{Mode: mode, After: []string{"staging"}, Require: HealthGateRequireTraffic}
	return Shape{Kind: EnvSelfManaged, DeliveryPolicy: &p}
}

// require = "traffic" is refused, in every mode, to a control plane that does
// not judge it, and the refusal is forge's own so no caller warns past it.
func TestHealthGateTrafficIsRefusedToAReaderThatDoesNotJudgeIt(t *testing.T) {
	judges := &BundleReader{Features: append(BundleDocFeatures(), CapabilityEnforcesPromotionSoak, CapabilityEnforcesHealthGateTraffic)}
	for _, mode := range []DeliveryMode{DeliveryEnforce, DeliveryAudit, DeliveryOff} {
		s := trafficShape(mode)
		for name, r := range map[string]*BundleReader{
			"no features":            {},
			"judges soak, not this":  {Features: append(BundleDocFeatures(), CapabilityEnforcesPromotionSoak)},
			"decodes the gate alone": {Features: []string{BundleFeatureHealthGate}},
		} {
			for check, err := range map[string]error{
				"CheckHealthGateTraffic": r.CheckHealthGateTraffic(s),
				"CheckDeliveryControls":  r.CheckDeliveryControls(s),
			} {
				if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), CapabilityEnforcesHealthGateTraffic) {
					t.Errorf("%s, %s, %s = %v, want a refusal", mode, name, check, err)
				}
			}
		}
		if err := judges.CheckDeliveryControls(s); err != nil {
			t.Errorf("%s: refused a control plane that judges it: %v", mode, err)
		}
		if err := (*BundleReader)(nil).CheckDeliveryControls(s); err != nil {
			t.Errorf("%s: forge's own ledger refused it: %v", mode, err)
		}
	}
	if err := (&BundleReader{}).CheckHealthGateTraffic(trafficShape(DeliveryEnforce)); err == nil {
		t.Error("no refusal")
	}
}

// The value is never removed from a shape: a reader without the soak feature
// loses min_soak and keeps the ask.
func TestHealthGateTrafficIsNeverStripped(t *testing.T) {
	s := trafficShape(DeliveryAudit)
	s.DeliveryPolicy.HealthGate.MinSoak = "1h"
	got := (&BundleReader{Features: []string{BundleFeatureHealthGate}}).LimitShape(s).DeliveryPolicy
	if got == nil || got.HealthGate == nil || got.HealthGate.Require != HealthGateRequireTraffic || got.HealthGate.MinSoak != "" {
		t.Errorf("limited gate = %+v, want require traffic kept and min_soak gone", got)
	}
}

func TestHealthGateTrafficNeedsAfter(t *testing.T) {
	s := trafficShape(DeliveryEnforce)
	if err := s.DeliveryPolicy.ValidateDeliveryControls(); err != nil {
		t.Fatalf("require traffic refused: %v", err)
	}
	s.DeliveryPolicy.HealthGate.After = nil
	if err := s.DeliveryPolicy.ValidateDeliveryControls(); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "after") {
		t.Errorf("require traffic without after = %v, want a refusal", err)
	}
}
