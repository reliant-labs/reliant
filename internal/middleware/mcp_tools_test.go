package middleware_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	// Load Reliant's current RPC descriptors, as the API server does.
	_ "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/middleware"
)

func TestMCPToolsExcludesReliantRPCs(t *testing.T) {
	// Reliant serves its hand-written connector MCP endpoint, not its RPCs
	// as generated MCP tools. Opting an RPC in changes that security boundary.
	require.Empty(t, middleware.MCPTools(), "Reliant RPCs must not be exposed as generated MCP tools")
}
