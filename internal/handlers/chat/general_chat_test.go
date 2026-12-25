package chat

import (
	"fmt"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/workflow/messageconv"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/enums/v1"
)

func TestGeneralChatStartsWithoutProjectOrMachine(t *testing.T) {
	e := newStartDaemonEnv(t)
	response, err := e.start(t, func(r *pb.StartChatRequest) {
		r.GeneralChat, r.ProjectId, r.Workflow = true, "", ""
	})
	require.NoError(t, err)
	chat := response.Msg.GetChat()
	require.True(t, chat.GetGeneralChat())
	require.True(t, chat.GetNoMachine())
	require.Empty(t, chat.GetActiveDaemonId())
	require.NotEqual(t, e.projectID, chat.GetProjectId())
	project, err := e.svc.deps.ProjectRows.GetProject(e.ctx, chat.GetProjectId())
	require.NoError(t, err)
	require.True(t, project.SystemGeneralChat)
	require.Len(t, e.temporal.inputs, 1)
	require.NotContains(t, e.temporal.inputs[0].Inputs, "session_daemon_id")
}

func TestGeneralChatFirstMessageAttachments(t *testing.T) {
	e := newStartDaemonEnv(t)
	ids := make([]string, 0, 3)
	for _, a := range []struct{ name, mime, kind, content string }{
		{"notes.txt", "text/plain", "file_reference", "unique attached text"},
		{"picture.png", "image/png", "image", "image bytes"},
		{"paper.pdf", "application/pdf", "document", "pdf bytes"},
	} {
		id := uuid.NewString()
		ids = append(ids, id)
		require.NoError(t, rowreads.Of(e.repo).CreateAttachment(e.ctx, &db.Attachment{
			ID: id, UserID: "test-user", Filename: a.name, MimeType: a.mime, AttachmentType: a.kind, Content: []byte(a.content),
		}))
	}
	response, err := e.start(t, func(r *pb.StartChatRequest) {
		r.GeneralChat, r.ProjectId, r.Workflow = true, "", ""
		r.Attachments = ids
	})
	require.NoError(t, err)
	rows, err := rowreads.Of(e.repo).ListMessages(e.ctx, response.Msg.Chat.Id, db.MessageListOptions{})
	require.NoError(t, err)
	messages, err := messageconv.DbMessagesToMessages(e.ctx, rows, rowreads.Of(e.repo))
	require.NoError(t, err)
	require.NotEmpty(t, messages)
	require.Contains(t, messages[0].Parts, message.TextContent{Text: "Contents of notes.txt:\n```\nunique attached text\n```"})
	require.Contains(t, messages[0].Parts, message.BinaryContent{MIMEType: "image/png", Data: []byte("image bytes")})
	require.Contains(t, fmt.Sprint(messages[0].Parts), "attachment_id="+ids[2])
}

func TestGeneralChatQueuedFollowupAttachmentsReachModel(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx, fx := setupAbsorbFixture(t, repo, "test-user", db.Active())
	_, err := repo.ORM().Bun().NewRaw(`UPDATE chats SET general_chat = true WHERE id = ?`, fx.chatID).Exec(ctx)
	require.NoError(t, err)
	service, _ := idempotentService(t, repo, db.Active(), enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
	var ids []string
	for _, a := range []struct{ name, mime, kind, content string }{
		{"followup.txt", "text/plain", "file_reference", "followup text"},
		{"followup.png", "image/png", "image", "image bytes"},
		{"followup.pdf", "application/pdf", "document", "pdf bytes"},
	} {
		id := uuid.NewString()
		ids = append(ids, id)
		require.NoError(t, rowreads.Of(repo).CreateAttachment(ctx, &db.Attachment{
			ID: id, UserID: "test-user", Filename: a.name, MimeType: a.mime, AttachmentType: a.kind, Content: []byte(a.content),
		}))
	}
	req := sendNamed(t, fx.chatID, "followup", uuid.NewString())
	req.Msg.Attachments = ids
	response, err := service.SendMessage(ctx, req)
	require.NoError(t, err)
	require.True(t, response.Msg.Queued)
	drainThreadMailbox(t, repo, fx.chatID, fx.rootThreadID)
	rows, err := rowreads.Of(repo).ListMessages(ctx, fx.chatID, db.MessageListOptions{})
	require.NoError(t, err)
	messages, err := messageconv.DbMessagesToMessages(ctx, rows, rowreads.Of(repo))
	require.NoError(t, err)
	var found bool
	for _, m := range messages {
		if !strings.Contains(fmt.Sprint(m.Parts), "followup text") {
			continue
		}
		found = true
		require.Contains(t, m.Parts, message.BinaryContent{MIMEType: "image/png", Data: []byte("image bytes")})
		require.Contains(t, fmt.Sprint(m.Parts), "attachment_id="+ids[2])
	}
	require.True(t, found, "drained follow-up should include attachment contents")
}

func TestGeneralChatFirstMessageRejectsUnusableAttachments(t *testing.T) {
	e := newStartDaemonEnv(t)
	foreign := uuid.NewString()
	require.NoError(t, rowreads.Of(e.repo).CreateAttachment(e.ctx, &db.Attachment{
		ID: foreign, UserID: "someone-else", Filename: "secret.txt", MimeType: "text/plain", AttachmentType: "file_reference", Content: []byte("secret"),
	}))
	otherOrg := "another-org"
	foreignOrg := uuid.NewString()
	require.NoError(t, rowreads.Of(e.repo).CreateAttachment(e.ctx, &db.Attachment{
		ID: foreignOrg, UserID: "test-user", OrgID: &otherOrg, Filename: "secret.txt", MimeType: "text/plain", AttachmentType: "file_reference", Content: []byte("secret"),
	}))
	for _, id := range []string{foreign, foreignOrg, uuid.NewString()} {
		_, err := e.start(t, func(r *pb.StartChatRequest) {
			r.GeneralChat, r.ProjectId, r.Workflow = true, "", ""
			r.Attachments = []string{id}
		})
		require.Equal(t, connect.CodeNotFound, svcerr.Code(err))
		require.Equal(t, svcerr.NotFound("attachment "+id).Error(), err.Error())
	}
	require.Empty(t, e.temporal.inputs)
}

func TestGeneralChatRejectsScopedLaunches(t *testing.T) {
	e := newStartDaemonEnv(t)
	for name, mutate := range map[string]func(*pb.StartChatRequest){
		"project":       func(r *pb.StartChatRequest) { r.ProjectId = e.projectID },
		"machine":       func(r *pb.StartChatRequest) { r.DaemonId = ptr.Of("machine") },
		"workflow":      func(r *pb.StartChatRequest) { r.Workflow = "builtin://agent" },
		"existing chat": func(r *pb.StartChatRequest) { r.ChatId = ptr.Of("existing") },
	} {
		t.Run(name, func(t *testing.T) {
			_, err := e.start(t, func(r *pb.StartChatRequest) { r.GeneralChat = true; r.ProjectId = ""; r.Workflow = ""; mutate(r) })
			require.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err))
		})
	}
	_, err := e.start(t, func(r *pb.StartChatRequest) { r.Workflow = "builtin://conversation" })
	require.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err))
}
