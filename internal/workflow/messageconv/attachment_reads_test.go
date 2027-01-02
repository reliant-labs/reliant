// Copyright (c) 2027 Reliant Labs
package messageconv

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/attachment"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/models/message"
)

// describedBy answers GetAttachmentsByIDs from a GetAttachment: the rows that
// exist, without their content, last id first (the query promises no order).
func describedBy(get func(context.Context, string) (*db.Attachment, error)) func(context.Context, []string) ([]*db.Attachment, error) {
	return func(ctx context.Context, ids []string) ([]*db.Attachment, error) {
		var found []*db.Attachment
		for _, id := range slices.Backward(ids) {
			att, err := get(ctx, id)
			if err != nil {
				return nil, err
			}
			if att != nil {
				row := *att
				row.ID, row.Content = id, nil
				found = append(found, &row)
			}
		}
		return found, nil
	}
}

// attachmentHistory is one message per role, each naming an attachment of
// every type in the block a save gives it, one of each kind that is gone, and
// one image twice.
type attachmentHistory struct {
	repo     *MockStore
	messages []*db.Message
	blocks   map[string][]*db.MessageContentBlock
	window   *db.ContextWindow
	// read is every id read whole, described every batch of ids described.
	read      []string
	described [][]string
}

func newAttachmentHistory(t *testing.T) *attachmentHistory {
	t.Helper()
	h := &attachmentHistory{blocks: map[string][]*db.MessageContentBlock{}, window: &db.ContextWindow{ID: "cw"}}
	atts := map[string]*db.Attachment{}
	ptr := func(s string) *string { return &s }
	for role, name := range map[reliantv1.MessageRole]string{
		reliantv1.MessageRole_MESSAGE_ROLE_USER:      "user",
		reliantv1.MessageRole_MESSAGE_ROLE_TOOL:      "tool",
		reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT: "assistant",
	} {
		h.messages = append(h.messages, &db.Message{ID: name, ChatID: "chat", Role: role, ContextWindowID: "cw"})
		add := func(typ reliantv1.ContentBlockType, content string) {
			block := &db.MessageContentBlock{MessageID: name, Position: len(h.blocks[name]), BlockType: typ, Content: ptr(content)}
			if typ == reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_RESULT {
				block.ToolCallID = ptr("call-" + content)
			}
			h.blocks[name] = append(h.blocks[name], block)
		}
		for _, typ := range attachment.Types() {
			blockType, ok := core.AttachmentBlockType(string(typ))
			if !ok {
				continue
			}
			id := name + "-" + string(typ)
			if role == reliantv1.MessageRole_MESSAGE_ROLE_TOOL {
				add(reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_RESULT, "result of "+id)
			}
			add(blockType, id)
			atts[id] = &db.Attachment{ID: id, Filename: id + ".txt", AttachmentType: string(typ), Content: []byte("bytes of " + id), MimeType: map[attachment.AttachmentType]string{
				attachment.TypeImage: "image/png", attachment.TypeDisplay: "image/png", attachment.TypeVideo: "video/mp4", attachment.TypeDocument: "application/pdf",
			}[typ]}
		}
		add(reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_IMAGE, name+"-image")
		add(reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_IMAGE, "gone-image")
		add(reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_DOCUMENT, "gone-document")
		add(reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_FILE_REFERENCE, "gone-file")
	}
	get := func(_ context.Context, id string) (*db.Attachment, error) { return atts[id], nil }
	h.repo = &MockStore{
		GetAttachmentFunc: func(ctx context.Context, id string) (*db.Attachment, error) {
			h.read = append(h.read, id)
			return get(ctx, id)
		},
		GetAttachmentsByIDsFunc: func(ctx context.Context, ids []string) ([]*db.Attachment, error) {
			h.described = append(h.described, ids)
			return describedBy(get)(ctx, ids)
		},
		GetContextWindowFunc:  func(context.Context, string) (*db.ContextWindow, error) { return h.window, nil },
		ListContentBlocksFunc: func(_ context.Context, id string) ([]*db.MessageContentBlock, error) { return h.blocks[id], nil },
		ListContentBlocksForMessagesFunc: func(_ context.Context, ids []string) ([]*db.MessageContentBlock, error) {
			var all []*db.MessageContentBlock
			for _, id := range ids {
				all = append(all, h.blocks[id]...)
			}
			return all, nil
		},
	}
	return h
}

// Describing the attachments first changes what is read, never what the model
// is sent: the parts are those of a conversion that reads every one whole, in
// the same order, or a provider's prompt cache would miss.
func TestDescribingAttachmentsChangesNoPart(t *testing.T) {
	t.Parallel()
	h := newAttachmentHistory(t)
	ctx := context.Background()
	want := make([]message.Message, len(h.messages))
	for i, msg := range h.messages {
		want[i] = buildMessage(ctx, msg, h.blocks[msg.ID], h.window, h.repo, nil)
		require.NotEmpty(t, want[i].Parts, msg.ID)
	}

	got, err := DbMessagesToMessages(ctx, h.messages, h.repo)
	require.NoError(t, err)
	assert.Equal(t, want, got)
	for i, msg := range h.messages {
		one, err := DbMessageToMessage(ctx, msg, h.repo)
		require.NoError(t, err)
		assert.Equal(t, want[i], one)
	}
}

// Only what reaches the model is read whole: images, text files and the PDF in
// a tool's result. The rest is described in one query for the whole history.
func TestOnlyWhatTheModelGetsIsReadWhole(t *testing.T) {
	t.Parallel()
	h := newAttachmentHistory(t)
	_, err := DbMessagesToMessages(context.Background(), h.messages, h.repo)
	require.NoError(t, err)

	require.Len(t, h.described, 1)
	var stored []string
	for _, id := range h.read {
		if att, _ := describedBy(h.repo.GetAttachmentFunc)(context.Background(), []string{id}); len(att) == 1 && !slices.Contains(stored, id) {
			stored = append(stored, id)
		}
	}
	assert.ElementsMatch(t, []string{
		"user-image", "user-file_reference",
		"assistant-image", "assistant-file_reference",
		"tool-image", "tool-file_reference", "tool-document",
	}, stored)
}

// A history with no image or document asks nothing about attachments.
func TestNoAttachmentsNoQuery(t *testing.T) {
	t.Parallel()
	msgs, repo := newFixture(3)
	_, err := DbMessagesToMessages(context.Background(), msgs, repo) // the query would panic: countingRepo has none
	require.NoError(t, err)
}

// One query describes every attachment of the history, so its failure fails
// the conversion and the step is tried again. Going on without would send the
// model a history that had quietly lost them all.
func TestDescribingAttachmentsFailsTheConversion(t *testing.T) {
	t.Parallel()
	h := newAttachmentHistory(t)
	down := errors.New("connection reset")
	h.repo.GetAttachmentsByIDsFunc = func(context.Context, []string) ([]*db.Attachment, error) { return nil, down }

	_, err := DbMessagesToMessages(context.Background(), h.messages, h.repo)
	require.ErrorIs(t, err, down)
	_, err = DbMessageToMessage(context.Background(), h.messages[0], h.repo)
	require.ErrorIs(t, err, down)
}
