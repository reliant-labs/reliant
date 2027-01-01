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
// message on the chat's main thread, attributed to it, under the id the
// launch chose.
func TestSaveSeedMessagesWritesThroughTheMessageWriter(t *testing.T) {
	t.Parallel()
	writer := &MockMessageWriter{
		SaveMessageToThreadFunc: func(context.Context, string, string, int32, string, *string, []string, *int32) (*db.Message, error) {
			return &db.Message{ID: "saved-notice"}, nil
		},
		SaveMessageToThreadOnceFunc: func(context.Context, string, string, int32, string, *string, []string, *int32, string) (*db.Message, bool, error) {
			return nil, true, nil
		},
	}
	l := &Launcher{messages: writer}
	txCtx := context.WithValue(context.Background(), seedTxKey{}, "launch-tx")
	notice := []SeedMessage{{Role: reliantv1.MessageRole_MESSAGE_ROLE_SYSTEM, Content: "notice"}}
	seed := seedContent{userContent: "hello", hasUserContent: true}
	seedID := newSeedMessageID(Spec{Attachments: []string{"att"}}, seed)
	require.NotEmpty(t, seedID.id)

	id, err := l.saveSeedMessages(txCtx, "chat", "thread", notice, seed, []string{"att"}, seedID)
	require.NoError(t, err)
	require.Equal(t, seedID.id, id)

	system := writer.SaveMessageToThreadCalls()
	require.Len(t, system, 1)
	require.Equal(t, int32(reliantv1.MessageRole_MESSAGE_ROLE_SYSTEM), system[0].Role)
	require.Equal(t, "notice", system[0].Content)
	require.Equal(t, "launch-tx", system[0].Ctx.Value(seedTxKey{}), "the save joins the launch transaction")

	user := writer.SaveMessageToThreadOnceCalls()
	require.Len(t, user, 1)
	require.Equal(t, int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), user[0].Role)
	require.Equal(t, "hello", user[0].Content)
	require.Equal(t, []string{"att"}, user[0].AttachmentIDs)
	require.Equal(t, seedID.id, user[0].MessageID)
	require.Equal(t, "launch-tx", user[0].Ctx.Value(seedTxKey{}), "the save joins the launch transaction")
	require.Equal(t, "chat", user[0].ChatID)
	require.Equal(t, "thread", user[0].Thread)
	require.Equal(t, "thread", *user[0].WorkflowID)
}

// The launch names the seed's user message exactly when it saves one.
func TestNewSeedMessageID(t *testing.T) {
	t.Parallel()
	text := seedContent{userContent: "hello", hasUserContent: true}

	require.Equal(t, seedMessageID{}, newSeedMessageID(Spec{}, seedContent{}))
	require.Equal(t, seedMessageID{}, newSeedMessageID(Spec{ClientMessageID: "client-id"}, seedContent{}))
	require.Equal(t, seedMessageID{id: "client-id", fromClient: true}, newSeedMessageID(Spec{ClientMessageID: "client-id"}, text))

	attachmentsOnly := newSeedMessageID(Spec{Attachments: []string{"att"}}, seedContent{})
	require.NotEmpty(t, attachmentsOnly.id)
	require.False(t, attachmentsOnly.fromClient)
}

// A seed with no user message saves none.
func TestSaveSeedMessagesWithoutAUserMessage(t *testing.T) {
	t.Parallel()
	writer := &MockMessageWriter{}
	l := &Launcher{messages: writer}

	id, err := l.saveSeedMessages(context.Background(), "chat", "thread", nil, seedContent{}, nil, seedMessageID{})
	require.NoError(t, err)
	require.Empty(t, id)
	require.Empty(t, writer.SaveMessageToThreadOnceCalls())
	require.Empty(t, writer.SaveMessageToThreadCalls())
}

// The user message saves at most once. A taken id the client chose is
// ErrClientMessageReused; one the launch chose is not the client's doing; a
// failed save is the launch's error.
func TestSaveSeedMessagesSavesOnce(t *testing.T) {
	t.Parallel()
	created := true
	var saveErr error
	writer := &MockMessageWriter{SaveMessageToThreadOnceFunc: func(context.Context, string, string, int32, string, *string, []string, *int32, string) (*db.Message, bool, error) {
		return nil, created, saveErr
	}}
	l := &Launcher{messages: writer}
	seed := seedContent{userContent: "hello", hasUserContent: true}
	client := seedMessageID{id: "client-id", fromClient: true}
	save := func(id seedMessageID) (string, error) {
		return l.saveSeedMessages(context.Background(), "chat", "thread", nil, seed, nil, id)
	}

	id, err := save(client)
	require.NoError(t, err)
	require.Equal(t, "client-id", id)

	created = false
	_, err = save(client)
	require.ErrorIs(t, err, ErrClientMessageReused)
	_, err = save(seedMessageID{id: "chosen"})
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrClientMessageReused)

	saveErr = errors.New("boom")
	_, err = save(client)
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
