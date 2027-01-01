package testcapture

import (
	"os"

	"github.com/reliant-labs/forge/pkg/testreport"
)

// usageOf is what the exited process and the descendants it waited for cost:
// CPU time on every OS, peak RSS where the OS reports it (maxRSSKB). nil
// when the process never ran.
func usageOf(ps *os.ProcessState) *testreport.LaneResources {
	if ps == nil {
		return nil
	}
	return &testreport.LaneResources{
		CPUUserMS:   ps.UserTime().Milliseconds(),
		CPUSystemMS: ps.SystemTime().Milliseconds(),
		MaxRSSKB:    maxRSSKB(ps),
	}
}

// addUsage is a and b as one command's: CPU summed, the larger peak kept.
func addUsage(a, b *testreport.LaneResources) *testreport.LaneResources {
	switch {
	case a == nil:
		return b
	case b == nil:
		return a
	}
	return &testreport.LaneResources{
		CPUUserMS:   a.CPUUserMS + b.CPUUserMS,
		CPUSystemMS: a.CPUSystemMS + b.CPUSystemMS,
		MaxRSSKB:    max(a.MaxRSSKB, b.MaxRSSKB),
	}
}
