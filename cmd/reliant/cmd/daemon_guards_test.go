// Copyright (c) 2025 Reliant Labs
package cmd

import (
	"math"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/diskguard"
	"github.com/reliant-labs/reliant/internal/heavyjob"
	"github.com/reliant-labs/reliant/internal/llm/tools/shell"
	"github.com/reliant-labs/reliant/internal/proctree"
	"github.com/reliant-labs/reliant/internal/runenv"
	"github.com/reliant-labs/reliant/internal/toolexec/daemonruntime"
)

// guardsFor loads DaemonConfig the way `daemon start` does and returns the
// guard policy it hands the daemon runtime.
func guardsFor(t *testing.T, env map[string]string) daemonruntime.Guards {
	t.Helper()
	for _, k := range []string{"RELIANT_DISK_RECLAIM_AT", "RELIANT_DISK_REFUSE_AT", "RELIANT_HEAVY_COMMANDS", "RELIANT_HEAVY_SHARE", "RELIANT_HEAVY_CPU_WEIGHT", "RELIANT_HEAVY_MEMORY_HIGH", "RELIANT_COMMAND_THREADS", "RELIANT_COMMAND_CPU_WEIGHTS", "RELIANT_BACKGROUND_IDLE_REAP"} {
		t.Setenv(k, "")
	}
	for k, v := range env {
		t.Setenv(k, v)
	}
	runenv.ConfigureForTest(t, "")
	cmd, _, err := NewRootCmd().Find([]string{"daemon", "start"})
	require.NoError(t, err)
	require.NoError(t, cmd.ParseFlags(nil))
	dcfg, err := loadDaemonConfig(cmd)
	require.NoError(t, err)
	return daemonGuards(dcfg)
}

// The proto's heavy_commands default is the gate's own default: the two are
// one list written twice, and this is what keeps them one.
func TestDaemonGuards_DefaultHeavyCommandsAreTheGatesDefault(t *testing.T) {
	g := guardsFor(t, nil)
	assert.Equal(t, heavyjob.DefaultCommands, g.HeavyCommands)
	assert.Equal(t, diskguard.Config{}, g.Disk, "unset thresholds keep the guard's defaults")
	assert.Zero(t, g.HeavyShare, "an unset share is derived from the slot pool")
	assert.Zero(t, g.CommandThreads, "an unset thread limit is derived from the machine")
}

func TestDaemonGuards_HeavyShare(t *testing.T) {
	g := guardsFor(t, map[string]string{"RELIANT_HEAVY_SHARE": "6"})
	assert.Equal(t, 6, g.HeavyShare)
}

// heavy_cpu_weight and heavy_memory_high reach the gate: unset derives both,
// "off" bounds no memory, and a size that does not parse keeps the default
// rather than stopping the daemon.
func TestDaemonGuards_HeavyCPUWeightAndMemoryHigh(t *testing.T) {
	g := guardsFor(t, nil)
	assert.Zero(t, g.HeavyCPUWeight, "an unset weight is heavyjob.DefaultCPUWeight")
	assert.Zero(t, g.HeavyMemoryHigh, "an unset memory bound is derived from the slot pool")

	g = guardsFor(t, map[string]string{"RELIANT_HEAVY_CPU_WEIGHT": "100", "RELIANT_HEAVY_MEMORY_HIGH": "16GiB"})
	assert.Equal(t, 100, g.HeavyCPUWeight)
	assert.Equal(t, int64(16<<30), g.HeavyMemoryHigh)

	assert.Equal(t, int64(heavyjob.MemoryHighOff), guardsFor(t, map[string]string{"RELIANT_HEAVY_MEMORY_HIGH": "off"}).HeavyMemoryHigh)
	assert.Zero(t, guardsFor(t, map[string]string{"RELIANT_HEAVY_MEMORY_HIGH": "lots"}).HeavyMemoryHigh)
}

// The env var a command at its thread limit is told to raise is the one
// command_threads reads.
func TestDaemonGuards_CommandThreads(t *testing.T) {
	g := guardsFor(t, map[string]string{"RELIANT_COMMAND_THREADS": "4096"})
	assert.Equal(t, 4096, g.CommandThreads)
	assert.Contains(t, proctree.CommandThreadsSetting, "command_threads")
	assert.Contains(t, proctree.CommandThreadsSetting, "RELIANT_COMMAND_THREADS")
}

// command_cpu_weights reaches the limiter, read the way `daemon start` reads
// it: unset is no rule (every command at the kernel's weight), a comma-
// separated list is its rules, and a rule that does not parse is skipped
// without stopping the daemon or losing the others.
func TestDaemonGuards_CommandCPUWeights(t *testing.T) {
	assert.True(t, guardsFor(t, nil).CommandCPUWeights.Empty(), "unset: every command keeps the kernel's weight")

	g := guardsFor(t, map[string]string{"RELIANT_COMMAND_CPU_WEIGHTS": "workflow:pr=600,trigger:trg-1=800,workflow:rc-train=lots"})
	assert.Equal(t, 600, g.CommandCPUWeights.For(proctree.Owner{Workflow: "pr"}))
	assert.Equal(t, 800, g.CommandCPUWeights.For(proctree.Owner{Workflow: "pr", TriggerID: "trg-1"}))
	assert.Zero(t, g.CommandCPUWeights.For(proctree.Owner{Workflow: "rc-train"}), "the rule that does not parse is skipped")
	assert.Contains(t, proctree.CPUWeightsSetting, "RELIANT_COMMAND_CPU_WEIGHTS")
}

// background_idle_reap, loaded the way `daemon start` loads it, reaches the
// runtime's idle reaper: unset is the 4h default, a duration is that window,
// and an explicit 0 turns idle reaping off rather than reading as "unset".
func TestDaemonGuards_BackgroundIdleReap(t *testing.T) {
	assert.Equal(t, shell.DefaultIdleReap, guardsFor(t, nil).IdleReapWindow())
	assert.Equal(t, 4*time.Hour, shell.DefaultIdleReap, "the owner's window (2026-11-02)")
	assert.Equal(t, 90*time.Minute, guardsFor(t, map[string]string{"RELIANT_BACKGROUND_IDLE_REAP": "90m"}).IdleReapWindow())
	assert.Zero(t, guardsFor(t, map[string]string{"RELIANT_BACKGROUND_IDLE_REAP": "0"}).IdleReapWindow(), "0 is off")
	// The runtime's own zero value (an entry point that sets no Guards) is
	// the default, not off.
	assert.Equal(t, shell.DefaultIdleReap, daemonruntime.Guards{}.IdleReapWindow())
}

// What production daemons run with. Neither of the two ways a daemon is
// started outside dev overrides background_idle_reap, so both run the schema
// default:
//
//   - a workspace pod gets only the env control-plane's workspace operator
//     sets, which is none of the guard settings — pinned there by
//     TestWorkspacePodSetsNoDaemonGuardSetting
//     (control-plane internal/operators/workspace/daemon_guard_env_test.go);
//   - Electron spawns it with BackendManager.buildDaemonEnv, which sets none
//     either and passes on a value the user exported — pinned by
//     electron/test/backend-manager-instance-identity.test.js ("The daemon's environment").
//
// The default is written three times (the proto, the KCL schema rendered
// from it, and shell.DefaultIdleReap); this pins the rendered one to the
// runtime's, and TestDaemonGuards_BackgroundIdleReap pins what any value
// becomes once loaded.
func TestDaemonGuards_BackgroundIdleReapProductionDefault(t *testing.T) {
	schema, err := os.ReadFile(filepath.Join("..", "..", "..", "deploy", "kcl", "config_gen.k"))
	require.NoError(t, err)
	m := regexp.MustCompile(`(?m)^\s+background_idle_reap: str = "([^"]*)"$`).FindSubmatch(schema)
	require.NotNil(t, m, "config_gen.k's DaemonConfig declares background_idle_reap")
	rendered, err := time.ParseDuration(string(m[1]))
	require.NoError(t, err)
	assert.Equal(t, shell.DefaultIdleReap, rendered, "the KCL schema's default is the runtime's")
}

func TestDaemonGuards_HeavyCommandsReplaceOrClearTheDefault(t *testing.T) {
	g := guardsFor(t, map[string]string{"RELIANT_HEAVY_COMMANDS": "cargo build, bazel test* ,,"})
	assert.Equal(t, []string{"cargo build", "bazel test*"}, g.HeavyCommands)

	g = guardsFor(t, map[string]string{"RELIANT_HEAVY_COMMANDS": ","})
	require.NotNil(t, g.HeavyCommands, "an empty list must not read as the default")
	assert.Empty(t, g.HeavyCommands)
}

func TestDaemonGuards_DiskThresholds(t *testing.T) {
	g := guardsFor(t, map[string]string{"RELIANT_DISK_RECLAIM_AT": "85", "RELIANT_DISK_REFUSE_AT": "off"})
	assert.InDelta(t, 0.85, g.Disk.ReclaimAt, 1e-9)
	assert.True(t, math.IsInf(g.Disk.RefuseAt, 1))

	// A threshold the guard cannot read keeps its default; the daemon still
	// starts.
	g = guardsFor(t, map[string]string{"RELIANT_DISK_RECLAIM_AT": "ninety", "RELIANT_DISK_REFUSE_AT": "96%"})
	assert.Zero(t, g.Disk.ReclaimAt)
	assert.InDelta(t, 0.96, g.Disk.RefuseAt, 1e-9)
}
