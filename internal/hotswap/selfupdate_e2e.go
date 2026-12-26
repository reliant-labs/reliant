// Copyright (c) 2026 Reliant Labs
//go:build selfupdate_e2e

package hotswap

import (
	"os"

	"github.com/reliant-labs/reliant/internal/hotswap/internal/stashwrite"
)

// The full variant of the daemon e2e/selfupdate runs: while the file the test
// names exists, a Stash is cut off after its first byte.
func init() {
	full := os.Getenv("SELFUPDATE_E2E_FULL_FILE") //nolint:forbidigo // the test's channel to its own build; not configuration
	write := stashwrite.Write
	limited := stashwrite.Limited(write, 1)
	stashwrite.Write = func(f *os.File, data []byte) (int, error) {
		if _, err := os.Stat(full); err == nil {
			return limited(f, data)
		}
		return write(f, data)
	}
}
