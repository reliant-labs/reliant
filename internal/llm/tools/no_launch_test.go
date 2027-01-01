// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"

	"github.com/reliant-labs/reliant/internal/authz"
)

// noLaunch is ctx for a test that runs a tool itself: no run's launch limits
// it (authz.WithNoLaunch). A context that says neither this nor how to read a
// launch is refused by the tools that ask.
func noLaunch(ctx context.Context) context.Context {
	return authz.WithNoLaunch(ctx, "a test runs the tool itself")
}
