// Copyright (c) 2026 Reliant Labs
//go:build selfupdate_e2e

package hotswap

import (
	"os"
	"slices"

	"github.com/reliant-labs/reliant/internal/hotswap/internal/stashwrite"
	"github.com/reliant-labs/reliant/internal/version"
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

// The older variant: the version the test names takes over no running tool
// calls, as the releases before #5119, and says so to the next image.
func init() {
	older := os.Getenv("SELFUPDATE_E2E_NO_CALLS_VERSION") //nolint:forbidigo // the test's channel to its own build; not configuration
	if older == version.Version {
		kinds = slices.DeleteFunc(slices.Clone(kinds), func(kind string) bool { return kind == KindCall })
	}
}
