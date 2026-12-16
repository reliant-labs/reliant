// Copyright (c) 2025 Reliant Labs
//go:build linux

package machinefingerprint

import (
	"os"
	"strings"
)

// machineIDFiles are where systemd and D-Bus keep the machine id, in the
// order systemd documents them.
var machineIDFiles = []string{"/etc/machine-id", "/var/lib/dbus/machine-id"}

// readRawMachineID is the first non-empty machine id file, or "".
func readRawMachineID() string {
	for _, path := range machineIDFiles {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		if id := strings.TrimSpace(string(data)); id != "" {
			return id
		}
	}
	return ""
}
