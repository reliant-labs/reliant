// Copyright (c) 2026 Reliant Labs
package cmd

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/kcleval"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/store"
)

// TestLedgerRetentionDefaultReachesTheWorker pins the deployed ledger
// retention end to end: a WorkerConfig that leaves the retention settings
// unset must project RELIANT_WORKER_CHAT_UPDATE_RETENTION and
// RELIANT_WORKER_STEP_EXECUTION_RETENTION as "0s" (deletion off) and the start
// delay as "1h", the rows an hour as "500000", and
// RELIANT_WORKER_RUN_EVENT_LOG_RETENTION as "2160h" (on),
// into the worker's env through config_gen.workloadEnvMap, and
// explicit settings must reach it as written; the worker config loaded from
// that env must parse to those values. The retention loop's own tests take
// durations directly, so without this a dropped env-map entry, or a default
// that enabled deletion, would ship unnoticed.
func TestLedgerRetentionDefaultReachesTheWorker(t *testing.T) {
	testkit.Slow(t, "evaluates deploy/kcl through `forge env kcl eval`",
		testkit.Inputs("deploy/kcl/**"))

	const fixture = "deploy/kcl/testdata/ledger_retention_default.k"
	project := kcleval.Options{ProjectDir: "../../..", Binary: pinnedForge(t)}
	names := []string{
		"RELIANT_WORKER_CHAT_UPDATE_RETENTION",
		"RELIANT_WORKER_STEP_EXECUTION_RETENTION",
		"RELIANT_WORKER_LEDGER_RETENTION_START_DELAY",
		"RELIANT_WORKER_NODE_OBSERVATION_RETENTION",
		"RELIANT_WORKER_RUN_EVENT_LOG_RETENTION",
		"RELIANT_WORKER_LEDGER_RETENTION_ROWS_PER_HOUR",
	}
	for _, tc := range []struct {
		selector                              string
		want                                  map[string]string
		chats, steps, startWait, observations time.Duration
		runLog                                time.Duration
		rowsPerHour                           int32
	}{
		// Run event log retention is on by default, at the pinned
		// catalog's retention (store.CatalogSnapshotRetention).
		{"default_worker", map[string]string{names[0]: "0s", names[1]: "0s", names[2]: "1h", names[3]: "0s", names[4]: "2160h", names[5]: "500000"}, 0, 0, time.Hour, 0, store.CatalogSnapshotRetention, 500_000},
		{"enabled_worker", map[string]string{names[0]: "720h", names[1]: "2160h", names[2]: "0s", names[3]: "4320h", names[4]: "0s", names[5]: "0"}, 720 * time.Hour, 2160 * time.Hour, 0, 4320 * time.Hour, 0, 0},
	} {
		t.Run(tc.selector, func(t *testing.T) {
			var env map[string]any
			require.NoError(t, kclSelect(fixture, tc.selector, &env, project))
			for name, want := range tc.want {
				got, ok := env[name]
				require.True(t, ok, "the projected env has no %s: %v", name, env)
				require.Equal(t, want, fmt.Sprint(got), name)
			}

			// Load the worker config from the variables as projected.
			for _, name := range names {
				t.Setenv(name, "")
				require.NoError(t, os.Unsetenv(name))
				t.Setenv(name, fmt.Sprint(env[name]))
			}
			worker, err := config.LoadWorkerConfig(findServerCmd(t, "worker"))
			require.NoError(t, err)
			require.Equal(t, tc.chats, worker.GetChatUpdateRetention().AsDuration())
			require.Equal(t, tc.steps, worker.GetStepExecutionRetention().AsDuration())
			require.Equal(t, tc.startWait, worker.GetLedgerRetentionStartDelay().AsDuration())
			require.Equal(t, tc.observations, worker.GetNodeObservationRetention().AsDuration())
			require.Equal(t, tc.runLog, worker.GetRunEventLogRetention().AsDuration())
			require.Equal(t, tc.rowsPerHour, worker.GetLedgerRetentionRowsPerHour())
		})
	}
}
