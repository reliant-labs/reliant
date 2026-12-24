// MCP tool registry — scaffolded once; yours to customize.

package middleware

import (
	"github.com/reliant-labs/forge/pkg/mcpkit"
)

// MCPTools returns the set of RPCs this app serves as MCP tools on /mcp, each
// called in process through the same interceptor chain as any other call.
//
// It is DERIVED, not maintained: an RPC is here because its proto says
//
//	rpc ListOrders(ListOrdersRequest) returns (ListOrdersResponse) {
//	  option idempotency_level = NO_SIDE_EFFECTS;
//	  option (forge.v1.method) = { mcp: true };
//	}
//
// (or its service sets mcp: true), and a mutating RPC only when it also says
// mcp_mutating: true. Descriptions are the RPCs' proto comments; the schemas
// are the protojson form of their messages, buf.validate rules included,
// projected by protoc-gen-connect-openapi at forge generate.
//
// Each service's tools are in its own mcp_tools_<service>_gen.go, which
// appends them here at package init, so the table is complete once this
// package is initialized (read it from a function, not from another
// package-level var of this package). One file per service is what lets two
// branches that opt different services in merge without a conflict.
func MCPTools() []mcpkit.Tool { return mcpTools }

var mcpTools = []mcpkit.Tool{}
