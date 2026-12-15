// Copyright (c) 2025 Reliant Labs

package connections

import (
	"context"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/vault"
)

// RevokeConnection exposes the best-effort revoke Service.Delete runs, so a
// test can drive an mcp_oauth revoke directly.
func RevokeConnection(ctx context.Context, p *Provider, doer HTTPDoer, conn *core.Connection, token vault.Secret) {
	p.revokeConnection(ctx, doer, conn, token)
}
