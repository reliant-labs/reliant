// Copyright (c) 2025 Reliant Labs
//go:build darwin

package machinefingerprint

import (
	"context"
	"os/exec"
	"time"
)

// ioregTimeout bounds the one ioreg call; it answers in milliseconds.
const ioregTimeout = 5 * time.Second

// readRawMachineID is the hardware UUID macOS reports for the platform
// (IOPlatformUUID), or "" when ioreg cannot say.
func readRawMachineID() string {
	ctx, cancel := context.WithTimeout(context.Background(), ioregTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/sbin/ioreg", "-rd1", "-c", "IOPlatformExpertDevice").Output()
	if err != nil {
		return ""
	}
	return parseIOPlatformUUID(string(out))
}
