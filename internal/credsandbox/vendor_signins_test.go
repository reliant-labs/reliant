// Copyright (c) 2026 Reliant Labs

package credsandbox

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
)

// Gemini CLI's, Cursor Agent's and Copilot CLI's sign-ins are hidden like
// Claude's and Codex's.
func TestDefaultPlan_HidesVendorSignIns(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("FORGE_HOME", "")
	p := DefaultPlan()

	for _, rel := range []string{".gemini", ".cursor/cli-config.json", ".cursor/mcp.json", ".config/cursor", ".copilot"} {
		assert.Contains(t, p.Hide, filepath.Join(home, rel))
	}
	assert.Empty(t, p.DeprecatedReadable, "deprecated: never set")
}
