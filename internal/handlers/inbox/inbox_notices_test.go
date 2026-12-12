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
	"github.com/reliant-labs/reliant/internal/db/core"
)

var noticeSentAt = time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC)

func storedNotice(id string, org *string, chatLive bool) *core.InboxNotice {
	return &core.InboxNotice{
		ID: id, UserID: "user-1", SenderUserID: "user-1", OrgID: org,
		ChatID: "chat-" + id, RunID: "run-" + id, ProjectID: "p1", ProjectName: "GTM",
		WorkflowName: "gtm-founder-reminders", ChatTitle: "Founder digest",
		Title: "This week in GTM", BodyMD: "**3** items wait on you", Link: "/gtm/calendar",
		CreatedAt: noticeSentAt, ExpiresAt: noticeSentAt.Add(30 * 24 * time.Hour), ChatLive: chatLive,
	}
}

// noticeEnv is an inbox whose caller has the notices list returns, and has
// dismissed the item ids in dismissed.
func noticeEnv(t *testing.T, list func() ([]*core.InboxNotice, error), dismissed ...string) *Service {
	t.Helper()
	repo := newInflightRepo(0)
	repo.notices.ListTriggersForUserFunc = func(context.Context, core.TriggerFilters) ([]*core.Trigger, error) { return nil, nil }
	repo.items.ListDismissedInboxItemIDsFunc = func(_ context.Context, _ string, ids []string) (map[string]bool, error) {
		out := map[string]bool{}
		for _, id := range dismissed {
			out[id] = true
		}
		return out, nil
	}
	deps := repo.deps()
	deps.InboxNotices = &MockInboxNotices{ListInboxNoticesFunc: func(_ context.Context, userID string, now time.Time, limit int) ([]*core.InboxNotice, error) {
		require.Equal(t, "user-1", userID, "the caller's own notices")
		require.Equal(t, maxInboxNotices, limit)
		require.False(t, now.IsZero())
		return list()
	}}
	return NewTestInbox(t, WithInboxDeps(deps))
}

func listNotices(t *testing.T, svc *Service, ctx context.Context, req *reliantv1.ListInboxRequest) ([]*reliantv1.InboxItem, *reliantv1.ListInboxResponse) {
	t.Helper()
	resp, err := svc.ListInbox(ctx, connect.NewRequest(req))
	require.NoError(t, err)
	var got []*reliantv1.InboxItem
	for _, it := range resp.Msg.Items {
		if it.Kind == reliantv1.InboxItemKind_INBOX_ITEM_KIND_NOTICE {
			got = append(got, it)
		}
	}
	return got, resp.Msg
}

// A notice a workflow sent is listed as an informational NOTICE item about
// the run that sent it, read-only, until the person dismisses it.
func TestListInbox_ListsNotices(t *testing.T) {
	svc := noticeEnv(t, func() ([]*core.InboxNotice, error) {
		return []*core.InboxNotice{storedNotice("n1", nil, true)}, nil
	})
	got, resp := listNotices(t, svc, userCtx(), &reliantv1.ListInboxRequest{})
	require.Len(t, got, 1)
	it := got[0]
	assert.Equal(t, "notice:n1", it.ItemId)
	assert.Equal(t, reliantv1.InboxCategory_INBOX_CATEGORY_AUTOMATION, it.Category)
	assert.False(t, it.Habitual)
	assert.Equal(t, "chat-n1", it.ChatId, "it opens the run that sent it")
	assert.Equal(t, "run-n1", it.RunId)
	assert.Equal(t, "p1", it.ProjectId)
	assert.Equal(t, "GTM", it.ProjectName)
	assert.Equal(t, "gtm-founder-reminders", it.WorkflowName)
	assert.Equal(t, noticeSentAt.Format(time.RFC3339Nano), it.WaitingSince)
	n := it.GetNotice()
	assert.Equal(t, "n1", n.GetNoticeId())
	assert.Equal(t, "This week in GTM", n.GetTitle())
	assert.Equal(t, "**3** items wait on you", n.GetBodyMd())
	assert.Equal(t, "/gtm/calendar", n.GetLink())
	assert.Empty(t, n.GetOrgId())
	assert.Zero(t, resp.BlockingCount, "nothing waits on a notice")
	assert.True(t, resp.HasInformational)

	// Dismissed: gone.
	svc = noticeEnv(t, func() ([]*core.InboxNotice, error) {
		return []*core.InboxNotice{storedNotice("n1", nil, true)}, nil
	}, "notice:n1")
	got, _ = listNotices(t, svc, userCtx(), &reliantv1.ListInboxRequest{})
	assert.Empty(t, got)
	assert.True(t, isInboxItemID("notice:n1"), "DismissInboxItem accepts a notice's id")
}

// A notice outlives the run that sent it; once the run's chat is gone the
// item names no run, so it never links to one that cannot be opened.
func TestListInbox_NoticeOfAGoneRunNamesNoRun(t *testing.T) {
	svc := noticeEnv(t, func() ([]*core.InboxNotice, error) {
		return []*core.InboxNotice{storedNotice("n1", nil, false)}, nil
	})
	got, _ := listNotices(t, svc, userCtx(), &reliantv1.ListInboxRequest{})
	require.Len(t, got, 1)
	assert.Empty(t, got[0].ChatId)
	assert.Empty(t, got[0].RunId)
	assert.Equal(t, "This week in GTM", got[0].GetNotice().GetTitle())
}

// A notice belongs to the org of the run that sent it: it is listed in that
// org's scope, and not to someone who has left that org.
func TestListInbox_NoticesFollowTheirOrg(t *testing.T) {
	org := func(s string) *string { return &s }
	list := func() ([]*core.InboxNotice, error) {
		return []*core.InboxNotice{storedNotice("n-acme", org("acme"), true), storedNotice("n-home", org("home"), true)}, nil
	}
	ids := func(items []*reliantv1.InboxItem) []string {
		out := []string{}
		for _, it := range items {
			out = append(out, it.ItemId)
		}
		return out
	}

	both := authz.WithMembership(userCtx(), memberOf{"home": true, "acme": true})
	got, _ := listNotices(t, noticeEnv(t, list), both, &reliantv1.ListInboxRequest{})
	assert.ElementsMatch(t, []string{"notice:n-acme", "notice:n-home"}, ids(got))

	left := authz.WithMembership(userCtx(), memberOf{"home": true})
	got, _ = listNotices(t, noticeEnv(t, list), left, &reliantv1.ListInboxRequest{})
	assert.Equal(t, []string{"notice:n-home"}, ids(got), "a member who left acme no longer sees its notices")

	var reads inboxReads
	it := noticeItem(storedNotice("n-acme", org("acme"), true))
	placedOrg, placed := reads.itemOrg(it)
	assert.Equal(t, placedInOrg, placed)
	require.NotNil(t, placedOrg)
	assert.Equal(t, "acme", *placedOrg, "placed by the org stored with it, not by a chat read")

	placedOrg, placed = reads.itemOrg(noticeItem(storedNotice("n-none", nil, true)))
	assert.Equal(t, placedInOrg, placed)
	assert.Nil(t, placedOrg, "a run of no org: the default org lists it")
}

// Notices are advisory: a failed read leaves them out and lists the rest.
func TestListInbox_NoticeReadFailureListsTheRest(t *testing.T) {
	svc := noticeEnv(t, func() ([]*core.InboxNotice, error) { return nil, errors.New("database unavailable") })
	got, _ := listNotices(t, svc, userCtx(), &reliantv1.ListInboxRequest{})
	assert.Empty(t, got)
}
