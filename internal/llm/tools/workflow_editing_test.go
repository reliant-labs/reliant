// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/workflowdraftstest"

	"github.com/reliant-labs/reliant/internal/store"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/rctx"
)

// setupTestDB returns this package's isolated, reset-per-test database. It
// already seeds the shared "test-project" (see db.SetupTestDB), so tests can
// reference that project ID without creating it themselves.
func setupTestDB(t *testing.T) (*db.TestDB, func()) {
	t.Helper()
	return db.SetupTestDB(t)
}

// createTestContext creates a tool context with the test user ID
// Use empty string for chatID to avoid FK constraint issues
func createTestContext(t *testing.T, chatID string) *rctx.ToolContext {
	t.Helper()
	// Set user ID in context using the context key
	ctx := noLaunch(context.WithValue(context.Background(), auth.UserIDContextKey, "test-user"))
	// Use chatID as thread ID for test convenience (plan tools scope by thread)
	return rctx.NewToolContext(ctx, chatID, chatID, nil, nil)
}

// createTestChat creates a chat in the database for tests that need chat association
func createTestChat(t *testing.T, repo *db.TestDB, chatID string) {
	t.Helper()
	workflowName := "test-workflow"
	now := time.Now()
	err := rowreads.Of(repo).CreateChat(context.Background(), &db.Chat{
		ID:           chatID,
		Title:        "Test Chat",
		ProjectID:    "test-project",
		UserID:       "test-user",
		WorkflowName: &workflowName,
		CreatedAt:    now,
		UpdatedAt:    now,
		LastActive:   now,
	})
	require.NoError(t, err)
}

// validWorkflowYAML is a minimal valid workflow YAML for testing
const validWorkflowYAML = `name: test-workflow
entry: [agent]
nodes:
  - id: agent
    type: call_llm
    args:
      model: mock
edges: []
`

// =============================================================================
// WriteWorkflow Tests
// =============================================================================

func TestWriteWorkflow_RequiresID(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	tool := NewWriteWorkflowTool(WithChats(repo), workflowdraftstest.New(t, repo))
	ctx := createTestContext(t, "")

	t.Run("writes workflow content to draft", func(t *testing.T) {
		// First create a draft
		now := time.Now()
		uniqueID := uuid.New().String()[:8]
		draft := &db.WorkflowDraft{
			ID:        uuid.New().String(),
			UserID:    "test-user",
			Name:      "placeholder-" + uniqueID,
			Slug:      "placeholder-" + uniqueID,
			CreatedAt: now,
			UpdatedAt: now,
		}
		err := workflowdraftstest.New(t, repo).CreateWorkflowDraft(context.Background(), draft)
		require.NoError(t, err)

		params := WriteWorkflowParams{
			ID:      draft.ID,
			Content: validWorkflowYAML,
		}

		inputJSON, _ := json.Marshal(params)
		resp, err := tool.Run(ctx, ToolCall{
			ID:    "test-1",
			Name:  "write_workflow",
			Input: string(inputJSON),
		})

		require.NoError(t, err)
		assert.False(t, resp.IsError, "Should not be an error: %s", resp.Content)
		assert.Contains(t, resp.Content, "updated successfully")
		assert.Contains(t, resp.Content, "test-workflow")

		// Verify metadata
		var result WriteWorkflowResult
		err = json.Unmarshal([]byte(resp.Metadata), &result)
		require.NoError(t, err)
		assert.False(t, result.Created, "Should indicate created=false for update")
		assert.Equal(t, "test-workflow", result.Name)
		assert.NotEmpty(t, result.ID)
		assert.Equal(t, "test-workflow", result.Slug)
	})

	t.Run("writes workflow with name override", func(t *testing.T) {
		// First create a draft
		now := time.Now()
		uniqueID := uuid.New().String()[:8]
		draft := &db.WorkflowDraft{
			ID:        uuid.New().String(),
			UserID:    "test-user",
			Name:      "placeholder-" + uniqueID,
			Slug:      "placeholder-" + uniqueID,
			CreatedAt: now,
			UpdatedAt: now,
		}
		err := workflowdraftstest.New(t, repo).CreateWorkflowDraft(context.Background(), draft)
		require.NoError(t, err)

		name := "My Custom Name"
		params := WriteWorkflowParams{
			ID:      draft.ID,
			Name:    &name,
			Content: validWorkflowYAML,
		}

		inputJSON, _ := json.Marshal(params)
		resp, err := tool.Run(ctx, ToolCall{
			ID:    "test-2",
			Name:  "write_workflow",
			Input: string(inputJSON),
		})

		require.NoError(t, err)
		assert.False(t, resp.IsError, "Should not be an error: %s", resp.Content)
		assert.Contains(t, resp.Content, "My Custom Name")

		var result WriteWorkflowResult
		err = json.Unmarshal([]byte(resp.Metadata), &result)
		require.NoError(t, err)
		assert.Equal(t, "My Custom Name", result.Name)
		assert.Equal(t, "my-custom-name", result.Slug)
	})
}

func TestWriteWorkflow_UpdateExisting(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	tool := NewWriteWorkflowTool(WithChats(repo), workflowdraftstest.New(t, repo))
	ctx := createTestContext(t, "")

	// First create a draft
	// Note: slug must match what generateSlugFromName would produce
	now := time.Now()
	existingDraft := &db.WorkflowDraft{
		ID:         uuid.New().String(),
		UserID:     "test-user",
		Name:       "Original Name",
		Slug:       "original-name",
		Definition: validWorkflowYAML,
		Status:     db.WorkflowDraftStatusComplete,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	err := workflowdraftstest.New(t, repo).CreateWorkflowDraft(context.Background(), existingDraft)
	require.NoError(t, err)

	t.Run("updates existing workflow with ID", func(t *testing.T) {
		updatedYAML := `name: updated-workflow
entry: [agent]
nodes:
  - id: agent
    type: call_llm
    args:
      model:
        tags: [flagship]
edges: []
`
		params := WriteWorkflowParams{
			ID:      existingDraft.ID,
			Content: updatedYAML,
		}

		inputJSON, _ := json.Marshal(params)
		resp, err := tool.Run(ctx, ToolCall{
			ID:    "test-update",
			Name:  "write_workflow",
			Input: string(inputJSON),
		})

		require.NoError(t, err)
		assert.False(t, resp.IsError, "Should not be an error: %s", resp.Content)
		assert.Contains(t, resp.Content, "updated successfully")

		var result WriteWorkflowResult
		err = json.Unmarshal([]byte(resp.Metadata), &result)
		require.NoError(t, err)
		assert.False(t, result.Created, "Should indicate created=false for update")
		assert.Equal(t, existingDraft.ID, result.ID)
		assert.Equal(t, "updated-workflow", result.Name)
		// Slug is regenerated from the new name
		assert.Equal(t, "updated-workflow", result.Slug)
	})

	t.Run("returns error for non-existent ID", func(t *testing.T) {
		nonExistentID := uuid.New().String()
		params := WriteWorkflowParams{
			ID:      nonExistentID,
			Content: validWorkflowYAML,
		}

		inputJSON, _ := json.Marshal(params)
		resp, err := tool.Run(ctx, ToolCall{
			ID:    "test-not-found",
			Name:  "write_workflow",
			Input: string(inputJSON),
		})

		require.NoError(t, err) // Tool returns error in response, not as Go error
		assert.True(t, resp.IsError)
		assert.Contains(t, resp.Content, "not found")
	})
}

func TestWriteWorkflow_ConflictDetection(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	tool := NewWriteWorkflowTool(WithChats(repo), workflowdraftstest.New(t, repo))
	ctx := createTestContext(t, "")

	// Create a draft
	now := time.Now()
	draft := &db.WorkflowDraft{
		ID:         uuid.New().String(),
		UserID:     "test-user",
		Name:       "Conflict Test",
		Slug:       "conflict-test-12345678",
		Definition: validWorkflowYAML,
		Status:     db.WorkflowDraftStatusComplete,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	err := workflowdraftstest.New(t, repo).CreateWorkflowDraft(context.Background(), draft)
	require.NoError(t, err)

	t.Run("detects conflict when workflow was modified", func(t *testing.T) {
		// Fetch fresh from DB to get the actual stored version
		freshDraft, err := workflowdraftstest.New(t, repo).GetWorkflowDraft(context.Background(), draft.ID)
		require.NoError(t, err)
		require.NotNil(t, freshDraft)

		// Simulate fetching an older version (current version - 1)
		oldVersion := freshDraft.Version - 1

		params := WriteWorkflowParams{
			ID:              draft.ID,
			Content:         validWorkflowYAML,
			ExpectedVersion: &oldVersion,
		}

		inputJSON, _ := json.Marshal(params)
		resp, err := tool.Run(ctx, ToolCall{
			ID:    "test-conflict",
			Name:  "write_workflow",
			Input: string(inputJSON),
		})

		require.NoError(t, err)
		assert.True(t, resp.IsError, "Expected error for version mismatch, got: %s", resp.Content)
		assert.Contains(t, resp.Content, "modified since you last viewed")
	})

	t.Run("succeeds when version matches", func(t *testing.T) {
		// Fetch fresh from DB to get the actual stored version
		freshDraft, err := workflowdraftstest.New(t, repo).GetWorkflowDraft(context.Background(), draft.ID)
		require.NoError(t, err)

		// Use the database version (which is what the code compares against)
		currentVersion := freshDraft.Version

		params := WriteWorkflowParams{
			ID:              draft.ID,
			Content:         validWorkflowYAML,
			ExpectedVersion: &currentVersion,
		}

		inputJSON, _ := json.Marshal(params)
		resp, err := tool.Run(ctx, ToolCall{
			ID:    "test-no-conflict",
			Name:  "write_workflow",
			Input: string(inputJSON),
		})

		require.NoError(t, err)
		assert.False(t, resp.IsError, "Should succeed: %s", resp.Content)
	})
}

func TestWriteWorkflow_ValidationErrors(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	tool := NewWriteWorkflowTool(WithChats(repo), workflowdraftstest.New(t, repo))
	ctx := createTestContext(t, "")

	// Helper to create a draft with unique name
	createDraft := func(t *testing.T) *db.WorkflowDraft {
		now := time.Now()
		uniqueID := uuid.New().String()[:8]
		draft := &db.WorkflowDraft{
			ID:        uuid.New().String(),
			UserID:    "test-user",
			Name:      "placeholder-" + uniqueID,
			Slug:      "placeholder-" + uniqueID,
			CreatedAt: now,
			UpdatedAt: now,
		}
		err := workflowdraftstest.New(t, repo).CreateWorkflowDraft(context.Background(), draft)
		require.NoError(t, err)
		return draft
	}

	t.Run("returns error for empty content", func(t *testing.T) {
		draft := createDraft(t)
		params := WriteWorkflowParams{
			ID:      draft.ID,
			Content: "",
		}

		inputJSON, _ := json.Marshal(params)
		resp, err := tool.Run(ctx, ToolCall{
			ID:    "test-empty",
			Name:  "write_workflow",
			Input: string(inputJSON),
		})

		require.NoError(t, err)
		assert.True(t, resp.IsError)
		assert.Contains(t, resp.Content, "content is required")
	})

	t.Run("returns error for missing name", func(t *testing.T) {
		draft := createDraft(t)
		noNameYAML := `entry: [agent]
nodes:
  - id: agent
    type: call_llm
`
		params := WriteWorkflowParams{
			ID:      draft.ID,
			Content: noNameYAML,
		}

		inputJSON, _ := json.Marshal(params)
		resp, err := tool.Run(ctx, ToolCall{
			ID:    "test-no-name",
			Name:  "write_workflow",
			Input: string(inputJSON),
		})

		require.NoError(t, err)
		assert.True(t, resp.IsError)
		assert.Contains(t, resp.Content, "name is required")
	})

	t.Run("rejects a workflow with validation errors when complete:true and saves nothing", func(t *testing.T) {
		draft := createDraft(t)
		// YAML is valid but workflow structure is invalid (missing entry)
		invalidWorkflow := `name: invalid-workflow
nodes:
  - id: agent
    type: call_llm
`
		params := WriteWorkflowParams{
			ID:       draft.ID,
			Content:  invalidWorkflow,
			Complete: boolPtr(true),
		}

		inputJSON, _ := json.Marshal(params)
		resp, err := tool.Run(ctx, ToolCall{
			ID:    "test-invalid",
			Name:  "write_workflow",
			Input: string(inputJSON),
		})

		require.NoError(t, err)
		assert.True(t, resp.IsError, "validation errors must block a complete write: %s", resp.Content)
		assert.Contains(t, resp.Content, "must pass validation")

		stored, err := workflowdraftstest.New(t, repo).GetWorkflowDraft(context.Background(), draft.ID)
		require.NoError(t, err)
		assert.Equal(t, draft.Definition, stored.Definition, "the rejected content must not be persisted")
	})
}

func TestWriteWorkflow_ResponseStructure(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	tool := NewWriteWorkflowTool(WithChats(repo), workflowdraftstest.New(t, repo))
	ctx := createTestContext(t, "")

	// First create a draft
	// Note: slug must match what generateSlugFromName("test-workflow") produces
	now := time.Now()
	draft := &db.WorkflowDraft{
		ID:        uuid.New().String(),
		UserID:    "test-user",
		Name:      "test-workflow",
		Slug:      "test-workflow",
		CreatedAt: now,
		UpdatedAt: now,
	}
	err := workflowdraftstest.New(t, repo).CreateWorkflowDraft(context.Background(), draft)
	require.NoError(t, err)

	t.Run("returns structured response with all fields", func(t *testing.T) {
		params := WriteWorkflowParams{
			ID:      draft.ID,
			Content: validWorkflowYAML,
		}

		inputJSON, _ := json.Marshal(params)
		resp, err := tool.Run(ctx, ToolCall{
			ID:    "test-response",
			Name:  "write_workflow",
			Input: string(inputJSON),
		})

		require.NoError(t, err)
		assert.False(t, resp.IsError, "Should not be an error: %s", resp.Content)

		// Verify metadata is valid JSON
		var result WriteWorkflowResult
		err = json.Unmarshal([]byte(resp.Metadata), &result)
		require.NoError(t, err, "Metadata should be valid JSON")

		// Verify all fields are populated
		assert.NotEmpty(t, result.ID, "ID should be set")
		assert.NotEmpty(t, result.Name, "Name should be set")
		assert.NotEmpty(t, result.Slug, "Slug should be set")
		// Created should be false since we're updating an existing draft
		assert.False(t, result.Created, "Created should be false for update")

		// Verify slug matches the draft's slug (unchanged on update)
		assert.Equal(t, draft.Slug, result.Slug)

		// Verify response text contains key info
		assert.Contains(t, resp.Content, result.ID)
		assert.Contains(t, resp.Content, result.Slug)
	})
}

// =============================================================================
// CreateWorkflow Tests
// =============================================================================

func TestCreateWorkflow_DefaultTemplate(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	tool := NewCreateWorkflowTool(WithChats(repo), workflowdraftstest.New(t, repo), store.NewWorkflowDraftExtStore(repo.ORM()))
	ctx := createTestContext(t, "")

	// Create with no args — should use default template and random name
	resp, err := tool.Run(ctx, ToolCall{ID: "test-1", Name: "create_workflow", Input: "{}"})
	require.NoError(t, err)
	assert.False(t, resp.IsError, "Should not be an error: %s", resp.Content)
	assert.Contains(t, resp.Content, "created successfully")

	// Parse metadata
	var result CreateWorkflowResult
	err = json.Unmarshal([]byte(resp.Metadata), &result)
	require.NoError(t, err, "Metadata should be valid JSON")
	assert.NotEmpty(t, result.ID)
	assert.NotEmpty(t, result.Name)
	assert.NotEmpty(t, result.Slug)

	// Verify draft exists in DB
	draft, err := workflowdraftstest.New(t, repo).GetWorkflowDraft(context.Background(), result.ID)
	require.NoError(t, err)
	require.NotNil(t, draft)
	assert.Equal(t, result.Name, draft.Name)
	assert.NotEmpty(t, draft.Definition)
}

func TestCreateWorkflow_WithName(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	tool := NewCreateWorkflowTool(WithChats(repo), workflowdraftstest.New(t, repo), store.NewWorkflowDraftExtStore(repo.ORM()))
	ctx := createTestContext(t, "")

	name := "my-custom-workflow"
	inputJSON, _ := json.Marshal(CreateWorkflowParams{Name: &name})
	resp, err := tool.Run(ctx, ToolCall{ID: "test-1", Name: "create_workflow", Input: string(inputJSON)})
	require.NoError(t, err)
	assert.False(t, resp.IsError, "Should not be an error: %s", resp.Content)

	var result CreateWorkflowResult
	err = json.Unmarshal([]byte(resp.Metadata), &result)
	require.NoError(t, err)
	assert.Equal(t, name, result.Name)
	assert.Equal(t, "my-custom-workflow", result.Slug)

	// Verify the template has the name replaced
	draft, err := workflowdraftstest.New(t, repo).GetWorkflowDraft(context.Background(), result.ID)
	require.NoError(t, err)
	assert.Contains(t, draft.Definition, "name: my-custom-workflow")
	assert.NotContains(t, draft.Definition, "name: agent")
}

func TestCreateWorkflow_WithContent(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	tool := NewCreateWorkflowTool(WithChats(repo), workflowdraftstest.New(t, repo), store.NewWorkflowDraftExtStore(repo.ORM()))
	ctx := createTestContext(t, "")

	content := validWorkflowYAML
	inputJSON, _ := json.Marshal(CreateWorkflowParams{Content: &content})
	resp, err := tool.Run(ctx, ToolCall{ID: "test-1", Name: "create_workflow", Input: string(inputJSON)})
	require.NoError(t, err)
	assert.False(t, resp.IsError, "Should not be an error: %s", resp.Content)

	var result CreateWorkflowResult
	err = json.Unmarshal([]byte(resp.Metadata), &result)
	require.NoError(t, err)
	// Name should be extracted from the YAML
	assert.Equal(t, "test-workflow", result.Name)
	assert.Equal(t, "test-workflow", result.Slug)

	// Verify content is stored as-is
	draft, err := workflowdraftstest.New(t, repo).GetWorkflowDraft(context.Background(), result.ID)
	require.NoError(t, err)
	assert.Equal(t, validWorkflowYAML, draft.Definition)
}

func TestCreateWorkflow_WithInvalidContent(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	tool := NewCreateWorkflowTool(WithChats(repo), workflowdraftstest.New(t, repo), store.NewWorkflowDraftExtStore(repo.ORM()))
	ctx := createTestContext(t, "")

	// Does not parse as a workflow: rejected even as a draft.
	invalidYAML := "name: broken\nnodes: not-a-list"
	inputJSON, _ := json.Marshal(CreateWorkflowParams{Content: &invalidYAML})
	resp, err := tool.Run(ctx, ToolCall{ID: "test-1", Name: "create_workflow", Input: string(inputJSON)})
	require.NoError(t, err)
	assert.True(t, resp.IsError, "unparseable content must block the create: %s", resp.Content)
	assert.Contains(t, resp.Content, "NOT created")

	// Nothing was created.
	existing, err := workflowdraftstest.New(t, repo).GetWorkflowDraftBySlug(context.Background(), "test-user", "broken")
	require.NoError(t, err)
	assert.Nil(t, existing)
}

// racingDraftStore runs another write just before the first versioned save,
// as a second edit_workflow call issued in the same turn does.
type racingDraftStore struct {
	WorkflowDrafts
	race func()
}

func (s *racingDraftStore) UpdateWorkflowDraftDefinitionAtVersion(ctx context.Context, id string, version int64, name, slug, definition string, status db.WorkflowDraftStatus) error {
	if race := s.race; race != nil {
		s.race = nil
		race()
	}
	return s.WorkflowDrafts.UpdateWorkflowDraftDefinitionAtVersion(ctx, id, version, name, slug, definition, status)
}

// Two edits of non-overlapping regions that both read one version must both
// land: the second is re-applied to the content the first saved. Before, both
// reported success and only one persisted.
func TestEditWorkflow_ConcurrentEditsBothApply(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := createTestContext(t, "")

	const content = "name: race-test\ndescription: one\nentry: [agent]\nnodes:\n  - id: agent\n    type: call_llm\n    args:\n      model: mock\nedges: []\n"
	now := time.Now()
	draft := &db.WorkflowDraft{
		ID: uuid.New().String(), UserID: "test-user", Name: "race-test", Slug: "race-test-" + uuid.NewString()[:8],
		Definition: content, Status: db.WorkflowDraftStatusDraft, CreatedAt: now, UpdatedAt: now,
	}
	require.NoError(t, workflowdraftstest.New(t, repo).CreateWorkflowDraft(context.Background(), draft))

	edit := func(drafts writeWorkflowDrafts, oldS, newS string) ToolResponse {
		in, _ := json.Marshal(EditWorkflowParams{ID: draft.ID, OldString: oldS, NewString: newS})
		resp, err := NewEditWorkflowTool(WithChats(repo), drafts).Run(ctx, ToolCall{ID: "e", Name: EditWorkflowToolName, Input: string(in)})
		require.NoError(t, err)
		return resp
	}
	store := &racingDraftStore{WorkflowDrafts: workflowdraftstest.New(t, repo)}
	store.race = func() {
		resp := edit(workflowdraftstest.New(t, repo), "description: one", "description: two")
		require.False(t, resp.IsError, resp.Content)
	}
	resp := edit(store, "model: mock", "model: other")
	require.False(t, resp.IsError, resp.Content)

	got, err := workflowdraftstest.New(t, repo).GetWorkflowDraft(context.Background(), draft.ID)
	require.NoError(t, err)
	assert.Contains(t, got.Definition, "description: two", "the racing edit is kept")
	assert.Contains(t, got.Definition, "model: other", "the edit saved second is re-applied, not dropped")
}

// A caller that pinned expected_version gets the conflict instead of a retry.
func TestEditWorkflow_PinnedVersionConflictsInsteadOfRetrying(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := createTestContext(t, "")

	now := time.Now()
	draft := &db.WorkflowDraft{
		ID: uuid.New().String(), UserID: "test-user", Name: "race-pinned", Slug: "race-pinned-" + uuid.NewString()[:8],
		Definition: validWorkflowYAML, Status: db.WorkflowDraftStatusDraft, CreatedAt: now, UpdatedAt: now,
	}
	require.NoError(t, workflowdraftstest.New(t, repo).CreateWorkflowDraft(context.Background(), draft))
	read, err := workflowdraftstest.New(t, repo).GetWorkflowDraft(context.Background(), draft.ID)
	require.NoError(t, err)

	drafts := workflowdraftstest.New(t, repo)
	store := &racingDraftStore{WorkflowDrafts: drafts, race: func() {
		require.NoError(t, drafts.UpdateWorkflowDraftDefinition(context.Background(), draft.ID, read.Name, read.Slug, strings.Replace(validWorkflowYAML, "edges: []", "edges: []\n", 1), db.WorkflowDraftStatusDraft))
	}}
	in, _ := json.Marshal(EditWorkflowParams{ID: draft.ID, OldString: "model: mock", NewString: "model: other", ExpectedVersion: &read.Version})
	resp, err := NewEditWorkflowTool(WithChats(repo), store).Run(ctx, ToolCall{ID: "e", Name: EditWorkflowToolName, Input: string(in)})
	require.NoError(t, err)
	assert.True(t, resp.IsError, resp.Content)
	assert.Contains(t, resp.Content, "was not applied")

	got, err := workflowdraftstest.New(t, repo).GetWorkflowDraft(context.Background(), draft.ID)
	require.NoError(t, err)
	assert.Contains(t, got.Definition, "model: mock")
}
