// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/db/dbtest"
	"github.com/reliant-labs/reliant/internal/workflowdraftstest"

	"github.com/reliant-labs/reliant/internal/store"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
)

// createResolverDraft inserts a draft owned by "test-user", with unique
// names. Names and slugs are unique per call because drafts are unique on
// (user_id, slug) and these tests run in parallel against one database.
func createResolverDraft(t *testing.T, repo *db.TestDB) *db.WorkflowDraft {
	t.Helper()
	now := time.Now()
	unique := uuid.New().String()[:8]
	draft := &db.WorkflowDraft{
		ID:         uuid.New().String(),
		UserID:     "test-user",
		Name:       "Resolver Draft " + unique,
		Slug:       "resolver-draft-" + unique,
		Definition: validWorkflowYAML,
		Status:     db.WorkflowDraftStatusComplete,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	require.NoError(t, workflowdraftstest.New(t, repo).CreateWorkflowDraft(context.Background(), draft))
	return draft
}

func TestResolveWorkflowDraft_ByUUID(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	draft := createResolverDraft(t, repo)
	ctx := createTestContext(t, "")

	got, err := resolveWorkflowDraft(ctx, workflowdraftstest.New(t, repo), draft.ID)
	require.NoError(t, err)
	assert.Equal(t, draft.ID, got.ID)
}

func TestResolveWorkflowDraft_BySlug(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	draft := createResolverDraft(t, repo)
	ctx := createTestContext(t, "")

	got, err := resolveWorkflowDraft(ctx, workflowdraftstest.New(t, repo), draft.Slug)
	require.NoError(t, err)
	assert.Equal(t, draft.ID, got.ID)
}

func TestResolveWorkflowDraft_ByName(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	draft := createResolverDraft(t, repo)
	ctx := createTestContext(t, "")

	// The display name is not the slug, so this can only be served by the
	// name lookup that runs after the slug lookup misses.
	got, err := resolveWorkflowDraft(ctx, workflowdraftstest.New(t, repo), draft.Name)
	require.NoError(t, err)
	assert.Equal(t, draft.ID, got.ID)
}

func TestResolveWorkflowDraft_NotFound(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	t.Run("unknown name names both recovery tools", func(t *testing.T) {
		ctx := createTestContext(t, "")
		_, err := resolveWorkflowDraft(ctx, workflowdraftstest.New(t, repo), "no-such-workflow")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "create_workflow")
		assert.Contains(t, err.Error(), "list_workflows")
	})

	t.Run("unknown uuid names both recovery tools", func(t *testing.T) {
		ctx := createTestContext(t, "")
		_, err := resolveWorkflowDraft(ctx, workflowdraftstest.New(t, repo), uuid.New().String())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "create_workflow")
		assert.Contains(t, err.Error(), "list_workflows")
	})

	t.Run("empty id errors even in a chat context", func(t *testing.T) {
		chatID := "resolver-empty-" + uuid.New().String()
		createTestChat(t, repo, chatID)
		ctx := createTestContext(t, chatID)

		_, err := resolveWorkflowDraft(ctx, workflowdraftstest.New(t, repo), "")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "`id` is required")
		assert.Contains(t, err.Error(), "create_workflow")
		assert.Contains(t, err.Error(), "list_workflows")
	})
}

// TestWorkflowTools_RequireID: every workflow/scenario tool that targets an
// existing workflow declares `id` as required, rejects an empty id, and does
// so even when a draft is still bound to the chat via the retired chat_id
// column — nothing binds a chat to a workflow any more.
func TestWorkflowTools_RequireID(t *testing.T) {
	t.Parallel()
	repo, rawDB, cleanup := db.SetupTestDBWithRawDB(t)
	defer cleanup()

	chatID := "require-id-" + uuid.New().String()
	createTestChat(t, repo, chatID)
	// A draft the chat is (legacy-)bound to. An empty id must not find it.
	bound := createResolverDraft(t, repo)
	_, err := rawDB.Exec(`UPDATE workflow_drafts SET chat_id = $1 WHERE id = $2`, chatID, bound.ID)
	require.NoError(t, err)

	tools := map[string]Tool{
		GetWorkflowToolName:   NewGetWorkflowTool(WithChats(repo), workflowdraftstest.New(t, repo)),
		"edit_workflow":       NewEditWorkflowTool(WithChats(repo), workflowdraftstest.New(t, repo)),
		"write_workflow":      NewWriteWorkflowTool(WithChats(repo), workflowdraftstest.New(t, repo)),
		ListScenariosToolName: NewListScenariosTool(repo, workflowdraftstest.New(t, repo), store.NewWorkflowScenarioExtStore(repo.ORM())),
		"view_scenario":       NewViewScenarioTool(repo, workflowdraftstest.New(t, repo), store.NewWorkflowScenarioExtStore(repo.ORM())),
		"edit_scenario":       NewEditScenarioTool(repo, workflowdraftstest.New(t, repo), store.NewWorkflowScenarioExtStore(repo.ORM())),
		"write_scenario":      NewWriteScenarioTool(WithChats(repo), workflowdraftstest.New(t, repo), store.NewWorkflowScenarioExtStore(repo.ORM()), nil),
		"delete_scenario":     NewDeleteScenarioTool(repo, workflowdraftstest.New(t, repo), store.NewWorkflowScenarioExtStore(repo.ORM())),
		"run_scenario":        NewRunScenarioTool(WithChats(repo), workflowdraftstest.New(t, repo), store.NewWorkflowScenarioExtStore(repo.ORM()), nil),
	}
	require.Len(t, tools, 9)
	extra := map[string]string{
		"edit_workflow":   `"old_string":"a","new_string":"b"`,
		"write_workflow":  `"content":"name: x"`,
		"view_scenario":   `"name":"s"`,
		"edit_scenario":   `"name":"s","old_string":"a","new_string":"b"`,
		"write_scenario":  `"name":"s","content":"name: s"`,
		"delete_scenario": `"name":"s"`,
		"run_scenario":    `"name":"s"`,
	}
	for name, tool := range tools {
		t.Run(name, func(t *testing.T) {
			require.Contains(t, tool.ParamSchema().Required, "id", "%s must declare id as required", name)

			input := `{"id":""`
			if e := extra[name]; e != "" {
				input += "," + e
			}
			input += "}"
			resp, err := tool.Run(createTestContext(t, chatID), ToolCall{ID: "req-id", Name: name, Input: input})
			require.NoError(t, err)
			require.True(t, resp.IsError, "%s must reject an empty id: %s", name, resp.Content)
			assert.Contains(t, resp.Content, "`id` is required")
		})
	}
}

func TestResolveWorkflowDraft_OtherUsersUUIDNotFound(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	now := time.Now()
	unique := uuid.New().String()[:8]
	foreign := &db.WorkflowDraft{
		ID: uuid.New().String(), UserID: "someone-else", Name: "Foreign " + unique,
		Slug: "foreign-" + unique, Definition: validWorkflowYAML,
		Status: db.WorkflowDraftStatusComplete, CreatedAt: now, UpdatedAt: now,
	}
	require.NoError(t, workflowdraftstest.New(t, repo).CreateWorkflowDraft(context.Background(), foreign))

	_, err := resolveWorkflowDraft(createTestContext(t, ""), workflowdraftstest.New(t, repo), foreign.ID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "workflow not found")
}

// rawDraftLookup returns its one draft by every key, as an owner-filtered
// store read does before authz confirms it.
type rawDraftLookup struct{ draft *db.WorkflowDraft }

func (r rawDraftLookup) GetWorkflowDraft(context.Context, string) (*db.WorkflowDraft, error) {
	return r.draft, nil
}

func (r rawDraftLookup) GetWorkflowDraftByName(context.Context, string, string) (*db.WorkflowDraft, error) {
	return r.draft, nil
}

func (r rawDraftLookup) GetWorkflowDraftBySlug(context.Context, string, string) (*db.WorkflowDraft, error) {
	return r.draft, nil
}

// liveIn is a membership of the orgs it names only.
type liveIn map[string]bool

func (m liveIn) IsMember(_ context.Context, _, orgID string) (bool, bool, error) {
	return m[orgID], true, nil
}

// A saved workflow of an org its owner has left is not found by any key a
// tool call names: its UUID, its slug or its name. One of a live org is.
func TestResolveWorkflowDraft_RemovedMemberByEveryKey(t *testing.T) {
	t.Parallel()
	globex, home := "globex", "home"
	left := &db.WorkflowDraft{ID: uuid.New().String(), UserID: "test-user", OrgID: &globex, Name: "Left Flow", Slug: "left-flow"}
	kept := &db.WorkflowDraft{ID: uuid.New().String(), UserID: "test-user", OrgID: &home, Name: "Home Flow", Slug: "home-flow"}
	tc := createTestContext(t, "")
	tc.Context = authz.WithMembership(tc.Context, liveIn{"home": true})

	for _, key := range []string{left.ID, left.Slug, left.Name} {
		_, err := resolveWorkflowDraft(tc, rawDraftLookup{left}, key)
		require.Error(t, err, "a removed member's draft by %q", key)
		assert.Contains(t, err.Error(), "workflow not found")
	}
	for _, key := range []string{kept.ID, kept.Slug, kept.Name} {
		got, err := resolveWorkflowDraft(tc, rawDraftLookup{kept}, key)
		require.NoError(t, err, "a live member's draft by %q", key)
		assert.Equal(t, kept.ID, got.ID)
	}
}

func TestCreateWorkflow_DuplicateSlugIsClearToolError(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := createTestContext(t, "")

	name := "dup-" + uuid.New().String()[:8]
	content := "name: " + name + "\nentry: [run]\nnodes:\n  - id: run\n    type: run\n    command: echo hi\n"
	input, _ := json.Marshal(CreateWorkflowParams{Content: &content})
	call := ToolCall{ID: "c", Name: "create_workflow", Input: string(input)}

	first, err := NewCreateWorkflowTool(WithChats(repo), workflowdraftstest.New(t, repo), store.NewWorkflowDraftExtStore(repo.ORM())).Run(ctx, call)
	require.NoError(t, err)
	require.False(t, first.IsError, first.Content)

	attempts := dbtest.CountTx(repo)
	second, err := NewCreateWorkflowTool(WithChats(repo), workflowdraftstest.NewWithTx(t, repo, attempts), store.NewWorkflowDraftExtStore(repo.ORM())).Run(ctx, call)
	require.NoError(t, err)
	require.True(t, second.IsError)
	assert.Contains(t, second.Content, name)
	assert.Contains(t, second.Content, "list_workflows")
	assert.NotContains(t, second.Content, "SQLSTATE")
	assert.Zero(t, attempts.Retries(), "a duplicate slug must not be retried")
}

// TestCreateWorkflow_ReturnedIDWorksWithoutChatBinding: create_workflow's id is
// the only handle a chat needs.
func TestCreateWorkflow_ReturnedIDWorksWithoutChatBinding(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	chatID := "create-then-get-" + uuid.New().String()
	createTestChat(t, repo, chatID)
	ctx := createTestContext(t, chatID)

	name := "unbound-" + uuid.New().String()[:8]
	content := "name: " + name + "\ndescription: before\nentry: [run]\nnodes:\n  - id: run\n    type: run\n    command: echo hi\n"
	createInput, _ := json.Marshal(CreateWorkflowParams{Content: &content})
	resp, err := NewCreateWorkflowTool(WithChats(repo), workflowdraftstest.New(t, repo), store.NewWorkflowDraftExtStore(repo.ORM())).Run(ctx, ToolCall{ID: "c", Name: "create_workflow", Input: string(createInput)})
	require.NoError(t, err)
	require.False(t, resp.IsError, resp.Content)
	var created CreateWorkflowResult
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &created))
	assert.Contains(t, resp.Content, "Pass this `id`")

	input, _ := json.Marshal(GetWorkflowParams{ID: created.ID})
	got, err := NewGetWorkflowTool(WithChats(repo), workflowdraftstest.New(t, repo)).Run(ctx, ToolCall{ID: "g", Name: GetWorkflowToolName, Input: string(input)})
	require.NoError(t, err)
	assert.False(t, got.IsError, got.Content)
	assert.Contains(t, got.Content, created.ID)

	edit, _ := json.Marshal(EditWorkflowParams{ID: created.ID, OldString: "description: before", NewString: "description: after"})
	ed, err := NewEditWorkflowTool(WithChats(repo), workflowdraftstest.New(t, repo)).Run(ctx, ToolCall{ID: "e", Name: "edit_workflow", Input: string(edit)})
	require.NoError(t, err)
	require.False(t, ed.IsError, ed.Content)

	stored, err := workflowdraftstest.New(t, repo).GetWorkflowDraft(ctx, created.ID)
	require.NoError(t, err)
	assert.Contains(t, stored.Definition, "description: after", "the edit must land on the draft named by id")
}
