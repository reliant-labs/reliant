package tools_daemon

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	cfgpkg "github.com/reliant-labs/reliant/internal/projectconfig"
)

// A skill's keywords reach the stored catalog the skill tool searches; a
// daemon that predates them sends none, and the stored skill has none.
func TestFlattenIndexedSkills_CarriesKeywords(t *testing.T) {
	blob := flattenIndexedSkills([]*reliantv1.IndexedSkill{
		{SkillPath: "forge/observability/uptime", Name: "uptime", Keywords: []string{"pingdom", "is my site down"}},
		{SkillPath: "go", Name: "go"},
	})
	require.NotNil(t, blob)
	assert.NotContains(t, *blob, `"keywords":null`, "an absent list is omitted")

	skills, err := cfgpkg.ParseStoredSkills(blob)
	require.NoError(t, err)
	require.Len(t, skills, 2)
	assert.Equal(t, []string{"pingdom", "is my site down"}, skills[0].Keywords)
	assert.Nil(t, skills[1].Keywords)
}
