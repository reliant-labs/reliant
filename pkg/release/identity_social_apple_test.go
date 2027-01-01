package release

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func appleIdentity() ShapeIdentity {
	i := uuidIdentity()
	i.UserIDFormat = ""
	i.Social = []ShapeIdentitySocial{
		{Type: IdentitySocialGitHub, ClientID: "Iv1.abc", ClientSecretSecret: "GH_SECRET", Scopes: []string{"user:email"}},
		{Type: IdentitySocialApple, ClientID: "com.acme.web", ClientSecretSecret: "APPLE_KEY", Scopes: []string{"name", "email"}, TeamID: "ABCDE12345", KeyID: "FGHIJ67890"},
	}
	return i
}

func TestShapeIdentity_AppleValidate(t *testing.T) {
	ok := appleIdentity()
	if err := ok.validate(nil); err != nil {
		t.Fatalf("apple with its ids: %v", err)
	}
	for name, mutate := range map[string]func(*ShapeIdentity){
		"no team id":      func(i *ShapeIdentity) { i.Social[1].TeamID = "" },
		"a short key id":  func(i *ShapeIdentity) { i.Social[1].KeyID = "FGHIJ" },
		"github's own id": func(i *ShapeIdentity) { i.Social[0].TeamID = "ABCDE12345" },
	} {
		i := appleIdentity()
		mutate(&i)
		if err := i.validate(nil); err == nil || !strings.Contains(err.Error(), "team_id") {
			t.Errorf("%s: err = %v, want one naming team_id", name, err)
		}
	}
}

// A shape recorded before Apple encodes, and so hashes, as it did.
func TestShapeIdentitySocial_AppleKeysAreOmittedForOthers(t *testing.T) {
	raw, err := json.Marshal(appleIdentity().Social[0])
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"type":"github","client_id":"Iv1.abc","client_secret_secret":"GH_SECRET","scopes":["user:email"]}`; string(raw) != want {
		t.Errorf("github encodes as %s, want %s", raw, want)
	}
}

func TestBundleReader_CheckIdentitySocialApple(t *testing.T) {
	apple, plain := appleIdentity(), appleIdentity()
	plain.Social = plain.Social[:1]
	both := []string{BundleFeatureIdentitySocialApple, CapabilityConvergesIdentitySocialApple}
	for name, tc := range map[string]struct {
		r       *BundleReader
		shape   Shape
		wantErr string
	}{
		"names neither":                   {&BundleReader{}, Shape{Identity: &apple}, both[0]},
		"decodes without converging":      {&BundleReader{Features: both[:1]}, Shape{Identity: &apple}, both[1]},
		"one of several identities":       {&BundleReader{}, Shape{Identities: []ShapeIdentity{plain, apple}}, both[0]},
		"decodes and converges":           {&BundleReader{Features: both}, Shape{Identity: &apple}, ""},
		"the machine ledger (nil reader)": {nil, Shape{Identity: &apple}, ""},
		"no apple needs nothing":          {&BundleReader{}, Shape{Identity: &plain}, ""},
	} {
		err := tc.r.CheckIdentitySocialApple(tc.shape)
		switch {
		case tc.wantErr == "" && err != nil:
			t.Errorf("%s: %v", name, err)
		case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr) || !strings.Contains(err.Error(), "Nothing was sent")):
			t.Errorf("%s: err = %v, want one naming %q and that nothing was sent", name, err, tc.wantErr)
		}
	}
}

func TestBundleReader_LimitStripsOnlyAppleForAnOlderReader(t *testing.T) {
	i := appleIdentity()
	got := (&BundleReader{Features: []string{BundleFeatureIdentitySignIn}}).limitIdentity(i)
	if len(got.Social) != 1 || got.Social[0].Type != IdentitySocialGitHub {
		t.Errorf("an older reader was sent social %+v, want GitHub alone", got.Social)
	}
	if len(i.Social) != 2 {
		t.Error("limiting changed its input")
	}
	if !slices.Contains(BundleDocFeatures(), BundleFeatureIdentitySocialApple) || slices.Contains(BundleDocFeatures(), CapabilityConvergesIdentitySocialApple) {
		t.Error("the decode feature is advertised with the pin; converging it is added by hand")
	}
}
