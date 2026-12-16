package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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

func TestDeleteProjectCreatedForApp_PausesTheProjectsTriggers(t *testing.T) {
	w := newLinkWorld(t)
	created := w.linkApp(shopApp(nil))
	w.exec(`INSERT INTO triggers (id, user_id, project_id, name, kind, workflow) VALUES ('t-1', $1, $2, 't-1', 'schedule', 'agent')`,
		linkOwner, created.ProjectID)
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

	// A deploy-made project that holds a repository (a remote deploy's, or
	// one a person added).
	withRepo := w.linkApp(shopApp(func(in *store.LinkAppToProjectInput) {
		withRemote(in)
		in.AppName, in.AppID = "cart", "app-cart"
	}))
	require.Equal(t, store.AppLinkCreated, withRepo.Outcome)
	assert.Equal(t, store.DeleteProjectCreatedForAppResult{Outcome: store.AppProjectKept, ProjectID: withRepo.ProjectID, Reason: store.AppProjectKeptHasRepository},
		w.deleteCreated("cart", "app-cart"))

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
