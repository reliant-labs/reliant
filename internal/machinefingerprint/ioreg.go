// Copyright (c) 2025 Reliant Labs

package machinefingerprint

import "strings"

// parseIOPlatformUUID reads the IOPlatformUUID value out of
// `ioreg -rd1 -c IOPlatformExpertDevice` output, a line of the shape
//
//	"IOPlatformUUID" = "564D1E9B-7C52-5D8B-9F1E-0A2B3C4D5E6F"
//
// It is build-independent so its tests run on every OS.
func parseIOPlatformUUID(out string) string {
	for _, line := range strings.Split(out, "\n") {
		key, value, ok := strings.Cut(line, "=")
		if !ok || strings.Trim(strings.TrimSpace(key), `"`) != "IOPlatformUUID" {
			continue
		}
		return strings.Trim(strings.TrimSpace(value), `"`)
	}
	return ""
}
