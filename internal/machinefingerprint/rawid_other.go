// Copyright (c) 2025 Reliant Labs
//go:build !darwin && !linux && !windows

package machinefingerprint

// readRawMachineID has no source on this OS, so the daemon reports no
// fingerprint and keeps the hostname fallback.
func readRawMachineID() string {
	return ""
}
