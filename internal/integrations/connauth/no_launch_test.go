// Copyright (c) 2025 Reliant Labs
package connauth_test

import (
	"context"

	"github.com/reliant-labs/reliant/internal/authz"
)

// noLaunch is ctx for a test that runs a tool itself: no run's launch limits
// it (authz.WithNoLaunch).
func noLaunch(ctx context.Context) context.Context {
	return authz.WithNoLaunch(ctx, "a test runs the tool itself")
}
