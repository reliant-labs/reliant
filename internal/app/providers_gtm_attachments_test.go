// Copyright (c) 2026 Reliant Labs

package app

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/integrations/chatattach"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/rowreads"
)

// orgOfOne is an authz.Membership in which everyone belongs to "org-1".
type orgOfOne struct{}

func (orgOfOne) IsMember(_ context.Context, _, orgID string) (bool, bool, error) {
	return orgID == "org-1", true, nil
}

// An agent copies onto a GTM item only attachments of the end user its run
// acts for.
func TestGtmAttachesTheRunsEndUsersFiles(t *testing.T) {
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := authz.WithMembership(context.Background(), orgOfOne{})
	now := time.Now().UTC()

	endUsers := map[string]*string{"": nil}
	for _, name := range []string{"a", "b"} {
		id := uuid.NewString()
		_, err := repo.ORM().Bun().NewRaw(`INSERT INTO engine_end_users (id, org_id, external_id) VALUES (?, 'org-1', ?)`, id, id).Exec(ctx)
		require.NoError(t, err)
		endUsers[name] = &id
	}
	chat := func(endUser string) string {
		id := uuid.NewString()
		require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{ID: id, UserID: "test-user", ProjectID: "test-project", CreatedAt: now, UpdatedAt: now, LastActive: now}))
		_, err := repo.ORM().Bun().NewRaw(`UPDATE chats SET org_id = ?, end_user_id = ? WHERE id = ?`, ptr.Of("org-1"), endUsers[endUser], id).Exec(ctx)
		require.NoError(t, err)
		return id
	}
	gtm := gtmAttachments{db: repo.ORM()}

	for _, tc := range []struct {
		name       string
		chat, file string
		ok         bool
	}{
		{"its own end user's", "a", "a", true},
		{"no end user on either side", "", "", true},
		{"another end user's", "a", "b", false},
		{"an end user's, in a chat without one", "", "a", false},
		{"no end user's, in an end user's chat", "a", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id, err := chatattach.ForChat(rowreads.WithRepo(repo), chat(tc.file)).
				Save(ctx, httpaction.AttachmentFile{Filename: "shot.png", Content: []byte("png")})
			require.NoError(t, err)

			_, body, err := gtm.Open(ctx, gtmsvc.Actor{Kind: gtmsvc.ActorAgent, UserID: "test-user", OrgID: "org-1", ChatID: chat(tc.chat)}, id)

			if tc.ok {
				require.NoError(t, err)
				got, err := io.ReadAll(body)
				require.NoError(t, err)
				require.Equal(t, "png", string(got))
				return
			}
			require.ErrorIs(t, err, gtmsvc.ErrNotFound, "as for a missing file")
		})
	}
}
