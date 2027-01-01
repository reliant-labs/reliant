// Copyright (c) 2026 Reliant Labs

package gtm_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// GetItem says which agent drafted the item, and nothing when there is
// nothing the caller may be told.
func TestGetItem_DraftedBy(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)
	item := gtmsvc.Item{ID: "it1", Format: gtmsvc.FormatShortPost, CreatedChatID: "chat-1"}
	by := gtmsvc.ItemDrafter{WorkflowID: "wf-1", WorkflowName: "Weekly posts", WorkflowSlug: "weekly-posts", WorkflowOwnerID: "u-bob", ChatID: "chat-1"}
	m.GetItemFunc = func(context.Context, gtmsvc.Actor, gtmsvc.GetItemInput) (gtmsvc.Item, error) { return item, nil }
	m.ItemDrafterFunc = func(context.Context, gtmsvc.Actor, string) (gtmsvc.ItemDrafter, error) { return by, nil }
	get := func() *pb.GtmItemDraftedBy {
		t.Helper()
		got, err := svc.GetItem(sessionCtx(t, "u-bob"), connect.NewRequest(&pb.GetItemRequest{OrgId: testOrg, Id: "it1"}))
		require.NoError(t, err)
		return got.Msg.GetDraftedBy()
	}
	got := get()
	assert.Equal(t, "wf-1", got.GetWorkflowId())
	assert.Equal(t, "Weekly posts", got.GetWorkflowName())
	assert.Equal(t, "weekly-posts", got.GetWorkflowSlug())
	assert.Equal(t, "u-bob", got.GetWorkflowOwnerId())
	assert.Equal(t, "chat-1", got.GetChatId())

	by = gtmsvc.ItemDrafter{}
	assert.Nil(t, get(), "nothing the caller may be told")

	item.CreatedChatID = ""
	assert.Nil(t, get(), "a person's item")
	assert.Equal(t, 2, m.CallCount("ItemDrafter"), "a person's item asks nothing more")
}
