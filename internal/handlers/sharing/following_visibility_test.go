package sharing

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/viewertest"
)

// execFixture runs one statement against the fixture's database.
func execFixture(t *testing.T, f *viewertest.Fixture, q string, args ...any) {
	t.Helper()
	_, err := f.Repo.ORM().Bun().NewRaw(q, args...).Exec(context.Background())
	require.NoError(t, err, q)
}

// storedAccess is the chat's stored visibility, "private" for NULL.
func storedAccess(t *testing.T, f *viewertest.Fixture, chatID string) string {
	t.Helper()
	var v []string
	require.NoError(t, f.Repo.ORM().Bun().NewRaw(`SELECT COALESCE(visibility, 'private') FROM chats WHERE id = ?`, chatID).
		Scan(context.Background(), &v))
	require.Len(t, v, 1)
	return v[0]
}

// SetChatVisibility on a chat that follows its project changes what is
// stored, whether or not the project is shared now: PRIVATE stops it
// following, so sharing the project later shows nothing, and ORG shares the
// chat itself, so unsharing the project later hides nothing its owner shared.
func TestSetChatVisibilityOnAFollowingChat(t *testing.T) {
	for _, shared := range []bool{true, false} {
		project := "a private project"
		if shared {
			project = "a shared project"
		}
		for name, tc := range map[string]struct {
			admin       bool
			to          pb.ResourceVisibility
			want        string
			refused     bool
			notReadable bool
		}{
			"the owner makes it private":   {to: private, want: "private"},
			"the owner shares it":          {to: org, want: "org"},
			"an admin makes it private":    {admin: true, to: private, want: "private"},
			"an admin may never share it":  {admin: true, to: org, want: "project", refused: true},
		} {
			t.Run(name+", "+project, func(t *testing.T) {
				svc, f := sharingFixture(t)
				chat := f.PrivateChatID
				execFixture(t, f, `UPDATE chats SET visibility = 'project' WHERE id = ?`, chat)
				if !shared {
					execFixture(t, f, `UPDATE projects SET visibility = NULL, shared_at = NULL WHERE id = ?`, f.ProjectID)
				}
				ctx := f.Owner
				if tc.admin {
					ctx = f.Admin
				}
				got, err := setChat(svc, ctx, chat, tc.to)
				// An admin reads a following chat only while its project is
				// shared; otherwise it does not exist for them.
				if tc.admin && !shared {
					require.Error(t, err)
					assert.Equal(t, "project", storedAccess(t, f, chat))
					return
				}
				if tc.refused {
					require.Error(t, err)
					assert.Equal(t, tc.want, storedAccess(t, f, chat))
					return
				}
				require.NoError(t, err)
				assert.True(t, got.Changed)
				assert.Equal(t, tc.want, storedAccess(t, f, chat))
			})
		}
	}
}
