// Copyright (c) 2026 Reliant Labs
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/gtm"
)

type replyIntegrationGate func(context.Context, string, string) (context.Context, error)

func (g replyIntegrationGate) AdmitIntegration(ctx context.Context, runID, integrationID string) (context.Context, error) {
	return g(ctx, runID, integrationID)
}

func TestRecordGtmReply_IntegrationPolicyFailsClosed(t *testing.T) {
	for _, reason := range []string{"integration_not_allowed", "policy service unavailable", "missing gate"} {
		t.Run(reason, func(t *testing.T) {
			m := gtmMock(t)
			// Even an entitled service with a valid personal mailbox must
			// never be reached: it could otherwise read and persist Gmail.
			m.RecordReplyFunc = func(context.Context, gtm.Actor, gtm.RecordReplyInput) (gtm.RecordReplyResult, error) {
				t.Fatal("policy refusal must prevent Gmail reads and reply storage")
				return gtm.RecordReplyResult{}, nil
			}
			var gate replyIntegrationGate
			if reason != "missing gate" {
				gate = func(ctx context.Context, runID, integrationID string) (context.Context, error) {
					assert.Equal(t, "thread-1", runID, "use the workflow run, not its chat or mailbox owner")
					assert.Equal(t, "gmail", integrationID)
					return ctx, errors.New(reason)
				}
			}
			var tool Tool
			if gate == nil {
				tool = NewRecordGtmReplyTool(gtmChats{}, m)
			} else {
				tool = newRecordGtmReplyTool(gtmChats{}, m, gate)
			}
			resp := runGTM(t, tool, gtmTestChat, `{"message_id":"a","thread_id":"b"}`)
			require.True(t, resp.IsError)
			assert.Contains(t, resp.Content, "Nothing was saved")
			assert.Empty(t, m.RecordReplyCalls())
		})
	}
}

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

// record_gtm_publish_pr records the pull request on the item, as the run's
// agent, at the item's current revision, and nothing else; a repeat with
// the same URL writes nothing.
func TestRecordGtmPublishPR(t *testing.T) {
	const url = "https://github.com/acme/site/pull/7"
	m := gtmMock(t)
	m.GetItemFunc = func(_ context.Context, a gtm.Actor, in gtm.GetItemInput) (gtm.Item, error) {
		assert.Equal(t, gtmAgent, a)
		assert.Equal(t, "item-1", in.ID)
		return gtm.Item{ID: "item-1", Revision: 4}, nil
	}
	m.UpdateItemFunc = func(_ context.Context, a gtm.Actor, in gtm.UpdateItemInput) (gtm.Item, error) {
		assert.Equal(t, gtmAgent, a)
		require.NotNil(t, in.PublishPRURL)
		assert.Equal(t, gtm.UpdateItemInput{ID: "item-1", ExpectedRevision: 4, PublishPRURL: in.PublishPRURL}, in, "publish_pr_url and nothing else")
		assert.Equal(t, url, *in.PublishPRURL)
		return gtm.Item{ID: "item-1", Revision: 5, PublishPRURL: url}, nil
	}
	resp := runGTM(t, newGTMTestTool(ToolRecordGtmPublishPR, m, nil), gtmTestChat, `{"item_id":" item-1 ","pr_url":"`+url+`"}`)
	assert.Equal(t, map[string]any{"item_id": "item-1", "revision": float64(5), "publish_pr_url": url}, decodeGTM(t, resp))
	var meta RecordGtmPublishPROutput
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta), "the structured output a node reads")
	assert.Equal(t, url, meta.PublishPRURL)
	require.Len(t, m.UpdateItemCalls(), 1)

	t.Run("already recorded", func(t *testing.T) {
		m.GetItemFunc = func(context.Context, gtm.Actor, gtm.GetItemInput) (gtm.Item, error) {
			return gtm.Item{ID: "item-1", Revision: 5, PublishPRURL: url}, nil
		}
		decodeGTM(t, runGTM(t, newGTMTestTool(ToolRecordGtmPublishPR, m, nil), gtmTestChat, `{"item_id":"item-1","pr_url":"`+url+`"}`))
		assert.Len(t, m.UpdateItemCalls(), 1, "no second write")
	})
	t.Run("not https", func(t *testing.T) {
		resp := runGTM(t, newGTMTestTool(ToolRecordGtmPublishPR, m, nil), gtmTestChat, `{"item_id":"item-1","pr_url":"javascript:alert(1)"}`)
		assert.True(t, resp.IsError)
	})
}

// run_gtm_blog_publisher runs the blog publisher as the run's agent and
// hands the workflow what it did and what waits for a press.
func TestRunGtmBlogPublisher(t *testing.T) {
	m := gtmMock(t)
	at := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	m.RunBlogPublisherFunc = func(_ context.Context, a gtm.Actor) (gtm.BlogPublisherRun, error) {
		assert.Equal(t, gtmAgent, a)
		return gtm.BlogPublisherRun{
			Published:   []gtm.BlogReadyPost{{ItemID: "item-1", Title: "Launch", Revision: 2}},
			Republished: true,
			Ready:       []gtm.BlogReadyPost{{ItemID: "item-2", Title: "Next", Revision: 4, ScheduledAt: &at}},
			URL:         "https://blog.acme.com",
		}, nil
	}
	resp := runGTM(t, newGTMTestTool(ToolRunGtmBlogPublisher, m, nil), gtmTestChat, `{}`)
	out := decodeGTM(t, resp)
	assert.Equal(t, "https://blog.acme.com", out["url"])
	assert.Equal(t, true, out["republished"])
	assert.Equal(t, []any{map[string]any{"item_id": "item-2", "title": "Next", "revision": float64(4), "scheduled_at": "2026-12-12T09:00:00Z"}}, out["ready"])
	var meta RunGtmBlogPublisherOutput
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta), "the structured output a node reads")
	require.Len(t, meta.Published, 1)
}
