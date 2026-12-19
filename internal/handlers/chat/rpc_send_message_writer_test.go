// Copyright (c) 2025 Reliant Labs
package chat

import (
	"context"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/enums/v1"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// SendMessage writes its notes and its message through the messagewrite
// service, as composed in production (app.newMessagewrite). These tests wire
// that service in place of the repository and pin what each write path keeps:
// the writes inside the send's transaction join it, and a named send is saved
// at most once.

// recordingWriter is the production message writer, recording each call.
type recordingWriter struct {
	messagewrite.Service
	mu    sync.Mutex
	calls []writerCall
}

type writerCall struct {
	once    bool
	role    reliantv1.MessageRole
	content string
}

func newRecordingWriter(t *testing.T, repo *db.TestDB) *recordingWriter {
	t.Helper()
	o := repo.ORM()
	svc, err := messagewrite.New(messagewrite.Deps{
		Tx:          repo,
		Order:       store.NewMessageOrderCounterExtStore(o),
		Messages:    store.NewMessageExtStore(o),
		Windows:     store.NewContextWindowExtStore(o),
		Threads:     store.NewThreadExtStore(o),
		Workflows:   store.NewWorkflowExtStore(o),
		Blocks:      store.NewMessageContentBlockExtStore(o),
		Attachments: store.NewAttachmentExtStore(o),
		Updates:     chatupdates.Over(repo),
	})
	require.NoError(t, err)
	return &recordingWriter{Service: messagewrite.NewServiceWithForgeMiddleware(svc)}
}

func (w *recordingWriter) record(once bool, role int32, content string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.calls = append(w.calls, writerCall{once: once, role: reliantv1.MessageRole(role), content: content})
}

func (w *recordingWriter) recorded() []writerCall {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]writerCall(nil), w.calls...)
}

func (w *recordingWriter) SaveMessageToThread(ctx context.Context, chatID, thread string, role int32, content string, workflowID *string, attachmentIDs []string, displayStyle *int32) (*core.Message, error) {
	w.record(false, role, content)
	return w.Service.SaveMessageToThread(ctx, chatID, thread, role, content, workflowID, attachmentIDs, displayStyle)
}

func (w *recordingWriter) SaveMessageToThreadOnce(ctx context.Context, chatID, thread string, role int32, content string, workflowID *string, attachmentIDs []string, displayStyle *int32, messageID string) (*core.Message, bool, error) {
	w.record(true, role, content)
	return w.Service.SaveMessageToThreadOnce(ctx, chatID, thread, role, content, workflowID, attachmentIDs, displayStyle, messageID)
}

func withNote(req *connect.Request[reliantv1.SendMessageRequest], note string) *connect.Request[reliantv1.SendMessageRequest] {
	req.Msg.Messages = append(req.Msg.Messages, &reliantv1.InputMessage{
		Role: reliantv1.MessageRole_MESSAGE_ROLE_SYSTEM, Content: note,
	})
	return req
}

// A send to a chat with no live run saves its note and its message to the
// transcript through the writer; without a client id, as a plain save.
func TestSendMessage_UnnamedSendSavesThroughMessageWriter(t *testing.T) {
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx, fx := setupAbsorbFixture(t, repo, "test-user", db.Completed())
	service, _ := idempotentService(t, repo, db.Completed(), enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)
	writer := newRecordingWriter(t, repo)
	service.deps.Writer = writer

	resp, err := service.SendMessage(ctx, withNote(sendMessageRequest(t, fx.chatID, "hello"), "a note"))
	require.NoError(t, err)

	assert.Equal(t, []writerCall{
		{role: reliantv1.MessageRole_MESSAGE_ROLE_SYSTEM, content: "a note"},
		{role: reliantv1.MessageRole_MESSAGE_ROLE_USER, content: "hello"},
	}, writer.recorded())
	assert.Equal(t, 1, countUserMessages(t, ctx, repo, fx.chatID, "a note"))
	assert.Equal(t, 1, countUserMessages(t, ctx, repo, fx.chatID, "hello"))
	saved, err := rowreads.Of(repo).GetMessage(ctx, resp.Msg.MessageId)
	require.NoError(t, err)
	require.NotNil(t, saved)
	assert.Equal(t, fx.chatID, saved.ChatID)
}

// A named send is saved once, under the client's id, and a repeat of it
// writes nothing further.
func TestSendMessage_NamedSendSavesOnceThroughMessageWriter(t *testing.T) {
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx, fx := setupAbsorbFixture(t, repo, "test-user", db.Completed())
	service, temporal := idempotentService(t, repo, db.Completed(), enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)
	writer := newRecordingWriter(t, repo)
	service.deps.Writer = writer
	id := uuid.NewString()

	resp, err := service.SendMessage(ctx, withNote(sendNamed(t, fx.chatID, "named", id), "a note"))
	require.NoError(t, err)
	assert.Equal(t, id, resp.Msg.MessageId)
	assert.Equal(t, []writerCall{
		{role: reliantv1.MessageRole_MESSAGE_ROLE_SYSTEM, content: "a note"},
		{once: true, role: reliantv1.MessageRole_MESSAGE_ROLE_USER, content: "named"},
	}, writer.recorded())

	temporal.status = enums.WORKFLOW_EXECUTION_STATUS_RUNNING
	resp, err = service.SendMessage(ctx, withNote(sendNamed(t, fx.chatID, "named", id), "a note"))
	require.NoError(t, err)
	assert.Equal(t, id, resp.Msg.MessageId)
	assert.Len(t, writer.recorded(), 2, "the repeat writes nothing")
	assert.Equal(t, 1, countUserMessages(t, ctx, repo, fx.chatID, "a note"))
	assert.Equal(t, 1, countUserMessages(t, ctx, repo, fx.chatID, "named"))
}

// missFirstLookup answers the send's first "already saved?" check with no,
// as a twin that commits between that check and the insert leaves it.
type missFirstLookup struct {
	Messages
	mu     sync.Mutex
	missed bool
}

func (m *missFirstLookup) FindMessage(ctx context.Context, id string) (*core.Message, error) {
	m.mu.Lock()
	miss := !m.missed
	m.missed = true
	m.mu.Unlock()
	if miss {
		return nil, nil
	}
	return m.Messages.FindMessage(ctx, id)
}

// Two repeats of a named send racing past the check: the loser's once-save
// writes nothing, and the note the writer saved ahead of it inside the send's
// transaction rolls back with it. The caller is answered with the winner's id.
func TestSaveIncomingMessages_OnceLoserRollsBackItsNotes(t *testing.T) {
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx, fx := setupAbsorbFixture(t, repo, "test-user", db.Completed())
	service, _ := idempotentService(t, repo, db.Completed(), enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)
	writer := newRecordingWriter(t, repo)
	service.deps.Writer = writer
	service.deps.Messages = &missFirstLookup{Messages: service.deps.Messages}
	id := uuid.NewString()

	// The winner, committed first.
	_, created, err := writer.Service.SaveMessageToThreadOnce(ctx, fx.chatID, fx.rootThreadID,
		int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), "named", &fx.rootThreadID, nil, nil, id)
	require.NoError(t, err)
	require.True(t, created)

	chat, err := store.GetChat(ctx, repo.ORM(), fx.chatID)
	require.NoError(t, err)
	req := sendNamed(t, fx.chatID, "named", id)
	notes := []*reliantv1.InputMessage{{Role: reliantv1.MessageRole_MESSAGE_ROLE_SYSTEM, Content: "a losing note"}}
	savedID, err := service.saveIncomingMessages(ctx, req, chat, fx.rootThreadID, fx.rootThreadID, notes, "named", true)
	require.NoError(t, err)

	assert.Equal(t, id, savedID)
	assert.Equal(t, []writerCall{
		{role: reliantv1.MessageRole_MESSAGE_ROLE_SYSTEM, content: "a losing note"},
		{once: true, role: reliantv1.MessageRole_MESSAGE_ROLE_USER, content: "named"},
	}, writer.recorded())
	assert.Zero(t, countUserMessages(t, ctx, repo, fx.chatID, "a losing note"), "the note rolls back with the send's transaction")
	assert.Equal(t, 1, countUserMessages(t, ctx, repo, fx.chatID, "named"))
}

// A send to a running thread queues its message and saves its note to the
// transcript through the writer; a changed param adds the hidden notice.
func TestSendMessage_QueuedSendSavesNotesThroughMessageWriter(t *testing.T) {
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx, fx := setupAbsorbFixture(t, repo, "test-user", db.Active())
	service, _ := idempotentService(t, repo, db.Active(), enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
	writer := newRecordingWriter(t, repo)
	service.deps.Writer = writer

	resp, err := service.SendMessage(ctx, withNote(sendMessageRequest(t, fx.chatID, "queued"), "a note"))
	require.NoError(t, err)
	assert.True(t, resp.Msg.Queued)

	calls := writer.recorded()
	require.NotEmpty(t, calls)
	assert.Equal(t, writerCall{role: reliantv1.MessageRole_MESSAGE_ROLE_SYSTEM, content: "a note"}, calls[0])
	assert.Contains(t, calls, writerCall{role: reliantv1.MessageRole_MESSAGE_ROLE_SYSTEM, content: paramsChangedNotice})
	for _, c := range calls {
		assert.NotEqual(t, reliantv1.MessageRole_MESSAGE_ROLE_USER, c.role, "a queued message is not written to the transcript")
	}
	assert.Equal(t, 1, countUserMessages(t, ctx, repo, fx.chatID, "a note"))
	assert.Equal(t, 1, countUserMessages(t, ctx, repo, fx.chatID, paramsChangedNotice))
	queued, err := store.ListQueuedAgentMessagesForThread(ctx, repo.ORM(), fx.rootThreadID)
	require.NoError(t, err)
	assert.Len(t, queued, 1)
}

// paramsChangedNotice is the hidden note SendMessage saves when a live run's
// params change.
const paramsChangedNotice = "Some of your params have changed, which may include mode, tools, temperature, or something else. Please continue as planned."
