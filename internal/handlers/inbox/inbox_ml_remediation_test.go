// Copyright (c) 2026 Reliant Labs
package inbox

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/controlplane"
)

var mlProposedAt = time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)

func mlAction(id, org string) controlplane.MlRemediation {
	return controlplane.MlRemediation{
		ID: id, OrgID: org, ClusterID: "gpu-east", Env: "prod", Rule: "gpu_error", Action: "cordon_node",
		State: "proposed", Mode: "recommend", SubjectKind: "Node", SubjectName: "gpu-node-7",
		RunName: "llama-ft", RunNamespace: "research", FindingID: "f-1", Reason: "Xid 79 on gpu-node-7",
		CreatedAt: mlProposedAt, ExpiresAt: mlProposedAt.Add(30 * time.Minute),
	}
}

// mlEnv is an inbox whose caller is a member of orgs, each answering from byOrg (an error, or
// its pending actions).
func mlEnv(t *testing.T, orgIDs []string, byOrg func(ctx context.Context, orgID string) ([]controlplane.MlRemediation, error)) (*Service, *MockOrgLister, *MockMlRemediations) {
	t.Helper()
	repo := newInflightRepo(0)
	lister := &MockOrgLister{ListMyOrganizationsFunc: func(context.Context, string) ([]controlplane.MyOrganization, error) {
		out := make([]controlplane.MyOrganization, 0, len(orgIDs))
		for _, id := range orgIDs {
			out = append(out, controlplane.MyOrganization{ID: id, Role: "member", Slug: id + "-slug"})
		}
		return out, nil
	}}
	ml := &MockMlRemediations{ListPendingMlRemediationsFunc: func(ctx context.Context, jwt, orgID string, _ time.Time) ([]controlplane.MlRemediation, error) {
		require.Equal(t, "session-jwt", jwt, "asked as the caller")
		return byOrg(ctx, orgID)
	}}
	deps := mockDeps(repo)
	deps.Registrations, deps.MyOrgs, deps.MlRemediations = repo.regs, lister, ml
	svc := NewTestInbox(t, withDeps(deps))
	return svc, lister, ml
}

func listML(t *testing.T, svc *Service, msg *reliantv1.ListInboxRequest) ([]*reliantv1.InboxItem, *reliantv1.ListInboxResponse) {
	t.Helper()
	req := connect.NewRequest(msg)
	req.Header().Set("Authorization", "Bearer session-jwt")
	resp, err := svc.ListInbox(sessionCtx(), req)
	require.NoError(t, err)
	var got []*reliantv1.InboxItem
	for _, it := range resp.Msg.Items {
		if it.Kind == reliantv1.InboxItemKind_INBOX_ITEM_KIND_ML_REMEDIATION {
			got = append(got, it)
		}
	}
	return got, resp.Msg
}

// A pending proposal of each of the caller's orgs is listed, as a decision
// waiting on them that blocks no run: the badge shows a dot, not a count, and
// limit 0 answers the same counts without the items.
func TestListInbox_MlRemediationProposalsListed(t *testing.T) {
	svc, _, _ := mlEnv(t, []string{"acme", "beta"}, func(_ context.Context, org string) ([]controlplane.MlRemediation, error) {
		return []controlplane.MlRemediation{mlAction("a-"+org, org)}, nil
	})
	got, resp := listML(t, svc, &reliantv1.ListInboxRequest{})
	require.Len(t, got, 2)
	assert.Zero(t, resp.BlockingCount)
	assert.True(t, resp.HasInformational)

	byOrg := map[string]*reliantv1.InboxItem{}
	for _, it := range got {
		byOrg[it.GetMlRemediation().GetOrgId()] = it
	}
	it := byOrg["acme"]
	require.NotNil(t, it)
	p := it.GetMlRemediation()
	assert.Equal(t, "ml_remediation:acme:a-acme", it.ItemId)
	assert.True(t, isInboxItemID(it.ItemId), "dismissable")
	assert.Equal(t, reliantv1.InboxCategory_INBOX_CATEGORY_NEEDS_YOU, it.Category)
	assert.Equal(t, mlProposedAt.Format(time.RFC3339Nano), it.WaitingSince)
	assert.Equal(t, mlProposedAt.Add(30*time.Minute).Format(time.RFC3339Nano), p.GetExpiresAt())
	assert.Equal(t, "a-acme", p.GetActionId())
	assert.Equal(t, "gpu-east", p.GetClusterId())
	assert.Equal(t, "gpu-node-7", p.GetSubjectName())
	assert.Equal(t, "llama-ft", p.GetRunName())
	assert.Equal(t, "cordon_node", p.GetAction())
	assert.Equal(t, "gpu_error", p.GetRule())
	assert.Equal(t, "f-1", p.GetFindingId())
	assert.Equal(t, "proposed", p.GetState())
	assert.Equal(t, "acme-slug", p.GetOrgSlug(), "links open the item's own org")

	zero := int32(0)
	got, counts := listML(t, svc, &reliantv1.ListInboxRequest{Limit: &zero})
	assert.Empty(t, got)
	assert.True(t, counts.HasInformational, "counted without being listed")
	assert.True(t, counts.Truncated)
}

// An org scope lists its own proposals only; a project scope lists them too,
// as it does a machine's storage: an org's fleet is no project's.
func TestListInbox_MlRemediationScopes(t *testing.T) {
	svc, _, _ := mlEnv(t, []string{"acme", "beta"}, func(_ context.Context, org string) ([]controlplane.MlRemediation, error) {
		return []controlplane.MlRemediation{mlAction("a-"+org, org)}, nil
	})
	var reads inboxReads
	org, placed := reads.itemOrg(mlRemediationItem(mlAction("x", "acme"), "acme"))
	assert.Equal(t, placedInOrg, placed)
	require.NotNil(t, org)
	assert.Equal(t, "acme", *org)

	project := "p-1"
	got, resp := listML(t, svc, &reliantv1.ListInboxRequest{ProjectId: &project})
	assert.Len(t, got, 2)
	assert.Zero(t, resp.OtherProjectsCount)
}

// Recover gracefully: an outage, a slow control plane, an org without the
// "ml" entitlement, or no control plane at all lists no ML items and never
// fails the Inbox. A server without the service is not asked again
// for a while; an outage is asked again at the next read.
func TestListInbox_MlRemediationDegrades(t *testing.T) {
	prev := mlRemediationTimeout
	mlRemediationTimeout = 50 * time.Millisecond
	t.Cleanup(func() { mlRemediationTimeout = prev })

	var mu sync.Mutex
	calls := map[string]int{}
	svc, _, _ := mlEnv(t, []string{"down", "nope", "slow", "ok"}, func(ctx context.Context, org string) ([]controlplane.MlRemediation, error) {
		mu.Lock()
		calls[org]++
		mu.Unlock()
		switch org {
		case "down":
			return nil, connect.NewError(connect.CodeUnavailable, errors.New("control plane unavailable"))
		case "nope":
			return nil, connect.NewError(connect.CodeUnimplemented, errors.New("service unavailable"))
		case "slow":
			<-ctx.Done() // a control plane that does not answer in time
			return nil, ctx.Err()
		}
		return []controlplane.MlRemediation{mlAction("a-ok", org)}, nil
	})
	got, _ := listML(t, svc, &reliantv1.ListInboxRequest{})
	require.Len(t, got, 1, "the healthy org still lists")
	assert.Equal(t, "ok", got[0].GetMlRemediation().GetOrgId())

	_, _ = listML(t, svc, &reliantv1.ListInboxRequest{})
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, 1, calls["nope"], "unimplemented: not asked again within mlOffTTL")
	assert.Equal(t, 2, calls["down"], "an outage is asked again")
}

func TestListInbox_MlRemediationDenialDoesNotSuppressOtherMembers(t *testing.T) {
	denied := false
	svc, _, ml := mlEnv(t, []string{"acme"}, func(_ context.Context, org string) ([]controlplane.MlRemediation, error) {
		if denied {
			return nil, connect.NewError(connect.CodePermissionDenied, errors.New("membership revoked"))
		}
		return []controlplane.MlRemediation{mlAction("a", org)}, nil
	})
	got, _ := listML(t, svc, &reliantv1.ListInboxRequest{})
	require.Len(t, got, 1, "warm the removed member's memberships")
	denied = true
	got, _ = listML(t, svc, &reliantv1.ListInboxRequest{})
	require.Empty(t, got)
	denied = false
	ctx := auth.WithCredential(context.WithValue(context.Background(), auth.UserIDContextKey, "user-2"), auth.CredentialSession)
	got = listKinds(t, svc, ctx, "session-jwt", reliantv1.InboxItemKind_INBOX_ITEM_KIND_ML_REMEDIATION)
	require.Len(t, got, 1, "the other member still sees the org's proposals")
	assert.Equal(t, 3, ml.CallCount("ListPendingMlRemediations"))
}

// An org without the "ml" feature is refused whoever asks, so it is asked once
// within mlOffTTL. A denial for any other reason is asked again every time.
func TestListInbox_MlRemediationNotEntitledIsAskedOnce(t *testing.T) {
	var mu sync.Mutex
	calls := map[string]int{}
	svc, _, _ := mlEnv(t, []string{"no-ml", "denied"}, func(_ context.Context, org string) ([]controlplane.MlRemediation, error) {
		mu.Lock()
		calls[org]++
		mu.Unlock()
		err := connect.NewError(connect.CodePermissionDenied, errors.New("refused"))
		if org == "no-ml" {
			err.Meta().Set(svcerr.ReasonHeader, reasonFeatureNotEntitled)
		} else {
			err.Meta().Set(svcerr.ReasonHeader, "human_only")
		}
		return nil, err
	})
	for range 2 {
		got, _ := listML(t, svc, &reliantv1.ListInboxRequest{})
		require.Empty(t, got)
	}
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, map[string]int{"no-ml": 1, "denied": 2}, calls)
}

func TestListInbox_MlRemediationIsPersonOnly(t *testing.T) {
	svc, lister, ml := mlEnv(t, []string{"acme"}, func(_ context.Context, org string) ([]controlplane.MlRemediation, error) {
		return []controlplane.MlRemediation{mlAction("a", org)}, nil
	})
	got, _ := listML(t, svc, &reliantv1.ListInboxRequest{})
	require.Len(t, got, 1, "a session warms the membership cache")
	for _, credential := range []auth.Credential{auth.CredentialAccessToken, auth.CredentialOAuthClient, auth.CredentialUnknown} {
		got = listKinds(t, svc, auth.WithCredential(userCtx(), credential), "software-bearer", reliantv1.InboxItemKind_INBOX_ITEM_KIND_ML_REMEDIATION)
		assert.Empty(t, got, "%s must not see ML proposals", credential)
		assert.Equal(t, 1, ml.CallCount("ListPendingMlRemediations"))
		assert.Equal(t, 1, lister.CallCount("ListMyOrganizations"))
	}
}

// Nothing is asked without a person's session, or with no control plane.
func TestListInbox_MlRemediationNeedsSession(t *testing.T) {
	svc, lister, ml := mlEnv(t, []string{"acme"}, func(_ context.Context, org string) ([]controlplane.MlRemediation, error) {
		return []controlplane.MlRemediation{mlAction("a", org)}, nil
	})
	resp, err := svc.ListInbox(sessionCtx(), connect.NewRequest(&reliantv1.ListInboxRequest{}))
	require.NoError(t, err)
	assert.Empty(t, resp.Msg.Items)
	assert.Zero(t, ml.CallCount("ListPendingMlRemediations"))
	assert.Zero(t, lister.CallCount("ListMyOrganizations"))

	repo := newInflightRepo(0)
	deps := mockDeps(repo)
	deps.Registrations = repo.regs
	selfHosted := NewTestInbox(t, withDeps(deps))
	got, _ := listML(t, selfHosted, &reliantv1.ListInboxRequest{})
	assert.Empty(t, got)
}
