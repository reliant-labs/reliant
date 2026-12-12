// Copyright (c) 2025 Reliant Labs
package inbox

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// pendingSecrets lists the cards of the orgs it is asked about.
type pendingSecrets struct {
	cards []*core.Approval
	asked [][]string
}

func (p *pendingSecrets) Pending(_ context.Context, orgIDs []string) ([]*core.Approval, error) {
	p.asked = append(p.asked, orgIDs)
	in := map[string]bool{}
	for _, o := range orgIDs {
		in[o] = true
	}
	var out []*core.Approval
	for _, a := range p.cards {
		if c := a.SecretRequestCard(); c != nil && in[c.OrgID] {
			out = append(out, a)
		}
	}
	return out, nil
}

func secretCard(t *testing.T, id, org string) *core.Approval {
	t.Helper()
	raw, err := json.Marshal(core.SecretRequestCard{
		Kind: core.ApprovalKindSecretRequest, RequestID: id, OrgID: org, EnvironmentID: "env-1", Environment: "reliant/prod",
		SecretName: "ATTIO_SECRET", RequestKind: "grant", Hosts: []string{"api.attio.com"}, WorkflowName: "crm-sync",
		Workflow:    core.GrantPrincipal{Kind: core.GrantPrincipalWorkflow, Source: core.WorkflowSourceAccount, WorkflowID: "wf-1", Digest: "wfc1:abc"},
		RequestedBy: "member-1", RequestedAt: time.Date(2026, 12, 10, 1, 2, 3, 0, time.UTC),
	})
	require.NoError(t, err)
	m := string(raw)
	return &core.Approval{ID: "appr-" + id, ChatID: "chat-of-member", EntityID: core.SecretRequestCardEntityPrefix + id,
		Status: int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING), Metadata: &m, CreatedAt: time.Date(2026, 12, 10, 1, 2, 3, 0, time.UTC)}
}

func secretRequestEnv(t *testing.T, lister *MockOrgLister, cards ...*core.Approval) (*Service, *pendingSecrets) {
	t.Helper()
	repo := newInflightRepo(0)
	store := &pendingSecrets{cards: cards}
	deps := repo.deps()
	deps.OrgKeys = &MockOrgKeys{HasRejectedOrgKeysFunc: func(context.Context) (bool, error) { return false, nil }}
	deps.SecretRequests = store
	if lister != nil {
		deps.MyOrgs = lister
	}
	return NewTestInbox(t, withDeps(deps)), store
}

func listSecretRequests(t *testing.T, svc *Service, ctx context.Context, jwt string) []*reliantv1.InboxItem {
	t.Helper()
	req := connect.NewRequest(&reliantv1.ListInboxRequest{})
	if jwt != "" {
		req.Header().Set("Authorization", "Bearer "+jwt)
	}
	resp, err := svc.ListInbox(ctx, req)
	require.NoError(t, err)
	var got []*reliantv1.InboxItem
	for _, it := range resp.Msg.Items {
		if it.Kind == reliantv1.InboxItemKind_INBOX_ITEM_KIND_SECRET_REQUEST {
			got = append(got, it)
		}
	}
	return got
}

// A pending secret request reaches the owners and admins of its org, as
// control-plane names them for the caller's session, whoever's chat filed it;
// a member of another org hears nothing. The item carries the card and the
// approval Approve or Deny records the decision on.
func TestListInbox_SecretRequestsReachTheOrgsAdmins(t *testing.T) {
	svc, store := secretRequestEnv(t, adminOfAcme(), secretCard(t, "cr-acme", "acme"), secretCard(t, "cr-beta", "beta"))
	got := listSecretRequests(t, svc, sessionCtx(), "session-jwt")
	require.Len(t, got, 1)
	it := got[0]
	assert.Equal(t, inboxSecretRequestPrefix+"cr-acme", it.ItemId)
	assert.Equal(t, "chat-of-member", it.ChatId)
	p := it.GetSecretRequest()
	assert.Equal(t, "appr-cr-acme", p.GetApprovalId())
	assert.Equal(t, []string{"api.attio.com"}, p.GetCard().GetHosts())
	assert.Equal(t, "env-1", p.GetCard().GetEnvironmentId())
	assert.Equal(t, "wfc1:abc", p.GetCard().GetWorkflow().GetDefinitionDigest())
	assert.Equal(t, reliantv1.InboxCategory_INBOX_CATEGORY_NEEDS_YOU, inboxCategory(it))
	assert.Equal(t, [][]string{{"acme"}}, store.asked)

	var reads inboxReads
	org, placed := reads.itemOrg(it)
	assert.Equal(t, placedInOrg, placed)
	require.NotNil(t, org)
	assert.Equal(t, "acme", *org)
}

// Software never sees an org's secret requests, even right after the same
// user's session warmed the admin-org cache; the store is not asked for it.
func TestListInbox_SecretRequestsArePersonOnly(t *testing.T) {
	svc, store := secretRequestEnv(t, adminOfAcme(), secretCard(t, "cr-acme", "acme"))
	require.Len(t, listSecretRequests(t, svc, sessionCtx(), "session-jwt"), 1)
	asked := len(store.asked)
	for _, c := range []auth.Credential{auth.CredentialAccessToken, auth.CredentialOAuthClient, auth.CredentialUnknown} {
		assert.Empty(t, listSecretRequests(t, svc, auth.WithCredential(userCtx(), c), "rlat_agent-token"), "%s", c)
	}
	assert.Equal(t, asked, len(store.asked))
}

// With no session token to ask control-plane with (a cookie sign-in), the
// Inbox's own org is judged with the deployment's membership: an admin of it
// sees its requests, a member does not.
func TestSecretRequestItems_TheScopedOrgIsJudgedByTheMembership(t *testing.T) {
	svc, store := secretRequestEnv(t, nil, secretCard(t, "cr-acme", "acme"), secretCard(t, "cr-other", "other"))
	ctx := authz.WithMembership(sessionCtx(), adminOf("acme"))

	got := svc.secretRequestItems(ctx, "user-1", &core.OrgScope{OrgID: "acme"})
	require.Len(t, got, 1)
	assert.Equal(t, inboxSecretRequestPrefix+"cr-acme", got[0].ItemId)

	assert.Empty(t, svc.secretRequestItems(ctx, "user-1", &core.OrgScope{OrgID: "other"}), "a member of other")
	assert.Empty(t, svc.secretRequestItems(ctx, "user-1", nil), "no org to judge")
	assert.Equal(t, [][]string{{"acme"}}, store.asked)
}
