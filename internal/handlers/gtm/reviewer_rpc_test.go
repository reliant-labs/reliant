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
	gtm "github.com/reliant-labs/reliant/internal/handlers/gtm"
)

// Approving, or marking as sent, an email someone else reviews is
// FailedPrecondition, and the client reads whose it is and what to do.
func TestOnlyTheReviewer_OnTheWire(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)
	refused := &gtmsvc.ReviewerError{ItemID: "it1", Reviewer: "Alice"}
	m.UpdateItemFunc = func(context.Context, gtmsvc.Actor, gtmsvc.UpdateItemInput) (gtmsvc.Item, error) {
		return gtmsvc.Item{}, refused
	}
	m.MarkItemEmailSentFunc = func(context.Context, gtmsvc.Actor, gtmsvc.MarkItemEmailSentInput) (gtmsvc.Item, error) {
		return gtmsvc.Item{}, refused
	}
	_, approve := svc.UpdateItem(gtm.AuthedContext(t), connect.NewRequest(&pb.UpdateItemRequest{
		OrgId: testOrg, Id: "it1", ExpectedRevision: 2, Status: pb.GtmItemStatus_GTM_ITEM_STATUS_APPROVED.Enum(),
	}))
	_, mark := svc.MarkItemEmailSent(gtm.AuthedContext(t), connect.NewRequest(&pb.MarkItemEmailSentRequest{OrgId: testOrg, Id: "it1", ExpectedRevision: 2}))
	for _, err := range []error{approve, mark} {
		require.Error(t, err)
		assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
		assert.Contains(t, err.Error(), `"Alice"'s`)
		assert.Contains(t, err.Error(), "Assign to me")
	}
}

func TestCreateItem_ReviewerContract(t *testing.T) {
	for _, enforced := range []bool{false, true} {
		svc, m := mocked(t)
		m.CreateItemFunc = func(_ context.Context, _ gtmsvc.Actor, in gtmsvc.CreateItemInput) (gtmsvc.Item, error) {
			assert.Equal(t, enforced, in.ReviewerEnforced)
			assert.Nil(t, in.ReviewerUserID, "default reviewer is resolved by the domain")
			return gtmsvc.Item{}, nil
		}
		_, err := svc.CreateItem(gtm.AuthedContext(t), connect.NewRequest(&pb.CreateItemRequest{
			OrgId: testOrg, Format: pb.GtmItemFormat_GTM_ITEM_FORMAT_EMAIL, Title: "mail", ReviewerEnforced: enforced,
		}))
		require.NoError(t, err)
		require.Equal(t, 1, m.CallCount("CreateItem"))
	}
}

// GetItem says how an unsent email stands to the caller, whichever
// credential they use; anything else carries no caller.
func TestGetItem_Caller(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)
	item := gtmsvc.Item{ID: "it1", Format: gtmsvc.FormatEmail, Status: gtmsvc.ItemReview, ReviewerUserID: "u-alice"}
	m.GetItemFunc = func(context.Context, gtmsvc.Actor, gtmsvc.GetItemInput) (gtmsvc.Item, error) { return item, nil }
	m.ItemSenderFunc = func(_ context.Context, a gtmsvc.Actor, id string) (gtmsvc.ItemSender, error) {
		assert.Equal(t, "it1", id)
		return gtmsvc.ItemSender{Address: a.UserID + "@example.com"}, nil
	}
	get := func(ctx context.Context) *pb.GtmItemCaller {
		t.Helper()
		got, err := svc.GetItem(ctx, connect.NewRequest(&pb.GetItemRequest{OrgId: testOrg, Id: "it1"}))
		require.NoError(t, err)
		return got.Msg.GetCaller()
	}
	for _, ctx := range []context.Context{sessionCtx(t, "u-bob"), tokenCtx("u-bob", testOrg)} {
		c := get(ctx)
		assert.Equal(t, "u-bob", c.GetUserId(), "the caller, not the reviewer")
		assert.Equal(t, "u-bob@example.com", c.GetSendsFrom())
	}
	item.Status = gtmsvc.ItemSent
	assert.Nil(t, get(sessionCtx(t, "u-bob")))
	item.Status, item.Format = gtmsvc.ItemReview, gtmsvc.FormatLongPost
	assert.Nil(t, get(sessionCtx(t, "u-bob")))
}
