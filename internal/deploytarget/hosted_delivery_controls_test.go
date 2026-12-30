package deploytarget

import (
	"context"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

func frozenShape(mode release.DeliveryMode) release.Shape {
	p := release.DefaultDeliveryPolicy()
	p.Freeze = &release.ShapeFreeze{Mode: mode, AllowRollback: true, Override: release.FreezeOverrideReason, Windows: []release.ShapeFreezeWindow{
		{Name: "weekend", Reason: "no weekend deploys", Timezone: "UTC", WeeklyStart: "Fri 15:00", WeeklyEnd: "Mon 09:00"},
	}}
	return release.Shape{DeliveryPolicy: &p}
}

// THE SAFETY PROPERTY. A control plane that does not judge a freeze would
// record it and admit every promotion it refuses: the environment
// declaration refuses an enforcing one, naming the capability, rather than
// strip it. A pin bump alone (every decode feature) is not judging it.
func TestLimitDeclaredShapeRefusesAFreezeTheControlPlaneDoesNotJudge(t *testing.T) {
	for name, features := range map[string][]string{
		"predates it":                      nil,
		"a pin bump: every decode feature": release.BundleDocFeatures(),
	} {
		t.Run(name, func(t *testing.T) {
			cp := &sleepCP{fakeCP: &fakeCP{}, features: features}
			_, err := limitDeclaredShape(context.Background(), cp, HostedEnvRef{Name: "prod"}, frozenShape(release.DeliveryEnforce))
			if err == nil || !strings.Contains(err.Error(), release.CapabilityEnforcesDeployFreeze) {
				t.Fatalf("limitDeclaredShape = %v, want a refusal naming %s", err, release.CapabilityEnforcesDeployFreeze)
			}
		})
	}
}

// A control plane that judges it is sent the freeze as declared; an audit
// freeze is sent to one that decodes it and stripped for one that does not.
func TestLimitDeclaredShapeSendsAFreezeWhereItIsRead(t *testing.T) {
	judges := append(release.BundleDocFeatures(), release.CapabilityEnforcesDeployFreeze)
	got, err := limitDeclaredShape(context.Background(), &sleepCP{fakeCP: &fakeCP{}, features: judges}, HostedEnvRef{Name: "prod"}, frozenShape(release.DeliveryEnforce))
	if err != nil {
		t.Fatalf("limitDeclaredShape: %v", err)
	}
	if f := got.DeliveryPolicy.Freeze; f == nil || f.Mode != release.DeliveryEnforce || len(f.Windows) != 1 {
		t.Fatalf("freeze sent as %+v", got.DeliveryPolicy)
	}
	got, err = limitDeclaredShape(context.Background(), &sleepCP{fakeCP: &fakeCP{}, features: release.BundleDocFeatures()}, HostedEnvRef{Name: "prod"}, frozenShape(release.DeliveryAudit))
	if err != nil || got.DeliveryPolicy == nil || got.DeliveryPolicy.Freeze == nil {
		t.Fatalf("an audit freeze to a reader that decodes it: %+v, %v", got.DeliveryPolicy, err)
	}
	got, err = limitDeclaredShape(context.Background(), &sleepCP{fakeCP: &fakeCP{}}, HostedEnvRef{Name: "prod"}, frozenShape(release.DeliveryAudit))
	if err != nil || got.DeliveryPolicy != nil {
		t.Fatalf("an audit freeze to a reader that predates it: %+v, %v (want the policy stripped to none)", got.DeliveryPolicy, err)
	}
}
