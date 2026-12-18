// Copyright (c) 2025 Reliant Labs
package chatupdates_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/db/dbtest"
)

// A node's execution state is one NODE_EXECUTION update per call, keyed by
// its run and node, so a run's view reads each node's newest state; it is
// published once it commits.
func TestEmitNodeExecutionEvent_WritesTheNodesStateUnderItsRunAndNode(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	exit := 3

	state := &core.NodeExecutionState{NodeID: "build", NodeType: "run", WorkflowID: "wf-1", ChatID: f.chatID,
		Status: reliantv1.NodeExecutionStatus_NODE_EXECUTION_STATUS_RUNNING}
	require.NoError(t, f.svc.EmitNodeExecutionEvent(ctx, "started", state))
	state.Status = reliantv1.NodeExecutionStatus_NODE_EXECUTION_STATUS_FAILED
	state.ExitCode = &exit
	require.NoError(t, f.svc.EmitNodeExecutionEvent(ctx, "failed", state))
	require.Error(t, f.svc.EmitNodeExecutionEvent(ctx, "started", nil))

	rows := f.chatRows(t)
	require.Len(t, rows, 2)
	for _, row := range rows {
		assert.Equal(t, reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_NODE_EXECUTION, row.UpdateType)
		assert.Equal(t, "wf-1:build", row.EntityID)
	}
	latest, err := f.svc.GetLatestWorkflowNodeUpdates(ctx, f.chatID, "wf-1")
	require.NoError(t, err)
	require.Len(t, latest, 1)
	var data map[string]any
	require.NoError(t, json.Unmarshal(latest[0].Data, &data))
	assert.Equal(t, "failed", data["event_type"])
	assert.EqualValues(t, 3, data["exit_code"])
	assert.Equal(t, "node_execution", data["update_type"])

	chats, _ := f.pub.counts()
	assert.Equal(t, 2, chats)
}

// A service over a repository (Over) publishes through the repository's
// update publisher, read when the update commits: one set after the service
// was built still hears it.
func TestOver_PublishesThroughTheRepositorysPublisher(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()

	svc := chatupdates.Over(f.repo)
	var chats, users int
	f.repo.SetUpdatePublisher(dbtest.Publisher{
		Chat: func(string, int64, core.ChatUpdate) { chats++ },
		User: func(*core.UserUpdate) { users++ },
	})

	require.NoError(t, svc.CreateChatUpdate(ctx, f.chatID, reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_INFO, "info-1", `{}`))
	require.NoError(t, svc.CreateUserUpdate(ctx, &core.UserUpdate{
		UserID: f.userID, UpdateType: reliantv1.UserUpdateType_USER_UPDATE_TYPE_NOTIFICATION,
		EntityType: reliantv1.EntityType_ENTITY_TYPE_SYSTEM, EntityID: "n-1", Data: []byte(`{}`),
	}))
	assert.Equal(t, 1, chats)
	assert.Equal(t, 1, users)
}
