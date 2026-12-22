// yours: scaffolded once, never touched again — forge will not overwrite this file.
// Rename it freely once it holds real tests (e.g. to rpc_list_light_tools_test.go, beside the handler), or delete it:
// .forge/scaffolded/ records that forge wrote it, so forge never writes it again, even if ListLightTools is re-stubbed.
// ONE RPC PER FILE, no package-level identifiers, so two RPCs' owners never collide; CRUD RPCs are
// tested in handlers_crud_test.go.
// TestListLightTools_Generated: rows for `tdd.RunRPCCases`. The scaffold row is SELF-DESTRUCTING: it matches only
// forge's stub sentinel (not a bare CodeUnimplemented), so it fails once you implement ListLightTools —
// replace it then with Check / WantErr rows. Depth: `forge skill load testing/patterns`.
package light_tool_test

import (
	"testing"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/tdd"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"

	light_tool "github.com/reliant-labs/reliant/internal/handlers/light_tool"
)

// TestListLightTools_Generated runs the canonical scaffold rows for ListLightTools.
// Add more rows by appending tdd.RPCCase entries — never write a new
// Test<X> function for what is really a new row in this table.
func TestListLightTools_Generated(t *testing.T) {
	t.Parallel()

	// light_tool.NewTestLightTool (helpers_gen_test.go) returns the
	// light_tool *Service wired with stubbed dependencies. Override one
	// with light_tool.WithLightToolDeps(...), or per-row via Case.Setup.
	svc := light_tool.NewTestLightTool(t)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.ListLightToolsRequest, pb.ListLightToolsResponse]{
		{
			Name: "unimplemented_scaffold", // delete this row once you implement ListLightTools; it only asserts nobody has
			Req:  connect.NewRequest(&pb.ListLightToolsRequest{}),
			Ctx:  light_tool.AuthedContext(t), // authenticated test claims (UserID "test-user", role "admin")
			// replace with Check: func(t *testing.T, resp *connect.Response[pb.ListLightToolsResponse]) {...}, or WantErr: connect.CodeInvalidArgument
			WantScaffoldStub: true,
		},
	}, svc.ListLightTools)
}
