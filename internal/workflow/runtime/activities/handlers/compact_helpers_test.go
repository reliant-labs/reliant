// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/llm/drivers"
	"github.com/reliant-labs/reliant/internal/llmusage/llmusagetest"
	"github.com/reliant-labs/reliant/internal/models/message"
	cfgpkg "github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

// newTestCompact is a compact activity over h whose requests go to resolver's
// driver, or through the registry when it is nil.
func newTestCompact(t *testing.T, h *IdempotencyTestHelper, resolver drivers.DriverResolver) *CompactActivity {
	t.Helper()
	repo := h.Repo()
	requests := NewCallLLMActivity(CallLLMDeps{
		Store: catalogpintest.Repo(t, repo), Mailbox: store.NewAgentMessageExtStore(repo.ORM()), Threads: newThreadsFor(h),
		Spawns: store.NewToolCallExtStore(repo.ORM()), ToolResults: toolCallsOf(repo), DriverResolver: resolver,
		ConfigProvider: ambientConfigProvider{&cfgpkg.Config{}},
		Turns:          store.NewThreadRequestSnapshotExtStore(repo.ORM()),
	}).WithUsageRecorder(llmusagetest.New(t, repo))
	return NewCompactActivity(CompactDeps{Store: catalogpintest.Repo(t, repo), Threads: newThreadsFor(h), Workflows: store.NewWorkflowExtStore(h.Repo().ORM()), Requests: requests})
}

// turnOn is the snapshot of a turn on model that offered no tools.
func turnOn(model *reliantv1.ModelSelector) *turnSnapshot {
	return &turnSnapshot{Args: &reliantv1.CallLLMArgs{
		Model: &reliantv1.CelModelSelector{Value: &reliantv1.CelModelSelector_Literal{Literal: model}},
	}}
}

// recordTurnOn records such a turn as thread's last.
func recordTurnOn(t *testing.T, h *IdempotencyTestHelper, thread, model string) {
	t.Helper()
	raw, err := turnOn(&reliantv1.ModelSelector{Id: model}).encode()
	require.NoError(t, err)
	require.NoError(t, store.PutThreadRequestSnapshot(context.Background(), h.Repo().ORM(), thread, raw, time.Now()))
}

// summarizeAfter asks for the summary of a compaction of thread, in chat,
// dispatched with live, where turn was the thread's last. Accounts are routed
// by routing.
func summarizeAfter(t *testing.T, routing *AccountRouting, chat *db.Chat, thread string, turn *turnSnapshot, live RuntimeContext, selected ...*reliantv1.CelModelSelector) (string, error) {
	t.Helper()
	h := NewIdempotencyTestHelper(t)
	t.Cleanup(h.Cleanup)
	ctx := context.Background()
	project := h.CreateTestProject(ctx, "project-"+chat.ID, chat.UserID)
	h.CreateTestChat(ctx, chat.ID, project.ID, chat.UserID)
	if thread != chat.ID {
		h.CreateTestThread(ctx, chat.ID, thread)
	}
	inProject := *chat
	inProject.ProjectID = project.ID
	live.ChatID, live.Thread = chat.ID, thread

	a := newTestCompact(t, h, nil)
	a.requests.WithAccountRouting(routing)
	var summary string
	var err error
	runInActivity(t, h, func(ctx context.Context) error {
		history := []message.Message{{Role: message.User, Parts: []message.ContentPart{message.TextContent{Text: "hello"}}}}
		summary, _, err = a.summarize(ctx, &inProject, thread, live, turn, history, selected...)
		return nil
	})
	return summary, err
}
