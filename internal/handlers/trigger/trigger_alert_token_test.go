// Copyright (c) 2025 Reliant Labs
package trigger

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/client"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/dblock"
	"github.com/reliant-labs/reliant/internal/integrations/webhook"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/triggers"
	"github.com/reliant-labs/reliant/internal/vault"
)

// alertControlPlane is the control plane holding one receiver, and what a real
// triggers.Alerting and its webhook receiver need beside it: a sealer that
// keeps the text, a lock that is free, and a Temporal that starts nothing.
type alertControlPlane struct {
	token string
	// handover, when set, runs once while a token is being handed over.
	handover func()
}

func (c *alertControlPlane) UpsertAutopilotReceiver(_ context.Context, r controlplane.AutopilotReceiver) error {
	c.token = r.Token
	if f := c.handover; f != nil {
		c.handover = nil
		f()
	}
	return nil
}

func (c *alertControlPlane) DeleteAutopilotReceiver(context.Context, string) error { return nil }

func (c *alertControlPlane) ListAutopilotReceivers(context.Context) ([]controlplane.ListedAutopilotReceiver, error) {
	return nil, nil
}

func (c *alertControlPlane) Seal(_ context.Context, _ vault.Tenant, plaintext, _ []byte) ([]byte, error) {
	return append([]byte(nil), plaintext...), nil
}

func (c *alertControlPlane) Open(_ context.Context, _ vault.Tenant, ciphertext, _ []byte) ([]byte, error) {
	return append([]byte(nil), ciphertext...), nil
}

func (c *alertControlPlane) TryLock(context.Context, dblock.Key) (func(), bool, error) {
	return func() {}, true, nil
}

func (c *alertControlPlane) ExecuteWorkflow(context.Context, client.StartWorkflowOptions, any, ...any) (client.WorkflowRun, error) {
	return nil, nil
}

// However an automation was switched on, the first edit after it lets the token
// it replaces work a little longer: switching off ends the token of that time,
// and nothing of it is left once the automation has a new one.
func TestTheFirstEditAfterSwitchingOnKeepsTheOldAlertToken(t *testing.T) {
	t.Parallel()

	for name, switchedOn := range map[string]func(t *testing.T, cp *alertControlPlane, set, edit func(enabled bool)){
		"created on": func(*testing.T, *alertControlPlane, func(bool), func(bool)) {},
		"switched off and on": func(_ *testing.T, _ *alertControlPlane, set, _ func(bool)) {
			set(false)
			set(true)
		},
		"switched off and on by an edit": func(_ *testing.T, _ *alertControlPlane, _, edit func(bool)) {
			edit(false)
			edit(true)
		},
		// The token is then promoted while the automation is off.
		"switched off during an edit, then on": func(_ *testing.T, cp *alertControlPlane, set, edit func(bool)) {
			cp.handover = func() { set(false) }
			edit(true)
			set(true)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env, _ := setupInboundTriggerTest(t)
			cp, stores := &alertControlPlane{}, triggers.NewStores(env.repo)
			env.configure(t, func(d *Deps) {
				d.Alerting = triggers.NewAlerting(triggers.AlertingDeps{Receivers: cp, Store: stores, Sealer: cp, Locker: cp, PublicURL: "https://api.example.com"})
			})
			env.saveWorkflow(t, "oncall", alertTriageYAML)
			// A forge name, so the project has environments to receive
			// alerts for.
			_, err := store.SetProjectForgeName(t.Context(), env.repo.ORM(), env.projectID, env.userID, "shop")
			require.NoError(t, err)
			mux := http.NewServeMux()
			webhook.NewHooksReceiver(webhook.HooksOptions{Store: webhook.NewStores(env.repo), Inbox: webhook.NewStores(env.repo),
				Intake: triggers.NewIntake(stores, cp, "test-queue")}).Register(mux.Handle)

			id := env.enableOncall(t).Results[0].Activation.GetId()
			set := func(enabled bool) {
				t.Helper()
				_, err := env.svc.SetTriggerEnabled(env.ctx, connect.NewRequest(&reliantv1.SetTriggerEnabledRequest{Id: id, Enabled: enabled}))
				require.NoError(t, err)
			}
			edit := func(enabled bool) {
				t.Helper()
				got, err := env.svc.GetTrigger(env.ctx, connect.NewRequest(&reliantv1.GetTriggerRequest{Id: id}))
				require.NoError(t, err)
				_, err = env.update(t, got.Msg.Trigger, func(d *reliantv1.TriggerDefinition) { d.Enabled = &enabled })
				require.NoError(t, err)
			}
			post := func(token string) int {
				r := httptest.NewRequest(http.MethodPost, "/hooks/"+id, strings.NewReader(`{"status":"firing"}`))
				r.Header.Set("Authorization", "Bearer "+token)
				r.Header.Set("Idempotency-Key", token)
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, r)
				return w.Code
			}

			first := cp.token
			switchedOn(t, cp, set, edit)
			old := cp.token
			if old != first {
				assert.Equal(t, http.StatusNotFound, post(first), "the token from before it was switched off has ended")
			}
			edit(true)
			require.NotEqual(t, old, cp.token)
			assert.Equal(t, http.StatusAccepted, post(old), "the token the edit replaced")
			assert.Equal(t, http.StatusAccepted, post(cp.token), "the current token")
		})
	}
}
