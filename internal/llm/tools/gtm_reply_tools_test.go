// Copyright (c) 2026 Reliant Labs
package tools

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/gtm"
)

// record_gtm_reply calls RecordReply as the run's agent, and its structured
// output (what an invoke_tool node's next step reads) is the reply state,
// never the message.
func TestRecordGtmReply(t *testing.T) {
	m := gtmMock(t)
	m.RecordReplyFunc = func(_ context.Context, a gtm.Actor, in gtm.RecordReplyInput) (gtm.RecordReplyResult, error) {
		assert.Equal(t, gtmAgent, a)
		assert.Equal(t, gtm.RecordReplyInput{MessageID: "18c2f4a1b9e3d7f2", ThreadID: "18c2f4a1b9e3d7f0"}, in)
		return gtm.RecordReplyResult{Matched: true, ItemID: "item-1", CampaignID: "c-1", ContactID: "k-1", MessagesStored: 1, NeedsResponse: true, ContactReplied: true}, nil
	}
	resp := runGTM(t, newGTMTestTool(ToolRecordGtmReply, m, nil), gtmTestChat, `{"message_id":" 18c2f4a1b9e3d7f2 ","thread_id":"18c2f4a1b9e3d7f0"}`)
	out := decodeGTM(t, resp)
	assert.Equal(t, map[string]any{"matched": true, "item_id": "item-1", "campaign_id": "c-1", "contact_id": "k-1",
		"messages_stored": float64(1), "auto_reply": false, "needs_response": true, "contact_replied": true}, out)
	var meta RecordGtmReplyOutput
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta), "the structured output a node reads")
	assert.True(t, meta.Matched)

	t.Run("no match", func(t *testing.T) {
		m.RecordReplyFunc = func(context.Context, gtm.Actor, gtm.RecordReplyInput) (gtm.RecordReplyResult, error) {
			return gtm.RecordReplyResult{}, nil
		}
		out := decodeGTM(t, runGTM(t, newGTMTestTool(ToolRecordGtmReply, m, nil), gtmTestChat, `{"message_id":"a","thread_id":"b"}`))
		assert.Equal(t, false, out["matched"])
		assert.NotContains(t, out, "item_id")
	})
	t.Run("a Gmail failure is an error with its fixed reason", func(t *testing.T) {
		m.RecordReplyFunc = func(context.Context, gtm.Actor, gtm.RecordReplyInput) (gtm.RecordReplyResult, error) {
			return gtm.RecordReplyResult{}, gtm.ErrReplyReadFailed
		}
		resp := runGTM(t, newGTMTestTool(ToolRecordGtmReply, m, nil), gtmTestChat, `{"message_id":"a","thread_id":"b"}`)
		require.True(t, resp.IsError)
		assert.Contains(t, resp.Content, "could not read the email's thread from Gmail")
	})
}

// record_gtm_reply is node-exposed (the reply watcher), with its output
// fields typed for the next node, and reachable unattended: it is the
// watcher's own unattended step.
func TestRecordGtmReply_NodeExposedAndUnattended(t *testing.T) {
	require.True(t, IsNodeExposedTool(ToolRecordGtmReply))
	schema := NodeOutputSchema(ToolRecordGtmReply)
	require.NotNil(t, schema)
	for _, field := range []string{"matched", "item_id", "campaign_id", "contact_id", "messages_stored", "auto_reply", "needs_response", "contact_replied"} {
		_, ok := schema.Properties.Get(field)
		assert.True(t, ok, field)
	}
	for _, field := range []string{"body", "body_text", "subject", "from", "snippet"} {
		_, ok := schema.Properties.Get(field)
		assert.False(t, ok, "%s: the output never carries the message's text", field)
	}
	assert.Empty(t, UnattendedWithholding(ToolRecordGtmReply))
	assert.True(t, gtmCaps([]string{ToolRecordGtmReply}, nil, true).Offers(ToolRecordGtmReply))
}
