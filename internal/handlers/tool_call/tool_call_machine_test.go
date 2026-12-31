// Copyright (c) 2026 Reliant Labs
package tool_call

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/callmachine"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/db/dbtest"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/toolexec/toolexectest"
)

// notConnected is the router's answer for a named machine that is away.
func notConnected(t *testing.T) error {
	t.Helper()
	err := toolexec.NewNATSDaemonRouter(nil).
		SendToolExecutionCancel(callmachine.With(context.Background(), "ci-box"), "test-user", "x", "x")
	require.True(t, callmachine.IsNotConnected(err), "err = %v", err)
	return err
}

func runningCallOn(t *testing.T, daemonID *string, router *toolexectest.Recorder) (context.Context, *Service, *db.TestDB, dbtest.ToolCall) {
	t.Helper()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, "test-user")
	f := dbtest.SeedToolCall(t, ctx, repo, `{"command":"sleep 600"}`)
	now := time.Now().UTC()
	require.NoError(t, store.UpsertToolCall(ctx, repo.ORM(), &core.ToolCall{
		ID: f.ToolCallID, ChatID: f.ChatID, ToolName: "bash", Status: core.ToolCallStatusExecuting,
		DaemonID: daemonID, RequestedAt: now, StartedAt: &now, CreatedAt: now, UpdatedAt: now,
	}))
	svc := NewTestToolCall(t, WithToolCallDeps(Deps{
		Logger:    testkit.Logger(t),
		Config:    &config.Config{},
		Repo:      rowreads.WithRepo(repo),
		Workflows: store.NewWorkflowExtStore(repo.ORM()),
		Chats:     store.NewChatExtStore(repo.ORM()),
		Router:    router,
	}))
	return ctx, svc, repo, f
}

func TestToolCallSignals_NameTheMachineOfTheCallsRow(t *testing.T) {
	ciBox := "ci-box"
	for name, daemonID := range map[string]*string{"ci-box": &ciBox, "": nil} {
		router := &toolexectest.Recorder{}
		ctx, svc, _, f := runningCallOn(t, daemonID, router)

		_, err := svc.ConvertToBackground(ctx, connect.NewRequest(&reliantv1.ConvertToBackgroundRequest{ToolCallId: f.ToolCallID}))
		require.NoError(t, err)
		_, err = svc.CancelToolCall(ctx, connect.NewRequest(&reliantv1.CancelToolCallRequest{ToolCallId: f.ToolCallID}))
		require.NoError(t, err)

		require.Len(t, router.BackgroundCalls, 1)
		assert.Equal(t, name, router.BackgroundCalls[0].DaemonID)
		require.Len(t, router.CancelCalls, 1)
		assert.Equal(t, name, router.CancelCalls[0].DaemonID)
	}
}

// The call is cancelled for the chat, and whoever reads the answer or the row
// learns that the command itself was not stopped.
func TestCancelToolCall_SaysThatTheCallsMachineIsNotConnected(t *testing.T) {
	ciBox := "ci-box"
	ctx, svc, repo, f := runningCallOn(t, &ciBox, &toolexectest.Recorder{CancelErr: notConnected(t)})

	resp, err := svc.CancelToolCall(ctx, connect.NewRequest(&reliantv1.CancelToolCallRequest{ToolCallId: f.ToolCallID}))
	require.NoError(t, err)
	assert.True(t, resp.Msg.Success)
	assert.Equal(t, "This call's machine is not connected, so the stop could not be delivered. The command may still be running there.", resp.Msg.Message)

	call, err := rowreads.Of(repo).GetToolCall(ctx, f.ToolCallID)
	require.NoError(t, err)
	assert.Equal(t, core.ToolCallStatusCancelled, call.Status)
	require.NotNil(t, call.ErrorMessage)
	assert.Equal(t, resp.Msg.Message, *call.ErrorMessage)
}

// The daemon and execute_tools tell a user's stop by this text.
func TestCancelToolCall_SaysThatTheUserStoppedIt(t *testing.T) {
	router := &toolexectest.Recorder{}
	ctx, svc, repo, f := runningCallOn(t, nil, router)

	_, err := svc.CancelToolCall(ctx, connect.NewRequest(&reliantv1.CancelToolCallRequest{ToolCallId: f.ToolCallID}))
	require.NoError(t, err)

	require.Len(t, router.CancelCalls, 1)
	assert.Equal(t, "user cancelled tool call", router.CancelCalls[0].Reason)
	call, err := rowreads.Of(repo).GetToolCall(ctx, f.ToolCallID)
	require.NoError(t, err)
	require.NotNil(t, call.ErrorMessage)
	assert.Equal(t, "user cancelled tool call", *call.ErrorMessage)
}

// commandRecorder records the generic commands sent to a daemon.
type commandRecorder struct {
	toolexectest.Recorder
	commands []string
}

func (r *commandRecorder) SendDaemonCommand(_ context.Context, _, command string, _ []byte, _ int32) ([]byte, error) {
	r.commands = append(r.commands, command)
	return nil, nil
}

func (r *commandRecorder) SendDaemonCommandToDaemon(ctx context.Context, userID, _, command string, payload []byte, timeoutMs int32) ([]byte, error) {
	return r.SendDaemonCommand(ctx, userID, command, payload, timeoutMs)
}

// A move to the background of a call the user has stopped asks for the move
// and ends nothing: it does not know which process is the call's.
func TestConvertToBackground_EndsNoProcess(t *testing.T) {
	ctx, svc, repo, f := runningCallOn(t, nil, &toolexectest.Recorder{})
	router := &commandRecorder{}
	svc.deps.Router = router
	_, err := svc.CancelToolCall(ctx, connect.NewRequest(&reliantv1.CancelToolCallRequest{ToolCallId: f.ToolCallID}))
	require.NoError(t, err)
	router.CancelCalls = nil

	_, err = svc.ConvertToBackground(ctx, connect.NewRequest(&reliantv1.ConvertToBackgroundRequest{ToolCallId: f.ToolCallID}))
	require.NoError(t, err)

	assert.Empty(t, router.CancelCalls)
	assert.Empty(t, router.commands)
	call, err := rowreads.Of(repo).GetToolCall(ctx, f.ToolCallID)
	require.NoError(t, err)
	assert.Equal(t, core.ToolCallStatusCancelled, call.Status)
}

func TestConvertToBackground_RefusesWhenTheCallsMachineIsNotConnected(t *testing.T) {
	ciBox := "ci-box"
	ctx, svc, repo, f := runningCallOn(t, &ciBox, &toolexectest.Recorder{BackgroundErr: notConnected(t)})

	_, err := svc.ConvertToBackground(ctx, connect.NewRequest(&reliantv1.ConvertToBackgroundRequest{ToolCallId: f.ToolCallID}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnavailable, svcerr.Code(err))

	call, err := rowreads.Of(repo).GetToolCall(ctx, f.ToolCallID)
	require.NoError(t, err)
	assert.Equal(t, core.ToolCallStatusExecuting, call.Status, "the command still runs in the foreground")
}
