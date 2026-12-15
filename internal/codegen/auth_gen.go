package codegen

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/reliant-labs/forge/internal/checksums"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/templates"
)

// AuthSetupTemplateData is the data shape for the owned internal/app/auth.go
// scaffold (app-auth.go.tmpl).
type AuthSetupTemplateData struct {
	Module string
	// ConfigImport is the import path of the project's config package;
	// GenerateAuthSetupData fills it from the project's layout when unset.
	ConfigImport string
	// Graph renders the composition-graph form: APIKeyValidator takes the
	// serving pool (*DB), not the legacy *Infra.
	Graph       bool
	HasDatabase bool
	// AuthConfigType is the config-package type SetupAuth reads its jwt_*
	// settings from — the config that declares them (ConfigDeclaring): ""
	// is the root config, Config.
	AuthConfigType string
	// NoJWTConfig is true when no config the binary loads declares them:
	// SetupAuth then builds no validator, and a root that reaches the user
	// authenticator refuses to start until one is written.
	NoJWTConfig bool
}

// GenerateAuthSetup scaffolds internal/app/auth.go ONCE — the OWNED,
// user-editable SetupAuth() that picks the request authenticator in CODE
// (default: a JWT validator built from the typed config's jwt_* fields). It
// replaces the retired forge-owned auth_gen.go validator codegen:
// authentication is a code-wiring choice (which validator) reading
// per-deployment values that are ordinary config fields, not a static
// forge.yaml block.
//
// Scaffold-once, never overwritten after first emit (os.Stat guard) — the
// user owns the bytes. The generated cmd serve wiring calls app.SetupAuth
// and threads the returned validator into the auth interceptor.
func GenerateAuthSetup(modulePath, projectDir string) (bool, error) {
	return GenerateAuthSetupData(projectDir, AuthSetupTemplateData{Module: modulePath})
}

// GenerateAuthSetupData is GenerateAuthSetup with the whole template input:
// a project in graph mode passes Graph and HasDatabase.
//
// The bool reports whether this call created the file: false when the
// scaffold-once guard declined (the file exists, or was deleted on purpose),
// so a caller never prints "Scaffolded" for a file it did not write.
func GenerateAuthSetupData(projectDir string, data AuthSetupTemplateData) (bool, error) {
	appDir := filepath.Join(projectDir, "internal", "app")
	path := filepath.Join(appDir, "auth.go")
	rel := filepath.Join("internal", "app", "auth.go")
	if !checksums.ScaffoldOnceDecision(projectDir, rel) {
		// Scaffold-once, user-owned — never clobber an existing copy, and
		// never resurrect a deleted one. A project that wires auth its own
		// way (or has no auth surface at all) deletes this file and it
		// stays gone.
		return false, nil
	}
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		return false, fmt.Errorf("create internal/app dir: %w", err)
	}
	if data.ConfigImport == "" {
		data.ConfigImport = config.GoLayoutFor(projectDir).ConfigImport(data.Module)
	}
	content, err := templates.ProjectTemplates().Render("app-auth.go.tmpl", data)
	if err != nil {
		return false, fmt.Errorf("render app-auth.go.tmpl: %w", err)
	}
	if err := writeUserScaffold(path, content); err != nil {
		return false, err
	}
	checksums.RecordScaffold(projectDir, rel)
	return true, nil
}
