// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	activitytypes "github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// The root load of an end user's run says whether its start inputs are what the
// app sent: not for a chat a run or an automation started, nor for a branch of
// one, which keeps its stored inputs.
func TestLoadWorkflowActivity_RootLoadReportsWhereEndUserInputsCameFrom(t *testing.T) {
	t.Parallel()
	repo := db.NewTestRepo(t)
	defer repo.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	app := "svc-" + uuid.NewString()
	projectID := "project-" + uuid.NewString()
	endUser := "eu-" + uuid.NewString()
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{
		ID: projectID, UserID: app, Name: "app", Path: "engine-app://" + app, CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	_, err := repo.ORM().Bun().NewRaw(`INSERT INTO engine_end_users (id, org_id, external_id) VALUES (?0, 'org-1', 'cust-1')`, endUser).Exec(ctx)
	require.NoError(t, err)

	// chat makes a chat with its main thread, forked from parent when one is
	// named, and records its launch as kind with payload ("" records none).
	chat := func(endUserID *string, parent string, kind core.TriggerEventKind, payload map[string]any) string {
		t.Helper()
		id := "chat-" + uuid.NewString()
		require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{
			ID: id, UserID: app, ProjectID: projectID, Title: "run", State: db.ChatStateIdle, NoMachine: true,
			WorkflowID: &id, EndUserID: endUserID, CreatedAt: now, UpdatedAt: now, LastActive: now,
		}))
		thread := &db.Thread{ID: id, ChatID: id, Origin: db.ThreadOriginMain, Status: db.ThreadStatusRunning, CreatedAt: now}
		if parent != "" {
			thread.ParentThreadID = &parent
		}
		_, err := rowreads.Of(repo).CreateThread(ctx, thread)
		require.NoError(t, err)
		_, err = repo.ORM().Bun().NewRaw(`UPDATE chats SET workflow_id = ?0 WHERE id = ?0`, id).Exec(ctx)
		require.NoError(t, err)
		if kind != "" {
			created, err := rowreads.Of(repo).CreateTriggerEvent(ctx, &core.TriggerEvent{
				ID: uuid.NewString(), UserID: app, Kind: kind, DedupeKey: id, OccurredAt: now,
				Payload: payload, Outcome: core.TriggerEventLaunched, ChatID: &id, CreatedAt: now,
			})
			require.NoError(t, err)
			require.True(t, created)
		}
		return id
	}

	loads := NewLoadWorkflowActivity(catalogpintest.Repo(t, repo), workspaceRowsOf(repo)).
		WithChatStarts(chatStarts{store.NewTriggerEventExtStore(repo.ORM()), store.NewThreadExtStore(repo.ORM())})
	source := func(chatID string) string {
		t.Helper()
		out, err := loads.Execute(ctx, LoadWorkflowInput{WorkflowName: "builtin://agent", ChatID: chatID, Root: true})
		require.NoError(t, err)
		return out.EndUserInputs
	}

	fromApp := chat(&endUser, "", core.TriggerEventKindChatStart, map[string]any{})
	require.Equal(t, activitytypes.EndUserInputsFromApp, source(fromApp))
	require.Equal(t, activitytypes.EndUserInputsFromApp, source(chat(&endUser, fromApp, "", nil)), "a branch of the app's chat")

	// Engine's StartRun by an agent launches as agent.start_run without a
	// parent chat; a run's own start names the chat it came from.
	require.Equal(t, activitytypes.EndUserInputsFromApp, source(chat(&endUser, "", core.TriggerEventKindAgentStartRun, map[string]any{})))
	fromRun := chat(&endUser, "", core.TriggerEventKindAgentStartRun, map[string]any{"parent_chat_id": fromApp})
	require.Equal(t, activitytypes.EndUserInputsFromElsewhere, source(fromRun))
	require.Equal(t, activitytypes.EndUserInputsFromElsewhere, source(chat(&endUser, fromRun, "", nil)), "a branch of a run's chat")
	require.Equal(t, activitytypes.EndUserInputsFromElsewhere, source(chat(&endUser, fromRun, core.TriggerEventKindChatStart, map[string]any{})), "a branch somebody has written in")
	require.Equal(t, activitytypes.EndUserInputsFromElsewhere, source(chat(&endUser, "", core.TriggerEventKindSchedule, map[string]any{})))

	// No app's start records these.
	for _, kind := range []core.TriggerEventKind{core.TriggerEventKindManualRun, core.TriggerEventKindCLIRun, core.TriggerEventKindBuilderTest} {
		require.Equal(t, activitytypes.EndUserInputsFromElsewhere, source(chat(&endUser, "", kind, map[string]any{})), "%s", kind)
	}

	require.Empty(t, source(chat(nil, "", core.TriggerEventKindChatStart, map[string]any{})), "no end user")

	// Where how a chat began can no longer be read, no input counts: a chat
	// that is no branch and has no launch record, and a branch whose source
	// chat was deleted.
	require.Equal(t, activitytypes.EndUserInputsFromElsewhere, source(chat(&endUser, "", "", nil)), "no record to read")
	require.Equal(t, activitytypes.EndUserInputsFromElsewhere, source(chat(&endUser, "thread-gone", "", nil)), "the source is gone")

	// A run started from an end user's run says so, with no end user to bill
	// and no input of the app's.
	marked := map[string]any{}
	runevents.MarkEndUserRun(marked, true)
	fromMarked := chat(nil, "", core.TriggerEventKindAgentStartRun, marked)
	loads.WithLaunchEvents(NewTriggerReads(repo.ORM()))
	out, err := loads.Execute(ctx, LoadWorkflowInput{WorkflowName: "builtin://agent", ChatID: fromMarked, Root: true})
	require.NoError(t, err)
	require.Equal(t, activitytypes.EndUserInputsFromElsewhere, out.EndUserInputs)
	require.Empty(t, out.EndUserID)
	require.Empty(t, source(chat(nil, "", core.TriggerEventKindChatStart, map[string]any{})), "an ordinary run is as before")
	require.Empty(t, source(chat(nil, "", "", nil)), "one with no launch record too")

	loads.WithLaunchEvents(&faultyLaunches{failures: 1000})
	_, err = loads.Execute(ctx, LoadWorkflowInput{WorkflowName: "builtin://agent", ChatID: fromMarked, Root: true})
	var retried interface{ RetriedByIdentity() }
	require.ErrorAs(t, err, &retried, "the load is tried again, never taken for unmarked")

	unconfigured := NewLoadWorkflowActivity(catalogpintest.Repo(t, repo), workspaceRowsOf(repo))
	out, err = unconfigured.Execute(ctx, LoadWorkflowInput{WorkflowName: "builtin://agent", ChatID: fromApp, Root: true})
	require.NoError(t, err)
	require.Equal(t, activitytypes.EndUserInputsFromElsewhere, out.EndUserInputs, "with nothing to read the start from, no input counts")
}

type chatStarts struct {
	store.TriggerEventExtStore
	store.ThreadExtStore
}
