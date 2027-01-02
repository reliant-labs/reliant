// Copyright (c) 2025 Reliant Labs
package threads

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/attachment"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// A generated image is persisted as an attachment row and handed to the model
// as BinaryParts, but until the tool result also produced an IMAGE content
// block the USER saw nothing but an id in a wall of tool-result text. These
// tests pin the block that closes that gap.
//
// They drive buildToolContentBlocks through a fake repository.
//
// The builder RETURNS blocks rather than writing them — every block for a
// message now goes in through one atomic statement so concurrent writers cannot
// collide on seq. So these assert on the returned slice instead of on what the
// fake recorded. The contract being pinned is unchanged: block types, dense
// interleaved positions, and skip-don't-fail on an unusable attachment.
// GetAttachment is still a real read, which is why the fake repo remains.

// fakeBlockRepo serves attachment metadata from a fixed map. It embeds
// Repository so the many methods this path never calls do not have to be
// spelled out; calling one panics loudly rather than passing silently.
type fakeBlockRepo struct {
	Repository
	attachments map[string]*db.Attachment
	getErr      error
}

func newFakeBlockRepo() *fakeBlockRepo {
	return &fakeBlockRepo{attachments: map[string]*db.Attachment{}}
}

func (r *fakeBlockRepo) GetAttachment(ctx context.Context, id string) (*db.Attachment, error) {
	if r.getErr != nil {
		return nil, r.getErr
	}
	return r.attachments[id], nil
}

// GetAttachmentsForChat answers every row for every chat: who may hold what is
// attachment_ownership_test.go's, on a real database.
func (r *fakeBlockRepo) GetAttachmentsForChat(ctx context.Context, _ string, ids []string) (map[string]*db.Attachment, error) {
	found := map[string]*db.Attachment{}
	for _, id := range ids {
		att, err := r.GetAttachment(ctx, id)
		if err != nil {
			return nil, err
		}
		if att != nil {
			found[id] = att
		}
	}
	return found, nil
}

func (r *fakeBlockRepo) withImage(id string) *fakeBlockRepo {
	r.attachments[id] = &db.Attachment{
		ID:             id,
		Filename:       "generated-abc123.png",
		MimeType:       "image/png",
		AttachmentType: string(attachment.TypeImage),
		Content:        []byte{0x89, 0x50, 0x4E, 0x47},
	}
	return r
}

// TestToolResultAttachments_MaterializeImageBlocks is the core contract: an
// attachment id on a tool result becomes an IMAGE block whose Content is the
// id — byte-for-byte the representation the user-upload path produces, so the
// existing renderer and /api/attachments/{id} serving work unchanged.
func TestToolResultAttachments_MaterializeImageBlocks(t *testing.T) {
	t.Parallel()

	repo := newFakeBlockRepo().withImage("att-image-1")
	svc := New(Deps{Repo: repo})
	timestamp := time.Now().UTC()

	blocks, err := svc.buildToolContentBlocks(context.Background(), "msg-1", SaveMessageOpts{
		ToolResults: []ToolResult{{
			ToolCallID:    "toolu_1",
			Name:          "generate_image",
			Content:       "Generated generated-abc123.png.\nAttachment id: att-image-1",
			AttachmentIDs: []string{"att-image-1"},
		}},
	}, timestamp, nil)
	require.NoError(t, err)

	require.Len(t, blocks, 2, "expected the tool_result block plus a sibling image block")

	resultBlock := blocks[0]
	assert.Equal(t, reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_RESULT, resultBlock.BlockType)
	assert.Equal(t, 0, resultBlock.Position)
	require.NotNil(t, resultBlock.ToolCallID)
	assert.Equal(t, "toolu_1", *resultBlock.ToolCallID)

	imageBlock := blocks[1]
	assert.Equal(t, reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_IMAGE, imageBlock.BlockType,
		"a generated image must render through the same block type an uploaded one does")
	require.NotNil(t, imageBlock.Content)
	assert.Equal(t, "att-image-1", *imageBlock.Content,
		"the image block's content must be the attachment ID, matching the user-upload path")
	assert.Equal(t, 1, imageBlock.Position, "the image must follow the result it belongs to")
	assert.Equal(t, "msg-1", imageBlock.MessageID)
	assert.Nil(t, imageBlock.ToolCallID, "an image block is not a tool result and must not claim a tool call id")
}

// Positions must stay dense and ordered across several results, because the
// renderer sorts blocks by index. An image that sorts before the result it
// came from, or two blocks sharing an index, reorders the transcript.
func TestToolResultAttachments_PositionsInterleaveWithResults(t *testing.T) {
	t.Parallel()

	repo := newFakeBlockRepo().withImage("att-a").withImage("att-b")
	svc := New(Deps{Repo: repo})

	blocks, err := svc.buildToolContentBlocks(context.Background(), "msg-2", SaveMessageOpts{
		ToolResults: []ToolResult{
			{ToolCallID: "toolu_1", Name: "generate_image", Content: "one", AttachmentIDs: []string{"att-a"}},
			{ToolCallID: "toolu_2", Name: "bash", Content: "no attachments here"},
			{ToolCallID: "toolu_3", Name: "generate_image", Content: "two", AttachmentIDs: []string{"att-b"}},
		},
	}, time.Now().UTC(), nil)
	require.NoError(t, err)

	require.Len(t, blocks, 5)

	type blockShape struct {
		blockType reliantv1.ContentBlockType
		position  int
	}
	actual := make([]blockShape, 0, len(blocks))
	for _, block := range blocks {
		actual = append(actual, blockShape{block.BlockType, block.Position})
	}

	result := reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_RESULT
	image := reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_IMAGE
	assert.Equal(t, []blockShape{
		{result, 0}, // toolu_1
		{image, 1},  // att-a
		{result, 2}, // toolu_2, no attachment
		{result, 3}, // toolu_3
		{image, 4},  // att-b
	}, actual, "positions must be dense and each image must directly follow its own result")
}

// A tool result with no attachments must produce exactly the blocks it always
// did. This is the regression guard for every existing tool.
func TestToolResultAttachments_NoAttachmentsIsUnchanged(t *testing.T) {
	t.Parallel()

	repo := newFakeBlockRepo()
	svc := New(Deps{Repo: repo})

	blocks, err := svc.buildToolContentBlocks(context.Background(), "msg-3", SaveMessageOpts{
		ToolResults: []ToolResult{{ToolCallID: "toolu_1", Name: "bash", Content: "hello"}},
	}, time.Now().UTC(), nil)
	require.NoError(t, err)

	require.Len(t, blocks, 1)
	assert.Equal(t, reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_RESULT, blocks[0].BlockType)
}

// A missing, unreadable or non-image attachment must not fail the save. The
// message still carries the tool's text and the model's own view of the image,
// and the turn may have cost real money — discarding it over a thumbnail is
// the worse outcome. The tool_result block must still land.
func TestToolResultAttachments_UnusableAttachmentIsSkippedNotFatal(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		setup func(*fakeBlockRepo)
	}{
		{
			name:  "attachment row is missing",
			setup: func(r *fakeBlockRepo) {},
		},
		{
			name:  "attachment lookup fails",
			setup: func(r *fakeBlockRepo) { r.getErr = errors.New("connection reset") },
		},
		{
			name: "attachment is not an image",
			setup: func(r *fakeBlockRepo) {
				r.attachments["att-x"] = &db.Attachment{
					ID:             "att-x",
					AttachmentType: string(attachment.TypeFileReference),
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := newFakeBlockRepo()
			tc.setup(repo)
			svc := New(Deps{Repo: repo})

			blocks, err := svc.buildToolContentBlocks(context.Background(), "msg-4", SaveMessageOpts{
				ToolResults: []ToolResult{{
					ToolCallID:    "toolu_1",
					Name:          "generate_image",
					Content:       "generated",
					AttachmentIDs: []string{"att-x"},
				}},
			}, time.Now().UTC(), nil)
			require.NoError(t, err, "an unusable attachment must not discard a completed turn")

			require.Len(t, blocks, 1, "only the tool_result block should be built")
			assert.Equal(t, reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_RESULT, blocks[0].BlockType)
		})
	}
}

// A PDF a tool returned (view, read_attachment) is a document attachment and
// becomes a DOCUMENT block, which the history reload folds back into the tool
// result for the model. Skipping it, as non-image attachments once were, left
// the model with the text "PDF file: … (3 pages)" and no pages.
func TestToolResultAttachments_DocumentBecomesADocumentBlock(t *testing.T) {
	t.Parallel()

	repo := newFakeBlockRepo()
	repo.attachments["att-pdf-1"] = &db.Attachment{
		ID: "att-pdf-1", Filename: "report.pdf", MimeType: "application/pdf",
		AttachmentType: string(attachment.TypeDocument), Content: []byte("%PDF-1.4"),
	}
	svc := New(Deps{Repo: repo})
	blocks, err := svc.buildToolContentBlocks(context.Background(), "msg-1", SaveMessageOpts{
		ToolResults: []ToolResult{{ToolCallID: "toolu_1", Name: "view", Content: "PDF file: report.pdf", AttachmentIDs: []string{"att-pdf-1"}}},
	}, time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC), nil)
	require.NoError(t, err)
	require.Len(t, blocks, 2)
	assert.Equal(t, reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_DOCUMENT, blocks[1].BlockType)
	require.NotNil(t, blocks[1].Content)
	assert.Equal(t, "att-pdf-1", *blocks[1].Content)
	assert.Equal(t, 1, blocks[1].Position)
}

// A generated video rides in an IMAGE-typed block (the UI splits by MIME), and
// must not be skipped the way a non-image attachment is.
func TestToolResultAttachments_VideoBecomesABlock(t *testing.T) {
	t.Parallel()

	repo := newFakeBlockRepo()
	repo.attachments["att-video-1"] = &db.Attachment{
		ID: "att-video-1", Filename: "generated-abc123.mp4", MimeType: "video/mp4",
		AttachmentType: string(attachment.TypeVideo), Content: []byte("mp4"),
	}
	svc := New(Deps{Repo: repo})
	blocks, err := svc.buildToolContentBlocks(context.Background(), "msg-1", SaveMessageOpts{
		ToolResults: []ToolResult{{ToolCallID: "toolu_1", Name: "generate_video", Content: "ok", AttachmentIDs: []string{"att-video-1"}}},
	}, time.Now().UTC(), nil)
	require.NoError(t, err)
	require.Len(t, blocks, 2)
	assert.Equal(t, reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_IMAGE, blocks[1].BlockType)
	require.NotNil(t, blocks[1].Content)
	assert.Equal(t, "att-video-1", *blocks[1].Content)
}

// A person's message, and a tool's, hold an attachment of every type in the
// block the shared rule names. A person's gets a note for one it names none
// for; a tool's leaves that one out, and a file reference too.
func TestMessagesHoldEveryAttachmentType(t *testing.T) {
	t.Parallel()

	repo := newFakeBlockRepo()
	svc := New(Deps{Repo: repo, Chats: nil, Messages: nil, Senders: nil, Signaler: nil, ToolCanceler: nil})
	for _, typ := range attachment.Types() {
		id := "att-" + string(typ)
		repo.attachments[id] = &db.Attachment{ID: id, Filename: "file", AttachmentType: string(typ)}
		want, ok := core.AttachmentBlockType(string(typ))

		user, err := svc.buildUserContentBlocks(context.Background(), "msg-1", SaveMessageOpts{Attachments: []string{id}}, time.Now().UTC(), nil)
		require.NoError(t, err, typ)
		require.Len(t, user, 1, typ)
		if ok {
			assert.Equal(t, want, user[0].BlockType, typ)
			assert.Equal(t, id, *user[0].Content, typ)
		} else {
			assert.Equal(t, core.UnavailableAttachmentNote(id), *user[0].Content, typ)
		}

		tool, err := svc.buildToolContentBlocks(context.Background(), "msg-1", SaveMessageOpts{
			ToolResults: []ToolResult{{ToolCallID: "toolu_1", Name: "t", Content: "ok", AttachmentIDs: []string{id}}},
		}, time.Now().UTC(), nil)
		require.NoError(t, err, typ)
		if !ok || typ == attachment.TypeFileReference {
			assert.Len(t, tool, 1, typ)
			continue
		}
		require.Len(t, tool, 2, typ)
		assert.Equal(t, want, tool[1].BlockType, typ)
	}
}
