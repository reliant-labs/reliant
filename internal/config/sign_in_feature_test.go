package config

import (
	"fmt"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// signInConfigProto is the part of a scaffolded config proto features.sign_in
// reads: every SignInConfigFields field, declared.
func signInConfigProto() string {
	var b strings.Builder
	b.WriteString("syntax = \"proto3\";\npackage demo.config.v1;\nmessage AppConfig {\n  string jwt_issuer = 26;\n")
	for i, n := range SignInConfigFields {
		fmt.Fprintf(&b, "  string %s = %d;\n", n, 30+i)
	}
	b.WriteString("}\n")
	return b.String()
}

// A backend-only service — no identity.k, a config proto without the broker's
// fields — has no browser sign-in: sign_in derives OFF.
func TestDeriveFeatures_SignInOffForABackendOnlyService(t *testing.T) {
	root := serviceTree(t)
	write(t, root, "proto/demo/config/v1/config.proto", "syntax = \"proto3\";\nmessage AppConfig {\n  string jwt_issuer = 26;\n}\n")
	cfg := loadTree(t, root)
	if cfg.Features.SignInEnabled() {
		t.Fatal("sign_in must derive OFF with no identity.k and no sign-in config fields")
	}
}

// deploy/kcl/identity.k is the declaration of users: sign_in derives ON.
func TestDeriveFeatures_SignInOnWithIdentity(t *testing.T) {
	root := serviceTree(t)
	write(t, root, IdentityKCLRelPath, "import forge\n")
	if !loadTree(t, root).Features.SignInEnabled() {
		t.Fatal("sign_in must derive ON when deploy/kcl/identity.k exists")
	}
}

// A config proto declaring every broker field derives sign_in ON — every
// project scaffolded before the fields became conditional, and one that
// declares them later to grow a sign-in.
func TestDeriveFeatures_SignInOnWithBrokerFields(t *testing.T) {
	root := serviceTree(t)
	write(t, root, "proto/demo/config/v1/config.proto", signInConfigProto())
	if !loadTree(t, root).Features.SignInEnabled() {
		t.Fatal("sign_in must derive ON when a config proto declares every SignInConfigFields field")
	}
}

// One broker field is not the broker: the oidc_* fields alone describe a
// public PKCE client some other flow may use.
func TestDeriveFeatures_SignInNeedsEveryBrokerField(t *testing.T) {
	root := serviceTree(t)
	write(t, root, "proto/demo/config/v1/config.proto",
		"syntax = \"proto3\";\nmessage AppConfig {\n  string oidc_client_id = 30;\n  string oidc_redirect_uri = 31;\n}\n")
	if loadTree(t, root).Features.SignInEnabled() {
		t.Fatal("sign_in must stay OFF while some SignInConfigFields field is undeclared")
	}
}

// `features: {sign_in: false}` pins it off over the evidence, survives a
// write, and is a known key (validation accepts it).
func TestFeatures_PinSignInOff(t *testing.T) {
	root := serviceTree(t)
	write(t, root, IdentityKCLRelPath, "import forge\n")
	write(t, root, "proto/demo/config/v1/config.proto", signInConfigProto())
	cfg, err := loadTreeWith(t, root, "features:\n  sign_in: false\n")
	if err != nil {
		t.Fatalf("features.sign_in must be a known key: %v", err)
	}
	if cfg.Features.SignInEnabled() {
		t.Fatal("a pinned sign_in: false must win over identity.k and the broker fields")
	}
	if !cfg.Features.Pinned(FeatureSignIn) {
		t.Fatal("sign_in must report as pinned")
	}
	data, err := yaml.Marshal(NormalizeForWrite(cfg))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "sign_in: false") {
		t.Errorf("the sign_in pin must survive a write round-trip, got:\n%s", data)
	}
}

// A hand-built config (no tree to read) keeps the historical answer: a
// service has the sign-in stack.
func TestFeatures_SignInWithoutATree(t *testing.T) {
	var f FeaturesConfig
	if !f.SignInEnabled() {
		t.Fatal("a zero FeaturesConfig must resolve sign_in ON, as every feature but ingress and operators")
	}
	pinned, ok := f.Pin(FeatureSignIn, false)
	if !ok || pinned.SignInEnabled() {
		t.Fatal("Pin(sign_in, false) must turn it off")
	}
	if _, ok := pinned.EffectiveFeatures()[FeatureSignIn]; !ok {
		t.Fatal("EffectiveFeatures must list sign_in")
	}
}
