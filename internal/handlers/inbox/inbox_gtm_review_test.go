// Copyright (c) 2026 Reliant Labs
package inbox

import (
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/orgs"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

var gtmArrived = time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC)

type gtmEnv struct {
	svc     *Service
	role    string
	known   bool
	roleErr error
	err     error
	// own and unowned are how many wait on the caller, and on nobody.
	own, unowned int
	asked        []string // the orgs the search was told of
}

func newGtmEnv(t *testing.T, waiting ...string) *gtmEnv {
	t.Helper()
	e := &gtmEnv{role: orgs.RoleMember, known: true}
	repo := newInflightRepo(0)
	deps := mockDeps(repo)
	deps.Registrations = repo.regs
	deps.MyOrgs = &MockOrgLister{ListMyOrganizationsFunc: func(context.Context, string) ([]controlplane.MyOrganization, error) {
		return []controlplane.MyOrganization{{ID: "beta"}}, nil
	}}
	deps.Orgs = &MockOrgResolver{
		RoleFunc:       func(context.Context, string, string) (string, bool, error) { return e.role, e.known, e.roleErr },
		DefaultOrgFunc: func(context.Context, string) (string, error) { return "acme", nil },
		ListScopeFunc: func(_ context.Context, _, requested string, _ orgs.Backfill) (*core.OrgScope, error) {
			if requested == "" {
				return nil, nil
			}
			return &core.OrgScope{OrgID: requested}, nil
		},
	}
	deps.GtmOrgs = &MockGtmOrgs{ListGtmReviewOrgIDsFunc: func(_ context.Context, _ string, orgIDs []string) ([]string, error) {
		e.asked = orgIDs
		return waiting, nil
	}}
	deps.GtmReviews = &MockGtmReviews{GetReviewQueueFunc: func(_ context.Context, a gtm.Actor, unowned bool) (gtm.ReviewQueue, error) {
		assert.Equal(t, "user-1", a.UserID)
		q := gtm.ReviewQueue{Count: e.own, Newest: gtmArrived}
		if unowned {
			q.Count += e.unowned
		}
		return q, e.err
	}}
	e.svc = NewTestInbox(t, withDeps(deps))
	return e
}

func (e *gtmEnv) list(t *testing.T, ctx context.Context, msg *reliantv1.ListInboxRequest, jwt string) ([]*reliantv1.InboxItem, *reliantv1.ListInboxResponse) {
	t.Helper()
	req := connect.NewRequest(msg)
	if jwt != "" {
		req.Header().Set("Authorization", "Bearer "+jwt)
	}
	resp, err := e.svc.ListInbox(ctx, req)
	require.NoError(t, err)
	var got []*reliantv1.InboxItem
	for _, it := range resp.Msg.Items {
		if it.Kind == reliantv1.InboxItemKind_INBOX_ITEM_KIND_GTM_REVIEW {
			got = append(got, it)
		}
	}
	return got, resp.Msg
}

// One item an org, however many wait, read with no session.
func TestListInbox_GtmReviewWithNoSession(t *testing.T) {
	e := newGtmEnv(t, "acme")
	e.own = 43
	got, resp := e.list(t, userCtx(), &reliantv1.ListInboxRequest{}, "")
	require.Len(t, got, 1)
	it := got[0]
	assert.Equal(t, "gtm_review:acme@20261225T080000.000000", it.ItemId)
	assert.True(t, isInboxItemID(it.ItemId), "dismissable")
	assert.Equal(t, reliantv1.InboxCategory_INBOX_CATEGORY_NEEDS_YOU, it.Category)
	assert.Equal(t, gtmArrived.Format(time.RFC3339Nano), it.WaitingSince)
	assert.Equal(t, int32(43), it.GetGtmReview().Count)
	assert.Equal(t, "acme", it.GetGtmReview().OrgId)
	assert.Zero(t, resp.BlockingCount, "not urgent")
	assert.Equal(t, []string{"acme"}, e.asked, "the default org")

	id := it.ItemId
	e.own = 42
	got, _ = e.list(t, userCtx(), &reliantv1.ListInboxRequest{}, "")
	require.Len(t, got, 1)
	assert.Equal(t, id, got[0].ItemId, "fewer waiting is the same item")

	open, err := e.svc.OpenItems(t.Context(), "user-1")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{id: "acme"}, openItemIDs(open), "told outside the app too, as acme's")
	assert.False(t, open[0].Blocks)

	_, _ = e.list(t, sessionCtx(), &reliantv1.ListInboxRequest{}, "session-jwt")
	assert.Equal(t, []string{"acme", "beta"}, e.asked, "a session names the caller's other orgs")
}

type gtmReviewMembers struct{}

func (gtmReviewMembers) Member(context.Context, string, string) (string, bool, error) {
	return "member", true, nil
}

func TestListInbox_GtmReviewSelfTakeoverStaysDismissed(t *testing.T) {
	e := newGtmEnv(t, "acme") // a plain member, not an owner/admin
	now := gtmArrived
	reviews := gtm.New(gtm.Deps{
		Store: gtm.NewStore(storetest.New(t).ORM),
		Gate: &featuregate.MockGate{AllowedFunc: func(context.Context, featuregate.Feature, string, string) (bool, error) {
			return true, nil
		}},
		Members: gtmReviewMembers{},
		Clock:   &gtm.MockClock{NowFunc: func() time.Time { return now }},
	})
	e.svc.deps.GtmReviews = reviews
	bob := gtm.Actor{UserID: "user-1", OrgID: "acme", Kind: gtm.ActorPerson}
	alice := gtm.Actor{UserID: "alice", OrgID: "acme", Kind: gtm.ActorPerson}
	create := func(reviewer string) gtm.Item {
		t.Helper()
		it, err := reviews.CreateItem(t.Context(), alice, gtm.CreateItemInput{
			Format: gtm.FormatShortPost, Title: "Review", BodyMD: "Ready",
			Status: gtm.ItemReview, ReviewerUserID: &reviewer,
		})
		require.NoError(t, err)
		return it
	}
	create(bob.UserID)
	got, _ := e.list(t, userCtx(), &reliantv1.ListInboxRequest{}, "")
	require.Len(t, got, 1)
	id := got[0].ItemId
	dismissed := map[string]bool{}
	items := e.svc.deps.Items.(*MockItems)
	items.DismissInboxItemsFunc = func(_ context.Context, _ string, ids []string, _ time.Time) error {
		for _, id := range ids {
			dismissed[id] = true
		}
		return nil
	}
	items.ListDismissedInboxItemIDsFunc = func(context.Context, string, []string) (map[string]bool, error) {
		return dismissed, nil
	}
	_, err := e.svc.DismissInboxItem(userCtx(), connect.NewRequest(&reliantv1.DismissInboxItemRequest{ItemIds: []string{id}}))
	require.NoError(t, err)
	now = now.Add(time.Hour)
	it := create(alice.UserID)
	now = now.Add(time.Hour)
	_, err = reviews.UpdateItem(t.Context(), bob, gtm.UpdateItemInput{
		ID: it.ID, ExpectedRevision: it.Revision, ReviewerUserID: &bob.UserID,
	})
	require.NoError(t, err)
	q, err := reviews.GetReviewQueue(t.Context(), bob, false)
	require.NoError(t, err)
	assert.Equal(t, 2, q.Count)
	assert.Equal(t, id, gtmReviewItem("acme", q).ItemId)
	got, _ = e.list(t, userCtx(), &reliantv1.ListInboxRequest{}, "")
	assert.Empty(t, got, "taking a teammate's newer work does not resurrect a dismissed Inbox row")
}

// What nobody reviews waits on the org's owners and admins only; a role that
// cannot be told is neither.
func TestListInbox_GtmReviewUnowned(t *testing.T) {
	for _, tc := range []struct {
		name    string
		role    string
		unknown bool
		err     error
		own     int
		want    int32
	}{
		{name: "owner", role: orgs.RoleOwner, own: 1, want: 3},
		{name: "admin", role: orgs.RoleAdmin, want: 2},
		{name: "member who reviews", role: orgs.RoleMember, own: 1, want: 1},
		{name: "member who does not", role: orgs.RoleMember},
		{name: "unknown role", role: orgs.RoleAdmin, unknown: true, own: 1, want: 1},
		{name: "role outage", role: orgs.RoleAdmin, err: errors.New("down"), own: 1, want: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newGtmEnv(t, "acme")
			e.role, e.known, e.roleErr, e.own, e.unowned = tc.role, !tc.unknown, tc.err, tc.own, 2
			got, _ := e.list(t, userCtx(), &reliantv1.ListInboxRequest{}, "")
			if tc.want == 0 {
				assert.Empty(t, got)
				return
			}
			require.Len(t, got, 1)
			assert.Equal(t, tc.want, got[0].GetGtmReview().Count)
		})
	}
}

func TestListInbox_GtmReviewScope(t *testing.T) {
	e := newGtmEnv(t, "acme", "beta")
	e.own = 1
	got, _ := e.list(t, userCtx(), &reliantv1.ListInboxRequest{}, "")
	assert.Len(t, got, 2)

	org, project := "beta", "p1"
	got, resp := e.list(t, userCtx(), &reliantv1.ListInboxRequest{OrgId: &org, ProjectId: &project}, "")
	require.Len(t, got, 1, "in its org, whatever the project")
	assert.Equal(t, "beta", got[0].GetGtmReview().OrgId)
	assert.Zero(t, resp.OtherProjectsCount)

	got, _ = e.list(t, authz.WithCredentialOrg(userCtx(), "acme"), &reliantv1.ListInboxRequest{}, "")
	require.Len(t, got, 1, "a credential bound to an org reads that org's")
	assert.Equal(t, "acme", got[0].GetGtmReview().OrgId)

	e.err = gtm.ErrNotFound
	got, _ = e.list(t, userCtx(), &reliantv1.ListInboxRequest{}, "")
	assert.Empty(t, got, "no GTM there, or no longer a member")
}
