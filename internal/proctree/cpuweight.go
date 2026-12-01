// Copyright (c) 2026 Reliant Labs

package proctree

// KernelCPUWeight is cgroup v2's default cpu.weight, the one every command
// whose run declares none keeps.
const KernelCPUWeight = 100

// The bounds the kernel puts on cpu.weight.
const (
	MinCPUWeight = 1
	MaxCPUWeight = 10000
)

// CPUWeight is the cpu.weight a command's cgroup gets for a declared weight
// w: w clamped to the kernel's range, or 0 — nothing written, the kernel's
// 100 kept — when w is 0 (none declared) or the default itself.
//
// Why. cpu.weight divides only the CPU that commands contend for: an idle
// machine still gives every command all it asks for. On a saturated one a
// command at 600 gets six times the CPU of a sibling at 100. A machine that
// runs both agents' chats and a review pipeline (ovh-build-1, 2026-12-01: 3x
// oversubscribed, PR checks 1.9x slower than on an idle machine) lets the
// pipeline's checks finish near their uncontended speed while agents absorb
// the contention, and a pipeline machine can rank its release work above the
// pull requests it also checks. The weight is the run's: its root workflow
// declares it (placement.cpu_weight), and every command of the run — each
// thread, inline child and spawned sub-agent of it — carries it here
// (Owner.CPUWeight).
func CPUWeight(w int) int {
	if w <= 0 || w == KernelCPUWeight {
		return 0
	}
	return min(max(w, MinCPUWeight), MaxCPUWeight)
}
