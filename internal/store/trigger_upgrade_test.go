// Copyright (c) 2025 Reliant Labs
package store_test

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

func TestExplicitActivationsMayShareDeclaration(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 2; i++ {
		act := newStoreTrigger(fmt.Sprint("explicit-", i), fmt.Sprint("named-", i), base)
		act.WorkflowTrigger = strp("nightly")
		act.DaemonID = fmt.Sprint("machine-", i)
		require.NoError(t, store.InsertTrigger(ctx, env.ORM, act))
	}
	for i := 0; i < 2; i++ {
		act, err := store.GetTrigger(ctx, env.ORM, fmt.Sprint("explicit-", i))
		require.NoError(t, err)
		act.Message = "saved settings"
		act.Params = map[string]any{"setting": "saved"}
		require.NoError(t, env.ORM.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
			return store.UpdateTriggerInOrg(ctx, env.ORM, act)
		}))
		fresh, err := store.GetTrigger(ctx, env.ORM, act.ID)
		require.NoError(t, err)
		require.Equal(t, act.Message, fresh.Message)
		require.Equal(t, act.Params, fresh.Params)
		require.Equal(t, act.DaemonID, fresh.DaemonID)
	}
}

// Exercise both serial orders as well as the concurrent race below.
func TestUpgradeTriggerActivation_ExplicitCreationOrder(t *testing.T) {
	t.Parallel()
	for _, createFirst := range []bool{false, true} {
		t.Run(fmt.Sprint("createFirst=", createFirst), func(t *testing.T) {
			env := storetest.New(t)
			ctx := context.Background()
			base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			legacy := newStoreTrigger("legacy", "legacy", base)
			legacy.WorkflowTrigger = strp("legacy")
			require.NoError(t, store.InsertTrigger(ctx, env.ORM, legacy))
			create := func() {
				act := newStoreTrigger("explicit", "explicit", base)
				act.WorkflowTrigger = strp("replacement")
				require.NoError(t, store.InsertTrigger(ctx, env.ORM, act))
			}
			if createFirst {
				create()
			}
			moved, err := store.UpgradeTriggerActivation(ctx, env.ORM, legacy.ID, "legacy",
				core.TriggerUpgrade{ExpectedUpdatedAt: base, WorkflowTrigger: "replacement", Kind: legacy.Kind})
			require.NoError(t, err)
			require.Equal(t, !createFirst, moved)
			if !createFirst {
				create()
			}
		})
	}
}

func TestUpgradeTriggerActivation_ConcurrentSettingsWin(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	act := newStoreTrigger("settings", "settings", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	act.WorkflowTrigger = strp("legacy")
	require.NoError(t, store.InsertTrigger(ctx, env.ORM, act))
	snapshot, err := store.GetTrigger(ctx, env.ORM, act.ID)
	require.NoError(t, err)
	up := core.TriggerUpgrade{ExpectedUpdatedAt: snapshot.UpdatedAt, WorkflowTrigger: "replacement", Kind: act.Kind,
		Params: map[string]any{"setting": "old"}}
	_, err = env.SQL.ExecContext(ctx, `UPDATE triggers SET params = '{"setting":"saved"}', updated_at = updated_at + interval '1 second' WHERE id = $1`, act.ID)
	require.NoError(t, err)
	moved, err := store.UpgradeTriggerActivation(ctx, env.ORM, act.ID, "legacy", up)
	require.NoError(t, err)
	require.False(t, moved)
	fresh, err := store.GetTrigger(ctx, env.ORM, act.ID)
	require.NoError(t, err)
	require.Equal(t, "saved", fresh.Params["setting"])
	require.Equal(t, "legacy", *fresh.WorkflowTrigger)
	// The next pass replans from the saved settings and can adopt safely.
	up.ExpectedUpdatedAt, up.Params = fresh.UpdatedAt, fresh.Params
	moved, err = store.UpgradeTriggerActivation(ctx, env.ORM, act.ID, "legacy", up)
	require.NoError(t, err)
	require.True(t, moved)
}

func TestUpgradeTriggerActivation_SerializesWithCreation(t *testing.T) {
	t.Parallel()
	for _, create := range []bool{false, true} {
		t.Run(fmt.Sprint("create=", create), func(t *testing.T) {
			env := storetest.New(t)
			ctx := context.Background()
			base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			// Distinct legacy declarations can converge on one replacement.
			for i := 0; i < 2; i++ {
				act := newStoreTrigger(fmt.Sprint("legacy-", i), fmt.Sprint("legacy-", i), base)
				act.WorkflowTrigger = strp(fmt.Sprint("legacy-", i))
				require.NoError(t, store.InsertTrigger(ctx, env.ORM, act))
			}
			start := make(chan struct{})
			errs := make(chan error, 2)
			adopted := make(chan bool, 2)
			var wg sync.WaitGroup
			for i := 0; i < 2; i++ {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					<-start
					if create && i == 1 {
						act := newStoreTrigger("new", "new", base)
						act.WorkflowTrigger = strp("replacement")
						errs <- store.InsertTrigger(ctx, env.ORM, act)
						return
					}
					moved, err := store.UpgradeTriggerActivation(ctx, env.ORM, fmt.Sprint("legacy-", i), fmt.Sprint("legacy-", i),
						core.TriggerUpgrade{ExpectedUpdatedAt: base, WorkflowTrigger: "replacement", Kind: core.TriggerKindSchedule})
					adopted <- moved
					errs <- err
				}(i)
			}
			close(start)
			wg.Wait()
			close(errs)
			for err := range errs {
				require.NoError(t, err)
			}
			var count int
			require.NoError(t, env.SQL.QueryRowContext(ctx, `SELECT count(*) FROM triggers WHERE workflow_trigger = 'replacement'`).Scan(&count))
			if create {
				// Creation always succeeds. If it committed first adoption
				// declined; otherwise the explicit duplicate remains supported.
				want := 1
				if <-adopted {
					want++
				}
				require.Equal(t, want, count)
			} else {
				require.Equal(t, 1, count, "only one automatic upgrader may adopt")
			}
		})
	}
}

// UpgradeTriggerActivation moves an activation of a deprecated declared
// trigger onto its replacement in place, and only while the row still
// activates the deprecated one: a second writer finds nothing to move.
func TestUpgradeTriggerActivation_MovesInPlaceOnce(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	base := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)

	if _, err := env.SQL.ExecContext(ctx, `INSERT INTO connections (id, user_id, integration_id, auth_kind, name, status)
		VALUES ('conn-rc', $1, 'reliant_cloud', 'api_key', 'rc', 'active')`, storetest.SeedUserID); err != nil {
		t.Fatalf("insert connection: %v", err)
	}
	act := newStoreTrigger("trg-oncall", "Oncall · alertmanager", base)
	act.Kind = core.TriggerKindWebhook
	act.Config = json.RawMessage(`{"source":"alerting"}`)
	act.WorkflowTrigger = strp("alertmanager")
	act.Params = map[string]any{"service_repos": map[string]any{"api": "acme/shop"}}
	if err := store.InsertTrigger(ctx, env.ORM, act); err != nil {
		t.Fatalf("InsertTrigger: %v", err)
	}

	up := core.TriggerUpgrade{
		ExpectedUpdatedAt: act.UpdatedAt,
		WorkflowTrigger:   "platform-events",
		Kind:              core.TriggerKindIntegration,
		Projection: core.TriggerProjection{
			Config: json.RawMessage(`{"integration":"reliant_cloud","events":["alert.firing"],"match_any":{"project":["shop"]}}`),
			Filter: "trigger.payload.data.agent_eligible != false",
		},
		ConnectionID: "conn-rc",
		Params:       map[string]any{"service_repos": map[string]any{"api": "acme/shop"}, "forge_projects": []any{"shop"}},
	}
	moved, err := store.UpgradeTriggerActivation(ctx, env.ORM, "trg-oncall", "alertmanager", up)
	if err != nil || !moved {
		t.Fatalf("UpgradeTriggerActivation = %v, %v; want moved", moved, err)
	}
	got, err := store.GetTrigger(ctx, env.ORM, "trg-oncall")
	if err != nil {
		t.Fatalf("GetTrigger: %v", err)
	}
	if got.WorkflowTrigger == nil || *got.WorkflowTrigger != "platform-events" || got.Kind != core.TriggerKindIntegration ||
		got.ConnectionID == nil || *got.ConnectionID != "conn-rc" || got.Filter != up.Projection.Filter {
		t.Fatalf("after the move = %+v", got)
	}
	if got.Name != act.Name || !got.Enabled || got.Workflow != act.Workflow || !got.UpdatedAt.After(act.UpdatedAt) {
		t.Fatalf("the move changed what it must keep: %+v", got)
	}
	if projects, _ := got.Params["forge_projects"].([]any); len(projects) != 1 || projects[0] != "shop" {
		t.Fatalf("params = %+v, want forge_projects [shop]", got.Params)
	}
	var cfg core.IntegrationConfig
	if err := json.Unmarshal(got.Config, &cfg); err != nil || cfg.Integration != "reliant_cloud" {
		t.Fatalf("config = %s (%v)", got.Config, err)
	}

	// Idempotent: the row no longer activates alertmanager.
	moved, err = store.UpgradeTriggerActivation(ctx, env.ORM, "trg-oncall", "alertmanager", up)
	if err != nil || moved {
		t.Fatalf("second UpgradeTriggerActivation = %v, %v; want nothing moved", moved, err)
	}
	if moved, err := store.UpgradeTriggerActivation(ctx, env.ORM, "missing", "alertmanager", up); err != nil || moved {
		t.Fatalf("UpgradeTriggerActivation(missing) = %v, %v", moved, err)
	}
	if _, err := store.UpgradeTriggerActivation(ctx, env.ORM, "", "alertmanager", up); err == nil {
		t.Fatal("UpgradeTriggerActivation(\"\") = nil error, want one")
	}
}
