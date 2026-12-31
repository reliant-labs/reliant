package streaming

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/accountpurge/purgetest"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/viewertest"
)

// Deleting a chat, a project or an account empties the title and activity its
// org feed rows carried and keeps the rows: a client that was away catches up
// from its cursor with no gap, and reads an emptied SHARED or CHANGED row like
// any other. Rows of what still exists keep what they carried.
func TestStreamOrgUpdates_CatchesUpAcrossADeletion(t *testing.T) {
	const otherProject, otherChat = "other-project", "other-chat"
	for _, tc := range []struct {
		name string
		// deleted are the resource ids whose rows are emptied.
		deleted func(f *viewertest.Fixture) []string
		delete  func(ctx context.Context, t *testing.T, f *viewertest.Fixture)
	}{
		{
			name:    "a chat",
			deleted: func(f *viewertest.Fixture) []string { return []string{f.ChatID} },
			delete: func(ctx context.Context, t *testing.T, f *viewertest.Fixture) {
				require.NoError(t, rowreads.Of(f.Repo).DeleteChat(ctx, f.ChatID))
			},
		},
		{
			name:    "a project",
			deleted: func(f *viewertest.Fixture) []string { return []string{f.ChatID, f.ProjectID} },
			delete: func(ctx context.Context, t *testing.T, f *viewertest.Fixture) {
				require.NoError(t, rowreads.Of(f.Repo).DeleteProject(ctx, f.ProjectID, f.OwnerID))
			},
		},
		{
			name: "an account",
			// earlier-chat stands for a chat the owner deleted before.
			deleted: func(f *viewertest.Fixture) []string { return []string{f.ChatID, f.ProjectID, "earlier-chat"} },
			delete: func(ctx context.Context, t *testing.T, f *viewertest.Fixture) {
				_, err := purgetest.New(t, f.Repo).Purge(ctx, f.OwnerID)
				require.NoError(t, err)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, client := newOrgFeedService(t)
			ctx := context.Background()
			exec := func(q string, args ...any) {
				t.Helper()
				_, err := f.Repo.ORM().Bun().NewRaw(q, args...).Exec(ctx)
				require.NoError(t, err, q)
			}
			now := time.Now().UTC()
			// Another member's shared project and chat, which stay.
			exec(`INSERT INTO projects (id, user_id, org_id, name, path, created_at, updated_at, last_active)
				VALUES (?, ?, ?, 'Other', '/srv/other', ?, ?, ?)`, otherProject, f.AdminID, viewertest.OrgID, now, now, now)
			exec(`INSERT INTO chats (id, title, project_id, user_id, org_id, created_at, updated_at, last_active)
				VALUES (?, 'Other chat', ?, ?, ?, ?, ?, ?)`, otherChat, otherProject, f.AdminID, viewertest.OrgID, now, now, now)
			exec(`UPDATE projects SET visibility = 'org', shared_at = now() WHERE id = ?`, otherProject)
			exec(`UPDATE chats SET visibility = 'org', shared_at = now() WHERE id = ?`, otherChat)
			exec(`UPDATE chats SET title = 'Renamed' WHERE id = ?`, f.ChatID)
			exec(`UPDATE projects SET name = 'Renamed project' WHERE id = ?`, f.ProjectID)
			chatID, projectID := f.ChatID, f.ProjectID
			require.NoError(t, chatupdates.Over(f.Repo).CreateUserUpdate(ctx, &db.UserUpdate{
				UserID: f.OwnerID, ChatID: &chatID, ProjectID: &projectID,
				UpdateType: reliantv1.UserUpdateType_USER_UPDATE_TYPE_CHAT_ACTIVITY_CHANGED,
				EntityType: reliantv1.EntityType_ENTITY_TYPE_CHAT, EntityID: chatID,
				Data: json.RawMessage(`{"chat_id":"` + chatID + `","activity":2,"working_threads":1}`),
			}))
			exec(`SELECT org_feed_append(?, 1, 'chat', 'earlier-chat', ?, NULL, 'Earlier', NULL)`, viewertest.OrgID, f.OwnerID)
			before, last, _ := openOrgFeed(t, client, f.ViewerID, &reliantv1.StreamOrgUpdatesRequest{SinceSeq: 1})
			require.Len(t, before, int(last)-1, "one row per sequence before the deletion")

			tc.delete(ctx, t, f)

			after, latest, _ := openOrgFeed(t, client, f.ViewerID, &reliantv1.StreamOrgUpdatesRequest{SinceSeq: 1})
			require.Greater(t, latest, last, "the deletion is on the feed")
			require.Len(t, after, int(latest)-1, "one row per sequence: no gap")
			deleted := map[string]bool{}
			for _, id := range tc.deleted(f) {
				deleted[id] = true
			}
			for i, u := range after {
				assert.EqualValues(t, i+2, u.GetSequenceNumber())
				if deleted[u.GetResourceId()] {
					assert.Nil(t, u.Title, "row %d of %s keeps its title", u.GetSequenceNumber(), u.GetResourceId())
					assert.Nil(t, u.Activity, "row %d of %s keeps its activity", u.GetSequenceNumber(), u.GetResourceId())
				}
				if i < len(before) {
					assert.Equal(t, before[i].GetType(), u.GetType())
					assert.Equal(t, before[i].GetResourceId(), u.GetResourceId())
					if !deleted[u.GetResourceId()] {
						assert.Equal(t, before[i].Title, u.Title, "row %d of %s", u.GetSequenceNumber(), u.GetResourceId())
						assert.Equal(t, before[i].Activity, u.Activity, "row %d of %s", u.GetSequenceNumber(), u.GetResourceId())
					}
				}
			}
			for _, id := range tc.deleted(f) {
				var kept int
				require.NoError(t, f.Repo.ORM().Bun().NewRaw(
					`SELECT count(*) FROM org_updates WHERE resource_id = ? AND (title IS NOT NULL OR data <> '{}')`, id).Scan(ctx, &kept))
				assert.Zero(t, kept, "rows of %s that keep a title or data", id)
			}
		})
	}
}
