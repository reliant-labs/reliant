// Copyright (c) 2025 Reliant Labs
package chat

import (
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

func (e *startDaemonEnv) attachment(t *testing.T, owner string, org *string) string {
	t.Helper()
	id := uuid.NewString()
	require.NoError(t, rowreads.Of(e.repo).CreateAttachment(e.ctx, &db.Attachment{
		ID: id, UserID: owner, OrgID: org, Filename: "notes.txt", MimeType: "text/plain", AttachmentType: "file_reference", Content: []byte("notes"),
	}))
	return id
}

// heldAttachments are the attachment ids chatID's messages hold.
func (e *startDaemonEnv) heldAttachments(t *testing.T, chatID string) []string {
	t.Helper()
	messages, err := rowreads.Of(e.repo).ListMessages(e.ctx, chatID, db.MessageListOptions{})
	require.NoError(t, err)
	var ids []string
	for _, m := range messages {
		blocks, err := rowreads.Of(e.repo).ListContentBlocks(e.ctx, m.ID)
		require.NoError(t, err)
		for _, b := range blocks {
			if b.BlockType == pb.ContentBlockType_CONTENT_BLOCK_TYPE_FILE_REFERENCE && b.Content != nil {
				ids = append(ids, *b.Content)
			}
		}
	}
	return ids
}

// requireNoSuchAttachment is the one answer for an id that is no one's and one
// that is someone else's.
func requireNoSuchAttachment(t *testing.T, err error, id string) {
	t.Helper()
	require.Equal(t, connect.CodeNotFound, svcerr.Code(err), "%v", err)
	require.Equal(t, svcerr.NotFound("attachment "+id).Error(), err.Error())
}

// A chat's first message checks its attachments like every later message.
func TestStartChat_FirstMessageChecksItsAttachments(t *testing.T) {
	e := newStartDaemonEnv(t)
	otherOrg := "another-org"
	before := countChats(t, e)
	for name, id := range map[string]string{
		"someone else's": e.attachment(t, "someone-else", nil),
		"another org's":  e.attachment(t, "test-user", &otherOrg),
		"no one's":       uuid.NewString(),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := e.start(t, func(r *pb.StartChatRequest) { r.Attachments = []string{id} })
			requireNoSuchAttachment(t, err, id)
		})
	}
	require.Equal(t, before, countChats(t, e), "refused before anything is written")
	require.Empty(t, e.temporal.inputs)
}

func TestStartChat_FirstMessageKeepsTheCallersOwnAttachment(t *testing.T) {
	e := newStartDaemonEnv(t)
	own := e.attachment(t, "test-user", nil)
	historyReads := storetest.CountStatements(e.repo.ORM(), storetest.HeldHistoryReads)

	resp, err := e.start(t, func(r *pb.StartChatRequest) { r.Attachments = []string{own, own} })

	require.NoError(t, err)
	require.Zero(t, historyReads.Load(), "the owner's own file is settled without reading the chat's history")
	require.Equal(t, []string{own, own}, e.heldAttachments(t, resp.Msg.GetChat().GetId()))
}

// A branch's first send checks like any other, and keeps what the branch
// inherited even when its stamp is another organization's.
func TestStartChat_ABranchsFirstSendChecksItsAttachments(t *testing.T) {
	e := newStartDaemonEnv(t)
	own := e.attachment(t, "test-user", nil)
	first, err := e.start(t, func(r *pb.StartChatRequest) {
		r.NoMachine, r.Attachments = boolPtr(true), []string{own}
	})
	require.NoError(t, err)
	source := first.Msg.GetChat().GetId()
	// As after a move of the chat to another organization.
	_, err = e.repo.ORM().Bun().NewRaw(`UPDATE attachments SET org_id = 'org-before-the-move' WHERE id = ?`, own).Exec(e.ctx)
	require.NoError(t, err)
	branched, err := e.branch(t, source, nil)
	require.NoError(t, err)
	branchID := branched.Msg.GetChat().GetId()

	theirs := e.attachment(t, "someone-else", nil)
	historyReads := storetest.CountStatements(e.repo.ORM(), storetest.HeldHistoryReads)
	send := func(id string) error {
		_, err := e.start(t, func(r *pb.StartChatRequest) {
			r.ChatId, r.NoMachine, r.Attachments = &branchID, boolPtr(true), []string{id}
		})
		return err
	}
	requireNoSuchAttachment(t, send(theirs), theirs)
	require.NotContains(t, e.heldAttachments(t, branchID), theirs)

	require.Zero(t, historyReads.Load(), "another user's file is refused without reading the history")

	require.NoError(t, send(own))
	require.Contains(t, e.heldAttachments(t, branchID), own)
	require.NotZero(t, historyReads.Load(), "a file from before the move is found in the history")
}

// A person may attach any file of theirs by hand, in a chat started from an end
// user's run too: the send's check and the write both take it.
func TestMarkedChat_APersonAttachesAFileByHand(t *testing.T) {
	e := newStartDaemonEnv(t)
	now := time.Now().UTC()
	chatID := uuid.NewString()
	require.NoError(t, rowreads.Of(e.repo).CreateChat(e.ctx, &db.Chat{ID: chatID, UserID: "test-user", ProjectID: e.projectID,
		CreatedAt: now, UpdatedAt: now, LastActive: now}))
	_, err := rowreads.Of(e.repo).CreateThread(e.ctx, &db.Thread{ID: chatID, ChatID: chatID, CreatedAt: now})
	require.NoError(t, err)
	_, err = e.repo.ORM().Bun().NewRaw(`INSERT INTO trigger_events (id, user_id, kind, dedupe_key, occurred_at, outcome, chat_id, payload)
		VALUES (?0, 'test-user', 'workflow_event', ?0, NOW(), 'launched', ?1, ?2::jsonb)`,
		uuid.NewString(), chatID, `{"`+core.PayloadEndUserRun+`": true}`).Exec(e.ctx)
	require.NoError(t, err)
	id := e.attachment(t, "test-user", nil)

	forARun, err := rowreads.WithRepo(e.repo).GetAttachmentsForChat(e.ctx, chatID, []string{id})
	require.NoError(t, err)
	require.Empty(t, forARun, "a run names only the chat's own files")

	// An agent sending down the person's path names files as a run does.
	agent := core.WithMessageOrigin(e.ctx, core.MessageOrigin{ThreadID: chatID})
	_, err = messagewrite.Over(e.repo).SaveMessageToThread(agent, chatID, chatID, int32(pb.MessageRole_MESSAGE_ROLE_USER), "", nil, []string{id}, nil)
	require.NoError(t, err)
	require.Empty(t, e.heldAttachments(t, chatID))

	chat, err := rowreads.WithRepo(e.repo).GetChat(e.ctx, chatID)
	require.NoError(t, err)
	require.NoError(t, e.svc.requireUsableAttachments(e.ctx, chat, []string{id}))
	_, err = messagewrite.Over(e.repo).SaveMessageToThread(e.ctx, chatID, chatID, int32(pb.MessageRole_MESSAGE_ROLE_USER), "", nil, []string{id}, nil)
	require.NoError(t, err)
	require.Equal(t, []string{id}, e.heldAttachments(t, chatID))
}
