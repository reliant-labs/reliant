// Copyright (c) 2026 Reliant Labs
package tools

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/projectconfig"
)

func workEntitled() *Capabilities {
	return entitledCaps(map[string]bool{string(featuregate.Work): true}, []string{ToolView})
}

// An agent told to "file a task" or asked "what's on our board" searches for
// the words it was given, and finds the shared task tools.
func TestSearchTools_FindsTheWorkToolsByTheWordsPeopleUse(t *testing.T) {
	t.Parallel()
	var work []string
	for name, f := range featureGatedTools {
		if f == featuregate.Work {
			work = append(work, name)
		}
	}
	slices.Sort(work)

	for _, query := range []string{"task", "tasks", "board", "backlog", "goal", "ticket", "issue", "task board", "Backlog"} {
		t.Run(query, func(t *testing.T) {
			t.Parallel()
			found := searchResultNames(SearchTools(query, workEntitled()))
			for _, name := range work {
				assert.Contains(t, found, name)
			}
			for _, name := range searchResultNames(SearchTools(query, entitledCaps(nil, []string{ToolView}))) {
				assert.NotContains(t, work, name, "found without the feature")
			}
		})
	}
}

// "task" also names the private checklist's tools: the board's tools are listed
// together, and the answer says which is which.
func TestSearchTools_RanksTheBoardBesideTheChecklist(t *testing.T) {
	t.Parallel()
	position := func(names []string) (first, last int) {
		first = -1
		for i, name := range names {
			if f := featureGatedTools[name]; f == featuregate.Work {
				if first < 0 {
					first = i
				}
				last = i
			}
		}
		return first, last
	}

	for _, query := range []string{"task", "tasks", "goal"} {
		names := searchResultNames(SearchTools(query, workEntitled()))
		first, last := position(names)
		require.Equal(t, 0, first, "%s: %v", query, names)
		assert.Equal(t, 9, last-first, "%s: the ten are listed together in %v", query, names)
	}
	names := searchResultNames(SearchTools("task", workEntitled()))
	assert.Contains(t, names, ToolAddTask)
	assert.Contains(t, names, ToolListTasks)

	// An issue is usually another product's: a connected server's issue tool
	// comes before the board.
	const vendor = "mcp__linear__get_issue"
	connected := ResolveCapabilities(CapabilityInputs{
		Access:           ResolveToolAccess([]string{ToolView}, []string{LoadableWildcard}, []string{vendor}),
		Permission:       PermissionMutating,
		MCPTools:         []string{vendor},
		EntitledFeatures: map[string]bool{string(featuregate.Work): true},
	})
	issues := searchResultNames(SearchTools("issue", connected))
	first, last := position(issues)
	require.Greater(t, first, slices.Index(issues, vendor), "%v", issues)
	require.Contains(t, issues, vendor)
	assert.Equal(t, len(issues)-1, last, "%v", issues)
	// A query naming something else as well is not about the board.
	for _, name := range searchResultNames(SearchTools("linear issue", connected)) {
		assert.NotContains(t, featureGatedTools, name)
	}

	resp, err := (&loadToolTool{}).Execute(toolCtxWithCaps(t, workEntitled()), LoadToolParams{Query: "task"})
	require.NoError(t, err)
	assert.Contains(t, resp.Content, "private checklist")
	assert.Contains(t, resp.Content, `load_tool(name="tag:work")`)

	resp, err = (&loadToolTool{}).Execute(toolCtxWithCaps(t, entitledCaps(nil, []string{ToolView})), LoadToolParams{Query: "task"})
	require.NoError(t, err)
	assert.NotContains(t, resp.Content, "tag:work")
}

// The tasks skill comes with the tools: in the catalog of a run that can load
// them, whatever its machine synced, and absent from every other.
func TestWithServerSkills_TasksGoesWithTheTools(t *testing.T) {
	t.Parallel()
	synced := []projectconfig.StoredSkill{{SkillPath: "db", Name: "db", Description: "Database work", Body: "db"}}

	got := WithServerSkills(synced, workEntitled())
	require.Len(t, got, 2)
	assert.Len(t, synced, 1, "the synced catalog is shared, and left alone")
	assert.Contains(t, SkillsAnnouncement(got), "- tasks: ")
	_, body, ok := LoadSkillForInjection(got, "tasks")
	require.True(t, ok)
	assert.Contains(t, body, `load_tool(name="tag:work")`)

	for label, caps := range map[string]*Capabilities{
		"not entitled": entitledCaps(nil, []string{ToolView}),
		"no set":       nil,
		"cannot load":  {Permission: PermissionMutating, EntitledFeatures: []string{string(featuregate.Work)}},
	} {
		assert.Equal(t, synced, WithServerSkills(synced, caps), label)
	}

	own := []projectconfig.StoredSkill{{SkillPath: "tasks", Name: "tasks", Description: "Ours", Body: "ours"}}
	assert.Equal(t, own, WithServerSkills(own, workEntitled()), "a project's own skill of the name is kept")
	nested := []projectconfig.StoredSkill{{SkillPath: "ci/tasks", Name: "tasks", Description: "Taskfile", Body: "task"}}
	assert.Len(t, WithServerSkills(nested, workEntitled()), 2, "a nested skill ending in the name is another skill")
}

// Every name the tasks skill gives a tool or a parameter exists.
func TestTasksSkillNamesRealToolsAndParameters(t *testing.T) {
	t.Parallel()
	skills := WithServerSkills(nil, workEntitled())
	require.Len(t, skills, 1)
	body := skills[0].Body
	world := &workWorld{t: t}
	params := map[string]bool{}
	for name, f := range featureGatedTools {
		if f != featuregate.Work {
			continue
		}
		assert.Contains(t, body, "`"+name+"`", "the skill does not mention %s", name)
		for pair := world.tool(name).ParamSchema().Properties.Oldest(); pair != nil; pair = pair.Next() {
			params[pair.Key] = true
		}
	}
	for _, param := range []string{"show_board", "done_when", "projects", "role", "task", "claim_id", "fence", "reason", "kind", "ref", "lane", "expected_version", "wait_on", "goal"} {
		assert.Contains(t, body, param)
		assert.True(t, params[param], "no work tool takes %s", param)
	}
}
