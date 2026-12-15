// Copyright (c) 2026 Reliant Labs
package tools

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/llm/tools/names"
	"github.com/reliant-labs/reliant/internal/rctx"
)

// record_gtm_reply: the reply watcher's one step. A workflow the mailbox
// owner enables on their Gmail new-mail trigger runs it as an invoke_tool
// node, with no model, for each new message: it records the message when it
// replies to an email that owner sent through GTM, and stores nothing
// otherwise. Like every GTM tool (gtm_tools.go) it acts as
// gtm.Actor{Kind: Agent} for the run's owner, in the run's org, is
// feature-gated behind GTM and server-placed. Its result carries ids and
// the reply state only, never the message's text.

const ToolRecordGtmReply = names.ToolRecordGtmReply

type RecordGtmReplyParams struct {
	MessageID string `json:"message_id" jsonschema:"required,description=The new message's Gmail id (the Gmail trigger's message_id)."`
	ThreadID  string `json:"thread_id" jsonschema:"required,description=Its Gmail thread id (the Gmail trigger's thread_id)."`
}

// RecordGtmReplyOutput is record_gtm_reply's structured result: what a
// workflow's next node routes on (nodes.<id>.data.<field>).
type RecordGtmReplyOutput struct {
	// Matched: the message is in the thread of an email the run's owner
	// sent through GTM. False: nothing was stored.
	Matched bool `json:"matched"`
	// ItemID, CampaignID and ContactID are the sent item it was recorded
	// on, its campaign and its contact (empty for none).
	ItemID     string `json:"item_id,omitempty"`
	CampaignID string `json:"campaign_id,omitempty"`
	ContactID  string `json:"contact_id,omitempty"`
	// MessagesStored counts the thread's messages this call stored (0 on a
	// repeat).
	MessagesStored int `json:"messages_stored"`
	// AutoReply: the message is an auto-reply or out-of-office answer, which
	// never makes the email need a response.
	AutoReply bool `json:"auto_reply"`
	// NeedsResponse is the sent email's reply state after the call.
	NeedsResponse bool `json:"needs_response"`
	// ContactReplied: the item's contact is REPLIED (or further) in its
	// campaign.
	ContactReplied bool `json:"contact_replied"`
}

const recordGtmReplyDescription = "Record a new Gmail message as a reply to a GTM email the run's owner sent: the reply watcher workflow's step, run with no model from the Gmail new-mail trigger's message_id and thread_id. It matches only the owner's own sent GTM emails in that thread; anything else is matched=false and nothing is stored. On a match it stores the thread's new messages from the owner's Gmail, updates whether the email needs a response, and marks the contact REPLIED in its campaign. Calling it again for the same message changes nothing. It returns ids and the reply state, never the message's text (get_gtm_thread reads that)."

func recordGtmReply(ctx context.Context, svc GTMService, actor gtm.Actor, p RecordGtmReplyParams) ToolResponse {
	r, err := svc.RecordReply(ctx, actor, gtm.RecordReplyInput{MessageID: strings.TrimSpace(p.MessageID), ThreadID: strings.TrimSpace(p.ThreadID)})
	if err != nil {
		return gtmFailure(err, "GTM is not available for this run's organization.", true)
	}
	out := RecordGtmReplyOutput{
		Matched: r.Matched, ItemID: r.ItemID, CampaignID: r.CampaignID, ContactID: r.ContactID,
		MessagesStored: r.MessagesStored, AutoReply: r.AutoReply, NeedsResponse: r.NeedsResponse, ContactReplied: r.ContactReplied,
	}
	b, err := json.Marshal(out)
	if err != nil {
		return NewTextErrorResponse("Could not encode the result: " + err.Error())
	}
	return WithResponseMetadata(NewTextResponse(string(b)), out)
}

func NewRecordGtmReplyTool(repo runCallerStore, svc GTMService) Tool {
	return newRecordGtmReplyTool(repo, svc, nil)
}

func newRecordGtmReplyTool(repo runCallerStore, svc GTMService, gate httpaction.IntegrationGate) Tool {
	t := &gtmTool[RecordGtmReplyParams]{
		gtmDeps: gtmDeps{repo, svc}, name: ToolRecordGtmReply,
		description: recordGtmReplyDescription, run: recordGtmReply,
	}
	t.guard = func(ctx *rctx.ToolContext, _ gtmDeps, _ gtm.Actor, _ RecordGtmReplyParams) *ToolResponse {
		// ForUser deliberately restricts the read to the owner's personal
		// mailbox, but cannot judge the acting run's org policy. Judge that
		// separately, before RecordReply can read or store any mailbox data.
		if gate != nil {
			if _, err := gate.AdmitIntegration(ctx.Context, integrationRunID(ctx.ChatID, ctx.Thread), "gmail"); err == nil {
				return nil
			}
		}
		refused := NewTextErrorResponse("Gmail is not available for this run's organization. Nothing was saved.")
		return &refused
	}
	return NewToolWrapper[RecordGtmReplyParams, ToolResponse](t)
}

func (f *ToolsFactory) RecordGtmReply() Tool {
	gate, _ := f.integrationCredentials().(httpaction.IntegrationGate)
	return newRecordGtmReplyTool(f.store(), f.gtm(), gate)
}
