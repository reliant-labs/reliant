package store_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/projectpurge"
	"github.com/reliant-labs/reliant/internal/store"
)

// owns links app to project, as the deploy that made the project would.
func (w *linkWorld) owns(app, project string) {
	w.t.Helper()
	w.exec(`INSERT INTO project_hosted_apps (org_id, app_name, hosted_app_id, project_id, linked_by, created_project)
VALUES ($1, $2, $3, $4, 'created', true)`, linkOrg, app, "id-"+app, project)
}

// scheduleBy deletes project as by does.
func (w *linkWorld) scheduleBy(project, by string) {
	w.t.Helper()
	w.exec(`UPDATE projects SET delete_after = now() + interval '7 days', deleted_by = NULLIF($2, '') WHERE id = $1`, project, by)
}

func (w *linkWorld) restore(project string) {
	w.t.Helper()
	w.exec(`UPDATE projects SET delete_after = NULL, deleted_by = NULL WHERE id = $1`, project)
}

func (w *linkWorld) deletionRow(project, app, want, state, outcome string) {
	w.t.Helper()
	w.exec(`INSERT INTO project_app_deletions (project_id, app, org_id, request_key, actor_user_id, want, state, outcome)
VALUES ($1, $2, $3, 'k', $4, $5, $6, $7)`, project, app, linkOrg, linkOwner, want, state, outcome)
}

func (w *linkWorld) rehome(project string) {
	w.t.Helper()
	require.NoError(w.t, store.RehomeKeptApps(context.Background(), w.env.ORM, project))
}

func (w *linkWorld) bringBack(project string) store.KeptAppsReturned {
	w.t.Helper()
	out, err := store.ReturnKeptApps(context.Background(), w.env.ORM, project)
	require.NoError(w.t, err)
	return out
}

// movedOut deletes project, which owns app, and answers the app's home.
func (w *linkWorld) movedOut(project, app string) string {
	w.t.Helper()
	w.project(project, linkOwner, linkOrg)
	w.owns(app, project)
	w.scheduleBy(project, linkOwner)
	w.rehome(project)
	home := w.link(app).ProjectID
	require.NotEqual(w.t, project, home)
	return home
}

// Only an app known to stay moves: one that is going, is gone, or whose fate
// is not known keeps its link, and a system's deletion moves nothing.
func TestRehomeKeptApps_MovesOnlyTheAppsThatStay(t *testing.T) {
	w := newLinkWorld(t)
	cases := []struct {
		name, by, want, state, outcome string
		moves                          bool
	}{
		{"control-plane keeps it: needs an admin", linkOwner, "deleted", "refused", "needs_admin", true},
		{"control-plane keeps it: needs a step up", linkOwner, "deleted", "refused", "needs_step_up", true},
		{"control-plane keeps it: not enabled", linkOwner, "deleted", "refused", "not_enabled", true},
		{"no deletion was asked for", linkOwner, "", "", "", true},
		{"only a restore's row, done", linkOwner, "restored", "done", "cancelled", true},
		{"only a restore's row, pending", linkOwner, "restored", "pending", "", true},
		{"a restore too late: the purge had started", linkOwner, "restored", "refused", "purge_started", false},
		{"scheduled", linkOwner, "deleted", "done", "scheduled", false},
		{"already scheduled", linkOwner, "deleted", "done", "already_scheduled", false},
		{"purging", linkOwner, "purge_now", "done", "purging", false},
		{"not hosted", linkOwner, "deleted", "done", "not_hosted", false},
		{"the purge had started", linkOwner, "deleted", "refused", "purge_started", false},
		{"not answered", linkOwner, "deleted", "pending", "", false},
		{"failed", linkOwner, "deleted", "refused", "failed", false},
		{"a system's deletion", "system:agent-sandbox-ttl", "", "", "", false},
		{"nobody recorded", "", "", "", "", false},
	}
	var moving []string
	for i, c := range cases {
		project, app := fmt.Sprintf("p-%02d", i), fmt.Sprintf("app-%02d", i)
		w.project(project, linkOwner, linkOrg)
		w.owns(app, project)
		w.scheduleBy(project, c.by)
		if c.want != "" {
			w.deletionRow(project, app, c.want, c.state, c.outcome)
		}
		if c.moves {
			moving = append(moving, project)
		}
	}

	listed, err := store.ProjectsWithKeptAppsToMove(context.Background(), w.env.ORM, 100)
	require.NoError(t, err)
	assert.ElementsMatch(t, moving, listed, "the worker's list")

	for i, c := range cases {
		project, app := fmt.Sprintf("p-%02d", i), fmt.Sprintf("app-%02d", i)
		w.rehome(project)
		l := w.link(app)
		require.NotNil(t, l, c.name)
		assert.Equal(t, c.moves, l.ProjectID != project, c.name)
	}
	listed, err = store.ProjectsWithKeptAppsToMove(context.Background(), w.env.ORM, 100)
	require.NoError(t, err)
	assert.Empty(t, listed)
}

// DeleteProjectCreatedForApp is the system deleting the app itself: nothing
// moves.
func TestRehomeKeptApps_LeavesADyingAppsProject(t *testing.T) {
	w := newLinkWorld(t)
	created := w.linkApp(shopApp(nil))
	require.Equal(t, store.AppProjectDeleted, w.deleteCreated("shop", "app-1").Outcome)
	w.rehome(created.ProjectID)
	assert.Equal(t, created.ProjectID, w.link("shop").ProjectID)
	assert.Equal(t, 1, w.count(`SELECT count(*) FROM projects WHERE org_id = $1`, linkOrg), "no home is made")
}

// The home is never a colleague's project, even a shared one, nor a project of
// the deleter's that others can read (shared with the org, or with named
// people), nor their regular chats, though all have the code.
func TestRehomeKeptApps_NeverPutsTheAppWhereMorePeopleSeeIt(t *testing.T) {
	w := newLinkWorld(t)
	others := []struct{ id, user string }{
		{"p-theirs", "u-colleague"}, {"p-theirs-shared", "u-colleague"}, {"p-mine-shared", linkOwner}, {"p-mine-named", linkOwner},
		{"p-general", linkOwner},
	}
	for _, p := range others {
		w.project(p.id, p.user, linkOrg)
		w.repo("r-"+p.id, p.id, "", "https://github.com/acme/shop")
		w.forgeApp("r-"+p.id, "", "shop")
	}
	w.exec(`UPDATE projects SET visibility = 'org', shared_at = now() WHERE id IN ('p-theirs-shared', 'p-mine-shared')`)
	w.exec(`INSERT INTO project_members (project_id, user_id, granted_by) VALUES ('p-mine-named', 'u-colleague', $1)`, linkOwner)
	w.exec(`UPDATE projects SET system_general_chat = TRUE WHERE id = 'p-general'`)
	w.project("p-doomed", linkOwner, linkOrg)
	w.repo("r-doomed", "p-doomed", "", "https://github.com/acme/shop")
	w.forgeApp("r-doomed", "apps/web", "shop")
	w.owns("shop", "p-doomed")
	w.scheduleBy("p-doomed", linkOwner)

	w.rehome("p-doomed")
	l := w.link("shop")
	for _, p := range others {
		assert.NotEqual(t, p.id, l.ProjectID)
	}
	require.NotEqual(t, "p-doomed", l.ProjectID)
	assert.Equal(t, "created", l.LinkedBy)
	assert.Equal(t, 1, w.count(`SELECT count(*) FROM projects WHERE id = $1 AND user_id = $2 AND COALESCE(visibility, '') = ''`, l.ProjectID, linkOwner))
	assert.Equal(t, 1, w.count(`SELECT count(*) FROM repos r JOIN repo_forge_apps a ON a.repo_id = r.id
WHERE r.project_id = $1 AND r.remote_url = 'https://github.com/acme/shop' AND a.subpath = 'apps/web' AND a.forge_name = 'shop'`, l.ProjectID),
		"the new project says where the code is")
}

// What a person did with the app or its home since the move stands.
func TestReturnKeptApps_LeavesWhatAPersonDidSince(t *testing.T) {
	t.Run("they gave the app to another project", func(t *testing.T) {
		w := newLinkWorld(t)
		home := w.movedOut("p-doomed", "shop")
		w.project("p-chosen", linkOwner, linkOrg)
		require.NoError(t, store.SetAppProject(context.Background(), w.env.ORM,
			store.SetAppProjectInput{OrgID: linkOrg, AppName: "shop", ProjectID: "p-chosen", ExpectedProjectID: home}))
		w.restore("p-doomed")

		assert.Empty(t, w.bringBack("p-doomed").Apps)
		assert.Equal(t, "p-chosen", w.link("shop").ProjectID)
		assert.Equal(t, "person", w.link("shop").LinkedBy)
	})
	t.Run("they deleted the home", func(t *testing.T) {
		w := newLinkWorld(t)
		home := w.movedOut("p-doomed", "shop")
		w.scheduleBy(home, linkOwner)
		w.restore("p-doomed")

		assert.Empty(t, w.bringBack("p-doomed").Apps)
		assert.Equal(t, home, w.link("shop").ProjectID)
	})
	t.Run("the home got a chat, so it is kept without the app", func(t *testing.T) {
		w := newLinkWorld(t)
		home := w.movedOut("p-doomed", "shop")
		w.exec(`INSERT INTO chats (id, title, project_id, user_id, created_at, updated_at, last_active)
VALUES ('c-1', 'c-1', $1, $2, now(), now(), now())`, home, linkOwner)
		w.restore("p-doomed")

		out := w.bringBack("p-doomed")
		assert.Equal(t, []string{"shop"}, out.Apps)
		assert.Empty(t, out.RemovedProjectIDs)
		assert.Equal(t, "p-doomed", w.link("shop").ProjectID)
		assert.Equal(t, 1, w.count(`SELECT count(*) FROM projects WHERE id = $1 AND delete_after IS NULL`, home))
	})
	t.Run("nothing: the empty home is removed, once", func(t *testing.T) {
		w := newLinkWorld(t)
		home := w.movedOut("p-doomed", "shop")
		// Still deleted: nothing comes back.
		assert.Empty(t, w.bringBack("p-doomed").Apps)
		w.restore("p-doomed")

		out := w.bringBack("p-doomed")
		assert.Equal(t, []string{"shop"}, out.Apps)
		assert.Equal(t, []string{home}, out.RemovedProjectIDs)
		assert.Equal(t, "system:project-restore", w.deletedBy(home))
		id := "id-shop"
		assert.Equal(t, linkRow{ProjectID: "p-doomed", LinkedBy: "created", Created: true, HostedAppID: &id}, *w.link("shop"))
		assert.Equal(t, store.KeptAppsReturned{}, w.bringBack("p-doomed"))
		// Removing the home is the system's deletion: nothing moves out of it.
		w.rehome(home)
		assert.Equal(t, "p-doomed", w.link("shop").ProjectID)
	})
}

// The rows that say which apps of a deleted project are going outlive the
// pruning while the project can still be restored or purged.
func TestPruneSettledAppDeletions_KeepsTheRowsOfADeletedProject(t *testing.T) {
	w := newLinkWorld(t)
	w.project("p-doomed", linkOwner, linkOrg)
	w.scheduleBy("p-doomed", linkOwner)
	w.deletionRow("p-doomed", "shop", "deleted", "done", "scheduled")
	prune := func() int64 {
		n, err := store.PruneSettledAppDeletions(context.Background(), w.env.ORM, time.Now().Add(time.Hour), 10)
		require.NoError(t, err)
		return n
	}
	assert.Zero(t, prune())
	w.restore("p-doomed")
	assert.Equal(t, int64(1), prune())
}

// A restore against the move, and a delete against a deploy's link request:
// neither deadlocks, and the app ends in one place.
func TestKeptApps_RacesARestoreAndALink(t *testing.T) {
	testkit.Slow(t, "races the move against a restore and a link repeatedly")
	ctx := context.Background()
	org := linkOrg
	decided := core.ProjectDecision{OwnerUserID: linkOwner, OrgID: &org}

	t.Run("restore", func(t *testing.T) {
		w := newLinkWorld(t)
		purges := projectpurge.New(projectpurge.Deps{DB: w.env.ORM})
		for i := range 20 {
			project, app := fmt.Sprintf("p-%02d", i), fmt.Sprintf("app-%02d", i)
			w.project(project, linkOwner, linkOrg)
			w.owns(app, project)
			w.scheduleBy(project, linkOwner)

			moved, restored := make(chan error, 1), make(chan error, 1)
			go func() { moved <- store.RehomeKeptApps(ctx, w.env.ORM, project) }()
			go func() {
				_, err := purges.RestoreProject(ctx, project, decided)
				if err == nil {
					_, err = store.ReturnKeptApps(ctx, w.env.ORM, project)
				}
				restored <- err
			}()
			require.NoError(t, testkit.Receive(t, "the move", moved))
			require.NoError(t, testkit.Receive(t, "the restore", restored))
			require.Equal(t, project, w.link(app).ProjectID)
		}
		assert.Zero(t, w.count(`SELECT count(*) FROM project_hosted_apps l JOIN projects p ON p.id = l.project_id
WHERE p.delete_after IS NOT NULL`))
	})

	t.Run("link", func(t *testing.T) {
		w := newLinkWorld(t)
		purges := projectpurge.New(projectpurge.Deps{DB: w.env.ORM})
		for i := range 20 {
			project, app := fmt.Sprintf("p-%02d", i), fmt.Sprintf("app-%02d", i)
			w.project(project, linkOwner, linkOrg)
			w.owns(app, project)

			deleted, linked := make(chan error, 1), make(chan error, 1)
			go func() {
				_, err := purges.ScheduleProjectDeletion(ctx, project, linkOwner, time.Now().Add(core.ProjectDeleteWindow), decided)
				if err == nil {
					err = store.RehomeKeptApps(ctx, w.env.ORM, project)
				}
				deleted <- err
			}()
			go func() {
				_, err := store.LinkAppToProject(ctx, w.env.ORM, store.LinkAppToProjectInput{
					OrgID: linkOrg, AppID: "id-" + app, AppName: app, OwnerUserID: linkOwner,
				})
				linked <- err
			}()
			require.NoError(t, testkit.Receive(t, "the delete", deleted))
			require.NoError(t, testkit.Receive(t, "the link", linked))
			assert.Equal(t, 1, w.count(`SELECT count(*) FROM project_hosted_apps WHERE app_name = $1`, app))
			assert.NotEqual(t, project, w.link(app).ProjectID)
		}
	})
}
