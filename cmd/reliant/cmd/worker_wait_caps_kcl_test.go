// Copyright (c) 2026 Reliant Labs
package cmd

import (
	"fmt"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/kcleval"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/stretchr/testify/require"
)

// TestWorkerWaitCapsRenderAndLoad follows the deployment's typed KCL config
// through workerConfigEnvMap and root filtering into the actual process loader.
func TestWorkerWaitCapsRenderAndLoad(t *testing.T) {
	testkit.Slow(t, "evaluates deployment KCL with the pinned forge subprocess",
		testkit.Inputs("deploy/kcl/**"))
	project := kcleval.Options{ProjectDir: "../../..", Binary: pinnedForge(t)}
	for _, tc := range []struct {
		selector              string
		chat, org, conditions string
		timeout               string
	}{
		{"defaults", "5", "200", "10", "336h"},
		{"overrides", "7", "123", "4", "48h"},
	} {
		t.Run(tc.selector, func(t *testing.T) {
			var env map[string]any
			require.NoError(t, kclSelect("deploy/kcl/testdata/worker_wait_caps.k", tc.selector, &env, project))
			for key, want := range map[string]string{
				"RELIANT_WORKER_WAIT_MAX_OPEN_PER_CHAT": tc.chat,
				"RELIANT_WORKER_WAIT_MAX_OPEN_PER_ORG":  tc.org,
				"RELIANT_WORKER_WAIT_MAX_CONDITIONS":    tc.conditions,
				"RELIANT_WORKER_WAIT_MAX_TIMEOUT":       tc.timeout,
			} {
				require.Equal(t, want, env[key], "rendered %s", key)
				t.Setenv(key, env[key].(string))
			}
			cfg, err := config.LoadWorkerConfig(findServerCmd(t, "worker"))
			require.NoError(t, err)
			require.Equal(t, tc.chat, fmt.Sprint(cfg.GetWaitMaxOpenPerChat()))
			require.Equal(t, tc.org, fmt.Sprint(cfg.GetWaitMaxOpenPerOrg()))
			require.Equal(t, tc.conditions, fmt.Sprint(cfg.GetWaitMaxConditions()))
			wantTimeout, err := time.ParseDuration(tc.timeout)
			require.NoError(t, err)
			require.Equal(t, wantTimeout, cfg.GetWaitMaxTimeout().AsDuration())
		})
	}
}
