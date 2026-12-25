// Copyright (c) 2026 Reliant Labs
//go:build !linux

package heavyjob

import "errors"

// cgroupBounds has no cgroup to lower outside Linux: a slotted command runs
// at the weight and with the memory every other command has.
type cgroupBounds struct{}

func lowerBounds(bounds) *cgroupBounds { return &cgroupBounds{} }

func (*cgroupBounds) release() {}

// RaiseMemoryHigh has no cgroup to raise outside Linux.
func RaiseMemoryHigh(string, uint64, uint64) error { return errors.ErrUnsupported }
