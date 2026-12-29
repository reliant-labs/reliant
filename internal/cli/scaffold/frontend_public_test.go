package scaffold

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/codegen"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/configproto"
	"github.com/reliant-labs/forge/internal/generator"
	"github.com/reliant-labs/forge/internal/templates"
)

// writeDevMainK drops a deploy/kcl/dev/main.k rendered with or without the
// frontend/IdP wiring, i.e. the dev env of a project created with or without
// --frontend.
func writeDevMainK(t *testing.T, root string, withIDP bool) {
	t.Helper()
	dir := filepath.Join(root, "deploy", "kcl", "dev")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	content := renderNoFrontendEnv(t, "kcl/dev/main.k.tmpl", "dev")
	if withIDP {
		// The same declaration the HasFrontend template renders.
		content += "\n_idp = forge.HostInfra {\n    engine = \"zitadel\"\n    port = 8080\n}\n"
	}
	if err := os.WriteFile(filepath.Join(dir, "main.k"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestRunAddFrontend_NoIdPScaffoldsPublicFrontend is the regression guard for
// "every page redirects to /auth/sign-in": a frontend added to a project whose
// dev env declares no identity provider shipped the native sign-in guard, and
// nothing in that project can complete a sign-in. It must come out public.
func TestRunAddFrontend_NoIdPScaffoldsPublicFrontend(t *testing.T) {
	skipNpmInstall(t)
	dir := withTempProject(t, freshServiceForgeYAML)
	markServiceProject(t, dir)
	writeDevMainK(t, dir, false)

	if err := runFrontend(context.Background(), testFactory(), frontendArgs{name: "web"}); err != nil {
		t.Fatalf("runFrontend: %v", err)
	}

	providers, err := os.ReadFile(filepath.Join(dir, "frontends", "web", "src", "app", "providers.tsx"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(providers), `from "@/lib/auth/route-guard"`) || strings.Contains(string(providers), "<AppRouteGuard>") {
		t.Errorf("a project with no IdP must get a public frontend — providers.tsx still mounts RouteGuard")
	}
	if _, err := os.Stat(filepath.Join(dir, "frontends", "web", "src", "app", "auth")); !os.IsNotExist(err) {
		t.Errorf("a public frontend must not ship /auth sign-in screens (stat err = %v)", err)
	}
	// The choice is visible in the files (no route guard, no /auth screens),
	// not in forge.yaml: nothing is written there, and the frontend is derived
	// from frontends/web on disk.
	raw, err := os.ReadFile(filepath.Join(dir, "forge.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, removed := range []string{"auth_mode", "frontends:", "features:", "stack:"} {
		if strings.Contains(string(raw), removed) {
			t.Errorf("scaffolding a frontend must not write %q into forge.yaml:\n%s", removed, raw)
		}
	}
	cfg, err := generator.ReadProjectConfig(filepath.Join(dir, "forge.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Frontends) != 1 || cfg.Frontends[0].Name != "web" {
		t.Errorf("the scaffolded frontend must be derived from frontends/web, got %+v", cfg.Frontends)
	}
}

// TestRunAddFrontend_WithIdPKeepsTheSignInGate is the counterweight: a
// project that declares a dev IdP keeps the gated native frontend.
func TestRunAddFrontend_WithIdPKeepsTheSignInGate(t *testing.T) {
	skipNpmInstall(t)
	dir := withTempProject(t, freshServiceForgeYAML)
	markServiceProject(t, dir)
	writeDevMainK(t, dir, true)

	if err := runFrontend(context.Background(), testFactory(), frontendArgs{name: "web"}); err != nil {
		t.Fatalf("runFrontend: %v", err)
	}
	providers, err := os.ReadFile(filepath.Join(dir, "frontends", "web", "src", "app", "providers.tsx"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(providers), "<AppRouteGuard>") {
		t.Errorf("a project with a dev IdP must keep the sign-in gate")
	}
	if _, err := os.Stat(filepath.Join(dir, "frontends", "web", "src", "app", "auth", "sign-in", "page.tsx")); err != nil {
		t.Errorf("gated frontend must ship its sign-in screen: %v", err)
	}
}

func TestRunAddFrontend_PublicMobile(t *testing.T) {
	for _, scenario := range []string{"auth none", "sign_in disabled", "app without sign_in"} {
		t.Run(scenario, func(t *testing.T) {
			skipNpmInstall(t)
			dir := withTempProject(t, freshServiceForgeYAML)
			markServiceProject(t, dir)
			writeDevMainK(t, dir, false)
			path := filepath.Join(dir, "deploy", "kcl", "dev", "main.k")
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			extra := codegen.AuthNoneDeclaration
			if scenario == "sign_in disabled" {
				extra = ""
				if err := os.WriteFile(filepath.Join(dir, "forge.yaml"), []byte(freshServiceForgeYAML+"features:\n  sign_in: false\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "app without sign_in" {
				extra = `_mobile_app = forge.ClientApp { name = "demo-mobile", platform = "react-native", app_id = "com.demo.mobile", frontend = "mobile" }`
			}
			if err := os.WriteFile(path, append(raw, []byte("\n"+extra+"\n")...), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := runFrontend(context.Background(), testFactory(), frontendArgs{name: "mobile", kind: "mobile"}); err != nil {
				t.Fatal(err)
			}
			for _, rel := range []string{"app/_layout.tsx", "src/lib/auth/context.tsx"} {
				b, err := os.ReadFile(filepath.Join(dir, "frontends", "mobile", rel))
				if err != nil {
					t.Fatal(err)
				}
				for _, forbidden := range []string{"AuthGate", "signInWithHandoff", "fetchSessionIdentity", "signOutOfBroker", "loadSession"} {
					if strings.Contains(string(b), forbidden) {
						t.Errorf("%s contains %s in public app", rel, forbidden)
					}
				}
			}
			providerTest, err := os.ReadFile(filepath.Join(dir, "frontends/mobile/tests/auth-provider.test.tsx"))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(providerTest), "account-a") || !strings.Contains(string(providerTest), "stays signed out without storage or broker calls") {
				t.Error("public app must emit the no-op provider test, not the authenticated provider test")
			}
			for _, rel := range []string{"frontends/mobile/app/sign-in.tsx", "deploy/kcl/identity.k", "internal/app/login_broker.go"} {
				if _, err := os.Stat(filepath.Join(dir, rel)); !os.IsNotExist(err) {
					t.Errorf("public app unexpectedly has %s: %v", rel, err)
				}
			}
		})
	}
}

func TestRunAddFrontend_FreshMobile(t *testing.T) {
	skipNpmInstall(t)
	dir := withTempProject(t, freshServiceForgeYAML)
	markServiceProject(t, dir)
	writeDevMainK(t, dir, false)
	// A backend-only project's schema and root config exist before the first frontend.
	if err := os.MkdirAll(filepath.Join(dir, "db", "migrations"), 0o755); err != nil {
		t.Fatal(err)
	}
	layout := configproto.For("demo")
	data := layout.TemplateData("github.com/example/demo")
	data.NoSignIn = true
	body, err := templates.ProjectTemplates().Render("config.proto.tmpl", data)
	if err != nil {
		t.Fatal(err)
	}
	protoPath := filepath.Join(dir, layout.RootPath())
	if err := os.MkdirAll(filepath.Dir(protoPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(protoPath, body, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runFrontend(t.Context(), testFactory(), frontendArgs{name: "mobile", kind: "mobile"}); err != nil {
		t.Fatal(err)
	}
	for rel, wants := range map[string][]string{
		"deploy/kcl/dev/main.k":                         {`type = "rn"`, "forge.ClientApp", "sign_in = True"},
		"frontends/mobile/src/lib/auth/context.tsx":     {"signInWithHandoff", "fetchSessionIdentity"},
		"deploy/kcl/identity.k":                         {""},
		"idp-steps.yaml":                                {""},
		"frontends/mobile/tests/auth-provider.test.tsx": {"account-a", "fs_account_b"},
	} {
		raw, err := os.ReadFile(filepath.Join(dir, rel))
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range wants {
			if !strings.Contains(string(raw), want) {
				t.Errorf("%s missing %q", rel, want)
			}
		}
	}
	if !config.DeclaresSignInConfigFields(dir) {
		t.Error("mobile scaffold did not grow the broker config fields")
	}
}

// Run the emitted provider regression with the real mobile Jest configuration.
func TestRunAddFrontend_PublicMobileProviderSuite(t *testing.T) {
	if testing.Short() {
		t.Skip("installs mobile dependencies and runs generated Jest tests; runs in full mode")
	}
	if _, err := exec.LookPath("pnpm"); err != nil {
		t.Skip("pnpm not on PATH")
	}
	for _, scenario := range []string{"auth none", "sign_in disabled", "app without sign_in"} {
		t.Run(scenario, func(t *testing.T) {
			skipNpmInstall(t)
			dir := withTempProject(t, freshServiceForgeYAML)
			markServiceProject(t, dir)
			writeDevMainK(t, dir, false)
			path := filepath.Join(dir, "deploy/kcl/dev/main.k")
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			extra := codegen.AuthNoneDeclaration
			if scenario == "sign_in disabled" {
				extra = ""
				if err := os.WriteFile(filepath.Join(dir, "forge.yaml"), []byte(freshServiceForgeYAML+"features:\n  sign_in: false\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "app without sign_in" {
				extra = `_mobile_app = forge.ClientApp { name = "demo-mobile", platform = "react-native", app_id = "com.demo.mobile", frontend = "mobile" }`
			}
			if err := os.WriteFile(path, append(raw, []byte("\n"+extra+"\n")...), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := runFrontend(t.Context(), testFactory(), frontendArgs{name: "mobile", kind: "mobile"}); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
			defer cancel()
			for _, args := range [][]string{
				{"install", "--ignore-scripts"},
				{"test", "--runInBand", "tests/auth-provider.test.tsx"},
			} {
				cmd := exec.CommandContext(ctx, "pnpm", args...)
				cmd.Dir = filepath.Join(dir, "frontends", "mobile")
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("pnpm %v: %v\n%s", args, err, out)
				}
			}
		})
	}
}

// An explicit --auth-mode always wins over the IdP-derived default.
func TestResolveFrontendAuthMode_ExplicitWins(t *testing.T) {
	root := t.TempDir()
	writeDevMainK(t, root, false)
	if got := resolveFrontendAuthMode(root, authModeNative); got != authModeNative {
		t.Errorf("explicit native = %q", got)
	}
	writeDevMainK(t, root, true)
	if got := resolveFrontendAuthMode(root, authModeNone); got != authModeNone {
		t.Errorf("explicit none = %q", got)
	}
	if got := resolveFrontendAuthMode(root, ""); got != authModeNative {
		t.Errorf("default with IdP = %q, want native", got)
	}
}

// A commented-out engine line is not a declaration.
func TestProjectDeclaresDevIDP_IgnoresComments(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "deploy", "kcl", "dev")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.k"), []byte("#  engine = \"zitadel\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if projectDeclaresDevIDP(root) {
		t.Error("a commented engine line must not count as a declared IdP")
	}
}
