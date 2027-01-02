// Copyright (c) 2026 Reliant Labs
package store_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/testkit"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// The triggers that mark an app due for the control plane whenever who can open
// its project may have changed (app_audience_outbox). Everything here is SQL
// and the writers that exist without the outbox, so a writer that stops being
// seen fails here.

// audienceWorld is a project with one linked app ("shop"), a second project to
// move it to, and everything already sent.
func audienceWorld(t *testing.T) *linkWorld {
	t.Helper()
	w := newLinkWorld(t)
	w.project("p", linkOwner, linkOrg)
	w.project("q", linkOwner, linkOrg)
	w.exec(`INSERT INTO project_hosted_apps (org_id, app_name, hosted_app_id, project_id, linked_by) VALUES ($1, 'shop', 'app-1', 'p', 'created')`, linkOrg)
	w.exec(`INSERT INTO project_members (project_id, user_id, granted_by) VALUES ('p', 'u-seed', $1)`, linkOwner)
	w.sent()
	return w
}

// sent records every app as sent.
func (w *linkWorld) sent() {
	w.t.Helper()
	w.exec(`UPDATE app_audience_outbox SET sent_version = version`)
}

func (w *linkWorld) due(app string) bool {
	w.t.Helper()
	return w.count(`SELECT count(*) FROM app_audience_outbox WHERE org_id = $1 AND app_name = $2 AND version > sent_version`, linkOrg, app) == 1
}

func (w *linkWorld) version(app string) int {
	w.t.Helper()
	return w.count(`SELECT version FROM app_audience_outbox WHERE org_id = $1 AND app_name = $2`, linkOrg, app)
}

// Sharing and unsharing a project through the share's own writer marks its
// apps.
func TestAppAudienceIsMarkedBySharingAProject(t *testing.T) {
	t.Parallel()
	w := audienceWorld(t)
	share := core.ShareChange{Kind: core.ShareKindProject, ResourceID: "p", OrgID: linkOrg, OwnerUserID: linkOwner, ActorUserID: linkOwner, Action: core.ShareActionShare}

	changed, err := store.ApplyShareChange(context.Background(), w.env.ORM, share)
	require.NoError(t, err)
	require.True(t, changed)
	assert.True(t, w.due("shop"), "shared")

	w.sent()
	share.Action = core.ShareActionUnshare
	changed, err = store.ApplyShareChange(context.Background(), w.env.ORM, share)
	require.NoError(t, err)
	require.True(t, changed)
	assert.True(t, w.due("shop"), "unshared")
}

// Every column that says who can open an app marks it, and only those.
func TestAppAudienceIsMarkedByEveryColumnThatDecidesIt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, change string
		marks        bool
	}{
		{"projects.visibility", `UPDATE projects SET visibility = 'org', shared_at = now() WHERE id = 'p'`, true},
		{"projects.user_id", `UPDATE projects SET user_id = 'u-other' WHERE id = 'p'`, true},
		{"projects.delete_after", `UPDATE projects SET delete_after = now() + interval '7 days' WHERE id = 'p'`, true},
		{"projects.org_id", `UPDATE projects SET org_id = 'org-b' WHERE id = 'p'`, true},
		{"a project purged", `DELETE FROM projects WHERE id = 'p'`, true},
		{"project_members insert", `INSERT INTO project_members (project_id, user_id, granted_by) VALUES ('p', 'u-new', 'u-owner')`, true},
		{"project_members update", `UPDATE project_members SET user_id = 'u-renamed' WHERE project_id = 'p'`, true},
		{"project_members delete", `DELETE FROM project_members WHERE project_id = 'p'`, true},
		{"project_hosted_apps.project_id", `UPDATE project_hosted_apps SET project_id = 'q' WHERE app_name = 'shop'`, true},
		{"project_hosted_apps.hosted_app_id", `UPDATE project_hosted_apps SET hosted_app_id = 'app-2' WHERE app_name = 'shop'`, true},
		{"project_hosted_apps.linked_by", `UPDATE project_hosted_apps SET linked_by = 'person' WHERE app_name = 'shop'`, true},
		{"project_hosted_apps delete", `DELETE FROM project_hosted_apps WHERE app_name = 'shop'`, true},

		{"project_hosted_apps.updated_at, which every link request touches", `UPDATE project_hosted_apps SET updated_at = now(), hosted_app_id = 'app-1' WHERE app_name = 'shop'`, false},
		{"activity on the project", `UPDATE projects SET last_active = now(), updated_at = now(), name = 'renamed' WHERE id = 'p'`, false},
		{"a column written with the value it has", `UPDATE projects SET visibility = visibility, user_id = user_id WHERE id = 'p'`, false},
		{"another project", `UPDATE projects SET visibility = 'org', shared_at = now() WHERE id = 'q'`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := audienceWorld(t)
			before := w.version("shop")
			w.exec(tc.change)
			assert.Equal(t, tc.marks, w.due("shop"))
			if tc.marks {
				assert.Greater(t, w.version("shop"), before, "the version rises")
			}
		})
	}
}

// A new link is marked, with its app id when it has one.
func TestAppAudienceIsMarkedByANewLink(t *testing.T) {
	t.Parallel()
	w := audienceWorld(t)
	w.exec(`INSERT INTO project_hosted_apps (org_id, app_name, project_id, linked_by) VALUES ($1, 'cart', 'p', 'name')`, linkOrg)
	assert.True(t, w.due("cart"))
	assert.Equal(t, 1, w.count(`SELECT count(*) FROM app_audience_outbox WHERE app_name = 'cart' AND hosted_app_id IS NULL`))
}

// A link that loses its id keeps the row's last known one.
func TestAppAudienceKeepsTheLastKnownAppID(t *testing.T) {
	t.Parallel()
	w := audienceWorld(t)
	w.exec(`UPDATE project_hosted_apps SET project_id = 'q', hosted_app_id = NULL, linked_by = 'person' WHERE app_name = 'shop'`)
	assert.True(t, w.due("shop"))
	assert.Equal(t, 1, w.count(`SELECT count(*) FROM app_audience_outbox WHERE app_name = 'shop' AND hosted_app_id = 'app-1'`))
}

// An app that stays when its project is deleted is marked when it moves to its
// home, and again when a restore brings it back.
func TestAppAudienceIsMarkedByAKeptAppsMoveAndReturn(t *testing.T) {
	t.Parallel()
	w := audienceWorld(t)
	w.scheduleBy("p", linkOwner)
	w.sent()

	w.rehome("p")
	require.NotEqual(t, "p", w.link("shop").ProjectID, "the app moved")
	assert.True(t, w.due("shop"), "moved out of the deleted project")

	w.restore("p")
	w.sent()
	w.bringBack("p")
	require.Equal(t, "p", w.link("shop").ProjectID, "the app returned")
	assert.True(t, w.due("shop"), "brought back")
}

// A change that is rolled back marks nothing.
func TestAppAudienceIsNotMarkedByARolledBackChange(t *testing.T) {
	t.Parallel()
	w := audienceWorld(t)
	before := w.version("shop")
	tx, err := w.env.SQL.BeginTx(context.Background(), nil)
	require.NoError(t, err)
	_, err = tx.Exec(`UPDATE projects SET visibility = 'org', shared_at = now() WHERE id = 'p'`)
	require.NoError(t, err)
	_, err = tx.Exec(`DELETE FROM project_members WHERE project_id = 'p'`)
	require.NoError(t, err)
	require.NoError(t, tx.Rollback())
	assert.False(t, w.due("shop"))
	assert.Equal(t, before, w.version("shop"))
}

// The version never goes backwards: a row made again starts above every earlier
// one (the clock), and one ahead of the clock still rises (the counter).
func TestAppAudienceVersionNeverGoesBackwards(t *testing.T) {
	t.Parallel()
	w := audienceWorld(t)
	first := w.version("shop")

	w.exec(`DELETE FROM app_audience_outbox`)
	w.exec(`UPDATE projects SET visibility = 'org', shared_at = now() WHERE id = 'p'`)
	assert.Greater(t, w.version("shop"), first, "a row dropped and made again")

	ahead := int(time.Now().Add(24 * time.Hour).UnixMicro())
	w.exec(`UPDATE app_audience_outbox SET version = $1`, ahead)
	w.exec(`UPDATE projects SET visibility = NULL, shared_at = NULL WHERE id = 'p'`)
	assert.Equal(t, ahead+1, w.version("shop"), "a version ahead of the clock")
}

// Changes of several projects' apps at once mark them without deadlock.
func TestAppAudienceMarksConcurrentChangesWithoutDeadlock(t *testing.T) {
	testkit.Slow(t, "hundreds of concurrent transactions against Postgres")
	t.Parallel()
	w := audienceWorld(t)
	for _, project := range []string{"p", "q"} {
		for i := range 6 {
			app := fmt.Sprintf("%s-%d", project, i)
			w.exec(`INSERT INTO project_hosted_apps (org_id, app_name, hosted_app_id, project_id, linked_by) VALUES ($1, $2, $2, $3, 'created')`, linkOrg, app, project)
		}
	}
	const rounds = 25
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	run := func(queries ...string) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range rounds {
				for _, q := range queries {
					if _, err := w.env.SQL.ExecContext(context.Background(), q); err != nil {
						errs <- fmt.Errorf("%s: %w", q, err)
						return
					}
				}
			}
		}()
	}
	for _, project := range []string{"p", "q"} {
		run(`UPDATE projects SET visibility = 'org', shared_at = now() WHERE id = '`+project+`'`,
			`UPDATE projects SET visibility = NULL, shared_at = NULL WHERE id = '`+project+`'`)
		run(`INSERT INTO project_members (project_id, user_id, granted_by) VALUES ('`+project+`', 'u-racing', 'u-owner')`,
			`DELETE FROM project_members WHERE project_id = '`+project+`' AND user_id = 'u-racing'`)
		run(`UPDATE project_hosted_apps SET linked_by = 'person' WHERE app_name = '`+project+`-3'`,
			`UPDATE project_hosted_apps SET linked_by = 'created' WHERE app_name = '`+project+`-3'`)
	}
	run(`UPDATE app_audience_outbox SET sent_version = version WHERE app_name = 'p-1'`)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

// A person removed while an app is being linked to the project: the removal's
// mark waits for the link's, so it sees the new app. Without that wait the app
// could be sent with the removed person still on it, and never marked again.
func TestAppAudienceRemovalWaitsForALinkBeingWritten(t *testing.T) {
	t.Parallel()
	w := audienceWorld(t)
	ctx := context.Background()
	link, err := w.env.SQL.BeginTx(ctx, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = link.Rollback() })
	// The link's trigger is deferred to commit; fired at the insert here, it
	// holds the transaction at the point of committing.
	_, err = link.Exec(`SET CONSTRAINTS app_audience_link_added_or_removed IMMEDIATE`)
	require.NoError(t, err)
	_, err = link.Exec(`INSERT INTO project_hosted_apps (org_id, app_name, hosted_app_id, project_id, linked_by) VALUES ($1, 'cart', 'app-2', 'p', 'name')`, linkOrg)
	require.NoError(t, err)

	removed := make(chan error, 1)
	go func() {
		_, err := w.env.SQL.ExecContext(ctx, `DELETE FROM project_members WHERE project_id = 'p'`)
		removed <- err
	}()
	testkit.Eventually(t, "the removal waits for the link", func() bool {
		return w.count(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`) > 0
	})
	require.NoError(t, link.Commit())
	require.NoError(t, testkit.Receive(t, "the removal", removed))
	// Both apps carry the removal's mark (marked_at is its transaction's start),
	// not the link's own.
	assert.Equal(t, 2, w.count(`SELECT count(*) FROM app_audience_outbox`))
	assert.Equal(t, 1, w.count(`SELECT count(DISTINCT marked_at) FROM app_audience_outbox`), "the removal marked the new app too")
}
