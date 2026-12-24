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

	"github.com/reliant-labs/reliant/internal/cputier"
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
	for _, k := range []string{"RELIANT_DISK_RECLAIM_AT", "RELIANT_DISK_REFUSE_AT", "RELIANT_HEAVY_COMMANDS", "RELIANT_HEAVY_SHARE", "RELIANT_HEAVY_CPU_WEIGHT", "RELIANT_HEAVY_MEMORY_HIGH", "RELIANT_COMMAND_THREADS", "RELIANT_BACKGROUND_IDLE_REAP", "RELIANT_GO_TREE_CACHE", "RELIANT_COMMANDS_MEMORY_HIGH", "RELIANT_DAEMON_MEMORY_MIN", "RELIANT_CPU_TIERS"} {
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

// cpu_tiers reaches the limiter: unset or off is no tiers (the behaviour
// before them), "on" the recommended weights, a list its weights, and one
// that does not parse is no tiers rather than a daemon that will not start.
func TestDaemonGuards_CPUTiers(t *testing.T) {
	assert.Nil(t, guardsFor(t, nil).CPUTiers)
	assert.Nil(t, guardsFor(t, map[string]string{"RELIANT_CPU_TIERS": "off"}).CPUTiers)
	assert.Equal(t, cputier.Recommended, guardsFor(t, map[string]string{"RELIANT_CPU_TIERS": "on"}).CPUTiers)
	assert.Equal(t, cputier.Weights{"gate": 2500, "pr": 600, "default": 100},
		guardsFor(t, map[string]string{"RELIANT_CPU_TIERS": "gate=2500,pr=600"}).CPUTiers)
	assert.Nil(t, guardsFor(t, map[string]string{"RELIANT_CPU_TIERS": "gate=lots"}).CPUTiers)
}

func TestDaemonGuards_MemoryBounds(t *testing.T) {
	for _, tt := range []struct {
		name, high, min string
		want            proctree.MemoryBounds
	}{
		{name: "defaults"},
		{name: "explicit", high: "24GiB", min: "512MiB", want: proctree.MemoryBounds{CommandsHigh: 24 << 30, DaemonMin: 512 << 20}},
		{name: "off", high: "off", min: "off", want: proctree.MemoryBounds{CommandsHigh: -1, DaemonMin: -1}},
		{name: "invalid high", high: "lots", min: "1GiB", want: proctree.MemoryBounds{DaemonMin: 1 << 30}},
		{name: "invalid min", high: "8GiB", min: "lots", want: proctree.MemoryBounds{CommandsHigh: 8 << 30}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			g := guardsFor(t, map[string]string{
				"RELIANT_COMMANDS_MEMORY_HIGH": tt.high,
				"RELIANT_DAEMON_MEMORY_MIN":    tt.min,
			})
			assert.Equal(t, tt.want, g.Memory)
		})
	}
}

// go_tree_cache reaches the runtime as set: unset leaves the per-tree Go
// cache overlays on, "off" turns them off (proctree, gotreecache.go).
func TestDaemonGuards_GoTreeCache(t *testing.T) {
	assert.Empty(t, guardsFor(t, nil).GoTreeCache)
	assert.Equal(t, "off", guardsFor(t, map[string]string{"RELIANT_GO_TREE_CACHE": "off"}).GoTreeCache)
}

// The env var a command at its thread limit is told to raise is the one
// command_threads reads.
func TestDaemonGuards_CommandThreads(t *testing.T) {
	g := guardsFor(t, map[string]string{"RELIANT_COMMAND_THREADS": "4096"})
	assert.Equal(t, 4096, g.CommandThreads)
	assert.Contains(t, proctree.CommandThreadsSetting, "command_threads")
	assert.Contains(t, proctree.CommandThreadsSetting, "RELIANT_COMMAND_THREADS")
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
