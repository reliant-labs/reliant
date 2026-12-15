// Copyright (c) 2026 Reliant Labs
package tools

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/gtm"
)

// save_gtm_item passes a follow-up's link, days and in-thread choice, and a
// post's pull request, to the service; list_gtm_calendar its follow-up
// filters; and an item shows them back.
func TestGtmFollowUpParams(t *testing.T) {
	item := gtm.Item{ID: "it-2", Title: "Nudge", Format: gtm.FormatEmail, Status: gtm.ItemDraft, Revision: 1,
		FollowUpOfItemID: "it-1", FollowUpAfterDays: 3, InThread: true, NeedsResponse: true}
	var created gtm.CreateItemInput
	var updated gtm.UpdateItemInput
	var listed gtm.ListItemsInput
	svc := &gtm.MockService{
		CreateItemFunc: func(_ context.Context, _ gtm.Actor, in gtm.CreateItemInput) (gtm.Item, error) {
			created = in
			return item, nil
		},
		UpdateItemFunc: func(_ context.Context, _ gtm.Actor, in gtm.UpdateItemInput) (gtm.Item, error) {
			updated = in
			return item, nil
		},
		ListItemsFunc: func(_ context.Context, _ gtm.Actor, in gtm.ListItemsInput) (gtm.ListItemsResult, error) {
			listed = in
			return gtm.ListItemsResult{Items: []gtm.Item{item}}, nil
		},
	}
	save := newGTMTestTool(ToolSaveGtmItem, svc, nil)
	out := decodeGTM(t, runGTM(t, save, gtmTestChat, `{"format":"EMAIL","title":"Nudge","body_md":"Any thoughts?","follow_up_of_item_id":" it-1 ","follow_up_after_days":3,"in_thread":false}`))
	assert.Equal(t, "it-1", created.FollowUpOfItemID)
	assert.EqualValues(t, 3, created.FollowUpAfterDays)
	require.NotNil(t, created.InThread)
	assert.False(t, *created.InThread)
	assert.Equal(t, "it-1", out["follow_up_of_item_id"])
	assert.EqualValues(t, 3, out["follow_up_after_days"])
	assert.Equal(t, true, out["in_thread"])
	assert.Equal(t, true, out["needs_response"])

	decodeGTM(t, runGTM(t, save, gtmTestChat, `{"id":"it-2","expected_revision":1,"follow_up_of_item_id":"","follow_up_after_days":7,"publish_pr_url":"https://github.com/acme/site/pull/1"}`))
	require.NotNil(t, updated.FollowUpOfItemID)
	assert.Empty(t, *updated.FollowUpOfItemID, "an empty string makes it no follow-up")
	assert.EqualValues(t, 7, *updated.FollowUpAfterDays)
	assert.Nil(t, updated.InThread)
	assert.Equal(t, "https://github.com/acme/site/pull/1", *updated.PublishPRURL)

	list := newGTMTestTool(ToolListGtmCalendar, svc, nil)
	decodeGTM(t, runGTM(t, list, gtmTestChat, `{"due_before":"now","follow_up_of":"it-1","needs_response":true,"contact_id":"ct-1"}`))
	require.NotNil(t, listed.DueBefore)
	assert.Equal(t, "it-1", *listed.FollowUpOf)
	assert.True(t, *listed.NeedsResponse)
	assert.Equal(t, "ct-1", *listed.ContactID)
	resp := runGTM(t, list, gtmTestChat, `{"due_before":"soon"}`)
	assert.True(t, resp.IsError)
}
