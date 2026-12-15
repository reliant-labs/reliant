// Copyright (c) 2026 Reliant Labs
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools/names"
	"github.com/reliant-labs/reliant/internal/rctx"
)

type notifyHarness struct {
	tool    Tool
	stored  []*core.InboxNotice
	sent    int
	refetch *MockRefetcher
}

func newNotifyHarness(t *testing.T) *notifyHarness {
	t.Helper()
	h := &notifyHarness{refetch: &MockRefetcher{EmitUserRefetchFunc: func(context.Context, string, core.RefetchType, core.RefetchOpts) error { return nil }}}
	org, wf, run := "acme", "gtm-founder-reminders", "run-1"
	repo := &MockrunCallerStore{GetChatFunc: func(_ context.Context, id string) (*db.Chat, error) {
		return &db.Chat{ID: id, UserID: "owner", ProjectID: "project-1", OrgID: &org, WorkflowName: &wf, WorkflowID: &run}, nil
	}}
	notices := &MockInboxNoticeWriter{
		CountRunInboxNoticesFunc: func(_ context.Context, runID string) (int, error) {
			require.Equal(t, "run-1", runID)
			return h.sent, nil
		},
		InsertInboxNoticeFunc: func(_ context.Context, n *core.InboxNotice) (string, bool, error) {
			for _, s := range h.stored {
				if n.DedupeKey != "" && s.DedupeKey == n.DedupeKey {
					return s.ID, false, nil
				}
			}
			if h.sent >= core.InboxNoticesPerRun {
				return "", false, fmt.Errorf("this run already sent %d notices", core.InboxNoticesPerRun)
			}
			h.stored = append(h.stored, n)
			h.sent++
			return n.ID, true, nil
		},
	}
	h.tool = NewNotifyTool(repo, notices, h.refetch)
	return h
}

func (h *notifyHarness) call(t *testing.T, input map[string]any) (ToolResponse, NotifyOutput) {
	t.Helper()
	raw, err := json.Marshal(input)
	require.NoError(t, err)
	tc := rctx.NewToolContext(context.Background(), "chat-1", "thread-main", &rctx.Project{ID: "project-1"}, nil)
	resp, err := h.tool.Run(tc, ToolCall{ID: "toolu_notify_1", Name: ToolNotify, Input: string(raw)})
	require.NoError(t, err)
	var out NotifyOutput
	if resp.Metadata != "" {
		require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &out))
	}
	return resp, out
}

// notify stores one read-only notice for the run's owner, in the run's org,
// naming the run that sent it, and tells the owner's clients to refetch the
// Inbox.
func TestNotify_SendsToTheRunOwner(t *testing.T) {
	h := newNotifyHarness(t)
	resp, out := h.call(t, map[string]any{"title": "  This week\nin GTM ", "body": "**3** wait on you", "link": "/gtm/calendar"})
	require.False(t, resp.IsError, resp.Content)
	require.Len(t, h.stored, 1)
	n := h.stored[0]
	assert.Equal(t, "owner", n.UserID)
	assert.Equal(t, "owner", n.SenderUserID)
	require.NotNil(t, n.OrgID)
	assert.Equal(t, "acme", *n.OrgID)
	assert.Equal(t, "chat-1", n.ChatID)
	assert.Equal(t, "run-1", n.RunID, "the root run")
	assert.Equal(t, "project-1", n.ProjectID)
	assert.Equal(t, "gtm-founder-reminders", n.WorkflowName)
	assert.Equal(t, "This week in GTM", n.Title, "one line")
	assert.Equal(t, "**3** wait on you", n.BodyMD)
	assert.Equal(t, "/gtm/calendar", n.Link)
	assert.WithinDuration(t, n.CreatedAt.AddDate(0, 0, 30), n.ExpiresAt, time.Second, "30 days by default")
	assert.Equal(t, NotifyOutput{NoticeID: n.ID, Created: true}, out)
	require.Len(t, h.refetch.EmitUserRefetchCalls(), 1)
	assert.Equal(t, "owner", h.refetch.EmitUserRefetchCalls()[0].UserID)
	assert.Equal(t, core.RefetchInbox, h.refetch.EmitUserRefetchCalls()[0].RefetchType)
}

// A dedupe_key makes a repeat return the notice already sent.
func TestNotify_DedupeKeyReturnsTheNoticeAlreadySent(t *testing.T) {
	h := newNotifyHarness(t)
	h.sent = notifyPerRun - 1
	_, first := h.call(t, map[string]any{"title": "Digest", "dedupe_key": "founder-digest:2026-12-14"})
	resp, again := h.call(t, map[string]any{"title": "Digest", "dedupe_key": "founder-digest:2026-12-14"})
	require.False(t, resp.IsError, resp.Content)
	assert.Equal(t, first.NoticeID, again.NoticeID)
	assert.False(t, again.Created)
	assert.Len(t, h.stored, 1)
	assert.Len(t, h.refetch.EmitUserRefetchCalls(), 1, "nothing new to announce")
}

func TestNotify_RefusesBadInputAndCapsARun(t *testing.T) {
	h := newNotifyHarness(t)
	for name, in := range map[string]map[string]any{
		"no title":               {"body": "x"},
		"long title":             {"title": strings.Repeat("t", 201)},
		"http link":              {"title": "t", "link": "http://example.com"},
		"javascript link":        {"title": "t", "link": "javascript:alert(1)"},
		"protocol-relative link": {"title": "t", "link": "//evil.example"},
		"bare slash":             {"title": "t", "link": "/"},
		"too long":               {"title": "t", "expires_in_days": 91},
	} {
		resp, _ := h.call(t, in)
		assert.True(t, resp.IsError, name)
	}
	assert.Empty(t, h.stored, "nothing refused is stored")

	resp, out := h.call(t, map[string]any{"title": "t", "body": strings.Repeat("é", maxNoticeBodyRunes+10)})
	require.False(t, resp.IsError, resp.Content)
	assert.True(t, out.Truncated)
	assert.LessOrEqual(t, len([]rune(h.stored[0].BodyMD)), maxNoticeBodyRunes)
	assert.True(t, strings.HasSuffix(h.stored[0].BodyMD, noticeTruncated))

	h.sent = notifyPerRun
	resp, _ = h.call(t, map[string]any{"title": "one too many"})
	assert.True(t, resp.IsError)
	assert.Contains(t, resp.Content, "already sent 20 notices")
}

// notify runs with no machine, and as an invoke_tool node, in no bundle.
func TestNotify_Registration(t *testing.T) {
	assert.False(t, NeedsMachine(ToolNotify))
	assert.True(t, IsNodeExposedTool(ToolNotify))
	assert.True(t, names.IsNodeExposedToolName(ToolNotify))
	assert.Contains(t, names.AllToolNames, ToolNotify)
	def, ok := registryIndex()[ToolNotify]
	require.True(t, ok)
	assert.Empty(t, def.Tags)
	assert.Equal(t, PlacementServer, def.Placement)
}
