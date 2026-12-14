package handlers

import (
	"context"
	"testing"

	"github.com/google/uuid"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	cfgpkg "github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/llm"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/stretchr/testify/require"
)

func TestGeneralConversationProviderBoundary(t *testing.T) {
	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()
	ctx := context.Background()
	project := h.CreateTestProject(ctx, uuid.NewString(), uuid.NewString())
	chat := h.CreateTestChat(ctx, uuid.NewString(), project.ID, project.UserID)
	// The profile is immutable after creation; SaveChat intentionally updates
	// only editable columns. Simulate the flag set at creation.
	_, err := h.Repo().ORM().Bun().NewRaw(`UPDATE chats SET general_chat = true WHERE id = ?`, chat.ID).Exec(ctx)
	require.NoError(t, err)
	h.CreateTestUserMessageWithText(ctx, chat.ID, chat.ID, approvedBriefCanary)
	cfg := &cfgpkg.Config{GlobalMemoryMD: ambientGlobalCanary, ProjectMemoryMD: ambientProjectCanary, RepoMemories: map[string]string{"private": ambientRepoCanary}, Skills: []cfgpkg.StoredSkill{{Name: privateSkillPath, SkillPath: privateSkillPath, Description: skillCatalogCanary, Body: skillBodyCanary}}}
	driver := &ambientCaptureDriver{}
	handler := NewCallLLMActivity(CallLLMDeps{Store: rowreads.WithRepo(h.Repo()), Mailbox: store.NewAgentMessageExtStore(h.Repo().ORM()), Threads: threads.New(threads.Deps{Repo: rowreads.WithRepo(h.Repo()), Messages: store.NewMessageExtStore(h.Repo().ORM()), Senders: store.NewThreadExtStore(h.Repo().ORM())}), Spawns: store.NewToolCallExtStore(h.Repo().ORM()), ConfigProvider: ambientConfigProvider{cfg}, DriverResolver: func(context.Context, string, models.Preferences, ...llm.DriverOption) (llm.Driver, error) {
		return driver, nil
	}})
	input := callLLMInput(chat.ID, chat.ID, "mock-model")
	list := func(values ...string) *reliantv1.CelStringList {
		return &reliantv1.CelStringList{Value: &reliantv1.CelStringList_Literal{Literal: &reliantv1.StringList{Values: values}}}
	}
	args := input.Node.GetCallLlm()
	args.ToolsConfig = &reliantv1.ToolsConfig{PreloadedTools: list("tag:coding:default"), LoadableTools: list("*"), Spawn: list("anything")}
	args.Skills = list(privateSkillPath)
	var out CallLLMOutput
	require.NoError(t, h.ExecuteActivity(handler.Execute, input, &out))
	require.Len(t, driver.sent, 1)
	req := driver.sent[0]
	require.Empty(t, req.Tools)
	text := req.text(t)
	require.Contains(t, text, approvedBriefCanary)
	for _, canary := range []string{ambientGlobalCanary, ambientProjectCanary, ambientRepoCanary, privateSkillPath, skillCatalogCanary, skillBodyCanary} {
		require.NotContains(t, text, canary)
	}
}
