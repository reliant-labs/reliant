package release

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestLicenseGateCanonicalAndValidate(t *testing.T) {
	p := DefaultSelfHostedDeliveryPolicy()
	p.LicenseGate = &ShapeLicenseGate{Mode: DeliveryEnforce, Deny: []string{"SSPL-1.0", "AGPL-3.0"},
		Exemptions: []ShapeLicenseExempt{{Package: "z", Reason: "r", Expires: "2027-01-01"}, {Package: "a", Reason: "r", Expires: "2027-01-01"}}}
	got := p.Resolved().LicenseGate
	if !reflect.DeepEqual(got.Deny, []string{"AGPL-3.0", "SSPL-1.0"}) || got.Allow == nil || got.Exemptions[0].Package != "a" {
		t.Errorf("not canonical: %+v", got)
	}
	if p.IsDefault() {
		t.Error("a policy declaring a license gate reads as the default")
	}
	if err := p.validate(); err != nil {
		t.Fatalf("valid gate refused: %v", err)
	}
	for name, mutate := range map[string]func(g *ShapeLicenseGate){
		"bad mode":       func(g *ShapeLicenseGate) { g.Mode = "strict" },
		"allow and deny": func(g *ShapeLicenseGate) { g.Allow = []string{"AGPL-3.0"} },
		"padded":         func(g *ShapeLicenseGate) { g.Deny = []string{" MIT"} },
		"no reason":      func(g *ShapeLicenseGate) { g.Exemptions = []ShapeLicenseExempt{{Package: "a", Expires: "2027-01-01"}} },
		"impossible date": func(g *ShapeLicenseGate) {
			g.Exemptions = []ShapeLicenseExempt{{Package: "a", Reason: "r", Expires: "2027-02-31"}}
		},
		"open-ended":    func(g *ShapeLicenseGate) { g.Exemptions = []ShapeLicenseExempt{{Package: "a", Reason: "r"}} },
		"twice":         func(g *ShapeLicenseGate) { g.Exemptions = append(g.Exemptions, g.Exemptions[0]) },
		"empty package": func(g *ShapeLicenseGate) { g.Exemptions = []ShapeLicenseExempt{{Reason: "r", Expires: "2027-01-01"}} },
	} {
		q := p
		g := *p.LicenseGate
		g.Exemptions = append([]ShapeLicenseExempt{}, g.Exemptions...)
		mutate(&g)
		q.LicenseGate = &g
		if err := q.validate(); err == nil || !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: accepted (%v)", name, err)
		}
	}
	q := p
	q.ProvenanceSBOM.Mode = DeliveryOff
	q.VulnGate.Mode = DeliveryAudit
	if err := q.validate(); err == nil || !strings.Contains(err.Error(), "license_gate is enforce but provenance_sbom is off") {
		t.Errorf("enforce without SBOMs: %v", err)
	}
}

// A reader that does not name the feature gets the shape without the gate,
// and no policy at all when the gate was all that differed from the default.
func TestLimitStripsTheLicenseGate(t *testing.T) {
	pol := DefaultDeliveryPolicy()
	pol.LicenseGate = &ShapeLicenseGate{Mode: DeliveryEnforce}
	s := Shape{Kind: EnvSelfManaged, DeliveryPolicy: &pol}
	if got := (&BundleReader{}).LimitShape(s); got.DeliveryPolicy != nil {
		t.Errorf("a reader without %s got %+v", BundleFeatureLicenseGate, got.DeliveryPolicy)
	}
	if got := (&BundleReader{Features: []string{BundleFeatureLicenseGate}}).LimitShape(s); got.DeliveryPolicy == nil || got.DeliveryPolicy.LicenseGate == nil {
		t.Error("a reader naming the feature lost the gate")
	}
	if s.DeliveryPolicy.LicenseGate == nil {
		t.Error("LimitShape mutated its input")
	}
}
