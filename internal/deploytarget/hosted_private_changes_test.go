package deploytarget

import (
	"context"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

func TestLimitDeclaredShapePrivateChanges(t *testing.T) {
	no := false
	shape := release.Shape{Changes: map[string]release.ShapeChange{"backend": {Public: &no}}}
	for _, features := range [][]string{nil, release.BundleDocFeatures(), {release.CapabilityFiltersPrivateChanges}} {
		cp := &sleepCP{fakeCP: &fakeCP{}, features: features}
		if _, err := limitDeclaredShape(context.Background(), cp, HostedEnvRef{Name: "prod"}, shape); err == nil {
			t.Fatal("unsupported reader accepted private changes")
		}
	}
	cp := &sleepCP{fakeCP: &fakeCP{}, features: append(release.BundleDocFeatures(), release.CapabilityFiltersPrivateChanges)}
	got, err := limitDeclaredShape(context.Background(), cp, HostedEnvRef{Name: "prod"}, shape)
	if err != nil || got.Changes["backend"].IsPublic() {
		t.Fatalf("lost private declaration: %+v, %v", got, err)
	}
}
