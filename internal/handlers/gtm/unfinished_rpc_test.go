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

// An item carries the template text left in it, and a refusal over it
// reaches the client as FailedPrecondition naming each marker and where.
func TestUnfinishedDraft_OnTheWire(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)
	body := "Hi [FOUNDER: first name],\n\n---\n\n" + gtmsvc.ReviewNotesHeading + "\n\n- notes"

	m.GetItemFunc = func(context.Context, gtmsvc.Actor, gtmsvc.GetItemInput) (gtmsvc.Item, error) {
		return gtmsvc.Item{ID: "it1", BodyMD: body, UnfinishedMarkers: gtmsvc.UnfinishedMarkers("", "", body)}, nil
	}
	got, err := svc.GetItem(gtm.AuthedContext(t), connect.NewRequest(&pb.GetItemRequest{OrgId: testOrg, Id: "it1"}))
	require.NoError(t, err)
	ms := got.Msg.GetItem().GetUnfinishedMarkers()
	require.Len(t, ms, 2)
	assert.Equal(t, pb.GtmUnfinishedMarkerKind_GTM_UNFINISHED_MARKER_KIND_FOUNDER_PLACEHOLDER, ms[0].GetKind())
	assert.Equal(t, "body_md", ms[0].GetField())
	assert.Equal(t, int32(1), ms[0].GetLine())
	assert.Equal(t, "[FOUNDER: first name]", ms[0].GetText())
	assert.Equal(t, pb.GtmUnfinishedMarkerKind_GTM_UNFINISHED_MARKER_KIND_REVIEW_NOTES, ms[1].GetKind())
	assert.Equal(t, int32(5), ms[1].GetLine())

	m.UpdateItemFunc = func(context.Context, gtmsvc.Actor, gtmsvc.UpdateItemInput) (gtmsvc.Item, error) {
		return gtmsvc.Item{}, &gtmsvc.UnfinishedDraftError{ItemID: "it1", Action: "approve it", Markers: gtmsvc.UnfinishedMarkers("", "", body)}
	}
	_, err = svc.UpdateItem(gtm.AuthedContext(t), connect.NewRequest(&pb.UpdateItemRequest{
		OrgId: testOrg, Id: "it1", ExpectedRevision: 2, Status: pb.GtmItemStatus_GTM_ITEM_STATUS_APPROVED.Enum(),
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	assert.Contains(t, err.Error(), "an unfilled [FOUNDER] placeholder (body_md, line 1)")
	assert.Contains(t, err.Error(), `the heading "`+gtmsvc.ReviewNotesHeading+`" (body_md, line 5)`)
}
