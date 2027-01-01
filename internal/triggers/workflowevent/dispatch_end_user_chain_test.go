// Copyright (c) 2026 Reliant Labs
package workflowevent

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/agentruns"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/triggertest"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
)

// The end user is named on every launch event down the chain, through the real
// launcher and start_run: an end user's run, an automation, two starts, and a
// second automation.
func TestDispatch_TheEndUserIsNamedThroughStartRunAndTheDatabase(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	_, err := f.repo.DB().Exec(`INSERT INTO engine_end_users (id, org_id, external_id) VALUES ('eu-a', 'o1', 'eu-a')`)
	require.NoError(t, err)
	theirRun := f.humanRun("code-review")
	_, err = f.repo.DB().Exec(`UPDATE chats SET end_user_id = 'eu-a', engine_app_id = $2 WHERE id = $1`, theirRun, f.userID)
	require.NoError(t, err)
	on := f.addTrigger(f.userID, f.projectID, "on", "triage", Source{Workflows: []string{"code-review"}, EndUserRuns: true})
	after := f.addTrigger(f.userID, f.projectID, "after", "follow", Source{Workflows: []string{"triage"}, EndUserRuns: true})
	for _, slug := range []string{"triage", "follow"} {
		f.saveDeclaringWorkflow(slug, "name: "+slug+"\nentry: [a]\nnodes:\n  - id: a\n    type: approval\n    args: {title: ok}\n")
	}
	for _, trigger := range []*core.Trigger{on, after} {
		trigger.DaemonID, trigger.NoMachine = "", true
		require.NoError(t, triggertest.Update(ctx, f.repo, trigger))
	}

	results, err := f.dispatcher.Dispatch(ctx, f.finish(theirRun, core.RunEventFinished))
	require.NoError(t, err)
	chats := []string{launchedChat(t, results, on.ID)}

	events := store.NewTriggerEventExtStore(f.repo.ORM())
	startRun := tools.NewStartRunTool(tools.WithChats(f.repo), events, agentruns.New(f.launcher, nil))
	for _, call := range []string{"toolu_1", "toolu_2"} {
		parent := chats[len(chats)-1]
		input, err := json.Marshal(tools.StartRunParams{Workflow: "triage", Message: "go"})
		require.NoError(t, err)
		resp, err := startRun.Run(rctx.NewToolContext(ctx, parent, parent, nil, nil),
			tools.ToolCall{ID: call, Name: tools.StartRunToolName, Input: string(input)})
		require.NoError(t, err)
		require.False(t, resp.IsError, resp.Content)
		var meta tools.StartRunResponseMetadata
		require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
		chats = append(chats, meta.ChatID)
	}

	finished, err := emitFinishedAs(ctx, f, chats[len(chats)-1], "triage")
	require.NoError(t, err)
	results, err = f.dispatcher.Dispatch(ctx, finished)
	require.NoError(t, err)
	chats = append(chats, launchedChat(t, results, after.ID))

	for i, chatID := range chats {
		mark, err := runevents.LaunchEndUserMark(ctx, events, chatID)
		require.NoError(t, err)
		assert.Equal(t, runevents.MarkOfEndUser("eu-a"), mark, "run %d", i)
		row, err := store.NewChatExtStore(f.repo.ORM()).GetChatRow(ctx, chatID)
		require.NoError(t, err)
		assert.Nil(t, row.EndUserID, "run %d is not that end user's usage", i)
	}
}
