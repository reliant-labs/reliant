package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

// A promotion into an env that declares require = "traffic" is refused, before
// anything is recorded, by a control plane that does not judge it. The
// declaration's other failures warn and deploy anyway; this one must not.
func TestPromotionRefusesHealthGateTrafficOnAControlPlaneThatDoesNotJudgeIt(t *testing.T) {
	// Everything a control plane without the capability advertises, the
	// soak rules included.
	current := append(release.BundleDocFeatures(), release.CapabilityEnforcesPromotionSoak, release.CapabilityEnforcesPromotionChecks)
	for _, tc := range []struct {
		name string
		mode release.DeliveryMode
		old  []string
		// gates also enforces a check the control plane does not, whose own
		// refusal is one a promotion warns past: it must not be met first.
		gates bool
	}{
		{"enforce", release.DeliveryEnforce, current, false},
		{"audit", release.DeliveryAudit, current, false},
		{"beside a check it does not enforce either", release.DeliveryEnforce, release.BundleDocFeatures(), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			shape := releaseShape("api", release.UnitApplierHub)
			p := release.DefaultDeliveryPolicy()
			p.HealthGate = &release.ShapeHealthGate{Mode: tc.mode, After: []string{"staging"}, Require: release.HealthGateRequireTraffic}
			if tc.gates {
				p.RequiredGates = &release.ShapeRequiredGates{Mode: release.DeliveryEnforce, Names: []string{"smoke"}}
			}
			shape.DeliveryPolicy = &p
			promote := func(features []string) (*declarationPlane, error) {
				plane := newDeclarationPlane()
				plane.features = features
				withDeclarationPlane(t, plane, releaseShape("head-only", release.UnitApplierForge), commitOf("f"))
				digest := plane.recordBundle(t, "v1.0.0", shape, release.Provenance{Commit: commitOf("a")})
				noteBundleRecorded(t, "v1.0.0", digest)
				_, err := declareForPromotion(context.Background(), "prod", "v1.0.0",
					envLedger{Hosted: true, Rendered: prodBoundTo(""), Bindings: ranHistory{version: "v0.9.0"}}, nil)
				return plane, err
			}
			plane, err := promote(tc.old)
			if err == nil || !strings.Contains(err.Error(), release.CapabilityEnforcesHealthGateTraffic) || !strings.Contains(err.Error(), "NOTHING WAS RECORDED") {
				t.Fatalf("promotion = %v, want a refusal", err)
			}
			if n := plane.count(procEnsureEnv); n != 0 {
				t.Errorf("%d declaration(s) sent", n)
			}
			judges := append(current, release.CapabilityEnforcesHealthGateTraffic)
			if _, err := promote(judges); err != nil {
				t.Errorf("refused a control plane that judges it: %v", err)
			}
		})
	}
}
