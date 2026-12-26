// Copyright (c) 2026 Reliant Labs

package stallwatch

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

var t0 = time.Date(2026, 12, 15, 4, 51, 40, 0, time.UTC)

// ovh-build-1 at 04:51:40, 2026-12-15: the daemon logged nothing for 230s.
var thrashing = Pressure{OK: true, MemorySome: 88, MemoryFull: 86, IOSome: 82, CPUSome: 58,
	Machine: Memory{Total: 126 * gib, Available: 4 * gib}, Commands: Memory{Total: 107 * gib, Available: 20 * gib}}

const gib = uint64(1) << 30

func TestALateTickIsAStallWithItsCause(t *testing.T) {
	var heard []Stall
	w := New(Config{Read: func() Pressure { return thrashing }, OnStall: func(s Stall) { heard = append(heard, s) }})

	w.tick(t0, t0.Add(time.Second)) // on time
	assert.Empty(t, heard)
	w.tick(t0, t0.Add(231*time.Second))
	require.Len(t, heard, 1)
	assert.Equal(t, t0, heard[0].At)
	assert.Equal(t, 231*time.Second, heard[0].Duration)
	assert.Equal(t, 1, heard[0].N)
	assert.Equal(t, "memory", heard[0].Cause())
	assert.Contains(t, heard[0].Explain(), "frozen for 3m51s by a machine out of memory")

	last, count, ok := w.Last()
	require.True(t, ok)
	assert.Equal(t, 1, count)
	assert.Equal(t, heard[0], last)

	_, recent := w.Recent(t0.Add(231*time.Second+time.Minute), 5*time.Minute)
	assert.True(t, recent)
	_, recent = w.Recent(t0.Add(231*time.Second+10*time.Minute), 5*time.Minute)
	assert.False(t, recent)
}

// A freeze with memory to spare does not blame a machine out of memory.
func TestAMemoryStallWithMemoryToSpareSaysSo(t *testing.T) {
	for name, machine := range map[string]Memory{"spare": {Total: 126 * gib, Available: 69 * gib}, "unknown": {}} {
		got := Stall{Duration: 20 * time.Second, Pressure: Pressure{OK: true, MemoryFull: 25, Machine: machine}}.Explain()
		assert.Contains(t, got, "frozen for 20s while tasks on the machine waited for memory", name)
		assert.NotContains(t, got, "out of memory", name)
	}
}

func TestStallCauses(t *testing.T) {
	assert.Equal(t, "unknown", Pressure{}.Cause(), "no PSI: macOS, Windows")
	assert.Equal(t, "io", Pressure{OK: true, IOFull: 30}.Cause())
	assert.Equal(t, "cpu", Pressure{OK: true, CPUSome: 90}.Cause())
	assert.Equal(t, "unknown", Pressure{OK: true, CPUSome: 10}.Cause())
	assert.Contains(t, Stall{Duration: 40 * time.Second}.Explain(), "paused, asleep or overloaded")
}

// The machine turns degraded past ThrashOn and back only below ThrashOff, and
// each change is heard once.
func TestThrashingDegradesTheMachine(t *testing.T) {
	p := Pressure{OK: true}
	changes := 0
	w := New(Config{Read: func() Pressure { return p }, OnHealth: func() { changes++ }})
	tick := func() { w.tick(t0, t0.Add(time.Second)) }

	tick()
	assert.Equal(t, reliantv1.MachineHealthState_MACHINE_HEALTH_STATE_OK, w.Health().GetState())
	p = thrashing
	tick()
	h := w.Health()
	assert.Equal(t, reliantv1.MachineHealthState_MACHINE_HEALTH_STATE_DEGRADED, h.GetState())
	assert.Equal(t, CodeMemoryThrashing, h.GetCode())
	assert.Contains(t, h.GetReason(), "86% of the last minute")
	p.MemoryFull = 10 // between the two: stays degraded
	tick()
	assert.Equal(t, reliantv1.MachineHealthState_MACHINE_HEALTH_STATE_DEGRADED, w.Health().GetState())
	p.MemoryFull = 2
	tick()
	assert.Equal(t, reliantv1.MachineHealthState_MACHINE_HEALTH_STATE_OK, w.Health().GetState())
	assert.Equal(t, 2, changes)

	assert.Nil(t, New(Config{}).Health(), "no PSI: nothing to report")
	var nilW *Watcher
	assert.Nil(t, nilW.Health())
}

// ovh-build-1, 2026-12-24: one merge gate stuck at its own limit made every
// chat say the machine was out of memory, with 69 of its 126 GiB available.
// The machine is degraded only when it, or the limit its commands share, is
// nearly used up; and says which.
func TestTheVerdictNamesWhatIsShort(t *testing.T) {
	p := Pressure{OK: true, MemoryFull: 25, Machine: Memory{Total: 126 * gib, Available: 69 * gib}, Commands: Memory{Total: 107 * gib, Available: 50 * gib}}
	changes := 0
	w := New(Config{Read: func() Pressure { return p }, OnHealth: func() { changes++ }})
	verdict := func() string { w.tick(t0, t0.Add(time.Second)); return w.Health().GetCode() }

	assert.Empty(t, verdict(), "one command stuck at a limit of its own")
	assert.Equal(t, reliantv1.MachineHealthState_MACHINE_HEALTH_STATE_OK, w.Health().GetState())
	assert.Zero(t, changes)

	p.Commands.Available = 5 * gib
	assert.Equal(t, CodeCommandsMemoryLimit, verdict())
	assert.Contains(t, w.Health().GetReason(), "107.0 GiB of memory Reliant lets them share")
	assert.Contains(t, w.Health().GetReason(), "the machine itself still has memory")
	assert.NotContains(t, w.Health().GetReason(), "out of memory")
	p.Commands.Available = 13 * gib
	assert.Equal(t, CodeCommandsMemoryLimit, verdict(), "a little more is not the end of it")

	p.Machine.Available = 10 * gib
	assert.Equal(t, CodeMemoryThrashing, verdict(), "the machine's own shortage comes first")
	assert.Contains(t, w.Health().GetReason(), "out of memory: 10.0 GiB of 126.0 GiB is available")
	p.Machine.Available, p.Commands.Available = 69*gib, 50*gib
	assert.Empty(t, verdict())
	assert.Equal(t, 3, changes)

	p.Machine, p.Commands = Memory{}, Memory{}
	assert.Empty(t, verdict(), "nothing known about the memory: no claim about it")
}

func TestMergeHealth(t *testing.T) {
	ok := &reliantv1.MachineHealth{State: reliantv1.MachineHealthState_MACHINE_HEALTH_STATE_OK}
	bad := &reliantv1.MachineHealth{State: reliantv1.MachineHealthState_MACHINE_HEALTH_STATE_DEGRADED, Code: CodeMemoryThrashing}
	assert.Nil(t, MergeHealth(nil, nil))
	assert.Equal(t, ok, MergeHealth(nil, ok))
	assert.Equal(t, bad, MergeHealth(ok, bad))
}

func TestReadProc(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "pressure"), 0o755))
	write := func(res, content string) {
		require.NoError(t, os.WriteFile(filepath.Join(root, "pressure", res), []byte(content), 0o644))
	}
	write("memory", "some avg10=55.80 avg60=88.22 avg300=70.79 total=1\nfull avg10=54.43 avg60=86.08 avg300=69.34 total=1\n")
	write("io", "some avg10=61.89 avg60=82.39 avg300=69.33 total=1\nfull avg10=0.00 avg60=0.02 avg300=0.20 total=1\n")
	write("cpu", "some avg10=78.53 avg60=80.15 avg300=72.66 total=1\n")

	commands := t.TempDir()
	for name, content := range map[string]string{"memory.high": "1000", "memory.current": "990", "memory.stat": "anon 700\ninactive_file 290"} {
		require.NoError(t, os.WriteFile(filepath.Join(commands, name), []byte(content+"\n"), 0o644))
	}

	p := ReadProc(root, commands)()
	assert.True(t, p.OK)
	assert.InDelta(t, 86.08, p.MemoryFull, 0.001)
	assert.InDelta(t, 82.39, p.IOSome, 0.001)
	assert.InDelta(t, 80.15, p.CPUSome, 0.001)
	assert.Equal(t, Memory{Total: 1000, Available: 300}, p.Commands)
	write("memory", "some avg10=0.00 avg60=9.00 avg300=0.00 total=1\nfull avg10=0.00 avg60=1.00 avg300=0.00 total=1\n")
	assert.Equal(t, Memory{}, ReadProc(root, commands)().Commands, "no stall: the memory is not read")
	assert.False(t, ReadProc(t.TempDir(), "")().OK)
}
