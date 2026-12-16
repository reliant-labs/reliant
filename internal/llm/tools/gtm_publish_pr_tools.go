// Copyright (c) 2026 Reliant Labs
package tools

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/llm/tools/names"
)

// record_gtm_publish_pr: the blog publisher's last step. The workflow opens a
// pull request for an approved post through GitHub (ref.create, content.put,
// pr.create) and then runs this as an invoke_tool node, with no model, to
// record the pull request's URL on the item, so the next run leaves the post
// out. It records publish_pr_url and nothing else (the one edit an agent may
// make to an item past review), at the item's current revision. Like every
// GTM tool it acts as gtm.Actor{Kind: Agent} for the run's owner, in the
// run's org, is feature-gated behind GTM and server-placed.

const ToolRecordGtmPublishPR = names.ToolRecordGtmPublishPR

type RecordGtmPublishPRParams struct {
	ItemID string `json:"item_id" jsonschema:"required,description=The post's GTM item id."`
	PRURL  string `json:"pr_url" jsonschema:"required,description=The pull request opened for it (https)."`
}

// RecordGtmPublishPROutput is record_gtm_publish_pr's structured result.
type RecordGtmPublishPROutput struct {
	ItemID       string `json:"item_id"`
	Revision     int32  `json:"revision"`
	PublishPRURL string `json:"publish_pr_url"`
}

const recordGtmPublishPRDescription = "Record the pull request opened for an approved GTM post on its item (publish_pr_url): the blog publisher workflow's step, run with no model after it opens the pull request. It changes nothing else on the item, and a post with a recorded pull request is left out of the next run. Calling it again with the same URL changes nothing."

func recordGtmPublishPR(ctx context.Context, svc GTMService, actor gtm.Actor, p RecordGtmPublishPRParams) ToolResponse {
	id, url := strings.TrimSpace(p.ItemID), strings.TrimSpace(p.PRURL)
	if id == "" || url == "" {
		return gtmInvalid("item_id and pr_url are required")
	}
	if !strings.HasPrefix(url, "https://") {
		return gtmInvalid("pr_url must be an https URL")
	}
	it, err := svc.GetItem(ctx, actor, gtm.GetItemInput{ID: id})
	if err != nil {
		return gtmFailure(err, gtmNotFound("item", id, ToolListGtmCalendar), false)
	}
	if it.PublishPRURL != url {
		it, err = svc.UpdateItem(ctx, actor, gtm.UpdateItemInput{ID: id, ExpectedRevision: it.Revision, PublishPRURL: &url})
		if err != nil {
			return gtmFailure(err, gtmNotFound("item", id, ToolListGtmCalendar), true)
		}
	}
	out := RecordGtmPublishPROutput{ItemID: it.ID, Revision: it.Revision, PublishPRURL: it.PublishPRURL}
	b, err := json.Marshal(out)
	if err != nil {
		return NewTextErrorResponse("Could not encode the result: " + err.Error())
	}
	return WithResponseMetadata(NewTextResponse(string(b)), out)
}

func NewRecordGtmPublishPRTool(repo runCallerStore, svc GTMService) Tool {
	return newGTMTool(gtmDeps{repo, svc}, ToolRecordGtmPublishPR, recordGtmPublishPRDescription, recordGtmPublishPR)
}

func (f *ToolsFactory) RecordGtmPublishPR() Tool {
	return NewRecordGtmPublishPRTool(f.store(), f.gtm())
}
