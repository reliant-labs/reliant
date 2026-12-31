// Copyright (c) 2026 Reliant Labs

package controlplaneroutes

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/auth"
)

// oneKey is the keys of a server that holds one value; "" holds none.
func oneKey(t *testing.T, secret string) *auth.InternalServiceKeys {
	t.Helper()
	keys, err := auth.NewInternalServiceKeys(secret, "")
	require.NoError(t, err)
	return keys
}
