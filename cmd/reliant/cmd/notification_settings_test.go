// Copyright (c) 2026 Reliant Labs
package cmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/kcleval"
	"github.com/reliant-labs/forge/pkg/testkit"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/config"
)

const (
	notificationsEnabledEnv = "NOTIFICATIONS_ENABLED"
	notificationsAppURLEnv  = "NOTIFICATIONS_APP_URL"
	notificationsAppURL     = "https://app.reliantlabs.io"
)

// loadNotifications is the notifications block `server api` loads.
func loadNotifications(t *testing.T) *configv1.NotificationsConfig {
	t.Helper()
	cmd, _, err := NewRootCmd().Find([]string{"server", "api"})
	require.NoError(t, err)
	api, err := config.LoadApiServerConfig(cmd)
	require.NoError(t, err)
	return api.GetNotifications()
}

// TestNotificationSettingsReachTheAPIServer pins the switch that stops all
// notifications, and the address their links open, on the path production
// takes: an env's KCL (config_gen.workloadEnvMap for the api root, where the
// loop runs) projects both variables, and `server api` loads them. A switch
// that does not arrive leaves sending on, as that is its default.
func TestNotificationSettingsReachTheAPIServer(t *testing.T) {
	testkit.Slow(t, "evaluates deploy/kcl through `forge env kcl eval`",
		testkit.Inputs("deploy/kcl/**"))

	const fixture = "deploy/kcl/testdata/notifications.k"
	kcl := kcleval.Options{ProjectDir: "../../..", Binary: pinnedForge(t)}
	for _, tc := range []struct {
		selector    string
		wantEnabled string
		wantOn      bool
		wantURL     string
	}{
		{"notifications_default", "true", true, notificationsAppURL},
		{"notifications_set", "false", false, "https://app.example.test"},
		{"dev_api", "true", true, notificationsAppURL},
	} {
		t.Run(tc.selector, func(t *testing.T) {
			var env map[string]any
			require.NoError(t, kclSelect(fixture, tc.selector, &env, kcl))
			require.Equal(t, tc.wantEnabled, env[notificationsEnabledEnv], "the api server's projected %s", notificationsEnabledEnv)
			require.Equal(t, tc.wantURL, env[notificationsAppURLEnv], "the api server's projected %s", notificationsAppURLEnv)

			isolateServerAPIConfigEnv(t)
			t.Setenv(notificationsEnabledEnv, tc.wantEnabled)
			t.Setenv(notificationsAppURLEnv, tc.wantURL)
			got := loadNotifications(t)
			assert.Equal(t, tc.wantOn, got.GetEnabled())
			assert.Equal(t, tc.wantURL, got.GetAppUrl())
		})
	}
}

// The fast half of the test above: no KCL, just the load.
func TestNotificationSettingsLoad(t *testing.T) {
	isolateServerAPIConfigEnv(t)
	got := loadNotifications(t)
	assert.True(t, got.GetEnabled())
	assert.Equal(t, notificationsAppURL, got.GetAppUrl())

	t.Setenv(notificationsEnabledEnv, "false")
	assert.False(t, loadNotifications(t).GetEnabled())
}
