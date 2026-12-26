// Copyright (c) 2026 Reliant Labs

package stallwatch

import (
	"github.com/reliant-labs/reliant/internal/cgroupmem"
	"github.com/reliant-labs/reliant/internal/machinehealth"
)

// ReadProc reads the machine's pressure from procRoot ("/proc"), its memory,
// and what its commands have left of the limit on their cgroup, commands (""
// for none). A machine without PSI reads as Pressure{}.
func ReadProc(procRoot, commands string) func() Pressure {
	return func() Pressure {
		var p Pressure
		some, full, ok := machinehealth.Pressure(procRoot, "memory")
		if !ok {
			return Pressure{}
		}
		p.OK = true
		p.MemorySome, p.MemoryFull = some, max(full, 0)
		if some, full, ok := machinehealth.Pressure(procRoot, "io"); ok {
			p.IOSome, p.IOFull = some, max(full, 0)
		}
		if some, _, ok := machinehealth.Pressure(procRoot, "cpu"); ok {
			p.CPUSome = some
		}
		if p.MemoryFull < ThrashOff {
			return p
		}
		if total, available, ok := cgroupmem.MachineMemory(); ok {
			p.Machine = Memory{Total: total, Available: available}
		}
		if high, left, ok := cgroupmem.NewReader(commands).UnderHigh(); ok {
			p.Commands = Memory{Total: high, Available: left}
		}
		return p
	}
}
