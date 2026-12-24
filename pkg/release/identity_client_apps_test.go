package release

import (
	"slices"
	"strings"
	"testing"
)

func clientAppsIdentity() ShapeIdentity {
	return ShapeIdentity{
		Name: "identity", Runtime: IdentityRuntimeHosted, Login: ShapeIdentityLogin{Mode: IdentityLoginNative},
		Applications: []ShapeIdentityApplication{{Name: "prod:api", Workload: "api", Kind: IdentityAppNativeBroker, LoginOriginWorkload: "api"}},
		ClientApps: []ShapeIdentityClientApp{{
			Name: "acme-mobile", Frontend: "mobile",
			Redirects:       []string{"com.acme.mobile:/auth/handoff/callback"},
			NativeRedirects: []string{"https://links.acme.dev/auth/handoff/callback"},
		}},
	}
}

func TestShapeIdentity_ClientAppsValidate(t *testing.T) {
	ok := clientAppsIdentity()
	if err := ok.validate(nil); err != nil {
		t.Fatalf("a hosted identity's app: %v", err)
	}
	for name, c := range map[string]struct {
		mutate func(*ShapeIdentity)
		want   string
	}{
		"host-run":             {func(i *ShapeIdentity) { i.Runtime = IdentityRuntimeHost }, "belong to a hosted identity"},
		"no redirect":          {func(i *ShapeIdentity) { i.ClientApps[0].Redirects, i.ClientApps[0].NativeRedirects = nil, nil }, "has no redirect"},
		"duplicate":            {func(i *ShapeIdentity) { i.ClientApps = append(i.ClientApps, i.ClientApps[0]) }, "declared twice"},
		"bad name":             {func(i *ShapeIdentity) { i.ClientApps[0].Name = "Acme" }, "lowercase"},
		"scheme w/o dot":       {func(i *ShapeIdentity) { i.ClientApps[0].Redirects = []string{"acme:/cb"} }, "reverse-domain"},
		"redirect w/ query":    {func(i *ShapeIdentity) { i.ClientApps[0].Redirects = []string{"com.acme.app:/cb?x=1"} }, "reverse-domain"},
		"upper-case scheme":    {func(i *ShapeIdentity) { i.ClientApps[0].Redirects = []string{"Com.Acme.App:/cb"} }, "reverse-domain"},
		"http link":            {func(i *ShapeIdentity) { i.ClientApps[0].NativeRedirects = []string{"http://links.acme.dev/cb"} }, "exact https"},
		"wildcard link":        {func(i *ShapeIdentity) { i.ClientApps[0].NativeRedirects = []string{"https://*.acme.dev/cb"} }, "exact https"},
		"fragment link":        {func(i *ShapeIdentity) { i.ClientApps[0].NativeRedirects = []string{"https://links.acme.dev/cb#x"} }, "exact https"},
		"origin on web app":    {func(i *ShapeIdentity) { i.Applications[0].Kind = IdentityAppOIDCWeb }, "only to a native_broker"},
		"origin and login_uri": {func(i *ShapeIdentity) { i.Applications[0].LoginURI = "https://app.acme.dev/auth/sign-in" }, "one or the other"},
	} {
		i := clientAppsIdentity()
		i.ClientApps = slices.Clone(i.ClientApps)
		i.Applications = slices.Clone(i.Applications)
		c.mutate(&i)
		if err := i.validate(nil); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want one containing %q", name, err, c.want)
		}
	}
}

func TestShapeIdentity_ClientAppsAreCanonical(t *testing.T) {
	i := clientAppsIdentity()
	i.ClientApps = []ShapeIdentityClientApp{
		{Name: "b", Redirects: []string{"com.b.app:/z", "com.b.app:/a"}},
		{Name: "a", NativeRedirects: []string{"https://x.dev/b", "https://x.dev/a"}},
	}
	got := i.canonical().ClientApps
	if got[0].Name != "a" || got[1].Redirects[0] != "com.b.app:/a" || got[0].NativeRedirects[0] != "https://x.dev/a" {
		t.Errorf("not canonical: %+v", got)
	}
	if bare := (ShapeIdentity{Name: "identity", Runtime: IdentityRuntimeHosted}).canonical(); bare.ClientApps != nil {
		t.Errorf("an identity with no apps must encode as it did: %+v", bare.ClientApps)
	}
}

// A control plane must both decode the apps and converge them: one that
// decodes only would record apps it never reports, one that predates the keys
// would refuse the shape. Neither is ever sent the apps stripped.
func TestBundleReader_CheckIdentityClientApps(t *testing.T) {
	withApps := Shape{Identity: func() *ShapeIdentity { i := clientAppsIdentity(); return &i }()}
	originOnly := clientAppsIdentity()
	originOnly.ClientApps = nil
	noApps := Shape{Identity: &ShapeIdentity{Name: "identity", Runtime: IdentityRuntimeHosted}}

	for name, tc := range map[string]struct {
		r       *BundleReader
		shape   Shape
		wantErr string
	}{
		"names neither":                   {&BundleReader{}, withApps, BundleFeatureIdentityClientApps},
		"decodes without converging":      {&BundleReader{Features: []string{BundleFeatureIdentityClientApps}}, withApps, CapabilityConvergesIdentityClientApps},
		"converges what it cannot read":   {&BundleReader{Features: []string{CapabilityConvergesIdentityClientApps}}, withApps, BundleFeatureIdentityClientApps},
		"a bare origin workload counts":   {&BundleReader{}, Shape{Identity: &originOnly}, BundleFeatureIdentityClientApps},
		"decodes and converges":           {&BundleReader{Features: []string{BundleFeatureIdentityClientApps, CapabilityConvergesIdentityClientApps}}, withApps, ""},
		"the machine ledger (nil reader)": {nil, withApps, ""},
		"no apps needs nothing":           {&BundleReader{}, noApps, ""},
	} {
		err := tc.r.CheckIdentityClientApps(tc.shape)
		switch {
		case tc.wantErr == "" && err != nil:
			t.Errorf("%s: %v", name, err)
		case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr) || !strings.Contains(err.Error(), "Nothing was sent")):
			t.Errorf("%s: err = %v, want one naming %q and that nothing was sent", name, err, tc.wantErr)
		}
	}
}

func TestBundleDocFeatures_AdvertisesClientAppsButNotTheirConvergence(t *testing.T) {
	if !slices.Contains(BundleDocFeatures(), BundleFeatureIdentityClientApps) {
		t.Error("the decode feature must be advertised")
	}
	if slices.Contains(BundleDocFeatures(), CapabilityConvergesIdentityClientApps) {
		t.Error("convergence is a capability a control plane adds by hand, never part of the decode list")
	}
}
