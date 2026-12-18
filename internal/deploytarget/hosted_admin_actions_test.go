package deploytarget

import (
	"context"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

func adminActionsShape() release.Shape {
	return release.Shape{AdminActions: &release.ShapeAdminActions{
		Enabled: true, Port: release.DefaultAdminPort, RatePerMinute: release.DefaultAdminRatePerMinute,
		BulkMaxRows: release.DefaultAdminBulkMaxRows, KeyGeneration: 1, Actions: []release.ShapeAdminAction{},
	}}
}

// THE SAFETY PROPERTY. Admin actions enabled on a control plane that does
// not serve them, or does not deliver their keys, would be recorded (or
// stripped) while the env believes they are on: the environment declaration
// refuses them, naming what the control plane lacks. A pin bump alone (every
// decode feature) is not serving them.
func TestLimitDeclaredShapeRefusesAdminActionsTheControlPlaneDoesNotServe(t *testing.T) {
	for name, tc := range map[string]struct {
		features []string
		want     string
	}{
		"predates it":                      {nil, release.BundleFeatureAdminActions},
		"a pin bump: every decode feature": {release.BundleDocFeatures(), release.CapabilityServesAdminActions},
		"serves but delivers no keys":      {append(release.BundleDocFeatures(), release.CapabilityServesAdminActions), release.CapabilityDeliversAdminKeys},
	} {
		t.Run(name, func(t *testing.T) {
			cp := &sleepCP{fakeCP: &fakeCP{}, features: tc.features}
			_, err := limitDeclaredShape(context.Background(), cp, HostedEnvRef{Name: "prod"}, adminActionsShape())
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "admin_actions") {
				t.Fatalf("limitDeclaredShape = %v, want a refusal naming %s", err, tc.want)
			}
		})
	}
}

// A control plane that serves them and delivers their keys is sent the
// declaration as it is.
func TestLimitDeclaredShapeSendsAdminActionsWhereTheyAreServed(t *testing.T) {
	serves := append(release.BundleDocFeatures(), release.CapabilityServesAdminActions, release.CapabilityDeliversAdminKeys)
	got, err := limitDeclaredShape(context.Background(), &sleepCP{fakeCP: &fakeCP{}, features: serves}, HostedEnvRef{Name: "prod"}, adminActionsShape())
	if err != nil {
		t.Fatalf("limitDeclaredShape: %v", err)
	}
	if got.AdminActions == nil || !got.AdminActions.Enabled {
		t.Fatalf("admin actions sent as %+v", got.AdminActions)
	}
}
