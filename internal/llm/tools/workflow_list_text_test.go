// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/workflow/builtin"
)

// listTextStore is a project with these synced workflows.
type listTextStore struct{ workflows string }

func (s listTextStore) GetProjectWorkflowsJSON(context.Context, string) (*string, error) {
	return &s.workflows, nil
}

// listTextDrafts is one user's saved workflows.
type listTextDrafts struct {
	listWorkflowsDrafts
	rows []*db.WorkflowDraft
}

func (d listTextDrafts) ListWorkflowDraftsByUser(context.Context, string) ([]*db.WorkflowDraft, error) {
	return d.rows, nil
}

// The text list_workflows gives a model is a published surface: the structured
// output beside it must not move a byte of it.
func TestListWorkflowsTextIsExact(t *testing.T) {
	longDescription := strings.Repeat("long words ", 30)
	workflows, err := config.EncodeCatalogJSON([]config.StoredWorkflow{
		{Slug: "team-release", Name: "team-release", RelativePath: ".reliant/workflows/team-release.yaml",
			YAMLContent: "name: team-release\ntitle: Release\ndescription: Ship it <now>\n"},
		{Slug: "nameless", RelativePath: ".reliant/workflows/nameless.yaml", YAMLContent: "description: no name\n"},
	})
	require.NoError(t, err)
	drafts := listTextDrafts{rows: []*db.WorkflowDraft{
		{ID: "id-mine", UserID: "test-user", Slug: "mine", Name: "Mine", Status: db.WorkflowDraftStatusDraft,
			Description: &longDescription, Definition: "name: [unclosed"},
		{ID: "id-gone", UserID: "test-user", Slug: "gone", Name: "Gone", IsHidden: true, Definition: "name: gone\n"},
	}}

	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, "test-user")
	tc := rctx.NewToolContext(ctx, "chat", "chat", &rctx.Project{ID: "p"}, nil)
	resp, err := NewListWorkflowsTool(listTextStore{workflows: *workflows}, drafts).Run(tc, ToolCall{
		ID: "list", Name: ListWorkflowsToolName, Input: "{}",
	})
	require.NoError(t, err)
	require.False(t, resp.IsError, resp.Content)

	// The builtins' rows come from the embedded files, which change on their
	// own; the fixtures' rows are spelled out.
	rows := map[string]string{
		"mine": "| `mine` | `id-mine` | user | draft | ✗ | " + longDescription[:197] + "... |\n",
		"nameless.yaml": "| `nameless.yaml` | — | project | complete | ✗ | nameless.yaml has no name: field; " +
			"a project workflow is addressed by its name: (project://<name>) |\n",
		"team-release": "| `team-release` | — | project | complete | ✓ | Ship it <now> |\n",
	}
	files, err := fs.Glob(builtin.BuiltinWorkflowsFS, "*.yaml")
	require.NoError(t, err)
	for _, file := range files {
		if builtin.IsInternalWorkflow(strings.TrimSuffix(file, ".yaml")) {
			continue
		}
		data, err := builtin.BuiltinWorkflowsFS.ReadFile(file)
		require.NoError(t, err)
		var wf struct {
			Name, Title, Description string
		}
		require.NoError(t, yaml.Unmarshal(data, &wf))
		desc := wf.Description
		if desc == "" {
			desc = "(no description)"
		}
		if wf.Title != "" {
			desc = wf.Title + " — " + desc
		}
		if len(desc) > 200 {
			desc = headBytes(desc, 197) + "..."
		}
		rows[wf.Name] = fmt.Sprintf("| `%s` | — | builtin | complete | ✓ | %s |\n", wf.Name, desc)
	}
	names := make([]string, 0, len(rows))
	for name := range rows {
		names = append(names, name)
	}
	sort.Strings(names)

	want := "# Available Workflows\n\n" +
		"| Workflow | ID | Source | Status | Valid | Description |\n" +
		"|----------|----|--------|--------|-------|-------------|\n"
	for _, name := range names {
		want += rows[name]
	}
	want += "\nUse `get_workflow` with the `id` parameter to view the full YAML. " +
		"`id` accepts the Workflow name/slug above or the UUID; it is required.\n" +
		"Builtin and project workflows are read-only — copy one with `create_workflow` to make an editable draft.\n"

	assert.Equal(t, want, resp.Content)
}
