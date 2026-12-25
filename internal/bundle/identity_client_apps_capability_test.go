package bundle

import (
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

func hostedAppShape() release.Shape {
	return release.Shape{Identity: &release.ShapeIdentity{
		Name: "identity", Runtime: release.IdentityRuntimeHosted, Login: release.ShapeIdentityLogin{Mode: release.IdentityLoginNative},
		ClientApps: []release.ShapeIdentityClientApp{{Name: "acme-mobile", Redirects: []string{"com.acme.mobile:/auth/handoff/callback"}}},
	}}
}

// A bundle recorded on a control plane that decodes a hosted identity's
// mobile apps but does not converge them would record apps it never reports:
// refused at build, naming the capability, never recorded with them stripped.
func TestReaderHonoursIdentityClientApps(t *testing.T) {
	reader := &release.BundleReader{Features: release.BundleDocFeatures()}
	if err := checkReaderHonours(reader, hostedAppShape(), nil); err == nil || !strings.Contains(err.Error(), release.CapabilityConvergesIdentityClientApps) {
		t.Fatalf("decode-only backend: %v", err)
	}
	reader.Features = append(reader.Features, release.CapabilityConvergesIdentityClientApps)
	if err := checkReaderHonours(reader, hostedAppShape(), nil); err != nil {
		t.Fatal(err)
	}
}
