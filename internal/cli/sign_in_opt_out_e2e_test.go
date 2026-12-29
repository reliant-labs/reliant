//go:build e2e

package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/configproto"
	"github.com/reliant-labs/forge/internal/templates"
)

// assertNoBrowserSignInE2E asserts projectDir carries none of forge's browser
// sign-in: no login broker, no Sessions provider or broker mount in
// providers.go, no auth_sessions migration, no idp-steps.yaml and none of the
// broker's config fields.
func assertNoBrowserSignInE2E(t *testing.T, projectDir string) {
	t.Helper()
	for _, rel := range []string{"internal/app/login_broker.go", "idp-steps.yaml", "deploy/kcl/identity.k"} {
		if _, err := os.Stat(filepath.Join(projectDir, filepath.FromSlash(rel))); err == nil {
			t.Errorf("a project with no browser sign-in was handed %s", rel)
		}
	}
	providers := readFileE2E(t, filepath.Join(projectDir, "internal", "app", "providers.go"))
	for _, s := range []string{"NewSessions", "RegisterLoginBroker", "LoginBrokerConfigured"} {
		if strings.Contains(providers, s) {
			t.Errorf("providers.go wires %s in a project with no browser sign-in", s)
		}
	}
	if migs, _ := filepath.Glob(filepath.Join(projectDir, "db", "migrations", "*_create_auth_sessions.up.sql")); len(migs) > 0 {
		t.Errorf("a project with no browser sign-in was handed %v", migs)
	}
	if config.DeclaresSignInConfigFields(projectDir) {
		t.Error("the config proto declares the login broker's fields")
	}
}

// signInFieldsBlockE2E is the browser sign-in field block config.proto.tmpl
// declares for a project with users, as a project adding sign-in later copies
// it: everything from the OIDC section to the token validator's roles section.
func signInFieldsBlockE2E(t *testing.T) string {
	t.Helper()
	full, err := templates.ProjectTemplates().Render("config.proto.tmpl", configproto.For("x").TemplateData("example.com/x"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(full)
	start := strings.Index(s, "  // ── OIDC browser sign-in")
	end := strings.Index(s, "  // ── Roles and key fallback")
	if start < 0 || end < start {
		t.Fatalf("config.proto.tmpl no longer has the sign-in section markers this test copies between")
	}
	return s[start:end]
}

// growBrowserSignInE2E gives a project born with no frontend forge's browser
// sign-in, the way TestE2EBackendOnlyGrowsSignIn proves a project grows it:
// declare the broker's config fields, generate (which births the broker),
// then rescaffold providers.go (the Sessions provider, the broker's mount and
// the auth_sessions migration). The sign-in e2e tests drive that server.
func growBrowserSignInE2E(t *testing.T, forgeBin, projectDir, projectName string) {
	t.Helper()
	protoPath := filepath.Join(projectDir, filepath.FromSlash(configproto.For(projectName).RootPath()))
	proto := readFileE2E(t, protoPath)
	const anchor = "  // ── Roles and key fallback"
	if !strings.Contains(proto, anchor) {
		t.Fatalf("the scaffolded config proto has no %q to declare the sign-in fields at:\n%s", anchor, proto)
	}
	proto = strings.Replace(proto, anchor, signInFieldsBlockE2E(t)+anchor, 1)
	if err := os.WriteFile(protoPath, []byte(proto), 0o644); err != nil {
		t.Fatal(err)
	}
	runCmdTimeout(t, projectDir, 10*time.Minute, forgeBin, "generate")
	if err := os.Remove(filepath.Join(projectDir, "internal", "app", "providers.go")); err != nil {
		t.Fatal(err)
	}
	runCmdTimeout(t, projectDir, 10*time.Minute, forgeBin, "project", "rescaffold", filepath.Join("internal", "app", "providers.go"))
}

// TestE2EBackendOnlyGrowsSignIn is a project born with no frontend: it has
// none of forge's browser sign-in, says so in `forge project features`, and
// can still grow it — declaring the broker's config fields makes the next
// `forge generate` birth internal/app/login_broker.go, and `forge project
// rescaffold internal/app/providers.go` writes the Sessions provider, the
// broker's mount and the auth_sessions migration. The tree builds at every
// step. (Bearer-token and API-key auth on such a project are proven over real
// HTTP by TestE2EScaffoldAPIKeyAuth.)
func TestE2EBackendOnlyGrowsSignIn(t *testing.T) {
	t.Parallel() // independent project in its own t.TempDir; binary shared via sync.Once
	forgeBin := buildforgeBinary(t)
	projectDir := newProjectFromSharedE2E(t, forgeBin, widgetServiceProjectE2E)

	assertNoBrowserSignInE2E(t, projectDir)
	features := runCmdKeep(t, projectDir, forgeBin, "project", "features")
	if !regexp.MustCompile(`\[ \] sign_in\s+\(no deploy/kcl/identity\.k`).MatchString(features) {
		t.Errorf("forge project features must show sign_in derived off:\n%s", features)
	}

	// Add sign-in: declare the fields, as the auth skill says.
	protoPath := filepath.Join(projectDir, filepath.FromSlash(configproto.For("widgetapp").RootPath()))
	proto := readFileE2E(t, protoPath)
	const anchor = "  // ── Roles and key fallback"
	if !strings.Contains(proto, anchor) {
		t.Fatalf("the scaffolded config proto has no %q to declare the sign-in fields at:\n%s", anchor, proto)
	}
	proto = strings.Replace(proto, anchor, signInFieldsBlockE2E(t)+anchor, 1)
	if err := os.WriteFile(protoPath, []byte(proto), 0o644); err != nil {
		t.Fatal(err)
	}
	runCmdTimeout(t, projectDir, 10*time.Minute, forgeBin, "generate")
	assertPathExistsE2E(t, filepath.Join(projectDir, "internal", "app", "login_broker.go"))
	features = runCmdKeep(t, projectDir, forgeBin, "project", "features")
	if !regexp.MustCompile(`\[x\] sign_in`).MatchString(features) {
		t.Errorf("declaring the broker's fields must derive sign_in on:\n%s", features)
	}
	runCmdTimeout(t, projectDir, 10*time.Minute, "go", "build", "./...")

	// providers.go was born without the mount; rescaffolding it writes it.
	if err := os.Remove(filepath.Join(projectDir, "internal", "app", "providers.go")); err != nil {
		t.Fatal(err)
	}
	runCmdTimeout(t, projectDir, 10*time.Minute, forgeBin, "project", "rescaffold", filepath.Join("internal", "app", "providers.go"))
	providers := readFileE2E(t, filepath.Join(projectDir, "internal", "app", "providers.go"))
	for _, s := range []string{"NewSessions", "RegisterLoginBroker"} {
		if !strings.Contains(providers, s) {
			t.Errorf("a rescaffolded providers.go in a project with the broker's fields must wire %s:\n%s", s, providers)
		}
	}
	if migs, _ := filepath.Glob(filepath.Join(projectDir, "db", "migrations", "*_create_auth_sessions.up.sql")); len(migs) != 1 {
		t.Errorf("rescaffolding providers.go with Sessions must write the auth_sessions migration, got %v", migs)
	}
	runCmdTimeout(t, projectDir, 10*time.Minute, forgeBin, "generate")
	runCmdTimeout(t, projectDir, 10*time.Minute, "go", "build", "./...")
}

// TestE2EPinnedSignInOffBirthsNoBroker is features.sign_in pinned off on a
// project whose config DOES declare the broker's fields: `forge generate`
// births neither the broker nor its Sessions provider, and says nothing it
// did not do.
func TestE2EPinnedSignInOffBirthsNoBroker(t *testing.T) {
	t.Parallel() // independent project in its own t.TempDir; binary shared via sync.Once
	forgeBin := buildforgeBinary(t)
	projectDir := newProjectFromSharedE2E(t, forgeBin, widgetServiceProjectE2E)

	protoPath := filepath.Join(projectDir, filepath.FromSlash(configproto.For("widgetapp").RootPath()))
	proto := readFileE2E(t, protoPath)
	proto = strings.Replace(proto, "  // ── Roles and key fallback", signInFieldsBlockE2E(t)+"  // ── Roles and key fallback", 1)
	if err := os.WriteFile(protoPath, []byte(proto), 0o644); err != nil {
		t.Fatal(err)
	}
	forgeYAML := filepath.Join(projectDir, "forge.yaml")
	if err := os.WriteFile(forgeYAML, []byte(readFileE2E(t, forgeYAML)+"features:\n  sign_in: false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// providers.go is re-born under the pin: no Sessions, no mount.
	if err := os.Remove(filepath.Join(projectDir, "internal", "app", "providers.go")); err != nil {
		t.Fatal(err)
	}
	runCmdTimeout(t, projectDir, 10*time.Minute, forgeBin, "project", "rescaffold", filepath.Join("internal", "app", "providers.go"))
	out := runCmdKeep(t, projectDir, forgeBin, "generate")
	if strings.Contains(out, "login_broker.go") {
		t.Errorf("generate under features.sign_in: false mentions login_broker.go:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(projectDir, "internal", "app", "login_broker.go")); err == nil {
		t.Error("features.sign_in: false must keep the login broker from being born")
	}
	providers := readFileE2E(t, filepath.Join(projectDir, "internal", "app", "providers.go"))
	for _, s := range []string{"NewSessions", "RegisterLoginBroker"} {
		if strings.Contains(providers, s) {
			t.Errorf("providers.go wires %s under features.sign_in: false", s)
		}
	}
	runCmdTimeout(t, projectDir, 10*time.Minute, "go", "build", "./...")
}

// TestE2EFrontendProjectKeepsBrowserSignIn is the other side: a project born
// with a service and a frontend declares users, so it gets all of forge's
// browser sign-in — the identity, the broker's config fields, the broker, its
// Sessions provider and mount, the auth_sessions migration and idp-steps.yaml.
func TestE2EFrontendProjectKeepsBrowserSignIn(t *testing.T) {
	t.Parallel() // reads the shared project only
	forgeBin := buildforgeBinary(t)
	projectDir := sharedProjectE2E(t, forgeBin, dashboardCatalogProjectE2E)

	for _, rel := range []string{"internal/app/login_broker.go", "idp-steps.yaml", "deploy/kcl/identity.k"} {
		assertPathExistsE2E(t, filepath.Join(projectDir, filepath.FromSlash(rel)))
	}
	if !config.DeclaresSignInConfigFields(projectDir) {
		t.Error("a project with a frontend must declare the login broker's config fields")
	}
	providers := readFileE2E(t, filepath.Join(projectDir, "internal", "app", "providers.go"))
	for _, s := range []string{"NewSessions", "RegisterLoginBroker"} {
		if !strings.Contains(providers, s) {
			t.Errorf("providers.go of a project with a frontend must wire %s", s)
		}
	}
	if migs, _ := filepath.Glob(filepath.Join(projectDir, "db", "migrations", "*_create_auth_sessions.up.sql")); len(migs) != 1 {
		t.Errorf("a project with a frontend and a database must get the auth_sessions migration, got %v", migs)
	}
}
