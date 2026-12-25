package controlplane

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	adminactionsv1 "github.com/reliant-labs/reliant/gen/controlplane/services/admin_actions/v1"
	adminactionsv1connect "github.com/reliant-labs/reliant/gen/controlplane/services/admin_actions/v1/controlplanev1connect"
	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
)

// approvalsServer answers ListAdminActionApprovals with pages[cursor] (the
// cursor is the page's index as text, "" the first), recording each request.
func approvalsServer(t *testing.T, pages map[string]*adminactionsv1.ListAdminActionApprovalsResponse, fail error) (Service, *[]*connect.Request[adminactionsv1.ListAdminActionApprovalsRequest]) {
	t.Helper()
	var seen []*connect.Request[adminactionsv1.ListAdminActionApprovalsRequest]
	mux := http.NewServeMux()
	mux.Handle(adminactionsv1connect.AdminActionsServiceListAdminActionApprovalsProcedure, connect.NewUnaryHandler(
		adminactionsv1connect.AdminActionsServiceListAdminActionApprovalsProcedure,
		func(_ context.Context, req *connect.Request[adminactionsv1.ListAdminActionApprovalsRequest]) (*connect.Response[adminactionsv1.ListAdminActionApprovalsResponse], error) {
			seen = append(seen, req)
			if fail != nil {
				return nil, fail
			}
			return connect.NewResponse(pages[req.Msg.GetCursor()]), nil
		}))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return New(Deps{ControlPlane: &configv1.ControlPlaneConfig{Url: server.URL}}), &seen
}

// Every page is read, a short page included, as the caller, and each item
// maps whole; one past its expiry here is dropped against clock skew.
func TestListPendingAdminActionApprovals_ReadsEveryPage(t *testing.T) {
	now := time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC)
	live := &adminactionsv1.PendingAdminActionApproval{
		ApprovalId: "ap-1", RunId: "run-1", EnvironmentId: "env-prod", EnvironmentName: "prod",
		Procedure: "/orders.v1.OrderService/RefundOrder", Label: "Refund order",
		Requester:     &adminactionsv1.AdminActionActor{Kind: "user", Id: "u-ana", Name: "ana@acme.test"},
		ReasonPresent: true, ApprovalsReceived: 1, ApprovalsRequired: 2, BatchId: "b-1", RunCount: 3, Via: "console",
		CreatedAt: timestamppb.New(now.Add(-time.Hour)), ExpiresAt: timestamppb.New(now.Add(3 * time.Hour)),
	}
	svc, seen := approvalsServer(t, map[string]*adminactionsv1.ListAdminActionApprovalsResponse{
		// A short (empty) first page that still has a cursor.
		"":  {NextCursor: "1"},
		"1": {Approvals: []*adminactionsv1.PendingAdminActionApproval{live, {ApprovalId: "stale", ExpiresAt: timestamppb.New(now.Add(-time.Second))}}, NextCursor: "2"},
		"2": {Approvals: []*adminactionsv1.PendingAdminActionApproval{{ApprovalId: "ap-2", RunId: "run-9", EnvironmentName: "staging"}}},
	}, nil)

	got, err := svc.ListPendingAdminActionApprovals(context.Background(), "jwt-1", "org-acme", now)
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, AdminActionApproval{
		ApprovalID: "ap-1", RunID: "run-1", OrgID: "org-acme", EnvironmentID: "env-prod", EnvironmentName: "prod",
		Procedure: "/orders.v1.OrderService/RefundOrder", Label: "Refund order",
		RequesterKind: "user", RequesterID: "u-ana", RequesterName: "ana@acme.test",
		ReasonPresent: true, ApprovalsReceived: 1, ApprovalsNeeded: 2, BatchID: "b-1", RunCount: 3, Via: "console",
		CreatedAt: now.Add(-time.Hour), ExpiresAt: now.Add(3 * time.Hour),
	}, got[0])
	assert.Equal(t, "ap-2", got[1].ApprovalID)

	require.Len(t, *seen, 3)
	for _, req := range *seen {
		assert.Equal(t, "org-acme", req.Msg.GetOrgId())
		assert.Equal(t, int32(adminApprovalsPageSize), req.Msg.GetPageSize())
		assert.Equal(t, "Bearer jwt-1", req.Header().Get("Authorization"))
	}
}

// A control plane without the rpc answers Unimplemented, kept as its code so
// the Inbox can tell it from an outage.
func TestListPendingAdminActionApprovals_KeepsTheCode(t *testing.T) {
	svc, _ := approvalsServer(t, nil, connect.NewError(connect.CodeUnimplemented, errors.New("not served")))
	_, err := svc.ListPendingAdminActionApprovals(context.Background(), "jwt", "org", time.Now())
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnimplemented, connect.CodeOf(err))
}

// A server that answers a cursor it already gave is refused, never read as a
// whole list: the Inbox shows no approvals from a partial read.
func TestListPendingAdminActionApprovals_RefusesARepeatedCursor(t *testing.T) {
	svc, seen := approvalsServer(t, map[string]*adminactionsv1.ListAdminActionApprovalsResponse{
		"":      {Approvals: []*adminactionsv1.PendingAdminActionApproval{{ApprovalId: "ap-1"}}, NextCursor: "again"},
		"again": {NextCursor: "again"},
	}, nil)
	got, err := svc.ListPendingAdminActionApprovals(context.Background(), "jwt", "org", time.Now())
	require.ErrorContains(t, err, "repeated")
	assert.Nil(t, got)
	assert.Len(t, *seen, 2)
}
