// Copyright (c) 2026 Reliant Labs
package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

func TestDueInboxNudgesUnsupportedRetriesBacklog(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	today := now.Truncate(24 * time.Hour)
	org := "org-a"
	_, _, err := store.InsertInboxNotice(ctx, env.ORM, &core.InboxNotice{
		ID: "pending", UserID: "ada", SenderUserID: "ada", OrgID: &org,
		Title: "Digest", CreatedAt: now.Add(-2 * time.Hour), ExpiresAt: now.Add(7 * 24 * time.Hour),
	})
	require.NoError(t, err)
	require.NoError(t, store.RecordInboxNudge(ctx, env.ORM, "ada", org, today, 1, "unsupported", now))
	due, err := store.DueInboxNudges(ctx, env.ORM, now, today, time.Hour, 100)
	require.NoError(t, err)
	assert.Empty(t, due, "unsupported still suppresses further attempts today")

	tomorrow := now.Add(24 * time.Hour)
	day := today.Add(24 * time.Hour)
	due, err = store.DueInboxNudges(ctx, env.ORM, tomorrow, day, time.Hour, 100)
	require.NoError(t, err)
	assert.Equal(t, []store.InboxNudgeDue{{UserID: "ada", OrgID: org, Unread: 1}}, due,
		"the original backlog is due after the server upgrade without any new notice")
	require.NoError(t, store.RecordInboxNudge(ctx, env.ORM, "ada", org, day, 1, "sent", tomorrow))
	due, err = store.DueInboxNudges(ctx, env.ORM, tomorrow.Add(24*time.Hour), day.Add(24*time.Hour), time.Hour, 100)
	require.NoError(t, err)
	assert.Empty(t, due, "a supported delivery consumes the backlog")
}

// While the control plane has the email switched off, an ask it suppressed
// counts like a sent one: it is not repeated, and switching the email on later
// sends nothing for the notices it covered, only for one that arrives after.
func TestDueInboxNudgesSuppressedLeavesNoBacklog(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	today := now.Truncate(24 * time.Hour)
	org := "org-a"
	put := func(id string, at time.Time) {
		t.Helper()
		_, _, err := store.InsertInboxNotice(ctx, env.ORM, &core.InboxNotice{
			ID: id, UserID: "ada", SenderUserID: "ada", OrgID: &org,
			Title: "Digest", CreatedAt: at, ExpiresAt: at.Add(30 * 24 * time.Hour),
		})
		require.NoError(t, err)
	}
	put("before", now.Add(-2*time.Hour))
	require.NoError(t, store.RecordInboxNudge(ctx, env.ORM, "ada", org, today, 1, "suppressed", now))
	for days := range 4 {
		later := time.Duration(days) * 24 * time.Hour
		due, err := store.DueInboxNudges(ctx, env.ORM, now.Add(later), today.Add(later), time.Hour, 100)
		require.NoError(t, err)
		assert.Empty(t, due, "asked again %d days after the suppressed ask", days)
	}

	put("after", now.Add(time.Hour))
	due, err := store.DueInboxNudges(ctx, env.ORM, now.Add(24*time.Hour), today.Add(24*time.Hour), time.Hour, 100)
	require.NoError(t, err)
	assert.Equal(t, []store.InboxNudgeDue{{UserID: "ada", OrgID: org, Unread: 2}}, due, "a new notice is due, and the count is every unread one")
}

// Who is due a nudge: a member and org with a notice unread for over the
// grace, never asked today, and with a notice newer than the last ask.
func TestDueInboxNudges(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	today := now.Truncate(24 * time.Hour)
	orgA, orgB := "org-a", "org-b"
	put := func(id, user string, org *string, at time.Time) {
		t.Helper()
		n := &core.InboxNotice{ID: id, UserID: user, SenderUserID: user, OrgID: org, Title: "Digest " + id, CreatedAt: at, ExpiresAt: at.Add(30 * 24 * time.Hour)}
		_, _, err := store.InsertInboxNotice(ctx, env.ORM, n)
		require.NoError(t, err)
	}
	put("a1", "ada", &orgA, now.Add(-3*time.Hour))
	put("a2", "ada", &orgA, now.Add(-2*time.Hour))
	put("a3", "ada", &orgB, now.Add(-10*time.Minute)) // too new: within the grace
	put("b1", "bob", &orgA, now.Add(-2*time.Hour))
	put("n1", "nia", nil, now.Add(-2*time.Hour)) // no org: never nudged about
	put("c1", "cy", &orgA, now.Add(-2*time.Hour))
	_, err := env.ORM.Bun().NewRaw(`INSERT INTO inbox_dismissals (user_id, item_id) VALUES ('bob', 'notice:b1')`).Exec(ctx)
	require.NoError(t, err)

	due, err := store.DueInboxNudges(ctx, env.ORM, now, today, time.Hour, 100)
	require.NoError(t, err)
	assert.Equal(t, []store.InboxNudgeDue{{UserID: "ada", OrgID: orgA, Unread: 2}, {UserID: "cy", OrgID: orgA, Unread: 1}}, due,
		"bob dismissed his, nia's has no org, ada's org B notice is within the grace")

	// Asked today: not again today, whatever arrives.
	require.NoError(t, store.RecordInboxNudge(ctx, env.ORM, "ada", orgA, today, 2, "sent", now))
	require.NoError(t, store.RecordInboxNudge(ctx, env.ORM, "ada", orgA, today, 9, "deduplicated", now), "a second record for the day keeps the first")
	put("a4", "ada", &orgA, now.Add(-90*time.Minute))
	due, err = store.DueInboxNudges(ctx, env.ORM, now, today, time.Hour, 100)
	require.NoError(t, err)
	assert.Equal(t, []store.InboxNudgeDue{{UserID: "cy", OrgID: orgA, Unread: 1}}, due)

	// Tomorrow: ada only for a notice that arrived after the ask; cy, asked
	// yesterday with nothing new, not at all.
	require.NoError(t, store.RecordInboxNudge(ctx, env.ORM, "cy", orgA, today, 1, "sent", now))
	later := now.Add(26 * time.Hour)
	tomorrow := later.Truncate(24 * time.Hour)
	due, err = store.DueInboxNudges(ctx, env.ORM, later, tomorrow, time.Hour, 100)
	require.NoError(t, err)
	assert.Equal(t, []store.InboxNudgeDue{{UserID: "ada", OrgID: orgB, Unread: 1}}, due,
		"nothing arrived after either org A ask; ada's org B notice is past the grace now and was never asked about")
	put("a5", "ada", &orgA, now.Add(time.Hour))
	due, err = store.DueInboxNudges(ctx, env.ORM, later, tomorrow, time.Hour, 100)
	require.NoError(t, err)
	assert.Equal(t, []store.InboxNudgeDue{{UserID: "ada", OrgID: orgA, Unread: 4}, {UserID: "ada", OrgID: orgB, Unread: 1}}, due, "the count is every unread notice")
}
