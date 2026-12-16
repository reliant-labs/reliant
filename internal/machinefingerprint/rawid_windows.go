// Copyright (c) 2025 Reliant Labs
//go:build windows

package machinefingerprint

import (
	"golang.org/x/sys/windows/registry"
)

// readRawMachineID is the MachineGuid Windows writes at install, or "".
// WOW64_64KEY reads the 64-bit view from a 32-bit build too, where the value
// lives.
func readRawMachineID() string {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Cryptography`, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return ""
	}
	defer key.Close()
	guid, _, err := key.GetStringValue("MachineGuid")
	if err != nil {
		return ""
	}
	return guid
}
