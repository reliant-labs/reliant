// Copyright (c) 2026 Reliant Labs
package inbox

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/controlplane"
)

var adminAskedAt = time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC)

func adminApproval(id, org string) controlplane.AdminActionApproval {
	return controlplane.AdminActionApproval{
		ApprovalID: id, RunID: "run-" + id, OrgID: org,
		EnvironmentID: "env-prod", EnvironmentName: "prod",
		Procedure: "/orders.v1.OrderService/RefundOrder", Label: "Refund order",
		RequesterKind: "user", RequesterID: "u-ana", RequesterName: "ana@acme.test",
		ReasonPresent: true, ApprovalsReceived: 1, ApprovalsNeeded: 2,
		BatchID: "batch-1", RunCount: 3, Via: "console", Workload: "api", ReleaseID: "rel-42",
		CreatedAt: adminAskedAt, ExpiresAt: adminAskedAt.Add(4 * time.Hour),
	}
}

// adminEnv is an inbox whose caller is a member of orgIDs, each answering from byOrg.
func adminEnv(t *testing.T, orgIDs []string, byOrg func(ctx context.Context, orgID string) ([]controlplane.AdminActionApproval, error)) (*Service, *MockOrgLister, *MockAdminActionApprovals) {
	t.Helper()
	repo := newInflightRepo(0)
	lister := &MockOrgLister{ListMyOrganizationsFunc: func(context.Context, string) ([]controlplane.MyOrganization, error) {
		out := make([]controlplane.MyOrganization, 0, len(orgIDs))
		for _, id := range orgIDs {
			out = append(out, controlplane.MyOrganization{ID: id, Role: "member", Slug: id + "-slug"})
		}
		return out, nil
	}}
	approvals := &MockAdminActionApprovals{ListPendingAdminActionApprovalsFunc: func(ctx context.Context, jwt, orgID string, _ time.Time) ([]controlplane.AdminActionApproval, error) {
		require.Equal(t, "session-jwt", jwt, "asked as the caller")
		return byOrg(ctx, orgID)
	}}
	deps := mockDeps(repo)
	deps.Registrations, deps.MyOrgs, deps.AdminActionApprovals = repo.regs, lister, approvals
	return NewTestInbox(t, withDeps(deps)), lister, approvals
}

func listAdmin(t *testing.T, svc *Service, msg *reliantv1.ListInboxRequest) ([]*reliantv1.InboxItem, *reliantv1.ListInboxResponse) {
	t.Helper()
	req := connect.NewRequest(msg)
	req.Header().Set("Authorization", "Bearer session-jwt")
	resp, err := svc.ListInbox(sessionCtx(), req)
	require.NoError(t, err)
	var got []*reliantv1.InboxItem
	for _, it := range resp.Msg.Items {
		if it.Kind == reliantv1.InboxItemKind_INBOX_ITEM_KIND_ADMIN_ACTION_APPROVAL {
			got = append(got, it)
		}
	}
	return got, resp.Msg
}

func TestOrgAdminApprovals_Unconfigured(t *testing.T) {
	deps := mockDeps(newInflightRepo(0))
	deps.AdminActionApprovals = nil
	svc := NewTestInbox(t, withDeps(deps))
	assert.Empty(t, svc.orgAdminApprovals(context.Background(), "session-jwt", "acme", "acme-slug", adminAskedAt))
}

// An approval of each of the caller's orgs is listed whole, as a decision
// waiting on them that blocks no run of theirs: a dot, not a count.
func TestListInbox_AdminActionApprovalsListed(t *testing.T) {
	svc, _, _ := adminEnv(t, []string{"acme", "beta"}, func(_ context.Context, org string) ([]controlplane.AdminActionApproval, error) {
		return []controlplane.AdminActionApproval{adminApproval("ap-"+org, org)}, nil
	})
	got, resp := listAdmin(t, svc, &reliantv1.ListInboxRequest{})
	require.Len(t, got, 2)
	assert.Zero(t, resp.BlockingCount)
	assert.True(t, resp.HasInformational)

	var it *reliantv1.InboxItem
	for _, candidate := range got {
		if candidate.GetAdminActionApproval().GetOrgId() == "acme" {
			it = candidate
		}
	}
	require.NotNil(t, it)
	assert.Equal(t, "admin_action_approval:acme:ap-acme", it.ItemId)
	assert.True(t, isInboxItemID(it.ItemId), "dismissable")
	assert.Equal(t, reliantv1.InboxCategory_INBOX_CATEGORY_NEEDS_YOU, it.Category)
	assert.Equal(t, adminAskedAt.Format(time.RFC3339Nano), it.WaitingSince)
	p := it.GetAdminActionApproval()
	assert.Equal(t, &reliantv1.InboxAdminActionApproval{
		OrgId: "acme", ApprovalId: "ap-acme", RunId: "run-ap-acme",
		EnvironmentId: "env-prod", EnvironmentName: "prod",
		Procedure: "/orders.v1.OrderService/RefundOrder", Label: "Refund order",
		RequesterKind: "user", RequesterId: "u-ana", RequesterName: "ana@acme.test",
		ReasonPresent: true, ApprovalsReceived: 1, ApprovalsRequired: 2,
		ExpiresAt: adminAskedAt.Add(4 * time.Hour).Format(time.RFC3339Nano),
		BatchId:   "batch-1", RunCount: 3, Via: "console", Workload: "api", ReleaseId: "rel-42",
		OrgSlug: "acme-slug",
	}, p)
}

// An org scope lists its own approvals only; a project scope lists them all:
// an app environment's admin action is no reliant project's.
func TestListInbox_AdminActionApprovalScopes(t *testing.T) {
	svc, _, _ := adminEnv(t, []string{"acme", "beta"}, func(_ context.Context, org string) ([]controlplane.AdminActionApproval, error) {
		return []controlplane.AdminActionApproval{adminApproval("ap-"+org, org)}, nil
	})
	var reads inboxReads
	org, placed := reads.itemOrg(adminApprovalItem(adminApproval("x", "acme"), "acme"))
	assert.Equal(t, placedInOrg, placed)
	require.NotNil(t, org)
	assert.Equal(t, "acme", *org)

	project := "p-1"
	got, resp := listAdmin(t, svc, &reliantv1.ListInboxRequest{ProjectId: &project})
	assert.Len(t, got, 2)
	assert.Zero(t, resp.OtherProjectsCount)
}

// Recover gracefully: a control plane without the rpc, an outage or a slow
// one lists no approvals of that org and never fails the Inbox. Unimplemented
// is not asked again for a while; an outage is asked at the next read.
func TestListInbox_AdminActionApprovalsDegrade(t *testing.T) {
	prev := adminApprovalsTimeout
	adminApprovalsTimeout = 50 * time.Millisecond
	t.Cleanup(func() { adminApprovalsTimeout = prev })

	var mu sync.Mutex
	calls := map[string]int{}
	svc, _, _ := adminEnv(t, []string{"down", "nope", "slow", "ok"}, func(ctx context.Context, org string) ([]controlplane.AdminActionApproval, error) {
		mu.Lock()
		calls[org]++
		mu.Unlock()
		switch org {
		case "down":
			return nil, connect.NewError(connect.CodeUnavailable, errors.New("control plane unavailable"))
		case "nope":
			return nil, connect.NewError(connect.CodeUnimplemented, errors.New("not served"))
		case "slow":
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return []controlplane.AdminActionApproval{adminApproval("ap-ok", org)}, nil
	})
	got, _ := listAdmin(t, svc, &reliantv1.ListInboxRequest{})
	require.Len(t, got, 1, "the healthy org still lists")
	assert.Equal(t, "ok", got[0].GetAdminActionApproval().GetOrgId())

	_, _ = listAdmin(t, svc, &reliantv1.ListInboxRequest{})
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, 1, calls["nope"], "unimplemented: not asked again within adminApprovalsOffTTL")
	assert.Equal(t, 2, calls["down"], "an outage is asked again")
}

// A control plane that serves no org the rpc leaves the arm empty, and the
// rest of the Inbox lists as before.
func TestListInbox_AdminActionApprovalsEmptyWhenUnimplemented(t *testing.T) {
	svc, _, _ := adminEnv(t, []string{"acme"}, func(context.Context, string) ([]controlplane.AdminActionApproval, error) {
		return nil, connect.NewError(connect.CodeUnimplemented, errors.New("not served"))
	})
	got, resp := listAdmin(t, svc, &reliantv1.ListInboxRequest{})
	assert.Empty(t, got)
	assert.False(t, resp.HasInformational)
}

// A denial is this caller's: it never stops another member's read.
func TestListInbox_AdminActionApprovalDenialIsPerCaller(t *testing.T) {
	denied := false
	svc, _, approvals := adminEnv(t, []string{"acme"}, func(_ context.Context, org string) ([]controlplane.AdminActionApproval, error) {
		if denied {
			return nil, connect.NewError(connect.CodePermissionDenied, errors.New("not a member"))
		}
		return []controlplane.AdminActionApproval{adminApproval("ap", org)}, nil
	})
	got, _ := listAdmin(t, svc, &reliantv1.ListInboxRequest{})
	require.Len(t, got, 1)
	denied = true
	got, _ = listAdmin(t, svc, &reliantv1.ListInboxRequest{})
	require.Empty(t, got)
	denied = false
	ctx := auth.WithCredential(context.WithValue(context.Background(), auth.UserIDContextKey, "user-2"), auth.CredentialSession)
	got = listKinds(t, svc, ctx, "session-jwt", reliantv1.InboxItemKind_INBOX_ITEM_KIND_ADMIN_ACTION_APPROVAL)
	require.Len(t, got, 1, "the other member still sees theirs")
	assert.Equal(t, 3, approvals.CallCount("ListPendingAdminActionApprovals"))
}

// Only a person's session is asked for: a token decides nothing, so the
// control plane is not asked for one; nor is it with no control plane.
func TestListInbox_AdminActionApprovalsArePersonOnly(t *testing.T) {
	svc, _, approvals := adminEnv(t, []string{"acme"}, func(_ context.Context, org string) ([]controlplane.AdminActionApproval, error) {
		return []controlplane.AdminActionApproval{adminApproval("ap", org)}, nil
	})
	got, _ := listAdmin(t, svc, &reliantv1.ListInboxRequest{})
	require.Len(t, got, 1)
	for _, credential := range []auth.Credential{auth.CredentialAccessToken, auth.CredentialOAuthClient, auth.CredentialUnknown} {
		got = listKinds(t, svc, auth.WithCredential(userCtx(), credential), "software-bearer", reliantv1.InboxItemKind_INBOX_ITEM_KIND_ADMIN_ACTION_APPROVAL)
		assert.Empty(t, got, "%s must not see admin action approvals", credential)
	}
	assert.Equal(t, 1, approvals.CallCount("ListPendingAdminActionApprovals"))

	// Without a bearer there is nothing to ask as.
	resp, err := svc.ListInbox(sessionCtx(), connect.NewRequest(&reliantv1.ListInboxRequest{}))
	require.NoError(t, err)
	for _, it := range resp.Msg.Items {
		assert.NotEqual(t, reliantv1.InboxItemKind_INBOX_ITEM_KIND_ADMIN_ACTION_APPROVAL, it.Kind)
	}

	repo := newInflightRepo(0)
	deps := mockDeps(repo)
	deps.Registrations = repo.regs
	selfHosted := NewTestInbox(t, withDeps(deps))
	got, _ = listAdmin(t, selfHosted, &reliantv1.ListInboxRequest{})
	assert.Empty(t, got)
}
