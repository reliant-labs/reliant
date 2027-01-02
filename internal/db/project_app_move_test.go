// Copyright (c) 2026 Reliant Labs
package db

import (
	"context"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// Giving an app to another project locks both projects, so it cannot cross a
// deletion or an org move of either: a deletion of the project it leaves would
// otherwise take the app with it.
func TestSetAppProject_WaitsForTheProjectsWriters(t *testing.T) {
	for name, tc := range map[string]struct {
		project, write string
		want           error
	}{
		"the source is deleted": {"p-app", `UPDATE projects SET delete_after = NOW() WHERE id = 'p-app'`, core.ErrAppProjectDeleted},
		"the target is deleted": {"p-other", `UPDATE projects SET delete_after = NOW() WHERE id = 'p-other'`, core.ErrProjectScheduledForDeletion},
		"the target moves org":  {"p-other", `UPDATE projects SET org_id = '` + moveDst + `' WHERE id = 'p-other'`, store.ErrOrgChanged},
		"the source moves org":  {"p-app", `UPDATE projects SET org_id = '` + moveDst + `' WHERE id = 'p-app'`, core.ErrAppProjectChanged},
	} {
		t.Run(name, func(t *testing.T) {
			f := newMoveFixture(t)
			f.project("p-app", strp(moveSrc))
			f.project("p-other", strp(moveSrc))
			f.linkApp(moveSrc, "shop", "p-app")

			tx, err := f.raw.BeginTx(context.Background(), nil)
			require.NoError(t, err)
			t.Cleanup(func() { _ = tx.Rollback() })
			_, err = tx.Exec(`SELECT 1 FROM projects WHERE id = $1 FOR UPDATE`, tc.project)
			require.NoError(t, err)
			_, err = tx.Exec(tc.write)
			require.NoError(t, err)

			done := make(chan error, 1)
			go func() {
				done <- store.SetAppProject(context.Background(), f.repo.ORM(), store.SetAppProjectInput{
					OrgID: moveSrc, AppName: "shop", ProjectID: "p-other", ExpectedProjectID: "p-app",
				})
			}()
			testkit.Eventually(t, "the app's move waits for the project's row", func() bool {
				var waiting int
				require.NoError(t, f.raw.QueryRow(`SELECT count(*) FROM pg_stat_activity
WHERE datname = current_database() AND wait_event_type = 'Lock' AND query ILIKE '%FOR SHARE%'`).Scan(&waiting))
				return waiting > 0
			})
			require.NoError(t, tx.Commit())
			require.ErrorIs(t, testkit.Receive(t, "the app's move", done), tc.want)
			assert.Equal(t, "p-app", f.linkOf("shop"), "nothing is written")
		})
	}
}
