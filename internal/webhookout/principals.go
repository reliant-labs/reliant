// Copyright (c) 2025 Reliant Labs
package webhookout

import (
	"context"

	"github.com/reliant-labs/reliant/internal/auth"
)

// AuthPrincipals is Principals from the request's credential
// (auth.IsServiceAccount).
type AuthPrincipals struct{}

// IsServiceAccount reports whether ctx acts as a service account.
func (AuthPrincipals) IsServiceAccount(ctx context.Context) bool { return auth.IsServiceAccount(ctx) }
