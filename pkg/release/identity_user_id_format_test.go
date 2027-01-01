package release

import (
	"slices"
	"strings"
	"testing"
)

// uuidIdentity is a hosted identity with open sign-up whose accounts are
// created with UUIDv4 ids.
func uuidIdentity() ShapeIdentity {
	i := clientAppsIdentity()
	i.ClientApps, i.Applications = nil, []ShapeIdentityApplication{{Name: "prod:api", Workload: "api", Kind: IdentityAppNativeBroker}}
	i.Signup = &ShapeIdentitySignup{Mode: IdentitySignupOpen}
	i.Methods = []string{IdentityMethodPassword}
	i.UserIDFormat = IdentityUserIDFormatUUID
	return i
}

func TestShapeIdentity_UserIDFormatValidate(t *testing.T) {
	ok := uuidIdentity()
	if err := ok.validate(nil); err != nil {
		t.Fatalf("uuid with a sign-in declaration: %v", err)
	}
	for name, c := range map[string]struct {
		mutate func(*ShapeIdentity)
		want   string
	}{
		"unknown format":    {func(i *ShapeIdentity) { i.UserIDFormat = "snowflake" }, `user_id_format "snowflake"`},
		"no sign-in":        {func(i *ShapeIdentity) { i.Signup, i.Methods = nil, nil }, "declares no sign-in"},
		"a sharer's format": {func(i *ShapeIdentity) { i.ShareWith = "staging" }, "user_id_format belongs to the owner"},
	} {
		i := uuidIdentity()
		c.mutate(&i)
		if err := i.validate(nil); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want one containing %q", name, err, c.want)
		}
	}
}

func TestBundleReader_CheckIdentityUserIDFormat(t *testing.T) {
	withFormat := Shape{Identity: func() *ShapeIdentity { i := uuidIdentity(); return &i }()}
	plain := uuidIdentity()
	plain.UserIDFormat = ""
	inList := Shape{Identities: []ShapeIdentity{plain, uuidIdentity()}}

	for name, tc := range map[string]struct {
		r       *BundleReader
		shape   Shape
		wantErr string
	}{
		"names neither":                   {&BundleReader{}, withFormat, BundleFeatureIdentityUserIDFormat},
		"decodes without honouring":       {&BundleReader{Features: []string{BundleFeatureIdentityUserIDFormat}}, withFormat, CapabilityConvergesIdentityUserIDFormat},
		"honours what it cannot read":     {&BundleReader{Features: []string{CapabilityConvergesIdentityUserIDFormat}}, withFormat, BundleFeatureIdentityUserIDFormat},
		"one of several identities":       {&BundleReader{}, inList, BundleFeatureIdentityUserIDFormat},
		"decodes and honours":             {&BundleReader{Features: []string{BundleFeatureIdentityUserIDFormat, CapabilityConvergesIdentityUserIDFormat}}, withFormat, ""},
		"the machine ledger (nil reader)": {nil, withFormat, ""},
		"no format needs nothing":         {&BundleReader{}, Shape{Identity: &plain}, ""},
	} {
		err := tc.r.CheckIdentityUserIDFormat(tc.shape)
		switch {
		case tc.wantErr == "" && err != nil:
			t.Errorf("%s: %v", name, err)
		case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr) || !strings.Contains(err.Error(), "Nothing was sent")):
			t.Errorf("%s: err = %v, want one naming %q and that nothing was sent", name, err, tc.wantErr)
		}
	}
}

func TestBundleReader_LimitStripsUserIDFormatForAnOlderReader(t *testing.T) {
	i := uuidIdentity()
	if got := (&BundleReader{}).limitIdentity(i); got.UserIDFormat != "" {
		t.Errorf("an older reader was sent user_id_format %q", got.UserIDFormat)
	}
	if got := (&BundleReader{Features: []string{BundleFeatureIdentityUserIDFormat}}).limitIdentity(i); got.UserIDFormat != IdentityUserIDFormatUUID {
		t.Errorf("a reader that decodes it lost it: %q", got.UserIDFormat)
	}
}

func TestBundleDocFeatures_AdvertisesUserIDFormatButNotItsConvergence(t *testing.T) {
	if !slices.Contains(BundleDocFeatures(), BundleFeatureIdentityUserIDFormat) {
		t.Error("the decode feature must be advertised")
	}
	if slices.Contains(BundleDocFeatures(), CapabilityConvergesIdentityUserIDFormat) {
		t.Error("honouring it is a capability a control plane adds by hand, never part of the decode list")
	}
}
