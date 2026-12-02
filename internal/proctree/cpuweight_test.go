// Copyright (c) 2026 Reliant Labs

package proctree

import "testing"

// A declared weight is clamped to the kernel's range; none declared, or the
// kernel's own default, writes nothing.
func TestCPUWeight(t *testing.T) {
	for _, c := range []struct{ in, want int }{
		{0, 0},
		{-5, 0},
		{KernelCPUWeight, 0},
		{600, 600},
		{1, 1},
		{25, 25},
		{20000, MaxCPUWeight},
	} {
		if got := CPUWeight(c.in); got != c.want {
			t.Errorf("CPUWeight(%d) = %d, want %d", c.in, got, c.want)
		}
	}
}
