// Copyright (c) 2025 Reliant Labs
package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/controlplaneroutes"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/forgetest"
	"github.com/reliant-labs/reliant/internal/integrations/webhook"
	"github.com/reliant-labs/reliant/internal/triggers"
)

// Embedded methods are deliberately unused: an internal delivery must not read
// webhook credentials or enumerate other triggers.
type triggerSourceStore struct {
	webhook.Store
	reads []string
}

func (s *triggerSourceStore) GetTrigger(_ context.Context, id string) (*core.Trigger, error) {
	s.reads = append(s.reads, id)
	return &core.Trigger{ID: id, UserID: "user-1", Kind: core.TriggerKindWebhook, Enabled: true, Config: []byte(`{}`)}, nil
}

type triggerSourceIntake struct{ ids []string }

func (i *triggerSourceIntake) Accept(_ context.Context, trigger *core.Trigger, _ triggers.InboundEvent, _ triggers.AcceptOptions) (*triggers.AcceptResult, error) {
	i.ids = append(i.ids, trigger.ID)
	return &triggers.AcceptResult{}, nil
}

func loadTriggerSourceAPI(t *testing.T, value string) (*config.ApiServerConfig, error) {
	t.Helper()
	t.Setenv("RELIANT_CONTROL_PLANE_TRIGGER_SOURCES", value)
	cmd := &cobra.Command{Use: "api"}
	config.RegisterApiServerConfigFlags(cmd)
	for _, root := range config.Roots() {
		for _, c := range root.Configs {
			if _, ok := c.Message.(*config.ApiServerConfig); ok {
				return config.LoadApiServerConfigReach(cmd, c.Reach)
			}
		}
	}
	t.Fatal("no API config root")
	return nil, nil
}

// This checks the real deployment projection, not an env map assembled in Go.
// Dropping the KCL mapping or the loader's reach must fail the configured case.
func TestTriggerSourcesFromKCL(t *testing.T) {
	forge := forgetest.Pinned(t)
	root, err := filepath.Abs("../..")
	require.NoError(t, err)
	cmd := forge.Command(t.Context(), "kcl", "eval", "deploy/kcl/testdata/trigger_sources_api.k", "-S", "cases")
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	var cases map[string]map[string]any
	require.NoError(t, json.Unmarshal(out, &cases))
	for _, name := range []string{"default", "configured", "malformed", "missing_target", "missing_source", "duplicate"} {
		t.Run(name, func(t *testing.T) {
			env, ok := cases[name]
			require.True(t, ok)
			value, ok := env["RELIANT_CONTROL_PLANE_TRIGGER_SOURCES"].(string)
			require.True(t, ok, "API workload must project the source allowlist")
			if name == "default" {
				require.Empty(t, value)
			} else {
				require.NotEmpty(t, value, "explicit source mapping must survive projection")
			}
			if name == "configured" {
				require.Equal(t, "contact=trigger-contact,feedback=trigger-feedback", value)
			}
			checkTriggerSourceConfig(t, value, name != "default" && name != "configured")
		})
	}
}

// Keep loader, construction and delivery coverage running under -short too.
func TestTriggerSourcesFromAPIEnv(t *testing.T) {
	for _, value := range []string{"", "contact=trigger-contact,feedback=trigger-feedback", "contact", "contact=", "=trigger-contact", "contact=trigger-contact,contact=trigger-feedback"} {
		t.Run(value, func(t *testing.T) {
			checkTriggerSourceConfig(t, value, value != "" && value != "contact=trigger-contact,feedback=trigger-feedback")
		})
	}
}

func checkTriggerSourceConfig(t *testing.T, value string, invalid bool) {
	t.Helper()
	cfg, err := loadTriggerSourceAPI(t, value)
	if invalid && err != nil {
		return // Validation may reject malformed mappings at load time.
	}
	require.NoError(t, err)
	store := &triggerSourceStore{}
	intake := &triggerSourceIntake{}
	inbound := webhook.NewInbound(store, intake, nil, nil, "")
	d := HTTPRoutesDeps{Inbound: inbound, TriggerSources: cfg.GetControlPlaneTriggerSources()}
	const secret = "trigger-source-test-secret"
	keys, err := auth.NewInternalServiceKeys(secret, "")
	require.NoError(t, err)
	handler, err := triggerDeliverHandler(d, keys)
	if invalid {
		require.Error(t, err)
		require.Nil(t, handler)
		return
	}
	require.NoError(t, err)
	if value == "" {
		require.Empty(t, cfg.GetControlPlaneTriggerSources())
		require.Nil(t, handler, "empty configuration must leave the route absent")
		return
	}
	require.Equal(t, []string{"contact=trigger-contact", "feedback=trigger-feedback"}, cfg.GetControlPlaneTriggerSources())
	require.NotNil(t, handler)
	mux := http.NewServeMux()
	mux.Handle(controlplaneroutes.TriggerDeliverPath, handler)
	token, err := auth.SignInternalServiceToken(secret)
	require.NoError(t, err)
	for _, tc := range []struct {
		source, target string
		status         int
	}{
		{"contact", "trigger-contact", http.StatusAccepted},
		{"feedback", "trigger-feedback", http.StatusAccepted},
		{"unlisted", "", http.StatusNotFound},
		{"trigger-contact", "", http.StatusNotFound},
		{"trigger-feedback", "", http.StatusNotFound},
	} {
		store.reads, intake.ids = nil, nil
		req := httptest.NewRequest(http.MethodPost, "/internal/triggers/deliver/"+tc.source, strings.NewReader(`{"id":"m1"}`))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Idempotency-Key", "m1")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		require.Equal(t, tc.status, rec.Code, rec.Body.String())
		if tc.target == "" {
			require.Empty(t, store.reads)
			require.Empty(t, intake.ids)
		} else {
			require.Equal(t, []string{tc.target}, store.reads)
			require.Equal(t, []string{tc.target}, intake.ids)
		}
	}
	none, err := auth.NewInternalServiceKeys("", "")
	require.NoError(t, err)
	for _, disabled := range []struct {
		deps HTTPRoutesDeps
		keys *auth.InternalServiceKeys
	}{
		{d, none},
		{HTTPRoutesDeps{TriggerSources: d.TriggerSources}, keys},
	} {
		h, err := triggerDeliverHandler(disabled.deps, disabled.keys)
		require.NoError(t, err)
		require.Nil(t, h)
	}
}
