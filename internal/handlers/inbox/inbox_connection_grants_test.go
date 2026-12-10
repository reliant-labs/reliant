// Copyright (c) 2025 Reliant Labs
package inbox

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// pendingRequests is the store of pending access requests: it lists, for the
// orgs it is asked about, only those orgs' requests, and the caller's own
// personal ones.
type pendingRequests struct {
	rows  []core.PendingGrantRequest
	asked [][]string
}

func (p *pendingRequests) PendingGrantRequestOrgIDs(_ context.Context, after string, limit int) ([]string, error) {
	seen := map[string]bool{}
	var all []string
	for _, r := range p.rows {
		if r.OrgID != "" && r.OrgID > after && !seen[r.OrgID] {
			seen[r.OrgID] = true
			all = append(all, r.OrgID)
		}
	}
	sort.Strings(all)
	if len(all) > limit {
		all = all[:limit]
	}
	return all, nil
}

func (p *pendingRequests) ListPendingGrantRequestsFor(_ context.Context, userID string, orgIDs []string, _ int) ([]core.PendingGrantRequest, error) {
	p.asked = append(p.asked, orgIDs)
	in := map[string]bool{}
	for _, o := range orgIDs {
		in[o] = true
	}
	var out []core.PendingGrantRequest
	for _, r := range p.rows {
		switch {
		case r.OrgID == "" && r.Request.RequestedBy != "" && r.ConnectionName == "mine-of-"+userID:
			out = append(out, r)
		case r.OrgID != "" && in[r.OrgID]:
			out = append(out, r)
		}
	}
	return out, nil
}

func pending(id, org, name string) core.PendingGrantRequest {
	return core.PendingGrantRequest{
		ConnectionName: name, OrgID: org,
		Request: core.ConnectionGrantRequest{
			ID: id, ConnectionID: "conn-" + id, RequestedBy: "member-1", Status: core.GrantRequestPending,
			CreatedAt: time.Date(2026, 12, 10, 1, 2, 3, 0, time.UTC),
			Workflow:  core.GrantPrincipal{Kind: core.GrantPrincipalWorkflow, Source: core.WorkflowSourceAccount, WorkflowID: "wf-1", Digest: "wfc1:abc"},
		},
	}
}

func grantRequestEnv(t *testing.T, lister *MockOrgLister, rows ...core.PendingGrantRequest) (*Service, *pendingRequests) {
	t.Helper()
	repo := newInflightRepo(0)
	store := &pendingRequests{rows: rows}
	deps := Deps{Repo: repo, Registrations: repo.regs, OrgKeys: &MockOrgKeys{
		HasRejectedOrgKeysFunc: func(context.Context) (bool, error) { return false, nil },
	}, GrantRequests: store}
	if lister != nil {
		deps.MyOrgs = lister
	}
	return NewTestInbox(t, withDeps(deps)), store
}

func listGrantRequests(t *testing.T, svc *Service, ctx context.Context, jwt string) ([]*reliantv1.InboxItem, *reliantv1.ListInboxResponse) {
	t.Helper()
	req := connect.NewRequest(&reliantv1.ListInboxRequest{})
	if jwt != "" {
		req.Header().Set("Authorization", "Bearer "+jwt)
	}
	resp, err := svc.ListInbox(ctx, req)
	require.NoError(t, err)
	var got []*reliantv1.InboxItem
	for _, it := range resp.Msg.Items {
		if it.Kind == reliantv1.InboxItemKind_INBOX_ITEM_KIND_CONNECTION_GRANT_REQUEST {
			got = append(got, it)
		}
	}
	return got, resp.Msg
}

// A pending access request reaches the owners and admins of the connection's
// org, found from control-plane's live roles; a plain member of it, and an
// admin of another org, hear nothing. One item per request, keyed by the
// request id, informational, and placed in its org.
func TestListInbox_ConnectionGrantRequestsReachTheOrgsAdminsOnly(t *testing.T) {
	lister := &MockOrgLister{ListMyOrganizationsFunc: func(_ context.Context, jwt string) ([]controlplane.MyOrganization, error) {
		require.Equal(t, "session-jwt", jwt, "asked as the caller")
		return []controlplane.MyOrganization{{ID: "acme", Role: "admin"}, {ID: "beta", Role: "member"}}, nil
	}}
	svc, store := grantRequestEnv(t, lister,
		pending("r-acme-1", "acme", "Attio"), pending("r-acme-2", "acme", "Other"),
		pending("r-beta", "beta", "Beta key"), pending("r-else", "elsewhere", "Else key"))
	got, resp := listGrantRequests(t, svc, sessionCtx(), "session-jwt")
	require.Len(t, got, 2)
	assert.ElementsMatch(t, []string{inboxConnectionGrantPrefix + "r-acme-1", inboxConnectionGrantPrefix + "r-acme-2"},
		[]string{got[0].ItemId, got[1].ItemId})
	assert.Equal(t, [][]string{{"acme"}}, store.asked, "only the orgs the caller administers are asked about")

	var it *reliantv1.InboxItem
	for _, g := range got {
		if g.ItemId == inboxConnectionGrantPrefix+"r-acme-1" {
			it = g
		}
	}
	require.NotNil(t, it)
	p := it.GetConnectionGrantRequest()
	assert.Equal(t, "Attio", p.GetConnectionName())
	assert.Equal(t, "acme", p.GetOrgId())
	assert.Equal(t, "wfc1:abc", p.GetWorkflow().GetDefinitionDigest())
	assert.Equal(t, "member-1", p.GetRequestedBy())
	assert.False(t, inboxItemBlocks(it), "informational: no run waits on it")
	assert.Zero(t, resp.BlockingCount)
	assert.Equal(t, reliantv1.InboxCategory_INBOX_CATEGORY_ALERT, inboxCategory(it))
	var reads inboxReads
	org, placed := reads.itemOrg(it)
	assert.Equal(t, placedInOrg, placed)
	require.NotNil(t, org)
	assert.Equal(t, "acme", *org)
	assert.True(t, isInboxItemID(it.ItemId), "it can be dismissed like any item")
}

// Fail closed: with control-plane down nothing of an org's is shown (and no
// local guess stands in); with no session to ask as, or no control plane,
// nothing of an org's either. A person's OWN personal connection's requests
// are theirs regardless.
func TestListInbox_ConnectionGrantRequestsFailClosed(t *testing.T) {
	rows := []core.PendingGrantRequest{pending("r-acme", "acme", "Attio"), pending("r-mine", "", "mine-of-user-1")}
	down := &MockOrgLister{ListMyOrganizationsFunc: func(context.Context, string) ([]controlplane.MyOrganization, error) {
		return nil, errors.New("control plane unavailable")
	}}
	svc, _ := grantRequestEnv(t, down, rows...)
	got, _ := listGrantRequests(t, svc, sessionCtx(), "session-jwt")
	require.Len(t, got, 1, "an outage shows no organization's request")
	assert.Equal(t, inboxConnectionGrantPrefix+"r-mine", got[0].ItemId)

	svc, _ = grantRequestEnv(t, adminOfAcme(), rows...)
	got, _ = listGrantRequests(t, svc, sessionCtx(), "")
	require.Len(t, got, 1, "no session to ask as")
	assert.Equal(t, inboxConnectionGrantPrefix+"r-mine", got[0].ItemId)

	svc, _ = grantRequestEnv(t, nil, rows...)
	got, _ = listGrantRequests(t, svc, sessionCtx(), "session-jwt")
	require.Len(t, got, 1, "self-hosted: no control plane")
}

// Administering is a person's act: a credential software holds (the CLI
// login, an API token, an OAuth client, an unclassified one) sees nothing,
// even right after the same user's session warmed the cache of the orgs they
// administer, and the store is not asked on its behalf.
func TestListInbox_ConnectionGrantRequestsArePersonOnly(t *testing.T) {
	lister := adminOfAcme()
	svc, store := grantRequestEnv(t, lister, pending("r-acme", "acme", "Attio"), pending("r-mine", "", "mine-of-user-1"))
	got, _ := listGrantRequests(t, svc, sessionCtx(), "session-jwt")
	require.Len(t, got, 2, "the admin's session: warms the cache")
	asked := len(store.asked)

	for _, c := range []auth.Credential{auth.CredentialAccessToken, auth.CredentialOAuthClient, auth.CredentialUnknown} {
		got, _ = listGrantRequests(t, svc, auth.WithCredential(userCtx(), c), "rlat_agent-token")
		assert.Empty(t, got, "%s: the same user, but software may hold it", c)
	}
	assert.Equal(t, asked, len(store.asked), "nothing is read for software")
	assert.Equal(t, 1, lister.CallCount("ListMyOrganizations"), "asked once, for the session only")
}

// roleMembership answers the deployment's own roles: user-1 administers acme.
type roleMembership struct{}

func (roleMembership) IsMember(_ context.Context, userID, orgID string) (bool, bool, error) {
	return userID == "user-1" && orgID == "acme", true, nil
}

func (roleMembership) RoleFresh(_ context.Context, userID, orgID string) (string, bool, error) {
	if userID == "user-1" && orgID == "acme" {
		return "admin", true, nil
	}
	return "member", true, nil
}

// With no control plane to list the caller's orgs, each org that has a
// pending request is checked on its own against the deployment's membership:
// the admin of acme sees acme's request and not another org's.
func TestListInbox_ConnectionGrantRequestsWithNoControlPlaneUseTheMembership(t *testing.T) {
	svc, store := grantRequestEnv(t, nil, pending("r-acme", "acme", "Attio"), pending("r-other", "other", "Other"))
	ctx := authz.WithMembership(sessionCtx(), roleMembership{})
	got, _ := listGrantRequests(t, svc, ctx, "")
	require.Len(t, got, 1)
	assert.Equal(t, inboxConnectionGrantPrefix+"r-acme", got[0].ItemId)
	assert.Equal(t, [][]string{{"acme"}}, store.asked)
}

// With no control plane every org that has a pending request is a candidate,
// and the candidates are paged: an org past the first page is not dropped.
func TestListInbox_ConnectionGrantRequestsWithNoControlPlanePageTheCandidates(t *testing.T) {
	var rows []core.PendingGrantRequest
	for i := 0; i < connectionGrantCandidatePage+5; i++ {
		rows = append(rows, pending(fmt.Sprintf("r-%03d", i), fmt.Sprintf("org-%03d", i), "Attio"))
	}
	rows = append(rows, pending("r-acme", "zzz-acme", "Attio"))
	svc, _ := grantRequestEnv(t, nil, rows...)
	m := adminOf("zzz-acme")
	got, _ := listGrantRequests(t, svc, authz.WithMembership(sessionCtx(), m), "")
	require.Len(t, got, 1, "the admin's org sorts after the first page")
	assert.Equal(t, inboxConnectionGrantPrefix+"r-acme", got[0].ItemId)
}

// adminOf is a membership in which user-1 administers org.
type adminOf string

func (a adminOf) IsMember(_ context.Context, userID, orgID string) (bool, bool, error) {
	return userID == "user-1" && orgID == string(a), true, nil
}

func (a adminOf) RoleFresh(_ context.Context, userID, orgID string) (string, bool, error) {
	if userID == "user-1" && orgID == string(a) {
		return "admin", true, nil
	}
	return "member", true, nil
}
