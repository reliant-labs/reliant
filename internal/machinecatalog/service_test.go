// Copyright (c) 2025 Reliant Labs
package machinecatalog_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/machinecatalog"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// syncFixture: a project of org "acme" with a checkout record on a machine,
// and the service over the same database.
type syncFixture struct {
	repo                   *db.TestDB
	svc                    machinecatalog.Service
	user, project, machine string
}

func newSyncFixture(t *testing.T) *syncFixture {
	t.Helper()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx := context.Background()
	f := &syncFixture{repo: repo, svc: machinecatalog.NewFromORM(repo.ORM(), repo),
		user: "u-" + uuid.NewString(), project: uuid.NewString(), machine: "m-" + uuid.NewString()}
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	acme := "acme"
	require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: f.machine, UserID: f.user}))
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{ID: f.project, UserID: f.user, Name: "p", Path: "/work/p", OrgID: &acme,
		CreatedAt: at, UpdatedAt: at, LastActive: at}))
	require.NoError(t, rowreads.Of(repo).UpsertProjectDaemon(ctx, f.project, f.machine, f.checkoutPath(), nil))
	return f
}

func (f *syncFixture) checkoutPath() string { return "/work/" + f.machine }

func (f *syncFixture) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	_, err := f.repo.ORM().Bun().ExecContext(context.Background(), query, args...)
	require.NoError(t, err)
}

// snapshot is the machine's snapshot of projectID.
func (f *syncFixture) snapshot(projectID string) *core.ProjectConfigRecord {
	wj := `[{"slug":"release","name":"release","relative_path":"release.yaml","yaml_content":"name: release\n"}]`
	yaml := "from the machine"
	return &core.ProjectConfigRecord{ProjectID: projectID, DaemonID: f.machine, UserConfigYAML: &yaml,
		ProjectWorkflowsJSON: &wj, PushedAt: time.Date(2026, 12, 1, 12, 5, 0, 0, time.UTC)}
}

// requireNothingStored: neither the machine's catalog nor the project's
// record (the union) exists.
func (f *syncFixture) requireNothingStored(t *testing.T, projectID string) {
	t.Helper()
	_, err := f.svc.GetProjectMachineCatalogPushedAt(context.Background(), projectID, f.machine)
	require.True(t, svcerr.IsNotFound(err), "the machine's catalog was stored: %v", err)
	_, err = store.GetProjectConfigPushedAt(context.Background(), f.repo.ORM(), projectID)
	require.Error(t, err, "the project's record (the union of every machine's files) was written")
}

// The control the denials below are measured against: a snapshot of a
// project in the machine's org that it holds a checkout of is stored.
func TestSyncProjectConfigSnapshot_StoresAHeldProjectInScope(t *testing.T) {
	t.Parallel()
	f := newSyncFixture(t)
	ctx := context.Background()

	stored, err := f.svc.SyncProjectConfigSnapshot(ctx, f.snapshot(f.project), false, &core.OrgScope{OrgID: "acme"})
	require.NoError(t, err)
	require.True(t, stored)
	pushedAt, err := f.svc.GetProjectMachineCatalogPushedAt(ctx, f.project, f.machine)
	require.NoError(t, err)
	require.True(t, pushedAt.Equal(f.snapshot(f.project).PushedAt))
	_, err = store.GetProjectConfigPushedAt(ctx, f.repo.ORM(), f.project)
	require.NoError(t, err)
}

// Each check SyncProjectConfigSnapshot makes under the project's locks drops
// the snapshot on its own — writing neither the machine's catalog nor the
// project's union — even forced (force skips only the staleness check):
//   - the project's org, re-read under the lock, is outside the machine's
//     scope (another org's project, or one of no org when the scope keeps
//     to its org);
//   - the project is scheduled for deletion, or gone (a gone project has no
//     checkout record either, so that check drops it too);
//   - the machine has no checkout record of it (the machine-org cleanup
//     removed it; checked with no org scope, so the record alone decides);
//   - the user detached it (a detachment record, even beside a checkout row).
func TestSyncProjectConfigSnapshot_DropsASnapshotOutsideTheMachinesScopeOrCheckouts(t *testing.T) {
	t.Parallel()
	acme := &core.OrgScope{OrgID: "acme"}
	for _, tc := range []struct {
		name    string
		scope   *core.OrgScope
		prepare func(t *testing.T, f *syncFixture) (projectID string)
	}{
		{
			name:  "project of another org",
			scope: &core.OrgScope{OrgID: "globex"},
		},
		{
			name:  "project of no org, scope keeps to its org",
			scope: acme,
			prepare: func(t *testing.T, f *syncFixture) string {
				f.exec(t, `UPDATE projects SET org_id = NULL WHERE id = ?`, f.project)
				return f.project
			},
		},
		{
			name:  "project scheduled for deletion",
			scope: acme,
			prepare: func(t *testing.T, f *syncFixture) string {
				f.exec(t, `UPDATE projects SET delete_after = ? WHERE id = ?`, time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC), f.project)
				return f.project
			},
		},
		{
			name: "project gone",
			prepare: func(t *testing.T, f *syncFixture) string {
				return uuid.NewString()
			},
		},
		{
			name: "checkout removed by the machine-org cleanup",
			prepare: func(t *testing.T, f *syncFixture) string {
				gone, err := store.DetachProjectDaemonOfOtherOrg(context.Background(), f.repo.ORM(), f.project, f.machine, f.user, "globex")
				require.NoError(t, err)
				require.True(t, gone)
				return f.project
			},
		},
		{
			name:  "checkout detached by the user",
			scope: acme,
			prepare: func(t *testing.T, f *syncFixture) string {
				require.NoError(t, store.DetachProjectFromDaemon(context.Background(), f.repo.ORM(), f.project, f.machine, f.checkoutPath(), nil))
				return f.project
			},
		},
		{
			name:  "detachment beside a checkout row",
			scope: acme,
			prepare: func(t *testing.T, f *syncFixture) string {
				require.NoError(t, store.DetachProjectFromDaemon(context.Background(), f.repo.ORM(), f.project, f.machine, f.checkoutPath(), nil))
				f.exec(t, `INSERT INTO project_daemons (project_id, daemon_id, path, install_state) VALUES (?, ?, ?, 'installed')`,
					f.project, f.machine, f.checkoutPath())
				return f.project
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newSyncFixture(t)
			projectID := f.project
			if tc.prepare != nil {
				projectID = tc.prepare(t, f)
			}

			stored, err := f.svc.SyncProjectConfigSnapshot(context.Background(), f.snapshot(projectID), true, tc.scope)
			require.NoError(t, err)
			require.False(t, stored, "the snapshot was stored")
			f.requireNothingStored(t, projectID)
		})
	}
}

// catalog_changed_at moves when the content of the machine's workflows or
// presets does, never because the same files were uploaded again, and a row
// from before the column takes its last push.
func TestSyncProjectConfigSnapshot_KeepsWhenTheFilesLastChanged(t *testing.T) {
	t.Parallel()
	f := newSyncFixture(t)
	ctx := context.Background()
	push := func(minute int, change func(*core.ProjectConfigRecord)) time.Time {
		t.Helper()
		snap := f.snapshot(f.project)
		snap.PushedAt = snap.PushedAt.Add(time.Duration(minute) * time.Minute)
		if change != nil {
			change(snap)
		}
		stored, err := f.svc.SyncProjectConfigSnapshot(ctx, snap, false, nil)
		require.NoError(t, err)
		require.True(t, stored)
		row, err := store.GetProjectMachineCatalog(ctx, f.repo.ORM(), f.project, f.machine)
		require.NoError(t, err)
		require.True(t, row.PushedAt.Equal(snap.PushedAt))
		require.NotNil(t, row.CatalogChangedAt)
		return *row.CatalogChangedAt
	}
	first := push(0, nil)
	require.WithinDuration(t, time.Now(), first, time.Minute)
	require.True(t, push(1, nil).Equal(first), "the same files uploaded again")
	skills := `[{"name":"s"}]`
	require.True(t, push(2, func(r *core.ProjectConfigRecord) { r.ProjectSkillsJSON = &skills }).Equal(first), "a skill is not a workflow or preset")

	presets := `[{"name":"p","relative_path":"p.yaml","yaml_content":"name: p\n"}]`
	withPreset := func(r *core.ProjectConfigRecord) { r.ProjectPresetsJSON = &presets }
	second := push(3, withPreset)
	require.True(t, second.After(first), "a preset was added")

	f.exec(t, `UPDATE project_machine_catalogs SET catalog_changed_at = NULL WHERE project_id = ?`, f.project)
	pushed := f.snapshot(f.project).PushedAt.Add(3 * time.Minute)
	require.True(t, push(4, withPreset).Equal(pushed), "a row from before the column: the push that last carried these files")
}
