package release

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func validProtection() ShapeProtection {
	return ShapeProtection{
		Target: "web", Modes: []string{ProtectionBypassToken, ProtectionOrgMembers},
		SessionHours: 168, Source: ProtectionSourcePreviewDefault,
	}
}

// TestValidateProtection: every rule the KCL schema holds a declaration to is
// held again on the shape, for a shape that reached a reader some other way.
func TestValidateProtection(t *testing.T) {
	password := validProtection()
	password.Modes, password.PasswordSecret, password.ExemptPaths, password.Source =
		[]string{ProtectionOrgMembers, ProtectionPassword}, "SITE_PASSWORD", []string{"/webhooks"}, ProtectionSourceDeclared
	if err := validateProtection([]ShapeProtection{validProtection(), func() ShapeProtection { p := password; p.Target = "admin"; return p }()}); err != nil {
		t.Fatalf("valid protection refused: %v", err)
	}
	cases := map[string]struct {
		edit func(*ShapeProtection)
		want string
	}{
		"no target":             {func(p *ShapeProtection) { p.Target = "" }, "is not a workload or frontend name"},
		"no modes":              {func(p *ShapeProtection) { p.Modes = nil }, "has no modes"},
		"unknown mode":          {func(p *ShapeProtection) { p.Modes = []string{"sso"} }, `mode "sso"`},
		"duplicate mode":        {func(p *ShapeProtection) { p.Modes = []string{ProtectionOrgMembers, ProtectionOrgMembers} }, "twice"},
		"password mode, no key": {func(p *ShapeProtection) { p.Modes = []string{ProtectionPassword} }, "password_secret is set exactly when"},
		"key, no password mode": {func(p *ShapeProtection) { p.PasswordSecret = "X" }, "password_secret is set exactly when"},
		"exempt root":           {func(p *ShapeProtection) { p.ExemptPaths = []string{"/"} }, `exempt path "/"`},
		"exempt relative":       {func(p *ShapeProtection) { p.ExemptPaths = []string{"hooks"} }, `exempt path "hooks"`},
		"no session":            {func(p *ShapeProtection) { p.SessionHours = 0 }, "session_hours 0"},
		"session too long":      {func(p *ShapeProtection) { p.SessionHours = MaxProtectionSessionHours + 1 }, "session_hours 721"},
		"unknown source":        {func(p *ShapeProtection) { p.Source = "" }, "source"},
	}
	for name, tc := range cases {
		p := validProtection()
		tc.edit(&p)
		err := validateProtection([]ShapeProtection{p})
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: validateProtection = %v, want ErrInvalid naming %q", name, err, tc.want)
		}
	}
	if err := validateProtection([]ShapeProtection{validProtection(), validProtection()}); err == nil || !strings.Contains(err.Error(), `names "web" twice`) {
		t.Errorf("duplicate target: %v, want a refusal", err)
	}
	if err := (Shape{Kind: EnvPreview, Protection: []ShapeProtection{{Target: "web"}}}).Validate(); !errors.Is(err, ErrInvalid) {
		t.Errorf("Shape.Validate does not hold protection to the rules: %v", err)
	}
}

// TestCanonicalProtection: two producers listing the same gates in another
// order hash the same, and the input is not modified.
func TestCanonicalProtection(t *testing.T) {
	in := []ShapeProtection{
		{Target: "web", Modes: []string{ProtectionOrgMembers, ProtectionBypassToken}, ExemptPaths: []string{"/z", "/a"}, SessionHours: 1, Source: ProtectionSourceDeclared},
		{Target: "api", Modes: []string{ProtectionOrgMembers}, ExemptPaths: []string{}, SessionHours: 1, Source: ProtectionSourceDeclared},
	}
	got := (Shape{Protection: in}).Canonical().Protection
	want := []ShapeProtection{
		{Target: "api", Modes: []string{ProtectionOrgMembers}, SessionHours: 1, Source: ProtectionSourceDeclared},
		{Target: "web", Modes: []string{ProtectionBypassToken, ProtectionOrgMembers}, ExemptPaths: []string{"/a", "/z"}, SessionHours: 1, Source: ProtectionSourceDeclared},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Canonical = %+v, want %+v", got, want)
	}
	if in[0].Target != "web" || in[0].Modes[0] != ProtectionOrgMembers || in[0].ExemptPaths[0] != "/z" {
		t.Errorf("Canonical modified its input: %+v", in)
	}
	if got := (Shape{}).Canonical().Protection; got != nil {
		t.Errorf("no protection canonicalized to %+v, want nil", got)
	}
}

// TestBundleReader_LimitShapeProtection: a reader that does not decode the
// key is sent the shape without it — it serves the env public, as it always
// did — and the declaration it was cut from keeps it. Decoding is a document
// feature; enforcing is a capability the control plane adds by hand, so it is
// never in BundleDocFeatures.
func TestBundleReader_LimitShapeProtection(t *testing.T) {
	s := Shape{Kind: EnvPreview, Protection: []ShapeProtection{validProtection()}}
	if got := (&BundleReader{Features: []string{}}).LimitShape(s).Protection; got != nil {
		t.Errorf("LimitShape for a reader without %s kept protection: %+v", BundleFeatureProtection, got)
	}
	if len(s.Protection) != 1 {
		t.Errorf("LimitShape modified its input: %+v", s.Protection)
	}
	if got := (&BundleReader{Features: []string{BundleFeatureProtection}}).LimitShape(s).Protection; len(got) != 1 {
		t.Errorf("LimitShape for a reader with %s dropped protection: %+v", BundleFeatureProtection, got)
	}
	if !s.HasOptionalParts() {
		t.Error("a shape carrying protection reports no optional parts, so it would be sent without asking the reader")
	}
	if !slices.Contains(BundleDocFeatures(), BundleFeatureProtection) {
		t.Errorf("BundleDocFeatures does not name %s", BundleFeatureProtection)
	}
	if slices.Contains(BundleDocFeatures(), CapabilityEnforcesProtection) {
		t.Errorf("BundleDocFeatures names %s: a pin bump would claim a gate the proxy does not run", CapabilityEnforcesProtection)
	}
}
