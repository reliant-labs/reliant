// Copyright (c) 2026 Reliant Labs

package stallwatch

import "github.com/reliant-labs/reliant/internal/machinehealth"

// ReadProc reads the machine's pressure from procRoot ("/proc"); a machine
// without PSI reads as Pressure{}.
func ReadProc(procRoot string) func() Pressure {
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
		return p
	}
}
