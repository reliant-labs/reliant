// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
	"github.com/reliant-labs/reliant/internal/netguard"
	"github.com/reliant-labs/reliant/internal/rctx"
)

// An integration tool hands its executor the chat's attachments, bound to
// the CHAT's owner, not the request identity: the executor opens the owner's
// attachment, cannot open another user's, and what it saves is the owner's.
func TestIntegrationToolHandsExecutorTheChatOwnersAttachments(t *testing.T) {
	m, err := manifest.Parse([]byte(toolExecutorManifest), manifest.TrustCurated)
	require.NoError(t, err)
	repo := newFakeAttachmentRepo()
	repo.chat = &db.Chat{ID: "chat-1", UserID: "alice"}
	repo.stored["alices"] = &db.Attachment{ID: "alices", UserID: "alice", Filename: "q3.pdf", MimeType: "application/pdf", Content: []byte("%PDF")}
	repo.stored["malloys"] = &db.Attachment{ID: "malloys", UserID: "mallory", Filename: "x.txt", Content: []byte("x")}

	var opened *httpaction.AttachmentFile
	var openOtherErr error
	var savedID string
	reg := httpaction.NewExecutorRegistry()
	require.NoError(t, reg.Register("signer.tool_sign", func(ctx context.Context, call httpaction.ExecutorCall) (*httpaction.Result, error) {
		require.NotNil(t, call.Site.Attachments, "a call in a chat has its attachments")
		var err error
		opened, err = call.Site.Attachments.Open(ctx, "alices", 0)
		require.NoError(t, err)
		_, openOtherErr = call.Site.Attachments.Open(ctx, "malloys", 0)
		savedID, err = call.Site.Attachments.Save(ctx, httpaction.AttachmentFile{Filename: "reply.txt", MimeType: "text/plain", Content: []byte("hi")})
		require.NoError(t, err)
		return &httpaction.Result{StatusCode: 200, Data: map[string]any{"signed": "x"}}, nil
	}))
	t.Cleanup(UseIntegrationRunner(httpaction.NewRunner(netguard.New()).WithExecutors(reg)))

	tool := newIntegrationTool(m, m.GetActions()[0], &toolCredSource{}, nil, repo)
	// The request identity is someone else's; the chat's owner is alice.
	ctx := noLaunch(context.WithValue(context.Background(), auth.UserIDContextKey, "mallory"))
	resp, err := tool.Run(&rctx.ToolContext{Context: ctx, ChatID: "chat-1", Thread: "chat-1"},
		ToolCall{ID: "tc-1", Name: tool.Name(), Input: `{"text":"abc"}`})
	require.NoError(t, err)
	require.False(t, resp.IsError, resp.Content)

	require.NotNil(t, opened)
	assert.Equal(t, []byte("%PDF"), opened.Content)
	assert.ErrorIs(t, openOtherErr, httpaction.ErrAttachmentNotFound, "the request identity's files are not the chat's")
	require.Contains(t, repo.stored, savedID)
	assert.Equal(t, "alice", repo.stored[savedID].UserID)
}

// No chat, or no store, means no attachments: the executor sees nil.
func TestIntegrationToolWithoutChatHasNoAttachments(t *testing.T) {
	m, err := manifest.Parse([]byte(toolExecutorManifest), manifest.TrustCurated)
	require.NoError(t, err)
	var site []httpaction.Attachments
	reg := httpaction.NewExecutorRegistry()
	require.NoError(t, reg.Register("signer.tool_sign", func(_ context.Context, call httpaction.ExecutorCall) (*httpaction.Result, error) {
		site = append(site, call.Site.Attachments)
		return &httpaction.Result{StatusCode: 200, Data: map[string]any{"signed": "x"}}, nil
	}))
	t.Cleanup(UseIntegrationRunner(httpaction.NewRunner(netguard.New()).WithExecutors(reg)))

	repo := newFakeAttachmentRepo()
	for _, tc := range []struct {
		store  *fakeAttachmentRepo
		chatID string
	}{{repo, ""}, {nil, "chat-1"}} {
		var tool Tool
		if tc.store == nil {
			tool = newIntegrationTool(m, m.GetActions()[0], &toolCredSource{}, nil, nil)
		} else {
			tool = newIntegrationTool(m, m.GetActions()[0], &toolCredSource{}, nil, tc.store)
		}
		_, err := tool.Run(&rctx.ToolContext{Context: noLaunch(context.Background()), ChatID: tc.chatID, Thread: "run-1"},
			ToolCall{ID: "tc-1", Name: tool.Name(), Input: `{"text":"abc"}`})
		require.NoError(t, err)
	}
	require.Len(t, site, 2)
	assert.Nil(t, site[0])
	assert.Nil(t, site[1])
}
