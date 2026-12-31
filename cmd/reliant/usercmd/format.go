// Copyright (c) 2025 Reliant Labs
package usercmd

import "strings"

// orDash is s, or "-" for a table cell with nothing in it.
func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}
