// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/rctx"
)

func newReadAttachmentCtx() *rctx.ToolContext {
	return rctx.NewToolContext(context.Background(), "test-chat", "0", nil, nil)
}

func TestReadAttachmentReadPDF(t *testing.T) {
	t.Parallel()
	tool := &ReadAttachmentTool{}

	t.Run("small PDF returns whole document block", func(t *testing.T) {
		pdf := buildTestPDF(3)
		att := &db.Attachment{Filename: "small.pdf", Content: pdf}
		resp, err := tool.readPDF(att, "")
		require.NoError(t, err)
		assert.False(t, resp.IsError)
		assert.Equal(t, ToolResponseTypeImage, resp.Type)
		assert.Contains(t, resp.Content, "3 pages")
		require.Len(t, resp.BinaryParts, 1)
		assert.Equal(t, "application/pdf", resp.BinaryParts[0].MIMEType)
		assert.Equal(t, pdf, resp.BinaryParts[0].Data)
	})

	t.Run("large PDF without pages prompts for a range", func(t *testing.T) {
		att := &db.Attachment{Filename: "large.pdf", Content: buildTestPDF(PDFAutoInlinePageLimit + 5)}
		resp, err := tool.readPDF(att, "")
		require.NoError(t, err)
		assert.False(t, resp.IsError)
		assert.Equal(t, ToolResponseTypeText, resp.Type)
		assert.Empty(t, resp.BinaryParts)
		assert.Contains(t, resp.Content, "pages")
		assert.Contains(t, resp.Content, "read_attachment")
	})

	t.Run("large PDF with pages returns that range", func(t *testing.T) {
		att := &db.Attachment{Filename: "large.pdf", Content: buildTestPDF(PDFAutoInlinePageLimit + 5)}
		resp, err := tool.readPDF(att, "2-4")
		require.NoError(t, err)
		assert.False(t, resp.IsError)
		assert.Equal(t, ToolResponseTypeImage, resp.Type)
		require.Len(t, resp.BinaryParts, 1)
		assert.Equal(t, "application/pdf", resp.BinaryParts[0].MIMEType)
		assert.Contains(t, resp.Content, "pages 2-4")
	})

	t.Run("invalid page range surfaces an error response", func(t *testing.T) {
		att := &db.Attachment{Filename: "small.pdf", Content: buildTestPDF(2)}
		resp, err := tool.readPDF(att, "50-60")
		require.NoError(t, err)
		assert.True(t, resp.IsError)
	})
}

var _ readAttachmentStore = (*fakeAttachmentRepo)(nil)

// readAttachmentMembers is an authz.Membership over "user/org" keys.
type readAttachmentMembers map[string]bool

func (m readAttachmentMembers) IsMember(_ context.Context, userID, orgID string) (bool, bool, error) {
	return m[userID+"/"+orgID], true, nil
}

// The attachment id is model input, so it authorizes nothing: a chat reads its
// owner's attachments, an org-stamped one only from a chat of that org, and
// anything else answers as if it did not exist.
func TestReadAttachmentIsScopedToTheChatOwnerAndOrg(t *testing.T) {
	t.Parallel()

	orgA, orgB := "org-a", "org-b"
	repo := newFakeAttachmentRepo()
	text := func(id, owner string, org *string) *db.Attachment {
		return &db.Attachment{ID: id, UserID: owner, OrgID: org, Filename: id + ".txt", Content: []byte("contents of " + id)}
	}
	for _, att := range []*db.Attachment{
		text("own-unstamped", "alice", nil),
		text("own-in-a", "alice", &orgA),
		text("own-in-b", "alice", &orgB),
		text("bobs", "bob", nil),
		text("bobs-in-a", "bob", &orgA),
	} {
		repo.stored[att.ID] = att
	}
	tool := &ReadAttachmentTool{repo: repo}
	// alice is a live member of both orgs: what keeps an org-b file out of
	// an org-a chat is the chat's org, not her membership.
	ctx := newReadAttachmentCtx()
	ctx.Context = authz.WithMembership(ctx.Context, readAttachmentMembers{"alice/org-a": true, "alice/org-b": true})
	read := func(chat *db.Chat, id string) ToolResponse {
		t.Helper()
		repo.chat = chat
		resp, err := tool.Execute(ctx, ReadAttachmentParams{AttachmentID: id})
		require.NoError(t, err)
		return resp
	}

	inOrgA := &db.Chat{ID: "test-chat", UserID: "alice", OrgID: &orgA}
	noOrg := &db.Chat{ID: "test-chat", UserID: "alice"}
	for _, tc := range []struct {
		name string
		chat *db.Chat
		id   string
		ok   bool
	}{
		{"the owner's, stamped with the chat's org", inOrgA, "own-in-a", true},
		{"the owner's, stamped with none", inOrgA, "own-unstamped", true},
		{"the owner's, stamped with none, in a chat of no org", noOrg, "own-unstamped", true},
		{"the owner's, stamped with another org", inOrgA, "own-in-b", false},
		{"the owner's, org-stamped, in a chat of no org", noOrg, "own-in-a", false},
		{"another user's", inOrgA, "bobs", false},
		{"another user's in the chat's own org", inOrgA, "bobs-in-a", false},
	} {
		resp := read(tc.chat, tc.id)
		if tc.ok {
			assert.False(t, resp.IsError, "%s: %s", tc.name, resp.Content)
			assert.Contains(t, resp.Content, "contents of "+tc.id, tc.name)
			continue
		}
		assert.True(t, resp.IsError, tc.name)
		assert.Equal(t, "Attachment "+tc.id+" not found", resp.Content, "%s: answers as a missing id", tc.name)
		assert.NotContains(t, resp.Content, "contents of", tc.name)
	}

	assert.Equal(t, "Attachment no-such-id not found", read(inOrgA, "no-such-id").Content,
		"another user's id answers exactly as a missing one")
}

// With no chat to act for, nothing is read.
func TestReadAttachmentWithNoChatReadsNothing(t *testing.T) {
	t.Parallel()

	repo := newFakeAttachmentRepo()
	repo.stored["a"] = &db.Attachment{ID: "a", UserID: "alice", Filename: "a.txt", Content: []byte("secret")}
	tool := &ReadAttachmentTool{repo: repo}

	noChatID, err := tool.Execute(rctx.NewToolContext(context.Background(), "", "0", nil, nil), ReadAttachmentParams{AttachmentID: "a"})
	require.NoError(t, err)
	assert.True(t, noChatID.IsError)
	assert.NotContains(t, noChatID.Content, "secret")

	unreadableChat, err := tool.Execute(newReadAttachmentCtx(), ReadAttachmentParams{AttachmentID: "a"}) // repo.chat is nil
	require.NoError(t, err)
	assert.True(t, unreadableChat.IsError)
	assert.NotContains(t, unreadableChat.Content, "secret")
}

func TestReadAttachmentGuards(t *testing.T) {
	t.Parallel()
	tool := &ReadAttachmentTool{} // nil repo

	resp, err := tool.Execute(newReadAttachmentCtx(), ReadAttachmentParams{AttachmentID: "x"})
	require.NoError(t, err)
	assert.True(t, resp.IsError, "nil repo should produce an error response")
}
