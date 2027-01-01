// Copyright (c) 2025 Reliant Labs
package cmd

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/cmd/reliant/usercmd"
)

// The daemon's process-wide settings load from DaemonConfig, with their
// defaults when unset, and an unknown child priority stops the daemon (it
// used to mean "low" silently).
func TestDaemonProcessSettings(t *testing.T) {
	for _, name := range []string{"RELIANT_CHILD_PRIORITY", "RELIANT_WORKTREE_DIR", "RELIANT_CHROME_BROWSER_URL"} {
		t.Setenv(name, "") // restores the original afterwards
		require.NoError(t, os.Unsetenv(name))
	}
	cfg, err := loadDaemonConfig(daemonCommandWithArgs(t, "start"))
	require.NoError(t, err)
	assert.Equal(t, "low", cfg.GetChildPriority())
	assert.Empty(t, cfg.GetWorktreeDir())
	assert.Empty(t, cfg.GetChromeBrowserUrl())

	t.Setenv("RELIANT_CHILD_PRIORITY", "normal")
	t.Setenv("RELIANT_WORKTREE_DIR", "/data/worktrees")
	t.Setenv("RELIANT_CHROME_BROWSER_URL", "http://host.k3d.internal:9222")
	cfg, err = loadDaemonConfig(daemonCommandWithArgs(t, "start"))
	require.NoError(t, err)
	assert.Equal(t, "normal", cfg.GetChildPriority())
	assert.Equal(t, "/data/worktrees", cfg.GetWorktreeDir())
	assert.Equal(t, "http://host.k3d.internal:9222", cfg.GetChromeBrowserUrl())

	t.Setenv("RELIANT_CHILD_PRIORITY", "high")
	_, err = loadDaemonConfig(daemonCommandWithArgs(t, "start"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "child_priority")
}

// Startup carries the configured soak into the runtime, including the explicit
// zero rollback override; a negative duration must not start a daemon.
func TestDaemonAutoUpdateSoakReachesRuntime(t *testing.T) {
	const env = "RELIANT_DAEMON_AUTO_UPDATE_SOAK"
	for _, tc := range []struct {
		name, value string
		want        time.Duration
	}{
		{name: "unset", want: 4 * time.Hour},
		{name: "custom", value: "90m", want: 90 * time.Minute},
		{name: "rollback", value: "0", want: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(env, tc.value)
			if tc.name == "unset" {
				require.NoError(t, os.Unsetenv(env))
			}
			cfg, err := loadDaemonConfig(daemonCommandWithArgs(t, "start"))
			require.NoError(t, err)
			assert.Equal(t, tc.want, daemonHost(cfg).AutoUpdateSoak)
		})
	}

	t.Setenv(env, "-1s")
	_, err := loadDaemonConfig(daemonCommandWithArgs(t, "start"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "auto_update_soak")
}

// Startup carries the install bound into the runtime: 30 minutes unset, and an
// explicit 0 (wait for a quiet moment, as before the bound) stays 0.
func TestDaemonAutoUpdateWithinReachesRuntime(t *testing.T) {
	const env = "RELIANT_DAEMON_AUTO_UPDATE_WITHIN"
	for _, tc := range []struct {
		name, value string
		want        time.Duration
	}{
		{name: "unset", want: 30 * time.Minute},
		{name: "custom", value: "2h", want: 2 * time.Hour},
		{name: "off", value: "0", want: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(env, tc.value)
			if tc.name == "unset" {
				require.NoError(t, os.Unsetenv(env))
			}
			cfg, err := loadDaemonConfig(daemonCommandWithArgs(t, "start"))
			require.NoError(t, err)
			assert.Equal(t, tc.want, daemonHost(cfg).AutoUpdateWithin)
		})
	}

	t.Setenv(env, "-1s")
	_, err := loadDaemonConfig(daemonCommandWithArgs(t, "start"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "auto_update_within")
}

// The span relay opt-out loads from the values daemonConfigEnvMap renders
// (deploy/kcl/trace_relay_test.k) and from the flag: the relay is on
// unset and with "false", off with "true" or --no-trace-relay.
func TestDaemonNoTraceRelayReachesConfig(t *testing.T) {
	const env = "RELIANT_DAEMON_NO_TRACE_RELAY"
	for _, tc := range []struct {
		name, value string
		args        []string
		want        bool
	}{
		{name: "unset"},
		{name: "rendered false", value: "false"},
		{name: "rendered true", value: "true", want: true},
		{name: "flag", args: []string{"--no-trace-relay"}, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(env, tc.value)
			if tc.value == "" {
				require.NoError(t, os.Unsetenv(env))
			}
			cfg, err := loadDaemonConfig(daemonCommandWithArgs(t, "start", tc.args...))
			require.NoError(t, err)
			assert.Equal(t, tc.want, cfg.GetNoTraceRelay())
		})
	}
}

// The preview tunnel opt-out loads from its variable and from the flag, as
// the span relay's does: the tunnel is on unset and with "false", off with
// "true" or --no-preview-tunnel.
func TestDaemonNoPreviewTunnelReachesConfig(t *testing.T) {
	const env = "RELIANT_DAEMON_NO_PREVIEW_TUNNEL"
	for _, tc := range []struct {
		name, value string
		args        []string
		want        bool
	}{
		{name: "unset"},
		{name: "rendered false", value: "false"},
		{name: "rendered true", value: "true", want: true},
		{name: "flag", args: []string{"--no-preview-tunnel"}, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(env, tc.value)
			if tc.value == "" {
				require.NoError(t, os.Unsetenv(env))
			}
			cfg, err := loadDaemonConfig(daemonCommandWithArgs(t, "start", tc.args...))
			require.NoError(t, err)
			assert.Equal(t, tc.want, cfg.GetNoPreviewTunnel())
		})
	}
}

// fetch's reach into the user's own network is an explicit opt-in: off unless
// RELIANT_FETCH_ALLOW_PRIVATE_NETWORK is set, and carried into the daemon's Host.
func TestDaemonFetchAllowPrivateNetworkIsAnOptIn(t *testing.T) {
	t.Setenv("RELIANT_FETCH_ALLOW_PRIVATE_NETWORK", "")
	require.NoError(t, os.Unsetenv("RELIANT_FETCH_ALLOW_PRIVATE_NETWORK"))
	cfg, err := loadDaemonConfig(daemonCommandWithArgs(t, "start"))
	require.NoError(t, err)
	assert.False(t, cfg.GetFetchAllowPrivateNetwork())
	assert.False(t, daemonHost(cfg).AllowPrivateFetch)

	t.Setenv("RELIANT_FETCH_ALLOW_PRIVATE_NETWORK", "true")
	cfg, err = loadDaemonConfig(daemonCommandWithArgs(t, "start"))
	require.NoError(t, err)
	assert.True(t, cfg.GetFetchAllowPrivateNetwork())
	assert.True(t, daemonHost(cfg).AllowPrivateFetch)
}

// The daemon's egress ceiling is configurable and unset means the daemon's
// own defaults (0 reaches daemonruntime as "default").
func TestDaemonEgressLimitsAreConfigurable(t *testing.T) {
	envs := map[string]string{
		"RELIANT_DAEMON_EGRESS_USER_PER_MINUTE":     "300",
		"RELIANT_DAEMON_EGRESS_USER_BURST":          "40",
		"RELIANT_DAEMON_EGRESS_USER_MAX_CONCURRENT": "12",
		"RELIANT_DAEMON_EGRESS_HOST_MAX_CONCURRENT": "9",
	}
	for name := range envs {
		t.Setenv(name, "")
		require.NoError(t, os.Unsetenv(name))
	}
	cfg, err := loadDaemonConfig(daemonCommandWithArgs(t, "start"))
	require.NoError(t, err)
	assert.Zero(t, daemonHost(cfg).Egress.UserPerMinute)
	assert.Zero(t, daemonHost(cfg).Egress.HostMaxConcurrent)

	for name, v := range envs {
		t.Setenv(name, v)
	}
	cfg, err = loadDaemonConfig(daemonCommandWithArgs(t, "start"))
	require.NoError(t, err)
	got := daemonHost(cfg).Egress
	assert.Equal(t, 300, got.UserPerMinute)
	assert.Equal(t, 40, got.UserBurst)
	assert.Equal(t, 12, got.UserMaxConcurrent)
	assert.Equal(t, 9, got.HostMaxConcurrent)

	t.Setenv("RELIANT_DAEMON_EGRESS_USER_PER_MINUTE", "-1")
	_, err = loadDaemonConfig(daemonCommandWithArgs(t, "start"))
	require.Error(t, err, "a negative limit is refused at startup, like any other bad setting")
}

// `daemon start --label` declares the machine's durable labels: repeatable
// and comma-separated, it replaces RELIANT_DAEMON_LABELS, and a bad label is
// refused while the flags are parsed, before the daemon does anything.
func TestDaemonStartMachineLabels(t *testing.T) {
	t.Setenv("RELIANT_DAEMON_LABELS", "")
	require.NoError(t, os.Unsetenv("RELIANT_DAEMON_LABELS"))

	resolve := func(args ...string) (map[string]string, error) {
		cmd := daemonCommandWithArgs(t, "start", args...)
		cfg, err := loadDaemonConfig(cmd)
		if err != nil {
			return nil, err
		}
		return daemonMachineLabels(cmd, cfg, cmd.Flags().Lookup("label").Value.(*usercmd.LabelsFlag))
	}

	got, err := resolve()
	require.NoError(t, err)
	assert.Nil(t, got, "no flag and no config declares nothing")

	got, err = resolve("--label", "pool=pipeline", "--label", "gate=yes,size=2xl")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"pool": "pipeline", "gate": "yes", "size": "2xl"}, got)

	t.Setenv("RELIANT_DAEMON_LABELS", "pool=gate,team=ci")
	got, err = resolve()
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"pool": "gate", "team": "ci"}, got)
	got, err = resolve("--label", "pool=pipeline")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"pool": "pipeline"}, got, "the flag replaces the env list")

	t.Setenv("RELIANT_DAEMON_LABELS", "")

	for _, bad := range []string{"pool", "Pool=pipeline", "pool=pipeline,gate"} {
		cmd, _, err := NewRootCmd().Find([]string{"daemon", "start"})
		require.NoError(t, err)
		err = cmd.ParseFlags([]string{"--label", bad})
		require.Error(t, err, bad)
		assert.Contains(t, err.Error(), "--label", bad)
	}
}

// Only the label list in effect is checked: an invalid env/config list that
// --label replaces does not stop the daemon, and with no --label it does.
func TestDaemonStartLabelsCheckOnlyTheListInEffect(t *testing.T) {
	resolve := func(args ...string) (map[string]string, error) {
		cmd := daemonCommandWithArgs(t, "start", args...)
		cfg, err := loadDaemonConfig(cmd)
		if err != nil {
			return nil, err
		}
		return daemonMachineLabels(cmd, cfg, cmd.Flags().Lookup("label").Value.(*usercmd.LabelsFlag))
	}
	for _, bad := range []string{"Pool=x", "pool", "pool=pipeline,gate"} {
		t.Run(bad, func(t *testing.T) {
			t.Setenv("RELIANT_DAEMON_LABELS", bad)

			got, err := resolve("--label", "pool=pipeline")
			require.NoError(t, err, "--label replaces the invalid env list")
			assert.Equal(t, map[string]string{"pool": "pipeline"}, got)

			_, err = resolve()
			require.Error(t, err, "the invalid env list is in effect without --label")
			assert.Contains(t, err.Error(), "RELIANT_DAEMON_LABELS")
		})
	}
}

// The same through `daemon start` itself: with an invalid env list and no
// --label it stops before doing anything, naming the setting.
func TestDaemonStartRefusesInvalidConfiguredLabels(t *testing.T) {
	t.Setenv("RELIANT_DAEMON_LABELS", "Pool=x")
	_, err := executeRoot(t, "daemon", "start", "--data-dir", t.TempDir())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "RELIANT_DAEMON_LABELS")
}
