// Copyright (c) 2026 Reliant Labs

package credsandbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
}

// Helm's chart repositories stay readable until a later release: named in the
// plan for the notice, and neither hidden nor frozen.
func TestDefaultPlan_DeprecatedReadableIsNamedNotHidden(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("FORGE_HOME", "")
	p := DefaultPlan()

	repos := filepath.Join(home, ".config/helm/repositories.yaml")
	assert.Equal(t, []string{repos}, p.DeprecatedReadable)
	for _, list := range [][]string{p.Hide, p.ReadOnly, p.Seal} {
		assert.NotContains(t, list, repos)
	}
	assert.Contains(t, p.Hide, filepath.Join(home, ".config/helm/registry"), "Helm's registry logins are hidden")
}

func TestDeprecatedReadableNotice(t *testing.T) {
	assert.Empty(t, DeprecatedReadableNotice(nil), "nothing there: nothing to say")
	notice := DeprecatedReadableNotice([]string{"/h/.config/helm/repositories.yaml"})
	assert.Contains(t, notice, "a later release hides /h/.config/helm/repositories.yaml from credentials: none steps")
	assert.Equal(t, 1, strings.Count(notice, "\n"), "one line")

	_, link, found := strings.Cut(strings.TrimSpace(notice), "https://docs.reliantlabs.io/")
	page, section, _ := strings.Cut(link, "#")
	require.True(t, found, notice)
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", filepath.FromSlash(page)+".mdx"))
	require.NoError(t, err, "the page the notice links to")
	assert.Contains(t, strings.ToLower(string(raw)), "\n## "+strings.ReplaceAll(section, "-", " ")+"\n", "and its section")
}
