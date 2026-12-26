// Copyright (c) 2025 Reliant Labs
package chat

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/chatproto"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// A run that waits is named to each reader of the chat as they may read it
// (chat-collaboration.md §5.3, §11.1): the owner reads who imposed the wait,
// when it retries and, for a member's turn held for the org's accounts, the
// reason code; a member at reply or manage reads the reason code alone, never
// the owner's provider or its limits; a viewer at view, and everyone with
// collaboration off, reads the chat as before.
func TestGetChat_AWaitIsNamedToEachReader(t *testing.T) {
	collaboratorHold := "your organization's AI accounts (" + chatproto.CollaboratorHoldWhy + ")"
	collab := reliantv1.UsageLimitWaitReason_USAGE_LIMIT_WAIT_REASON_COLLABORATOR_ORG_ACCOUNTS

	type seen struct {
		provider, resumes bool
		reason            *reliantv1.UsageLimitWaitReason
	}
	for _, tc := range []struct {
		name     string
		provider string
		on       bool
		want     map[string]seen
	}{
		{"a member's turn held for the org's accounts", collaboratorHold, true, map[string]seen{
			collabOwner: {provider: true, resumes: true, reason: &collab}, collabReply: {reason: &collab}, collabManage: {reason: &collab},
			collabView: {provider: true, resumes: true},
		}},
		{"any other wait", "Anthropic", true, map[string]seen{
			collabOwner: {provider: true, resumes: true}, collabReply: {}, collabManage: {}, collabView: {provider: true, resumes: true},
		}},
		{"collaboration off", collaboratorHold, false, map[string]seen{
			collabOwner: {provider: true, resumes: true, reason: &collab}, collabReply: {provider: true, resumes: true},
			collabManage: {provider: true, resumes: true}, collabView: {provider: true, resumes: true},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCollabFixture(t, core.TriggerEventKindChatStart, db.Active())
			f.deps.Collaboration = &configv1.ChatCollaborationConfig{Enabled: tc.on}
			now := time.Now()
			require.NoError(t, store.RecordUsageLimitWait(context.Background(), f.repo.ORM(), f.chatID, f.chatID, tc.provider, "usage_limit_probe", now.Add(5*time.Minute), now))

			for reader, want := range tc.want {
				resp, err := f.service().GetChat(f.as(reader), connect.NewRequest(&reliantv1.GetChatRequest{ChatId: f.chatID}))
				require.NoError(t, err, reader)
				chat := resp.Msg.GetChat()
				assert.Equal(t, reliantv1.ChatActivity_CHAT_ACTIVITY_WAITING_FOR_USAGE_LIMIT, chat.GetActivity(), "%s reads that the run waits", reader)
				assert.Equal(t, want.provider, chat.UsageLimitProvider != nil, "%s: who imposed the wait", reader)
				assert.Equal(t, want.resumes, chat.UsageLimitResumesAt != nil, "%s: when it retries", reader)
				if !want.resumes {
					assert.False(t, chat.GetUsageLimitProbing(), "%s: the probe flag goes with the time", reader)
				}
				assert.Equal(t, want.reason, chat.UsageLimitWaitReason, "%s: the reason code", reader)
			}
		})
	}
}
