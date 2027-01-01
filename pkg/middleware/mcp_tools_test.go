package middleware

import "testing"

func TestMCPToolsZeroServicesExposesNoTools(t *testing.T) {
	t.Parallel()

	// This app opts no services into MCP; its committed registry must fail closed.
	if tools := MCPTools(); len(tools) != 0 {
		t.Fatalf("zero-service MCP registry exposes %d tools, want 0", len(tools))
	}
}
