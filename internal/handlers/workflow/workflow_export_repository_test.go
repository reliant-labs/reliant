package workflow

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/reliant-labs/forge/pkg/testkit"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/workflow/builtin"
	"github.com/reliant-labs/reliant/internal/workflow/definitionindex"
)

// exportableDrafts is a saved workflow of userID per builtin, under a name of
// its own: half as the app saves one (re-marshaled), half as an import stores
// one (the file as written, comments and all).
func exportableDrafts(t *testing.T, userID string) []*db.WorkflowDraft {
	t.Helper()
	entries, err := fs.ReadDir(builtin.BuiltinWorkflowsFS, ".")
	require.NoError(t, err)
	var out []*db.WorkflowDraft
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".yaml") {
			continue
		}
		data, err := builtin.BuiltinWorkflowsFS.ReadFile(entry.Name())
		require.NoError(t, err)
		wf, err := parseWorkflowYAML(data)
		require.NoError(t, err, entry.Name())
		original := "name: " + wf.Name
		wf.Name = "mine-" + wf.Name
		var definition []byte
		if len(out)%2 == 0 {
			definition, err = rpcWorkflowToYAML(wf)
			require.NoError(t, err, entry.Name())
		} else {
			require.Contains(t, string(data), original, entry.Name())
			definition = []byte(strings.Replace(string(data), original, "name: "+wf.Name, 1))
		}
		draft := savedWorkflow(generateSlug(wf.Name), string(definition))
		draft.UserID = userID
		out = append(out, draft)
	}
	require.NotEmpty(t, out)
	return out
}

// To share a saved workflow its owner exports it and commits the file to
// .reliant/workflows/ (the app no longer offers to share it). So an exported
// file, exactly as Export names and writes it, must be one the machine's
// loader reads and a teammate's library lists, as the same workflow.
func TestExportedWorkflowLoadsFromTheRepository(t *testing.T) {
	owner, teammate := uuid.NewString(), uuid.NewString()
	drafts := exportableDrafts(t, owner)
	bySlug := map[string]*db.WorkflowDraft{}
	for _, d := range drafts {
		bySlug[d.Slug] = d
	}

	exporterDeps := listVerdictDrafts{}.deps(testkit.Logger(t))
	exporterDeps.Drafts = &MockDrafts{GetWorkflowDraftBySlugFunc: func(_ context.Context, userID, slug string) (*db.WorkflowDraft, error) {
		if userID != owner {
			return nil, nil
		}
		return bySlug[slug], nil
	}}
	exporter := NewTestWorkflow(t, WithWorkflowDeps(exporterDeps))
	project := t.TempDir()
	dir := filepath.Join(project, ".reliant", "workflows")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	ownerCtx := context.WithValue(context.Background(), auth.UserIDContextKey, owner)
	for _, d := range drafts {
		resp, err := exporter.ExportWorkflow(ownerCtx, connect.NewRequest(&reliantv1.ExportWorkflowRequest{ProjectId: "project", Slug: d.Slug}))
		require.NoError(t, err, d.Slug)
		require.Equal(t, d.Slug+".yaml", resp.Msg.GetFilename())
		require.NoError(t, os.WriteFile(filepath.Join(dir, resp.Msg.GetFilename()), resp.Msg.GetYamlContent(), 0o600))
	}

	// What the machine syncs from the checkout, and the server stores.
	catalog, err := definitionindex.ReadDir(context.Background(), project, nil)
	require.NoError(t, err)
	synced, err := json.Marshal(catalog.StoredWorkflows())
	require.NoError(t, err)
	require.Len(t, catalog.Workflows, len(drafts), "every exported file is read")

	// A teammate has no saved workflow of these names: theirs is the file.
	deps := listVerdictDrafts{}.deps(testkit.Logger(t))
	syncedJSON := string(synced)
	deps.Repo.(*MockRepository).GetProjectWorkflowsJSONFunc = func(context.Context, string) (*string, error) { return &syncedJSON, nil }
	includeHidden := true
	resp, err := NewTestWorkflow(t, WithWorkflowDeps(deps)).ListWorkflows(
		context.WithValue(context.Background(), auth.UserIDContextKey, teammate),
		connect.NewRequest(&reliantv1.ListWorkflowsRequest{ProjectId: "project", IncludeHidden: &includeHidden}))
	require.NoError(t, err)
	require.Empty(t, resp.Msg.GetInvalidWorkflows(), "no exported file is refused")

	listed := map[string]*reliantv1.WorkflowListItem{}
	for _, w := range resp.Msg.GetWorkflows() {
		if w.GetSource() == "project" {
			listed[w.GetFilename()] = w
		}
	}
	for _, d := range drafts {
		require.Contains(t, listed, d.Slug, "listed as a workflow of the repository")
		saved, err := parseWorkflowYAML([]byte(d.Definition))
		require.NoError(t, err, d.Slug)
		file, err := os.ReadFile(filepath.Join(dir, d.Slug+".yaml"))
		require.NoError(t, err)
		committed, err := parseWorkflowYAML(file)
		require.NoError(t, err, d.Slug)
		assert.Truef(t, proto.Equal(saved, committed), "%s: the committed file is not the saved workflow", d.Slug)
	}
}
