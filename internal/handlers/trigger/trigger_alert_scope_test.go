// Copyright (c) 2026 Reliant Labs
package trigger

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/triggers"
)

// scopeControlPlane records the receivers written to it.
type scopeControlPlane struct {
	alertControlPlane
	sent []controlplane.AutopilotReceiver
}

func (c *scopeControlPlane) UpsertAutopilotReceiver(_ context.Context, r controlplane.AutopilotReceiver) error {
	c.sent = append(c.sent, r)
	return nil
}

// An automation turned on in a project with no app and no repository is on,
// says why no alert arrives, and is connected once an app is linked.
func TestAnAlertingAutomationInAProjectWithNothingConnectsOnceAnAppIsLinked(t *testing.T) {
	t.Parallel()

	env, _ := setupInboundTriggerTest(t)
	env.withOrgs(t) // the person is in acme
	cp, stores := &scopeControlPlane{}, triggers.NewStores(env.repo)
	alerting := triggers.NewAlerting(triggers.AlertingDeps{Receivers: cp, Store: stores, Sealer: cp, Locker: cp, PublicURL: "https://api.example.com"})
	env.configure(t, func(d *Deps) { d.Alerting = alerting })
	env.saveWorkflow(t, "oncall", alertTriageYAML)
	ctx := t.Context()
	raw := env.repo.ORM()
	_, err := raw.Exec(ctx, `UPDATE projects SET org_id = 'acme' WHERE id = $1`, env.projectID)
	require.NoError(t, err)

	resp := env.enableOncall(t)
	require.True(t, resp.Enabled, "%v", resp.Results)
	id := resp.Results[0].Activation.GetId()
	require.Empty(t, cp.sent, "a scope naming nothing is every environment of the organization")
	get := func() *reliantv1.Trigger {
		t.Helper()
		got, err := env.svc.GetTrigger(env.ctx, connect.NewRequest(&reliantv1.GetTriggerRequest{Id: id}))
		require.NoError(t, err)
		return got.Msg.Trigger
	}
	off := get()
	assert.True(t, off.GetEnabled())
	assert.Equal(t, reliantv1.TriggerHealthStatus_TRIGGER_HEALTH_STATUS_DEGRADED, off.GetHealth().GetStatus())
	assert.Equal(t, "No alerts yet: this project has no app or repository. Reliant connects them once it has one.",
		off.GetHealth().GetLastFailureDetail())

	_, err = raw.Exec(ctx, `INSERT INTO project_hosted_apps (org_id, app_name, project_id, linked_by, created_project)
		VALUES ('acme', 'shop', $1, 'name', false)`, env.projectID)
	require.NoError(t, err)

	_, err = alerting.Sweep(ctx)
	require.NoError(t, err)
	require.Len(t, cp.sent, 1)
	assert.Equal(t, []string{"shop"}, cp.sent[0].Projects)
	assert.NotEqual(t, reliantv1.TriggerHealthStatus_TRIGGER_HEALTH_STATUS_DEGRADED, get().GetHealth().GetStatus())
}
