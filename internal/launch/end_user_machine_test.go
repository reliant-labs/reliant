// Copyright (c) 2025 Reliant Labs

package launch

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
)

// A run for an end user has no machine, whatever the start asks for.

func (e *endUserStart) spec(t *testing.T, workflow string) Spec {
	endUser := "eu-1"
	return Spec{
		OwnerUserID: launchTestUserID, ProjectID: e.projectID, Workflow: workflow,
		Params: mockModelParams(t), Messages: userSeed("hello"), NewChatID: uuid.NewString(), EndUserID: &endUser,
	}
}

func TestLaunchForAnEndUserRecordsNoMachine(t *testing.T) {
	e := newEndUserStart(t)
	result, err := e.launcher.Launch(e.ctx, chatStartEvent(), e.spec(t, "builtin://agent"))
	require.NoError(t, err)

	chat, err := store.GetChat(e.ctx, e.repo.ORM(), result.Chat.ID)
	require.NoError(t, err)
	assert.True(t, chat.NoMachine)
	assert.Nil(t, chat.ActiveDaemonID)
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM chats WHERE id = ? AND no_machine AND active_daemon_id IS NULL`, chat.ID))
	_, input := e.starter.rootRun(t)
	assert.NotContains(t, input.Inputs, "session_daemon_id")
}

func TestLaunchForAnEndUserRefusesAMachine(t *testing.T) {
	e := newEndUserStart(t)
	spec := e.spec(t, "builtin://agent")
	spec.DaemonID = "machine-1"

	_, err := e.launcher.Launch(e.ctx, chatStartEvent(), spec)
	var validation *ValidationError
	require.True(t, errors.As(err, &validation), "got %T: %v", err, err)
	assert.Equal(t, ValidationFailedPrecondition, validation.Kind)
	assert.Equal(t, "a run for an end user has no machine: omit daemon_id", validation.Reason)
	assert.Empty(t, e.starter.calls)
	assert.Zero(t, e.count(t, `SELECT count(*) FROM chats WHERE id = ?`, spec.NewChatID))
}

func TestLaunchForAnEndUserRefusesAWorkflowThatNeedsAMachine(t *testing.T) {
	e := newEndUserStart(t)
	_, err := e.launcher.Launch(e.ctx, chatStartEvent(), e.spec(t, "builtin://parallel-compete"))
	var validation *ValidationError
	require.True(t, errors.As(err, &validation), "got %T: %v", err, err)
	assert.Contains(t, validation.Error(), "needs a machine")
	assert.Empty(t, e.starter.calls)
}

// A project whose chats land on a machine by default puts an end user's on
// none, whatever the workflow.
func TestLaunchForAnEndUserIgnoresTheProjectsMachine(t *testing.T) {
	e := newEndUserStart(t)
	pinner := &stubPinner{repo: e.repo, target: "vm"}
	e.launcher.pinner = pinner

	result, err := e.launcher.Launch(e.ctx, chatStartEvent(), e.spec(t, "builtin://agent"))
	require.NoError(t, err)
	assert.Equal(t, 1, e.count(t, `SELECT count(*) FROM chats WHERE id = ? AND no_machine AND active_daemon_id IS NULL`, result.Chat.ID))
	_, input := e.starter.rootRun(t)
	assert.NotContains(t, input.Inputs, "session_daemon_id")
}
