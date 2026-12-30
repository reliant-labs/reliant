// Copyright (c) 2025 Reliant Labs
package machinecatalog_test

import (
	"context"
	"maps"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
)

// writesReader is the reader of the process's one meter provider, installed on
// first use: otel's global delegates to the first provider set, and the counter
// is built once.
var writesReader = sync.OnceValue(func() *sdkmetric.ManualReader {
	reader := sdkmetric.NewManualReader()
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	return reader
})

// writesNow reads the counter of writes as part/result.
func writesNow(t *testing.T) map[string]int64 {
	t.Helper()
	return counterNow(t, "reliant.config_snapshot.writes")
}

func counterNow(t *testing.T, name string) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	require.NoError(t, writesReader().Collect(context.Background(), &rm))
	out := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			sum, ok := m.Data.(metricdata.Sum[int64])
			if m.Name != name || !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				part, _ := dp.Attributes.Value("part")
				result, _ := dp.Attributes.Value("result")
				out[part.AsString()+"/"+result.AsString()] = dp.Value
			}
		}
	}
	return out
}

// Each part of a stored snapshot is counted by what it did to the content that
// was there, and a dropped snapshot is not counted.
//
// Not parallel: the counter is the process's.
func TestSyncProjectConfigSnapshot_CountsWhatItWrote(t *testing.T) {
	f := newSyncFixture(t)
	ctx := context.Background()
	other := "m-" + uuid.NewString()
	require.NoError(t, rowreads.Of(f.repo).UpsertDaemon(ctx, &db.Daemon{ID: other, UserID: f.user}))
	require.NoError(t, rowreads.Of(f.repo).UpsertProjectDaemon(ctx, f.project, other, "/work/"+other, nil))

	text := func(s string) *string { return &s }
	skills, states := text(`[{"name":"s"}]`), text(`[{"path":"."}]`)
	minute := 0
	push := func(stored bool, change func(*core.ProjectConfigRecord)) map[string]int64 {
		t.Helper()
		minute++
		snap := f.snapshot(f.project)
		snap.PushedAt = snap.PushedAt.Add(time.Duration(minute) * time.Minute)
		if change != nil {
			change(snap)
		}
		before := writesNow(t)
		got, err := f.svc.SyncProjectConfigSnapshot(ctx, snap, false, nil)
		require.NoError(t, err)
		require.Equal(t, stored, got)
		after := writesNow(t)
		for k, n := range before {
			after[k] -= n
		}
		maps.DeleteFunc(after, func(_ string, n int64) bool { return n == 0 })
		return after
	}
	wrote := func(catalog, config, repoStates, record string) map[string]int64 {
		return map[string]int64{"catalog/" + catalog: 1, "config/" + config: 1, "repo_states/" + repoStates: 1, "record/" + record: 1}
	}

	require.Equal(t, wrote("first", "first", "first", "first"), push(true, nil))
	require.Equal(t, wrote("unchanged", "same_size", "unchanged", "same_size"), push(true, nil), "the same snapshot again")
	withSkill := func(r *core.ProjectConfigRecord) { r.ProjectSkillsJSON = skills }
	require.Equal(t, wrote("unchanged", "changed", "unchanged", "changed"), push(true, withSkill), "a skill was added")
	require.Equal(t, wrote("unchanged", "same_size", "changed", "same_size"),
		push(true, func(r *core.ProjectConfigRecord) { withSkill(r); r.RepoStatesJSON = states }), "a commit")
	require.Equal(t, wrote("changed", "same_size", "unchanged", "same_size"),
		push(true, func(r *core.ProjectConfigRecord) {
			withSkill(r)
			r.RepoStatesJSON = states
			r.ProjectWorkflowsJSON = text(`[{"slug":"release","name":"release","relative_path":"release.yaml","yaml_content":"name: another\n"}]`)
		}), "a workflow was edited and kept its length")
	require.Empty(t, push(false, func(r *core.ProjectConfigRecord) { r.PushedAt = r.PushedAt.Add(-time.Hour) }), "an older snapshot is dropped")

	// Another machine with the same files: new on its row, nothing new in the
	// record, though the record names another pusher now.
	same := func(r *core.ProjectConfigRecord) {
		withSkill(r)
		r.DaemonID = other
		r.ProjectWorkflowsJSON = text(`[{"slug":"release","name":"release","relative_path":"release.yaml","yaml_content":"name: another\n"}]`)
	}
	require.Equal(t, wrote("first", "first", "first", "same_size"), push(true, same))

	// A snapshot older than the record's last push writes the union alone.
	f.exec(t, `UPDATE project_configs SET pushed_at = '2027-01-01' WHERE project_id = ?`, f.project)
	require.Equal(t, wrote("unchanged", "same_size", "unchanged", "same_size"), push(true, same))
	require.Equal(t, wrote("unchanged", "changed", "unchanged", "changed"),
		push(true, func(r *core.ProjectConfigRecord) { same(r); r.ProjectSkillsJSON = text(`[{"name":"longer"}]`) }))
}

// The bytes are those of every text a part writes. Each text here has a length
// no sum of the others reaches, so one that is left out shows.
//
// Not parallel: the counter is the process's.
func TestSyncProjectConfigSnapshot_CountsTheBytesItWrote(t *testing.T) {
	f := newSyncFixture(t)
	ctx := context.Background()
	pad := func(prefix, suffix string, n int) *string {
		s := prefix + strings.Repeat("x", n-len(prefix)-len(suffix)) + suffix
		return &s
	}
	snap := f.snapshot(f.project)
	snap.UserConfigYAML, snap.ProjectConfigYAML, snap.LocalConfigYAML = pad("#", "", 1<<8), pad("#", "", 1<<9), pad("#", "", 1<<10)
	snap.GlobalMemoryMD, snap.ProjectMemoryMD = pad("", "", 1<<11), pad("", "", 1<<12)
	snap.MCPConfigs, snap.RuntimeType = pad(`{"user":"`, `"}`, 1<<13), pad("", "", 1<<14)
	snap.RepoMemoriesJSON = pad(`{"r":"`, `"}`, 1<<15)
	snap.RepoStatesJSON = pad(`[{"path":"`, `"}]`, 1<<16)
	snap.ProjectWorkflowsJSON = pad(`[{"slug":"a","name":"a","relative_path":"a.yaml","yaml_content":"`, `"}]`, 1<<17)
	snap.ProjectPresetsJSON = pad(`[{"name":"p","relative_path":"p.yaml","yaml_content":"`, `"}]`, 1<<18)
	snap.ProjectSkillsJSON = pad(`[{"skill_path":"s","name":"s","body":"`, `"}]`, 1<<19)
	snap.ProjectScenariosJSON = pad(`[{"workflow_slug":"a","name":"c","yaml_content":"`, `"}]`, 1<<20)

	push := func() map[string]int64 {
		t.Helper()
		snap.PushedAt = snap.PushedAt.Add(time.Minute)
		before := counterNow(t, "reliant.config_snapshot.written_bytes")
		stored, err := f.svc.SyncProjectConfigSnapshot(ctx, snap, false, nil)
		require.NoError(t, err)
		require.True(t, stored)
		after := counterNow(t, "reliant.config_snapshot.written_bytes")
		for k, n := range before {
			after[k] -= n
		}
		maps.DeleteFunc(after, func(_ string, n int64) bool { return n == 0 })
		return after
	}
	// What the tables hold is what the counter must say.
	size := func(table string, columns ...string) int64 {
		t.Helper()
		var n int64
		require.NoError(t, f.repo.ORM().QueryRow(ctx, `SELECT COALESCE(octet_length(`+strings.Join(columns, `), 0) + COALESCE(octet_length(`)+`), 0) FROM `+table+` WHERE project_id = $1`, f.project).Scan(&n))
		return n
	}
	texts := []string{"user_config_yaml", "project_config_yaml", "local_config_yaml", "global_memory_md", "project_memory_md", "mcp_configs", "repo_memories_json", "runtime_type"}
	stored := func(catalog, config, repoStates, record string) map[string]int64 {
		return map[string]int64{
			"catalog/" + catalog:        size("project_machine_catalogs", "workflows_json", "presets_json", "removed_json"),
			"config/" + config:          size("project_machine_catalogs", append([]string{"skills_json", "scenarios_json"}, texts...)...),
			"repo_states/" + repoStates: size("project_machine_catalogs", "repo_states_json"),
			"record/" + record:          size("project_configs", append([]string{"project_workflows_json", "project_presets_json", "project_skills_json", "project_scenarios_json"}, texts...)...),
		}
	}
	got := push()
	require.Equal(t, stored("first", "first", "first", "first"), got)
	require.Greater(t, got["record/first"], int64(1<<20))
	got = push()
	require.Equal(t, stored("unchanged", "same_size", "unchanged", "same_size"), got, "the same bytes are written again")

	// A workflow that is gone moves to the history of removed files.
	workflows := snap.ProjectWorkflowsJSON
	snap.ProjectWorkflowsJSON = nil
	got = push()
	require.Positive(t, size("project_machine_catalogs", "removed_json"))
	require.Equal(t, stored("changed", "same_size", "unchanged", "changed"), got)

	// Back again, but older than the record's last push: the union alone is written.
	snap.ProjectWorkflowsJSON = workflows
	f.exec(t, `UPDATE project_configs SET pushed_at = '2027-01-01' WHERE project_id = ?`, f.project)
	got = push()
	require.Equal(t, size("project_configs", "project_workflows_json", "project_presets_json", "project_skills_json", "project_scenarios_json", "repo_memories_json"), got["record/changed"])
}

// A write that fails is rolled back, so nothing is counted.
//
// Not parallel: the counter is the process's.
func TestSyncProjectConfigSnapshot_DoesNotCountAFailedWrite(t *testing.T) {
	f := newSyncFixture(t)
	f.exec(t, `ALTER TABLE project_configs ADD CONSTRAINT refuse CHECK (false) NOT VALID`)
	before := writesNow(t)
	_, err := f.svc.SyncProjectConfigSnapshot(context.Background(), f.snapshot(f.project), false, nil)
	require.Error(t, err)
	require.Equal(t, before, writesNow(t))
	f.requireNothingStored(t, f.project)
}
