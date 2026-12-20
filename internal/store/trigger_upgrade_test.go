// Copyright (c) 2025 Reliant Labs
package store_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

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
		WorkflowTrigger: "platform-events",
		Kind:            core.TriggerKindIntegration,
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
