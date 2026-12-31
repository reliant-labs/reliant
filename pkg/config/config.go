// Package config re-exports the two functions of internal/config that
// control-plane's tests call, because another module cannot import internal/.
// Its only users are control-plane's
// internal/deploy/{gtm_assets_enabled_test,prod_gtm_allowlist_render_test,reliant_env_schema_render_test}.go.
// Code in this module imports internal/config.
//
// Its Go API is not a v1 compatibility surface (reliant.md): it may change in
// a minor, and the control-plane pin bump that takes the change fixes the
// importers.
package config

import (
	forgeconfig "github.com/reliant-labs/forge/pkg/config"

	"github.com/reliant-labs/reliant/internal/config"
)

// Roots is every server root and the environment it reads.
func Roots() []forgeconfig.Root { return config.Roots() }

// RootNamed is the root called name, as Roots has it.
func RootNamed(name string) (forgeconfig.Root, bool) { return config.RootNamed(name) }
