// Copyright (c) 2025 Reliant Labs

package launch

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/daemonplacement"
	"github.com/reliant-labs/reliant/internal/db"
)

type seedTxKey struct{}

// A launch's seed messages are saved through its MessageWriter, on the
// launch transaction's context: the system notices first, then the user's
// message on the chat's main thread, attributed to it.
func TestSaveSeedMessagesWritesThroughTheMessageWriter(t *testing.T) {
	t.Parallel()
	writer := &MockMessageWriter{SaveMessageToThreadFunc: func(_ context.Context, _, _ string, _ int32, _ string, _ *string, _ []string, _ *int32) (*db.Message, error) {
		return &db.Message{ID: "saved-user"}, nil
	}}
	l := &Launcher{messages: writer}
	txCtx := context.WithValue(context.Background(), seedTxKey{}, "launch-tx")
	notice := []SeedMessage{{Role: reliantv1.MessageRole_MESSAGE_ROLE_SYSTEM, Content: "notice"}}

	id, err := l.saveSeedMessages(txCtx, "chat", "thread", notice, seedContent{userContent: "hello", hasUserContent: true}, []string{"att"}, "")
	require.NoError(t, err)
	require.Equal(t, "saved-user", id)

	calls := writer.SaveMessageToThreadCalls()
	require.Len(t, calls, 2)
	require.Equal(t, int32(reliantv1.MessageRole_MESSAGE_ROLE_SYSTEM), calls[0].Role)
	require.Equal(t, "notice", calls[0].Content)
	require.Equal(t, int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), calls[1].Role)
	require.Equal(t, "hello", calls[1].Content)
	require.Equal(t, []string{"att"}, calls[1].AttachmentIDs)
	for _, c := range calls {
		require.Equal(t, "launch-tx", c.Ctx.Value(seedTxKey{}), "the save joins the launch transaction")
		require.Equal(t, "chat", c.ChatID)
		require.Equal(t, "thread", c.Thread)
		require.Equal(t, "thread", *c.WorkflowID)
	}
	require.Empty(t, writer.SaveMessageToThreadOnceCalls())
}

// A client-chosen message id saves at most once: a taken id is
// ErrClientMessageReused, and a failed save is the launch's error.
func TestSaveSeedMessagesSavesAClientIDOnce(t *testing.T) {
	t.Parallel()
	created := true
	var saveErr error
	writer := &MockMessageWriter{SaveMessageToThreadOnceFunc: func(context.Context, string, string, int32, string, *string, []string, *int32, string) (*db.Message, bool, error) {
		return nil, created, saveErr
	}}
	l := &Launcher{messages: writer}
	seed := seedContent{userContent: "hello", hasUserContent: true}

	id, err := l.saveSeedMessages(context.Background(), "chat", "thread", nil, seed, nil, "client-id")
	require.NoError(t, err)
	require.Equal(t, "client-id", id)
	once := writer.SaveMessageToThreadOnceCalls()
	require.Len(t, once, 1)
	require.Equal(t, "client-id", once[0].MessageID)
	require.Empty(t, writer.SaveMessageToThreadCalls())

	created = false
	_, err = l.saveSeedMessages(context.Background(), "chat", "thread", nil, seed, nil, "client-id")
	require.ErrorIs(t, err, ErrClientMessageReused)

	saveErr = errors.New("boom")
	_, err = l.saveSeedMessages(context.Background(), "chat", "thread", nil, seed, nil, "client-id")
	require.ErrorContains(t, err, "failed to save first message: boom")
}

// New refuses a Store without the MessageWriter its seed messages are saved
// through.
func TestNewRequiresMessagesBesideStore(t *testing.T) {
	t.Parallel()
	require.PanicsWithValue(t, "launch: New requires Deps.Messages beside Deps.Store", func() {
		New(Deps{Locks: &MockOrgLocks{}, Store: &MockStore{}, Messages: nil, Chats: nil, TriggerEvents: &MockTriggerEventStore{}, Workflows: nil, Worktrees: nil, Installs: daemonplacement.NewRecords(nil), ProjectRows: nil, Projects: nil, Selections: nil, Threads: nil, Temporal: nil, Runs: nil, TaskQueue: "", Pinner: nil})
	})
}
