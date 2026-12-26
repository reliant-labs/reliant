package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// Counts cover the named people only, [from, to), apart by who started the
// chat.
func TestCountChatsByUserAndOrigin(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	from := time.Date(2026, 12, 19, 5, 0, 0, 0, time.UTC)
	to := from.AddDate(0, 0, 7)
	for _, c := range []struct {
		id, user string
		origin   core.ChatOrigin
		at       time.Time
	}{
		{"own-first-instant", "u1", core.ChatOriginUser, from},
		{"own", "u1", core.ChatOriginUser, from.Add(time.Hour)},
		{"scheduled", "u1", core.ChatOriginAutomation, from.Add(2 * time.Hour)},
		{"before", "u1", core.ChatOriginUser, from.Add(-time.Second)},
		{"at-the-end", "u1", core.ChatOriginUser, to},
		{"someone-else", "u2", core.ChatOriginUser, from.Add(time.Hour)},
	} {
		require.NoError(t, store.InsertChat(ctx, env.ORM, &core.Chat{
			ID: c.id, Title: c.id, ProjectID: storetest.SeedProjectID, UserID: c.user, Origin: c.origin,
			CreatedAt: c.at, UpdatedAt: c.at, LastActive: c.at,
		}))
	}
	got, err := store.CountChatsByUserAndOrigin(ctx, env.ORM, []string{"u1", "nobody"}, from, to)
	require.NoError(t, err)
	require.Equal(t, []store.ChatOriginCount{
		{UserID: "u1", Origin: int32(core.ChatOriginUser), Chats: 2},
		{UserID: "u1", Origin: int32(core.ChatOriginAutomation), Chats: 1},
	}, got)

	none, err := store.CountChatsByUserAndOrigin(ctx, env.ORM, nil, from, to)
	require.NoError(t, err)
	require.Empty(t, none)
}
