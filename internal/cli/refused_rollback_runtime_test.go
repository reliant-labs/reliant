package cli

import (
	"errors"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

// What a control plane offers only while it can enforce it, and an export whose
// credential holds no value, stop a new release and let a rollback through.
func TestPromotionWithASettingNotEnforceableNowStopsANewReleaseOnly(t *testing.T) {
	licensed := release.DefaultDeliveryPolicy()
	licensed.LicenseGate = &release.ShapeLicenseGate{Mode: release.DeliveryEnforce}
	exports := []release.ShapeTelemetryExport{{
		Name: "honeycomb", Kind: release.TelemetryExportOTLP, Signals: []string{"traces"},
		Endpoint: "https://api.honeycomb.io", Credential: "HONEYCOMB_HEADERS",
	}}
	for _, tc := range []struct {
		name, says string
		features   []string
		declare    func(*release.Shape)
	}{
		{"license gate", "delivery_policy.license_gate", nil,
			func(s *release.Shape) { s.DeliveryPolicy = &licensed }},
		{"analytics ceiling", "observability.analytics.mode", nil,
			func(s *release.Shape) {
				s.ObservabilityPolicy = &release.ShapeObservabilityPolicy{Analytics: &release.ShapeAnalytics{Mode: release.AnalyticsModeOff}}
			}},
		{"telemetry exports", "does not forward to exports right now", nil,
			func(s *release.Shape) { s.TelemetryExports = exports }},
		{"export credential", "env secret set --env prod HONEYCOMB_HEADERS",
			[]string{release.CapabilityForwardsTelemetryExports},
			func(s *release.Shape) { s.TelemetryExports = exports }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deploy, store := hostedPromoteFixture(t, "v1", "v2")
			shape := releaseShape("api", release.UnitApplierForge)
			tc.declare(&shape)
			plane := judgesNothing()
			plane.features = append(plane.features, tc.features...)
			withDeclarationPlane(t, plane, shape, commitOf("f"))
			before := deploy.callCount(procPromote)

			if out, err := promoteFrozen(t, store, "v3"); !errors.Is(err, release.ErrRefused) || !strings.Contains(err.Error(), tc.says) {
				t.Fatalf("new release = %v, want the refusal\n%s", err, out)
			}
			if n := deploy.callCount(procPromote) - before; n != 0 {
				t.Fatalf("%d promotion(s) recorded for a refused release", n)
			}
			out, err := promoteFrozen(t, store, "v1")
			if err != nil {
				t.Fatalf("rollback = %v\n%s", err, out)
			}
			for _, want := range []string{tc.says, "v1 already ran in prod", "NOT enforced"} {
				if !strings.Contains(out, want) {
					t.Errorf("the rollback's warning does not say %q:\n%s", want, out)
				}
			}
			if n := plane.count(procEnsureEnv); n != 0 {
				t.Errorf("%d declaration(s) sent", n)
			}
		})
	}
}
