package chat

import (
	"context"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/structpb"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/agentmailbox"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/preset"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/store"
)

func modelInput(defaultSelector *reliantv1.ModelSelector) *reliantv1.Input {
	cfg := &reliantv1.ModelInputConfig{}
	if defaultSelector != nil {
		cfg.Default = defaultSelector
	}
	return &reliantv1.Input{
		Type:   "model",
		Config: &reliantv1.Input_ModelInput{ModelInput: cfg},
	}
}

func groupInput(inputs map[string]*reliantv1.Input) *reliantv1.Input {
	return &reliantv1.Input{
		Type: "group",
		Config: &reliantv1.Input_GroupInput{GroupInput: &reliantv1.GroupInputConfig{
			Inputs: inputs,
		}},
	}
}

func TestBuildWorkflowInputs_EmptyToolsOverridesPreset(t *testing.T) {
	t.Parallel()

	service := &Service{}
	projectPath := t.TempDir()

	presetLoader := preset.NewLoaderForProject(projectPath)
	agentPreset, err := presetLoader.Load("general")
	require.NoError(t, err)
	require.NotNil(t, agentPreset)

	expectedToolsRaw, ok := agentPreset.Params["tools"]
	require.True(t, ok, "general preset should define tools")
	expectedTools, ok := expectedToolsRaw.([]interface{})
	require.True(t, ok, "tools should be a list")
	require.NotEmpty(t, expectedTools)

	userParams := map[string]*structpb.Value{
		"tools": structpb.NewListValue(&structpb.ListValue{Values: []*structpb.Value{}}),
	}

	initialInputs, err := service.launcher().BuildWorkflowInputs(
		context.Background(),
		"user-1",
		launch.Checkout{Path: projectPath},
		"",
		"builtin://agent",
		map[string]string{"default": "general"},
		userParams,
	)
	require.NoError(t, err)

	toolsRaw, exists := initialInputs["tools"]
	require.True(t, exists)
	tools, ok := toolsRaw.([]interface{})
	require.True(t, ok)
	require.Empty(t, tools)
}

func TestBuildWorkflowInputs_EmptySpawnPresetsOverridesPreset(t *testing.T) {
	t.Parallel()

	service := &Service{}
	projectPath := t.TempDir()

	presetLoader := preset.NewLoaderForProject(projectPath)
	agentPreset, err := presetLoader.Load("general")
	require.NoError(t, err)
	require.NotNil(t, agentPreset)

	expectedSpawnPresetsRaw, ok := agentPreset.Params["spawn_presets"]
	require.True(t, ok, "general preset should define spawn_presets")
	expectedSpawnPresets, ok := expectedSpawnPresetsRaw.([]interface{})
	require.True(t, ok, "spawn_presets should be a list")
	require.NotEmpty(t, expectedSpawnPresets)

	userParams := map[string]*structpb.Value{
		"spawn_presets": structpb.NewListValue(&structpb.ListValue{Values: []*structpb.Value{}}),
	}

	initialInputs, err := service.launcher().BuildWorkflowInputs(
		context.Background(),
		"user-1",
		launch.Checkout{Path: projectPath},
		"",
		"builtin://agent",
		map[string]string{"default": "general"},
		userParams,
	)
	require.NoError(t, err)

	spawnPresetsRaw, exists := initialInputs["spawn_presets"]
	require.True(t, exists)
	spawnPresets, ok := spawnPresetsRaw.([]interface{})
	require.True(t, ok)
	require.Empty(t, spawnPresets)
}

func TestBuildWorkflowInputs_NonEmptyToolsStillOverridePreset(t *testing.T) {
	t.Parallel()

	service := &Service{}
	projectPath := t.TempDir()

	userParams := map[string]*structpb.Value{
		"tools": structpb.NewListValue(&structpb.ListValue{Values: []*structpb.Value{
			structpb.NewStringValue("mcp__search"),
		}}),
	}

	initialInputs, err := service.launcher().BuildWorkflowInputs(
		context.Background(),
		"user-1",
		launch.Checkout{Path: projectPath},
		"",
		"builtin://agent",
		map[string]string{"default": "general"},
		userParams,
	)
	require.NoError(t, err)

	toolsRaw, exists := initialInputs["tools"]
	require.True(t, exists)
	tools, ok := toolsRaw.([]interface{})
	require.True(t, ok)
	require.Equal(t, []interface{}{"mcp__search"}, tools)
}

func TestBuildWorkflowInputs_WorkflowBuilderPresetUsesProviderNeutralFlagshipModel(t *testing.T) {
	t.Parallel()

	service := &Service{}
	projectPath := t.TempDir()

	initialInputs, err := service.launcher().BuildWorkflowInputs(
		context.Background(),
		"user-1",
		launch.Checkout{Path: projectPath},
		"",
		"builtin://agent",
		map[string]string{"": "workflow_builder"},
		nil,
	)
	require.NoError(t, err)

	modelRaw, exists := initialInputs["model"]
	require.True(t, exists)
	modelMap, ok := modelRaw.(map[string]interface{})
	require.True(t, ok)
	require.NotContains(t, modelMap, "id")
	require.Equal(t, []interface{}{models.TagFlagship}, modelMap["tags"])

	_, err = models.MustGetRegistry().Resolve(
		models.ModelSelector{Tags: []string{models.TagFlagship}},
		[]string{"codex"},
	)
	require.NoError(t, err, "workflow_builder flagship selector should resolve for Codex-only users")
}

func TestValidateWorkflowInputs_WorkflowBuilderModelThinkingShape(t *testing.T) {
	t.Parallel()

	service := &Service{}
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, "user-1")

	validInputs := map[string]interface{}{
		"mode": "auto",
		"model": map[string]interface{}{
			"id":             "mock",
			"thinking_level": "high",
		},
	}

	require.Empty(t, service.launcher().ValidateChatWorkflowInputs(ctx, "user-1", &db.Chat{ProjectID: "project-1"}, "builtin://agent", validInputs))

	invalidInputs := map[string]interface{}{
		"mode":           "auto",
		"thinking_level": "high",
		"model": map[string]interface{}{
			"id": "mock",
		},
	}

	validationErrors := service.launcher().ValidateChatWorkflowInputs(ctx, "user-1", &db.Chat{ProjectID: "project-1"}, "builtin://agent", invalidInputs)
	require.NotEmpty(t, validationErrors)
	require.Contains(t, validationErrors[0].Error(), "unknown input(s): thinking_level")
}

func TestBuildStateUpdateForActiveWorkflow_AppliesSelectedPresetAndEmptyToolOverride(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	ctx := context.Background()
	service := &Service{deps: Deps{Repo: catalogpintest.Repo(t, repo), Writer: testMessageWriter(repo), Projects: projectaccesstest.For(repo), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}}

	projectPath := t.TempDir()
	now := time.Now().UTC()
	err := rowreads.Of(repo).CreateProject(ctx, &db.Project{
		ID:         "project-1",
		UserID:     "user-1",
		Name:       "Project",
		Path:       projectPath,
		IsGitRepo:  false,
		CreatedAt:  now,
		UpdatedAt:  now,
		LastActive: now,
	})
	require.NoError(t, err)

	chat := &db.Chat{
		ID:              "chat-1",
		UserID:          "user-1",
		ProjectID:       "project-1",
		WorkflowName:    ptr.Of("builtin://agent"),
		SelectedPresets: map[string]string{"default": "general"},
	}

	params := map[string]*structpb.Value{
		"tools": structpb.NewListValue(&structpb.ListValue{Values: []*structpb.Value{}}),
	}

	stateUpdate, err := service.launcher().BuildStateUpdateForActiveWorkflow(
		ctx,
		"user-1",
		chat,
		"builtin://agent",
		map[string]string{"default": "general"},
		params,
	)
	require.NoError(t, err)

	toolsRaw, exists := stateUpdate["tools"]
	require.True(t, exists)
	tools, ok := toolsRaw.([]interface{})
	require.True(t, ok)
	require.Empty(t, tools)
}

func TestBuildStateUpdateForActiveWorkflow_UsesNewPresetSelection(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	ctx := context.Background()
	service := &Service{deps: Deps{Repo: catalogpintest.Repo(t, repo), Writer: testMessageWriter(repo), Projects: projectaccesstest.For(repo), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}}

	projectPath := t.TempDir()
	now := time.Now().UTC()
	err := rowreads.Of(repo).CreateProject(ctx, &db.Project{
		ID:         "project-2",
		UserID:     "user-2",
		Name:       "Project 2",
		Path:       projectPath,
		IsGitRepo:  false,
		CreatedAt:  now,
		UpdatedAt:  now,
		LastActive: now,
	})
	require.NoError(t, err)

	chat := &db.Chat{
		ID:              "chat-2",
		UserID:          "user-2",
		ProjectID:       "project-2",
		WorkflowName:    ptr.Of("builtin://agent"),
		SelectedPresets: map[string]string{"default": "general"},
	}

	stateUpdate, err := service.launcher().BuildStateUpdateForActiveWorkflow(
		ctx,
		"user-2",
		chat,
		"builtin://agent",
		map[string]string{"default": "general"},
		map[string]*structpb.Value{},
	)
	require.NoError(t, err)

	_, hasTools := stateUpdate["tools"]
	_, hasSpawnPresets := stateUpdate["spawn_presets"]
	require.True(t, hasTools)
	require.True(t, hasSpawnPresets)
}

func TestBuildStateUpdateForActiveWorkflow_AcceptsThinkingInModelSelector(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, "user-3")
	service := &Service{deps: Deps{Repo: catalogpintest.Repo(t, repo), Writer: testMessageWriter(repo), Projects: projectaccesstest.For(repo), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}}

	now := time.Now().UTC()
	err := rowreads.Of(repo).CreateProject(ctx, &db.Project{
		ID:         "project-3",
		UserID:     "user-3",
		Name:       "Project 3",
		Path:       t.TempDir(),
		IsGitRepo:  false,
		CreatedAt:  now,
		UpdatedAt:  now,
		LastActive: now,
	})
	require.NoError(t, err)

	chat := &db.Chat{
		ID:              "chat-3",
		UserID:          "user-3",
		ProjectID:       "project-3",
		WorkflowName:    ptr.Of("builtin://agent"),
		SelectedPresets: map[string]string{"": "workflow_builder"},
	}

	params := map[string]*structpb.Value{
		"mode": structpb.NewStringValue("auto"),
		"model": structpb.NewStructValue(&structpb.Struct{Fields: map[string]*structpb.Value{
			"id":             structpb.NewStringValue("mock"),
			"thinking_level": structpb.NewStringValue("high"),
		}}),
	}

	stateUpdate, err := service.launcher().BuildStateUpdateForActiveWorkflow(
		ctx,
		"user-3",
		chat,
		"builtin://agent",
		map[string]string{"": "workflow_builder"},
		params,
	)
	require.NoError(t, err)

	require.NotContains(t, stateUpdate, "thinking_level")
	modelMap, ok := stateUpdate["model"].(map[string]interface{})
	require.True(t, ok)
	require.Equal(t, "mock", modelMap["id"])
	require.Equal(t, "high", modelMap["thinking_level"])
	require.Empty(t, service.launcher().ValidateChatWorkflowInputs(ctx, "user-3", &db.Chat{ProjectID: "project-3"}, "builtin://agent", stateUpdate))
}

func TestBuildWorkflowInputs_LoadsUserPresetToolsFromDatabase(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	ctx := context.Background()
	service := &Service{deps: Deps{Repo: catalogpintest.Repo(t, repo), Writer: testMessageWriter(repo), Projects: projectaccesstest.For(repo), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}}
	projectPath := t.TempDir()
	now := time.Now().UTC()
	projectID := "project-user-preset"
	userID := "user-user-preset"

	err := rowreads.Of(repo).CreateProject(ctx, &db.Project{
		ID:         projectID,
		UserID:     userID,
		Name:       "Project User Preset",
		Path:       projectPath,
		IsGitRepo:  false,
		CreatedAt:  now,
		UpdatedAt:  now,
		LastActive: now,
	})
	require.NoError(t, err)

	customTools := []interface{}{"tag:coding:default"}
	_, err = rowreads.Of(repo).CreatePreset(ctx, &db.Preset{
		ID:        uuid.New().String(),
		UserID:    userID,
		ProjectID: ptr.Of(projectID),
		Name:      "General MCP Copy",
		Slug:      "general-mcp-copy",
		Tag:       "agent",
		Params: map[string]interface{}{
			"tools":         customTools,
			"spawn_presets": []interface{}{"general", "researcher"},
		},
	})
	require.NoError(t, err)

	initialInputs, err := service.launcher().BuildWorkflowInputs(
		ctx,
		userID,
		launch.Checkout{Path: projectPath},
		projectID,
		"builtin://agent",
		map[string]string{"default": "general-mcp-copy"},
		map[string]*structpb.Value{},
	)
	require.NoError(t, err)

	require.Equal(t, customTools, initialInputs["tools"])
	require.Equal(t, []interface{}{"general", "researcher"}, initialInputs["spawn_presets"])
}

func TestNormalizeLegacyModelSelectorString(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		raw           string
		wantID        string
		wantProviders []interface{}
		wantNil       bool
	}{
		{
			name:    "plain model id",
			raw:     "gpt-5.4-mini",
			wantID:  "gpt-5.4-mini",
			wantNil: false,
		},
		{
			name:          "legacy model at provider",
			raw:           "gpt-5.4-mini@codex",
			wantID:        "gpt-5.4-mini",
			wantProviders: []interface{}{"codex"},
			wantNil:       false,
		},
		{
			name:          "whitespace trimmed",
			raw:           "  gpt-5.4-mini@openai  ",
			wantID:        "gpt-5.4-mini",
			wantProviders: []interface{}{"openai"},
			wantNil:       false,
		},
		{
			name:    "empty string returns nil",
			raw:     "   ",
			wantNil: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotID, got := launch.NormalizeLegacyModelSelectorString(tt.raw)
			if tt.wantNil {
				require.Nil(t, got)
				require.Empty(t, gotID)
				return
			}
			require.NotNil(t, got)
			require.Equal(t, tt.wantID, gotID)
			require.Equal(t, tt.wantID, got["id"])
			if tt.wantProviders == nil {
				_, exists := got["providers"]
				require.False(t, exists)
			} else {
				require.Equal(t, tt.wantProviders, got["providers"])
			}
		})
	}
}

func TestNormalizeModelInputs_ConvertsLegacyModelProviderString(t *testing.T) {
	t.Parallel()

	inputs := map[string]interface{}{
		"agent": map[string]interface{}{
			"model": "gpt-5.4-mini@codex",
		},
	}
	schemas := map[string]*reliantv1.Input{
		"agent": groupInput(map[string]*reliantv1.Input{
			"model": modelInput(nil),
		}),
	}

	launch.NormalizeModelInputs(inputs, schemas)

	agent, ok := inputs["agent"].(map[string]interface{})
	require.True(t, ok)
	modelValue, ok := agent["model"].(map[string]interface{})
	require.True(t, ok)
	require.Equal(t, "gpt-5.4-mini", modelValue["id"])
	require.Equal(t, []interface{}{"codex"}, modelValue["providers"])
}

func TestBuildWorkflowInputs_EmptyNestedListsOverridePresetGroupValues(t *testing.T) {
	t.Parallel()

	service := &Service{}
	projectPath := t.TempDir()

	userParamsValue, err := structpb.NewValue(map[string]interface{}{
		"tools":         []interface{}{},
		"spawn_presets": []interface{}{},
	})
	require.NoError(t, err)

	initialInputs, err := service.launcher().BuildWorkflowInputs(
		context.Background(),
		"user-1",
		launch.Checkout{Path: projectPath},
		"",
		"builtin://agent",
		map[string]string{"default": "general"},
		map[string]*structpb.Value{"default": userParamsValue},
	)
	require.NoError(t, err)

	defaultGroup, ok := initialInputs["default"].(map[string]interface{})
	require.True(t, ok)
	require.Empty(t, defaultGroup["tools"])
	require.Empty(t, defaultGroup["spawn_presets"])
}

func TestValidateWorkflowParamStructure_AcceptsNestedKeys(t *testing.T) {
	t.Parallel()

	agentValue, err := structpb.NewValue(map[string]interface{}{
		"model": map[string]interface{}{"id": "gpt-4o"},
		"mode":  "planning",
	})
	require.NoError(t, err)

	err = launch.ValidateWorkflowParamStructure(map[string]*structpb.Value{
		"agent": agentValue,
	})
	require.NoError(t, err)
}

func TestValidateWorkflowParamStructure_RejectsDottedKeys(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		params   map[string]*structpb.Value
		expected string
	}{
		{
			name: "rejects top-level dotted key",
			params: map[string]*structpb.Value{
				"agent.model": structpb.NewStringValue("gpt-4o"),
			},
			expected: "agent.model",
		},
		{
			name: "rejects nested dotted key",
			params: map[string]*structpb.Value{
				"agent": structpb.NewStructValue(&structpb.Struct{Fields: map[string]*structpb.Value{
					"model.id": structpb.NewStringValue("gpt-4o"),
				}}),
			},
			expected: "agent.model.id",
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			err := launch.ValidateWorkflowParamStructure(testCase.params)
			require.Error(t, err)
			require.Contains(t, err.Error(), testCase.expected)
			require.Contains(t, err.Error(), "nested objects")
		})
	}
}

func TestBuildStateUpdateForActiveWorkflow_AcceptsNestedWorkflowParams(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	ctx := context.Background()
	service := &Service{deps: Deps{Repo: catalogpintest.Repo(t, repo), Writer: testMessageWriter(repo), Projects: projectaccesstest.For(repo), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}}

	projectPath := t.TempDir()
	now := time.Now().UTC()
	err := rowreads.Of(repo).CreateProject(ctx, &db.Project{
		ID:         "project-nested-params",
		UserID:     "user-nested-params",
		Name:       "Project Nested Params",
		Path:       projectPath,
		IsGitRepo:  false,
		CreatedAt:  now,
		UpdatedAt:  now,
		LastActive: now,
	})
	require.NoError(t, err)

	chat := &db.Chat{
		ID:           "chat-nested-params",
		UserID:       "user-nested-params",
		ProjectID:    "project-nested-params",
		WorkflowName: ptr.Of("builtin://agent"),
	}

	agentValue := structpb.NewStructValue(&structpb.Struct{Fields: map[string]*structpb.Value{
		"model": structpb.NewStructValue(&structpb.Struct{Fields: map[string]*structpb.Value{
			"id": structpb.NewStringValue("gpt-4o"),
		}}),
		"mode": structpb.NewStringValue("planning"),
	}})

	stateUpdate, err := service.launcher().BuildStateUpdateForActiveWorkflow(
		ctx,
		"user-nested-params",
		chat,
		"builtin://agent",
		nil,
		map[string]*structpb.Value{"agent": agentValue},
	)
	require.NoError(t, err)

	agentMap, ok := stateUpdate["agent"].(map[string]interface{})
	require.True(t, ok)
	require.Equal(t, "planning", agentMap["mode"])
	require.NotContains(t, stateUpdate, "agent.model")
}

func TestBuildWorkflowInputs_NormalizesBuiltinNestedLegacyModelSelector(t *testing.T) {
	t.Parallel()

	service := &Service{}
	projectPath := t.TempDir()

	initialInputs, err := service.launcher().BuildWorkflowInputs(
		context.Background(),
		"user-builtin-model-normalize",
		launch.Checkout{Path: projectPath},
		"",
		"builtin://agent",
		map[string]string{"default": "general"},
		map[string]*structpb.Value{"model": structpb.NewStringValue("gpt-5.4-mini@codex")},
	)
	require.NoError(t, err)

	modelValue, ok := initialInputs["model"].(map[string]interface{})
	require.True(t, ok)
	require.Equal(t, "gpt-5.4-mini", modelValue["id"])
	require.Equal(t, []interface{}{"codex"}, modelValue["providers"])
}

// The chat's checkout reaches the runtime as engine-injected inputs: project_path
// is workflow.path; worktree_path and worktree_branch are workflow.worktree_path
// and workflow.branch, set only for a chat in a reliant-created worktree. A
// client cannot supply any of them.
func TestBuildWorkflowInputs_InjectsTheChatCheckout(t *testing.T) {
	t.Parallel()

	service := &Service{}
	projectPath := t.TempDir()
	spoof := map[string]*structpb.Value{
		"project_path":    structpb.NewStringValue("/"),
		"worktree_path":   structpb.NewStringValue("/"),
		"worktree_branch": structpb.NewStringValue("evil"),
	}

	inWorktree, err := service.launcher().BuildWorkflowInputs(context.Background(), "user-1",
		launch.Checkout{Path: projectPath, WorktreePath: projectPath, Branch: "feature/x"},
		"", "builtin://agent", nil, spoof)
	require.NoError(t, err)
	require.Equal(t, projectPath, inWorktree["project_path"])
	require.Equal(t, projectPath, inWorktree["worktree_path"])
	require.Equal(t, "feature/x", inWorktree["worktree_branch"])

	mainCheckout, err := service.launcher().BuildWorkflowInputs(context.Background(), "user-1",
		launch.Checkout{Path: projectPath}, "", "builtin://agent", nil, spoof)
	require.NoError(t, err)
	require.Equal(t, projectPath, mainCheckout["project_path"])
	require.NotContains(t, mainCheckout, "worktree_path")
	require.NotContains(t, mainCheckout, "worktree_branch")
}
