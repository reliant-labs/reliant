package catalog

import (
	"os"
	"path/filepath"
	"testing"

	skillscore "github.com/reliant-labs/reliant/internal/skills/core"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A reliant skill may declare forge's `keywords:` list; strict scopes accept
// it as a known field.
func TestParseSkillMarkdown_Keywords(t *testing.T) {
	def, err := ParseSkillMarkdown("/tmp/uptime/SKILL.md", skillscore.ScopeProject, []byte(`---
name: uptime
description: Probe a URL.
keywords:
  - pingdom
  - "  is my site down "
  - ""
---
# Uptime`))
	require.NoError(t, err)
	assert.Equal(t, []string{"pingdom", "is my site down"}, def.Keywords)

	def, err = ParseSkillMarkdown("/tmp/uptime/SKILL.md", skillscore.ScopeProject, []byte(`---
name: uptime
description: Probe a URL.
---
# Uptime`))
	require.NoError(t, err)
	assert.Nil(t, def.Keywords, "a skill without keywords has none")
}

// A keywords value of another shape never fails a skill: before the field
// existed it was an unknown key a lenient (Claude, Codex) scope ignored.
func TestParseSkillMarkdown_KeywordsOfAnyShapeNeverFail(t *testing.T) {
	for name, value := range map[string]string{
		"scalar":  "keywords: pingdom",
		"mapping": "keywords:\n  a: b",
		"null":    "keywords:",
		"nested":  "keywords:\n  - [a, b]\n  - pingdom",
	} {
		for _, scope := range []skillscore.Scope{skillscore.ScopeProject, skillscore.ScopeClaude} {
			def, err := ParseSkillMarkdown("/tmp/uptime/SKILL.md", scope, []byte("---\nname: uptime\ndescription: Probe.\n"+value+"\n---\n# Uptime"))
			require.NoError(t, err, "%s in %s", name, scope)
			switch name {
			case "scalar", "nested":
				assert.Equal(t, []string{"pingdom"}, def.Keywords, "%s in %s", name, scope)
			default:
				assert.Nil(t, def.Keywords, "%s in %s", name, scope)
			}
		}
	}
}

func TestContentKeywords(t *testing.T) {
	assert.Equal(t, []string{"pingdom", "is my site down"},
		contentKeywords("---\nname: uptime\nkeywords:\n  - pingdom\n  - is my site down\n---\n# Uptime\n"))
	assert.Nil(t, contentKeywords("---\nname: uptime\n---\n# Uptime\n"))
	assert.Nil(t, contentKeywords("# no frontmatter\nkeywords:\n  - pingdom\n"))

	// Invalid YAML (an unquoted ": " in the description) keeps its keywords
	// through the line reader, as forge's parser does.
	assert.Equal(t, []string{"pingdom", "is my site down"},
		contentKeywords("---\nname: uptime\ndescription: Uptime: probes\nkeywords:\n  - pingdom\n  - 'is my site down'\nemit: forge\n  - not a keyword\n---\n# Uptime\n"))
}

// A forge skill's keywords come from its raw SKILL.md when its body loads:
// forgeskills.Skill has no field for them.
func TestForgeSkillKeywordsFromRawSkill(t *testing.T) {
	isolateHome(t)
	dir := t.TempDir()
	skillDir := filepath.Join(dir, ".forge", "skills", "kw-skill")
	require.NoError(t, os.MkdirAll(skillDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(
		"---\nname: kw-skill\ndescription: a skill with keywords\nemit: general\nkeywords:\n  - pingdom\n---\n# kw-skill\n"), 0o644))
	writeForgeProjectSkill(t, dir, "plain-skill", "a skill without keywords")

	defs := paths(discoverForgeSkills(dir, "", true))
	require.Contains(t, defs, "kw-skill")
	assert.Equal(t, []string{"pingdom"}, defs["kw-skill"].Keywords)

	ensureForgeYaml(t, dir)
	defs = paths(discoverForgeSkills(dir, "", true))
	require.Contains(t, defs, "forge/plain-skill")
	assert.Nil(t, defs["forge/plain-skill"].Keywords)
}

// A pinned forge that lists keywords (forge#3710 and later) hands them to the
// skill; one that does not, as every forge reliant has pinned before it,
// leaves them empty.
func TestPinnedProject_KeywordsFromThePinnedListing(t *testing.T) {
	isolateHome(t)
	useFakePinnedForge(t, &fakePinnedForge{})
	dir := pinnedProject(t)

	defs := paths(discoverForgeSkills(dir, "", false))
	loaded, err := loadForgeDefinition(defs["forge/only-in-v104"])
	require.NoError(t, err)
	assert.Equal(t, []string{"pinned phrase"}, loaded.Keywords)

	loaded, err = loadForgeDefinition(defs["db"])
	require.NoError(t, err)
	assert.Nil(t, loaded.Keywords)
}
