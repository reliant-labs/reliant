package inbox

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/notify"
)

// membershipAway cannot answer.
type membershipAway struct{}

func (membershipAway) IsMember(context.Context, string, string) (bool, bool, error) {
	return false, false, errors.New("control plane away")
}

func openItemIDs(items []notify.OpenItem) map[string]string {
	out := map[string]string{}
	for _, o := range items {
		out[o.Item.GetItemId()] = o.OrgID
	}
	return out
}

// OpenItems, read with no credential, is the Inbox of every org the person is
// still in, without what they dismissed.
func TestOpenItems(t *testing.T) {
	org := func(s string) *string { return &s }
	orgs := map[string]*string{"c-acme": org("acme"), "c-home": org("home"), "c-none": nil, "c-gone": org("home")}
	repo := newInflightRepo(0)
	repo.notices.ListTriggersForUserFunc = func(context.Context, core.TriggerFilters) ([]*core.Trigger, error) { return nil, nil }
	repo.chats.GetChatFunc = func(_ context.Context, id string) (*db.Chat, error) {
		return &db.Chat{ID: id, UserID: "user-1", OrgID: orgs[id]}, nil
	}
	repo.items.ListInboxPendingFunc = func(_ context.Context, userID string) ([]*core.InboxPending, error) {
		require.Equal(t, "user-1", userID)
		at := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)
		var out []*core.InboxPending
		for _, chat := range []string{"c-acme", "c-home", "c-none", "c-gone"} {
			out = append(out, &core.InboxPending{Kind: core.InboxPendingApproval, ItemKey: chat, ChatID: chat, ProjectID: "p", WaitingSince: at})
		}
		return out, nil
	}
	repo.items.ListDismissedInboxItemIDsFunc = func(context.Context, string, []string) (map[string]bool, error) {
		return map[string]bool{inboxApprovalPrefix + "c-gone": true}, nil
	}
	svc := NewTestInbox(t, WithInboxDeps(repo.deps()))

	items, err := svc.OpenItems(authz.WithMembership(t.Context(), memberOf{"home": true, "acme": true}), "user-1")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{
		inboxApprovalPrefix + "c-acme": "acme", inboxApprovalPrefix + "c-home": "home", inboxApprovalPrefix + "c-none": "",
	}, openItemIDs(items))
	for _, o := range items {
		assert.True(t, o.Blocks)
		assert.Equal(t, reliantv1.InboxCategory_INBOX_CATEGORY_NEEDS_YOU, o.Item.GetCategory())
	}

	left, err := svc.OpenItems(authz.WithMembership(t.Context(), memberOf{"home": true}), "user-1")
	require.NoError(t, err)
	assert.NotContains(t, openItemIDs(left), inboxApprovalPrefix+"c-acme", "someone who left acme")

	away, err := svc.OpenItems(authz.WithMembership(t.Context(), membershipAway{}), "user-1")
	require.NoError(t, err)
	assert.NotContains(t, openItemIDs(away), inboxApprovalPrefix+"c-acme", "membership that cannot be checked is not assumed")

	_, err = svc.OpenItems(t.Context(), "")
	require.Error(t, err)
	repo.items.ListInboxPendingFunc = func(context.Context, string) ([]*core.InboxPending, error) { return nil, errors.New("database away") }
	_, err = svc.OpenItems(t.Context(), "user-1")
	require.Error(t, err, "a failed read is never an empty inbox")
}
