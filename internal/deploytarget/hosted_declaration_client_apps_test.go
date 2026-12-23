package deploytarget

import (
	"context"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/pkg/release"
)

func clientAppShape() *release.Shape {
	return &release.Shape{
		Kind: release.EnvLocal,
		Identity: &release.ShapeIdentity{
			Name: "identity", Runtime: release.IdentityRuntimeHosted, Login: release.ShapeIdentityLogin{Mode: release.IdentityLoginNative},
			Applications: []release.ShapeIdentityApplication{{Name: "prod:api", Workload: "api", Kind: release.IdentityAppNativeBroker, LoginOriginWorkload: "api"}},
			ClientApps:   []release.ShapeIdentityClientApp{{Name: "acme-mobile", Redirects: []string{"com.acme.mobile:/auth/handoff/callback"}}},
		},
	}
}

// A hosted identity's mobile apps are declared only to a control plane that
// both decodes and converges them. Any other is REFUSED before a write: the
// declaration is never sent with the apps stripped, which would read as
// converged while nobody could sign in.
func TestEnsureHostedEnvironment_RefusesClientAppsToAControlPlaneThatCannotHonourThem(t *testing.T) {
	for name, c := range map[string]*capsCaller{
		"names no feature":                 {},
		"does not serve GetCapabilities":   {capsErr: &cloud.Error{HTTPStatus: 404}},
		"decodes every feature, converges": {features: release.BundleDocFeatures()},
	} {
		t.Run(name, func(t *testing.T) {
			ref := HostedEnvRef{Project: "p", Name: "prod", Kind: HostedEnvSelfManaged, Shape: clientAppShape()}
			_, _, err := EnsureHostedEnvironment(context.Background(), c, ref)
			if err == nil || !strings.Contains(err.Error(), "acme-mobile") || !strings.Contains(err.Error(), "Nothing was sent") {
				t.Fatalf("err = %v, want a refusal naming the app and that nothing was sent", err)
			}
			if c.ensured != nil {
				t.Errorf("the declaration was written despite the refusal: %v", c.ensured)
			}
		})
	}

	ok := &capsCaller{features: append(release.BundleDocFeatures(), release.CapabilityConvergesIdentityClientApps)}
	ref := HostedEnvRef{Project: "p", Name: "prod", Kind: HostedEnvSelfManaged, Shape: clientAppShape()}
	if _, _, err := EnsureHostedEnvironment(context.Background(), ok, ref); err != nil {
		t.Fatal(err)
	}
	got := sentShape(t, ok)
	for _, want := range []string{`"client_apps"`, "acme-mobile", `"login_origin_workload":"api"`} {
		if !strings.Contains(got, want) {
			t.Errorf("the shape sent lacks %s:\n%s", want, got)
		}
	}
}
