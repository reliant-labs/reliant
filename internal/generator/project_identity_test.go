package generator

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/codegen"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/configproto"
)

// TestProjectDeclaresIdentity pins how the regenerate lane reads "does this
// project have users?" back off the tree. deploy/kcl/identity.k is the
// declaration; without it, a dev env that still runs an identity provider (a
// project scaffolded before identity.k existed) keeps its compose IdP, and
// only a dev env that mentions none — what `--auth-mode none` writes — loses it.
func TestProjectDeclaresIdentity(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		identity bool
		devMainK string // "" writes no dev main.k
		want     bool
	}{
		{name: "identity.k declared", identity: true, devMainK: "x = 1\n", want: true},
		{name: "legacy: dev runs the zitadel host IdP", devMainK: "infra = [forge.HostInfra {name = \"idp\", engine = \"zitadel\"}]\n", want: true},
		{name: "legacy: dev binds the compose idp service", devMainK: "deploy = forge.Compose {service = \"idp\"}\n", want: true},
		{name: "no dev env to read", want: true},
		{name: "auth-mode none: no identity anywhere", devMainK: "# the dev identity provider, the IdP\nfrontends = []\n", want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			kcl := filepath.Join(dir, "deploy", "kcl")
			if err := os.MkdirAll(filepath.Join(kcl, "dev"), 0o755); err != nil {
				t.Fatal(err)
			}
			if tc.identity {
				if err := os.WriteFile(filepath.Join(kcl, "identity.k"), []byte("IDENTITY = 1\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if tc.devMainK != "" {
				if err := os.WriteFile(filepath.Join(kcl, "dev", "main.k"), []byte(tc.devMainK), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if got := projectDeclaresIdentity(dir); got != tc.want {
				t.Errorf("projectDeclaresIdentity = %v, want %v", got, tc.want)
			}
		})
	}
	if !projectDeclaresIdentity("") {
		t.Error(`projectDeclaresIdentity("") = false: with no tree to read, the IdP must be kept`)
	}
}

// TestDeclaresIdentityFollowsAuthNone pins the scaffold lane: a project with a
// frontend and a backend declares users unless it was created with
// --auth-mode none, and one with no frontend never does.
func TestDeclaresIdentityFollowsAuthNone(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		frontend string
		authNone bool
		want     bool
	}{
		{"frontend, native", "web", false, true},
		{"frontend, --auth-mode none", "web", true, false},
		{"no frontend", "", false, false},
	} {
		g := NewProjectGenerator("shop", t.TempDir(), "example.com/shop")
		g.ServiceName = "orders"
		g.FrontendName = tc.frontend
		g.AuthNone = tc.authNone
		if got := g.declaresIdentity(); got != tc.want {
			t.Errorf("%s: declaresIdentity = %v, want %v", tc.name, got, tc.want)
		}
		if err := g.generateKCLDeploy(); err != nil {
			t.Fatal(err)
		}
		dev, err := os.ReadFile(filepath.Join(g.Path, "deploy", "kcl", "dev", "main.k"))
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(string(dev), "\n"+codegen.AuthNoneDeclaration+"\n"); got != tc.authNone {
			t.Errorf("%s: explicit no-sign-in declaration = %v, want %v", tc.name, got, tc.authNone)
		}
		if tc.authNone && !strings.HasPrefix(string(dev), `"""`) {
			t.Error("the module docstring must stay first so KCL does not emit it as an output value")
		}
	}
}

// TestSignInFollowsIdentity pins the scaffold lane's browser sign-in: the
// config proto declares the login broker's fields, and idp-steps.yaml is
// written, exactly when the project declares users. A project with no
// frontend (an API called with bearer tokens and API keys), one created with
// --auth-mode none, and one created with --disable sign_in get neither, so
// the broker, its Sessions provider and the auth_sessions migration — each
// keyed on those fields — are never born. --disable sign_in leaves the API
// failing closed: unlike --auth-mode none it writes no no-sign-in declaration.
func TestSignInFollowsIdentity(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		frontend   string
		authNone   bool
		signInOff  bool
		wantSignIn bool
	}{
		{name: "frontend, native", frontend: "web", wantSignIn: true},
		{name: "frontend, --auth-mode none", frontend: "web", authNone: true},
		{name: "frontend, --disable sign_in", frontend: "web", signInOff: true},
		{name: "no frontend", frontend: ""},
		{name: "no frontend, --disable sign_in", frontend: "", signInOff: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g := NewProjectGenerator("shop", t.TempDir(), "example.com/shop")
			g.ServiceName = "orders"
			g.FrontendName = tc.frontend
			g.AuthNone = tc.authNone
			if tc.signInOff {
				g.Features = g.Features.With(config.FeatureSignIn, false)
				g.Features, _ = g.Features.Pin(config.FeatureSignIn, false)
			}
			if got := g.declaresIdentity(); got != tc.wantSignIn {
				t.Fatalf("declaresIdentity = %v, want %v", got, tc.wantSignIn)
			}
			if err := g.createConfigProto(); err != nil {
				t.Fatal(err)
			}
			proto, err := os.ReadFile(filepath.Join(g.Path, filepath.FromSlash(configproto.For(g.Name).RootPath())))
			if err != nil {
				t.Fatal(err)
			}
			for _, field := range config.SignInConfigFields {
				declared := regexp.MustCompile(`\b` + field + ` = \d+`).Match(proto)
				if declared != tc.wantSignIn {
					t.Errorf("config proto declares %s = %v, want %v", field, declared, tc.wantSignIn)
				}
			}
			for _, field := range []string{"jwt_issuer", "jwt_jwks_url", "cors_origins"} {
				if !strings.Contains(string(proto), field+" = ") {
					t.Errorf("config proto lost %s: bearer-token auth and CORS are not browser sign-in", field)
				}
			}
			if err := g.generateDockerCompose(); err != nil {
				t.Fatal(err)
			}
			_, statErr := os.Stat(filepath.Join(g.Path, "idp-steps.yaml"))
			if got := statErr == nil; got != tc.wantSignIn {
				t.Errorf("idp-steps.yaml written = %v, want %v", got, tc.wantSignIn)
			}
			if err := g.generateKCLDeploy(); err != nil {
				t.Fatal(err)
			}
			dev, err := os.ReadFile(filepath.Join(g.Path, "deploy", "kcl", "dev", "main.k"))
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(string(dev), "\n"+codegen.AuthNoneDeclaration+"\n"); got != tc.authNone {
				t.Errorf("no-sign-in declaration = %v, want %v: only --auth-mode none makes rpcs public", got, tc.authNone)
			}
		})
	}
}
