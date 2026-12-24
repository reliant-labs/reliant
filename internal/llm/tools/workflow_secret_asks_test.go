// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/automationpolicy"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/secretasks"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflowdraftstest"
)

// askingWorkflowYAML declares a secret it asks to be minted.
func askingWorkflowYAML(name string) string {
	return `name: ` + name + `
secrets:
  CP_READ:
    environment: reliant/prod
    mint:
      access_token: {scopes: [obs:read]}
      hosts: [api.reliantlabs.io]
entry: [read]
nodes:
  - id: read
    type: action
    uses: http/request@1
    with:
      url: https://api.reliantlabs.io/v1/x
      headers:
        Authorization: "Bearer {{ secrets.CP_READ }}"
`
}

type fakeDeclaredFiler struct{ got []DeclaredSecrets }

func (f *fakeDeclaredFiler) FileDeclaredSecrets(_ context.Context, in DeclaredSecrets) ([]DeclaredSecretFiled, error) {
	f.got = append(f.got, in)
	out := make([]DeclaredSecretFiled, 0, len(in.Asks))
	for _, a := range in.Asks {
		out = append(out, DeclaredSecretFiled{Name: a.Name, RequestID: "cr-1", Created: true})
	}
	return out, nil
}

// A card-approved save of a complete workflow files what it asks for, as
// the chat's owner in the chat's organization, naming the tool call; the
// card listed the ask before anything was saved. A draft files nothing.
func TestApprovedSaveFilesTheWorkflowsSecretAsks(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	t.Cleanup(cleanup)
	chatID := uuid.NewString()
	org := "org-" + uuid.NewString()[:8]
	now := time.Now()
	wfName := "test-workflow"
	require.NoError(t, rowreads.Of(repo).CreateChat(context.Background(), &db.Chat{
		ID: chatID, Title: "Test Chat", ProjectID: "test-project", UserID: "test-user", OrgID: &org,
		WorkflowName: &wfName, CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	filer := &fakeDeclaredFiler{}
	f := &secretToolsFixture{repo: repo, chatID: chatID,
		create: NewCreateWorkflowTool(WithChats(repo), workflowdraftstest.New(t, repo), store.NewWorkflowDraftExtStore(repo.ORM()), WithDeclaredSecretFiler(filer)),
	}

	name := "cp-" + uuid.NewString()[:8]
	call := toolCall(t, CreateWorkflowToolName, CreateWorkflowParams{Content: ptrString(askingWorkflowYAML(name)), Complete: ptrBool(true)})
	preview, asks, err := f.prepare(t, f.create, call, false)
	require.NoError(t, err)
	require.True(t, asks)
	assert.Contains(t, preview.Title, "Secret request: CP_READ in reliant/prod: sent only to api.reliantlabs.io; the control plane mints a token with obs:read")
	assert.Contains(t, preview.Title, "approving this as an owner or admin of the organization approves them too")

	resp := f.run(t, f.create, call, automationpolicy.Execution{Approvals: map[string]string{call.ID: preview.Hash}})
	require.False(t, resp.IsError, resp.Content)
	assert.Contains(t, resp.Content, "CP_READ: filed request cr-1; pending")
	require.Len(t, filer.got, 1)
	got := filer.got[0]
	assert.Equal(t, "test-user", got.UserID)
	assert.Equal(t, org, got.OrgID)
	assert.Equal(t, chatID, got.ChatID)
	assert.Equal(t, call.ID, got.ToolCallID)
	assert.EqualValues(t, 1, got.SavedVersion)
	assert.NotEmpty(t, got.WorkflowID)
	require.Len(t, got.Asks, 1)
	assert.Equal(t, secretasks.KindMint, got.Asks[0].Kind)

	draftCall := toolCall(t, CreateWorkflowToolName, CreateWorkflowParams{Content: ptrString(askingWorkflowYAML("cp-" + uuid.NewString()[:8])), Complete: ptrBool(false)})
	preview, _, err = f.prepare(t, f.create, draftCall, false)
	require.NoError(t, err)
	assert.Contains(t, preview.Title, "not filed while the workflow is a draft")
	resp = f.run(t, f.create, draftCall, automationpolicy.Execution{Approvals: map[string]string{draftCall.ID: preview.Hash}})
	require.False(t, resp.IsError, resp.Content)
	assert.True(t, strings.Contains(resp.Content, "none filed yet for CP_READ"), resp.Content)
	assert.Len(t, filer.got, 1, "a draft files nothing")
}
func ptrBool(b bool) *bool { return &b }
