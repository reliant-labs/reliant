package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

const sandboxActor = "system:agent-sandbox-ttl"

func (w *linkWorld) deleteCreated(app, hostedAppID string) store.DeleteProjectCreatedForAppResult {
	w.t.Helper()
	res, err := store.DeleteProjectCreatedForApp(context.Background(), w.env.ORM, store.DeleteProjectCreatedForAppInput{
		OrgID: linkOrg, AppName: app, HostedAppID: hostedAppID, By: sandboxActor, DeleteAfter: linkEpoch,
	})
	require.NoError(w.t, err)
	return res
}

func (w *linkWorld) deletedBy(projectID string) string {
	w.t.Helper()
	var by *string
	require.NoError(w.t, w.env.SQL.QueryRowContext(context.Background(),
		`SELECT deleted_by FROM projects WHERE id = $1`, projectID).Scan(&by))
	if by == nil {
		return ""
	}
	return *by
}

func TestDeleteProjectCreatedForApp_DeletesTheProjectMadeForTheApp(t *testing.T) {
	w := newLinkWorld(t)
	created := w.linkApp(shopApp(nil))
	require.Equal(t, store.AppLinkCreated, created.Outcome)

	res := w.deleteCreated("shop", "app-1")
	assert.Equal(t, store.DeleteProjectCreatedForAppResult{Outcome: store.AppProjectDeleted, ProjectID: created.ProjectID}, res)
	assert.Equal(t, sandboxActor, w.deletedBy(created.ProjectID), "the deletion names the system actor")
	assert.Equal(t, 1, w.count(`SELECT count(*) FROM projects WHERE id = $1 AND delete_after = $2`, created.ProjectID, linkEpoch),
		"due at once: the purge worker takes it on its next pass")
	assert.Equal(t, 0, w.count(`SELECT count(*) FROM project_app_deletions WHERE project_id = $1`, created.ProjectID),
		"no app cascade: the caller is deleting the app itself, and the cascade needs a person")

	// Idempotent: a repeat finds it in its delete window.
	again := w.deleteCreated("shop", "app-1")
	assert.Equal(t, store.DeleteProjectCreatedForAppResult{Outcome: store.AppProjectAlreadyDeleted, ProjectID: created.ProjectID}, again)

	// A deploy racing it after the delete is held, not re-linked.
	assert.Equal(t, store.AppLinkHeldByDeletedProject, w.linkApp(shopApp(nil)).Outcome)

	// Once purged, the link went with the project.
	w.exec(`DELETE FROM projects WHERE id = $1`, created.ProjectID)
	assert.Equal(t, store.DeleteProjectCreatedForAppResult{Outcome: store.AppProjectNoLink}, w.deleteCreated("shop", ""))
}

// A trigger turned on for the person by default does not keep the project, and
// is paused with it; once they changed it, it is theirs and keeps it.
func TestDeleteProjectCreatedForApp_PausesTheProjectsTriggers(t *testing.T) {
	w := newLinkWorld(t)
	created := w.linkApp(shopApp(nil))
	w.exec(`INSERT INTO triggers (id, user_id, project_id, name, kind, workflow) VALUES ('t-1', $1, $2, 't-1', 'schedule', 'agent')`,
		linkOwner, created.ProjectID)
	w.exec(`INSERT INTO inbox_notices (id, user_id, sender_user_id, project_id, title, link, dedupe_key, expires_at)
		VALUES ('n-1', $1, $1, $2, 'It is on', $3 || 't-1', $4 || 'builtin://x#daily', now() + interval '30 days')`,
		linkOwner, created.ProjectID, core.AutomationPathPrefix, core.DefaultTriggerOnPrefix)
	w.exec(`UPDATE triggers SET updated_at = created_at + interval '1 second' WHERE id = 't-1'`)
	assert.Equal(t, store.DeleteProjectCreatedForAppResult{Outcome: store.AppProjectKept, ProjectID: created.ProjectID,
		Reason: store.AppProjectKeptHasContent, KeptBy: "triggers"}, w.deleteCreated("shop", ""))

	w.exec(`UPDATE triggers SET updated_at = created_at WHERE id = 't-1'`)
	res := w.deleteCreated("shop", "")
	assert.Equal(t, store.AppProjectDeleted, res.Outcome)
	assert.Equal(t, []string{"t-1"}, res.PausedTriggerIDs)
	assert.Equal(t, 1, w.count(`SELECT count(*) FROM triggers WHERE id = 't-1' AND NOT enabled AND paused_reason = 'project_deleted'`))
}

func TestDeleteProjectCreatedForApp_NoLink(t *testing.T) {
	w := newLinkWorld(t)
	assert.Equal(t, store.DeleteProjectCreatedForAppResult{Outcome: store.AppProjectNoLink}, w.deleteCreated("shop", ""))

	created := w.linkApp(shopApp(nil))
	assert.Equal(t, store.DeleteProjectCreatedForAppResult{Outcome: store.AppProjectNoLink}, w.deleteCreated("shop", "app-other"),
		"a link of another app by the same name is not this app's")
	assert.Empty(t, w.deletedBy(created.ProjectID))

	// Another org's app of the same name never reaches this org's link.
	res, err := store.DeleteProjectCreatedForApp(context.Background(), w.env.ORM, store.DeleteProjectCreatedForAppInput{
		OrgID: "org-b", AppName: "shop", By: sandboxActor, DeleteAfter: linkEpoch,
	})
	require.NoError(t, err)
	assert.Equal(t, store.DeleteProjectCreatedForAppResult{Outcome: store.AppProjectNoLink}, res)
	assert.Empty(t, w.deletedBy(created.ProjectID))

	// A link whose project moved out of the org is not valid.
	w.exec(`UPDATE projects SET org_id = 'org-b' WHERE id = $1`, created.ProjectID)
	assert.Equal(t, store.DeleteProjectCreatedForAppResult{Outcome: store.AppProjectNoLink}, w.deleteCreated("shop", ""))
	assert.Empty(t, w.deletedBy(created.ProjectID))
}

func TestDeleteProjectCreatedForApp_NullAppIDMatches(t *testing.T) {
	w := newLinkWorld(t)
	w.project("p-made", linkOwner, linkOrg)
	w.exec(`INSERT INTO project_hosted_apps (org_id, app_name, project_id, linked_by, created_project) VALUES ($1, 'shop', 'p-made', 'created', true)`, linkOrg)
	assert.Equal(t, store.DeleteProjectCreatedForAppResult{Outcome: store.AppProjectDeleted, ProjectID: "p-made"}, w.deleteCreated("shop", "app-1"),
		"a link with no app id (the v1 route's) is any app's of the name")
}

func TestDeleteProjectCreatedForApp_KeepsWhatAPersonMadeOrUses(t *testing.T) {
	w := newLinkWorld(t)
	// A person's project the app was attached to by name.
	w.project("p-person", linkOwner, linkOrg)
	w.repo("r-person", "p-person", "", "")
	w.forgeApp("r-person", "", "shop")
	attached := w.linkApp(shopApp(nil))
	require.Equal(t, store.AppLinkAttached, attached.Outcome)
	assert.Equal(t, store.DeleteProjectCreatedForAppResult{Outcome: store.AppProjectKept, ProjectID: "p-person", Reason: store.AppProjectKeptNotCreatedForApp},
		w.deleteCreated("shop", "app-1"))

	// A deploy-made project with no repo of its own that a person gave one.
	withRepo := w.linkApp(shopApp(func(in *store.LinkAppToProjectInput) {
		in.AppName, in.AppID = "cart", "app-cart"
	}))
	require.Equal(t, store.AppLinkCreated, withRepo.Outcome)
	w.repo("r-cart", withRepo.ProjectID, "", "https://github.com/acme/cart")
	assert.Equal(t, store.DeleteProjectCreatedForAppResult{Outcome: store.AppProjectKept, ProjectID: withRepo.ProjectID, Reason: store.AppProjectKeptHasRepository},
		w.deleteCreated("cart", "app-cart"), "a lone repo that does not record the app is a person's")

	// A deploy-made project that another app's link also names.
	w.project("p-two", linkOwner, linkOrg)
	w.exec(`INSERT INTO project_hosted_apps (org_id, app_name, project_id, linked_by, created_project) VALUES
		($1, 'blog', 'p-two', 'created', true), ($1, 'blog-api', 'p-two', 'name', false)`, linkOrg)
	assert.Equal(t, store.DeleteProjectCreatedForAppResult{Outcome: store.AppProjectKept, ProjectID: "p-two", Reason: store.AppProjectKeptHoldsOtherApps},
		w.deleteCreated("blog", ""))

	for _, id := range []string{"p-person", withRepo.ProjectID, "p-two"} {
		assert.Empty(t, w.deletedBy(id), "%s is never deleted", id)
	}
	assert.Equal(t, 0, w.count(`SELECT count(*) FROM projects WHERE delete_after IS NOT NULL`))

	// Another app's link that is not valid (its project moved org: this is
	// a link in another org) holds nothing.
	w.project("p-solo", linkOwner, linkOrg)
	w.exec(`INSERT INTO project_hosted_apps (org_id, app_name, project_id, linked_by, created_project) VALUES
		($1, 'solo', 'p-solo', 'created', true), ('org-b', 'solo-old', 'p-solo', 'created', true)`, linkOrg)
	assert.Equal(t, store.AppProjectDeleted, w.deleteCreated("solo", "").Outcome)
}

// A deploy from a git checkout makes a project with one root repo of its
// remote recording the app, and no checkout: no person has touched it yet.
func TestDeleteProjectCreatedForApp_GitCheckoutDeploysProject(t *testing.T) {
	gitDeploy := func(w *linkWorld) string {
		w.t.Helper()
		created := w.linkApp(shopApp(withRemote))
		require.Equal(w.t, store.AppLinkCreated, created.Outcome)
		require.Equal(w.t, 1, w.count(`SELECT count(*) FROM repos WHERE project_id = $1`, created.ProjectID))
		return created.ProjectID
	}

	t.Run("untouched is deleted", func(t *testing.T) {
		w := newLinkWorld(t)
		id := gitDeploy(w)
		assert.Equal(t, store.DeleteProjectCreatedForAppResult{Outcome: store.AppProjectDeleted, ProjectID: id}, w.deleteCreated("shop", "app-1"))
		assert.Equal(t, sandboxActor, w.deletedBy(id))
	})

	t.Run("a second repo a person added is kept", func(t *testing.T) {
		w := newLinkWorld(t)
		id := gitDeploy(w)
		w.repo("r-docs", id, "docs", "https://github.com/acme/docs")
		assert.Equal(t, store.DeleteProjectCreatedForAppResult{Outcome: store.AppProjectKept, ProjectID: id, Reason: store.AppProjectKeptHasRepository},
			w.deleteCreated("shop", "app-1"))
		assert.Empty(t, w.deletedBy(id))
	})

	t.Run("a repo that no longer records the app is kept", func(t *testing.T) {
		w := newLinkWorld(t)
		id := gitDeploy(w)
		w.exec(`DELETE FROM repo_forge_apps WHERE repo_id IN (SELECT id FROM repos WHERE project_id = $1)`, id)
		assert.Equal(t, store.DeleteProjectCreatedForAppResult{Outcome: store.AppProjectKept, ProjectID: id, Reason: store.AppProjectKeptHasRepository},
			w.deleteCreated("shop", "app-1"))
	})

	t.Run("a checkout on a machine is kept", func(t *testing.T) {
		w := newLinkWorld(t)
		id := gitDeploy(w)
		w.exec(`INSERT INTO daemons (id, user_id, name) VALUES ('d-1', $1, 'd-1')`, linkOwner)
		// Even a clone only queued: a person asked for it.
		w.exec(`INSERT INTO project_daemons (project_id, daemon_id, path, install_state) VALUES ($1, 'd-1', '/w/shop', 'installing')`, id)
		assert.Equal(t, store.DeleteProjectCreatedForAppResult{Outcome: store.AppProjectKept, ProjectID: id, Reason: store.AppProjectKeptCheckedOut},
			w.deleteCreated("shop", "app-1"))
		assert.Empty(t, w.deletedBy(id))
	})

	t.Run("a checkout detached from a machine is kept", func(t *testing.T) {
		w := newLinkWorld(t)
		id := gitDeploy(w)
		w.exec(`INSERT INTO daemons (id, user_id, name) VALUES ('d-1', $1, 'd-1')`, linkOwner)
		w.exec(`INSERT INTO project_daemon_detachments (project_id, daemon_id, path) VALUES ($1, 'd-1', '/w/shop')`, id)
		assert.Equal(t, store.DeleteProjectCreatedForAppResult{Outcome: store.AppProjectKept, ProjectID: id, Reason: store.AppProjectKeptCheckedOut},
			w.deleteCreated("shop", "app-1"), "its folder is still on the machine's disk")
	})
}

// A chat that belongs to the project keeps it, whichever way it belongs and
// archived or not; a chat of another project does not.
func TestDeleteProjectCreatedForApp_KeepsAProjectWithChats(t *testing.T) {
	const chat = `INSERT INTO chats (id, title, project_id, user_id, state, no_machine, created_at, updated_at, last_active)
		VALUES ('c-1', 'c', $1, $2, $3, true, now(), now(), now())`
	for _, tc := range []struct {
		name, keptBy string
		seed         func(w *linkWorld, id string)
	}{
		{"a chat", "chats", func(w *linkWorld, id string) { w.exec(chat, id, linkOwner, core.ChatStateIdle) }},
		{"an archived chat", "chats", func(w *linkWorld, id string) { w.exec(chat, id, linkOwner, core.ChatStateArchived) }},
		{"a chat with it as a further project", "chat_projects", func(w *linkWorld, id string) {
			w.exec(chat, "p-other", linkOwner, core.ChatStateIdle)
			w.exec(`INSERT INTO chat_projects (chat_id, project_id) VALUES ('c-1', $1)`, id)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newLinkWorld(t)
			w.project("p-other", linkOwner, linkOrg)
			id := w.linkApp(shopApp(nil)).ProjectID
			tc.seed(w, id)
			assert.Equal(t, store.DeleteProjectCreatedForAppResult{Outcome: store.AppProjectKept, ProjectID: id, Reason: store.AppProjectKeptHasChats, KeptBy: tc.keptBy},
				w.deleteCreated("shop", "app-1"))
			assert.Empty(t, w.deletedBy(id))
		})
	}

	t.Run("another project's chat", func(t *testing.T) {
		w := newLinkWorld(t)
		w.project("p-other", linkOwner, linkOrg)
		id := w.linkApp(shopApp(nil)).ProjectID
		w.exec(chat, "p-other", linkOwner, core.ChatStateIdle)
		assert.Equal(t, store.DeleteProjectCreatedForAppResult{Outcome: store.AppProjectDeleted, ProjectID: id}, w.deleteCreated("shop", "app-1"))
	})
}

// Each insert holds the project's FK key-share lock until commit. Deletion
// must wait, then evaluate eligibility using a snapshot taken after that commit.
func TestDeleteProjectCreatedForApp_WaitsForProjectWriters(t *testing.T) {
	for _, tc := range []struct {
		name, insert, reason, keptBy string
	}{
		{"checkout", `INSERT INTO project_daemons (project_id, daemon_id, path, install_state) VALUES ($1, 'd-writer', '/w/shop', 'installing')`, store.AppProjectKeptCheckedOut, ""},
		{"detached checkout", `INSERT INTO project_daemon_detachments (project_id, daemon_id, path) VALUES ($1, 'd-writer', '/w/shop')`, store.AppProjectKeptCheckedOut, ""},
		{"repository", `INSERT INTO repos (id, project_id, name, relative_path) VALUES ('r-writer', $1, 'docs', 'docs')`, store.AppProjectKeptHasRepository, ""},
		{"other app", `INSERT INTO project_hosted_apps (org_id, app_name, project_id, linked_by, created_project) VALUES ('org-a', 'other-app', $1, 'name', false)`, store.AppProjectKeptHoldsOtherApps, ""},
		{"chat", `INSERT INTO chats (id, title, project_id, user_id, no_machine, created_at, updated_at, last_active) VALUES ('c-writer', 'c', $1, 'u-writer', true, now(), now(), now())`, store.AppProjectKeptHasChats, "chats"},
		{"chat's further project", `INSERT INTO chat_projects (chat_id, project_id) VALUES ('c-other', $1)`, store.AppProjectKeptHasChats, "chat_projects"},
		{"memory", `INSERT INTO memory_items (id, scope, owner_user_id, project_id, kind, subject, body, author_kind, content_hash) VALUES ('m-writer', 'project', 'u-writer', $1, 'fact', 'CI', 'runs migrations', 'agent', 'h')`, store.AppProjectKeptHasContent, "memory_items"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newLinkWorld(t)
			id := w.linkApp(shopApp(withRemote)).ProjectID
			w.exec(`INSERT INTO daemons (id, user_id, name) VALUES ('d-writer', $1, 'writer')`, linkOwner)
			w.project("p-other", linkOwner, linkOrg)
			w.exec(`INSERT INTO chats (id, title, project_id, user_id, no_machine, created_at, updated_at, last_active) VALUES ('c-other', 'c', 'p-other', $1, true, now(), now(), now())`, linkOwner)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			tx, err := w.env.SQL.BeginTx(ctx, nil)
			require.NoError(t, err)
			defer tx.Rollback()
			var writerPID int
			require.NoError(t, tx.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&writerPID))
			_, err = tx.ExecContext(ctx, tc.insert, id)
			require.NoError(t, err)

			type result struct {
				out store.DeleteProjectCreatedForAppResult
				err error
			}
			done := make(chan result, 1)
			go func() {
				out, err := store.DeleteProjectCreatedForApp(ctx, w.env.ORM, store.DeleteProjectCreatedForAppInput{
					OrgID: linkOrg, AppName: "shop", By: sandboxActor, DeleteAfter: linkEpoch,
				})
				done <- result{out, err}
			}()
			testkit.Eventually(t, "deletion to wait for the uncommitted project writer", func() bool {
				var waiting bool
				require.NoError(t, w.env.SQL.QueryRowContext(ctx, `SELECT EXISTS (
					SELECT 1 FROM pg_stat_activity WHERE datname = current_database()
					AND $1 = ANY(pg_blocking_pids(pid)))`, writerPID).Scan(&waiting))
				return waiting
			})
			require.NoError(t, tx.Commit())
			select {
			case res := <-done:
				require.NoError(t, res.err)
				assert.Equal(t, store.DeleteProjectCreatedForAppResult{Outcome: store.AppProjectKept, ProjectID: id, Reason: tc.reason, KeptBy: tc.keptBy}, res.out)
			case <-ctx.Done():
				t.Fatal("deletion did not finish after the project writer committed")
			}
			assert.Empty(t, w.deletedBy(id))
		})
	}
}

// The check reads after waiting for the project's row lock, so it needs a
// fresh snapshot per statement: under a stricter level a row committed during
// the wait would be missed.
func TestDeleteProjectCreatedForApp_RunsInReadCommitted(t *testing.T) {
	w := newLinkWorld(t)
	probe := w.env.Probe(t)
	for _, tc := range []struct{ app, hostedAppID, outcome string }{
		{"kept", "app-1", store.AppProjectKept},
		{"deleted", "app-2", store.AppProjectDeleted},
	} {
		in := shopApp(nil)
		in.AppName, in.AppID = tc.app, tc.hostedAppID
		id := w.linkApp(in).ProjectID
		if tc.outcome == store.AppProjectKept {
			w.exec(`UPDATE projects SET description = 'ours' WHERE id = $1`, id)
		}
		probe.Reset()
		res, err := store.DeleteProjectCreatedForApp(context.Background(), probe.ORM, store.DeleteProjectCreatedForAppInput{
			OrgID: linkOrg, AppName: tc.app, HostedAppID: tc.hostedAppID, By: sandboxActor, DeleteAfter: linkEpoch,
		})
		require.NoError(t, err)
		assert.Equal(t, tc.outcome, res.Outcome)
		assert.Equal(t, []string{"read committed"}, probe.Isolations(), tc.app)
	}
}

func TestDeleteProjectCreatedForApp_ProjectAlreadyInItsDeleteWindow(t *testing.T) {
	w := newLinkWorld(t)
	created := w.linkApp(shopApp(nil))
	w.exec(`UPDATE projects SET delete_after = $2, deleted_by = 'u-owner' WHERE id = $1`, created.ProjectID, linkEpoch.Add(7*24*time.Hour))
	assert.Equal(t, store.DeleteProjectCreatedForAppResult{Outcome: store.AppProjectAlreadyDeleted, ProjectID: created.ProjectID}, w.deleteCreated("shop", ""))
	assert.Equal(t, "u-owner", w.deletedBy(created.ProjectID), "the person's deletion keeps its date and author")
}

func TestDeleteProjectCreatedForApp_RefusesBadInput(t *testing.T) {
	w := newLinkWorld(t)
	for _, in := range []store.DeleteProjectCreatedForAppInput{
		{AppName: "shop", By: sandboxActor},
		{OrgID: linkOrg, By: sandboxActor},
		{OrgID: linkOrg, AppName: "shop"},
	} {
		_, err := store.DeleteProjectCreatedForApp(context.Background(), w.env.ORM, in)
		assert.Error(t, err)
	}
}
