// yours: scaffolded once, never touched again — forge will not overwrite this file.
// Rename it freely once it holds real tests (e.g. to rpc_create_project_group_test.go, beside the handler), or delete it:
// .forge/scaffolded/ records that forge wrote it, so forge never writes it again, even if CreateProjectGroup is re-stubbed.
// ONE RPC PER FILE, no package-level identifiers, so two RPCs' owners never collide; CRUD RPCs are
// tested in handlers_crud_test.go.
// TestCreateProjectGroup_Generated: rows for `tdd.RunRPCCases`. The scaffold row is SELF-DESTRUCTING: it matches only
// forge's stub sentinel (not a bare CodeUnimplemented), so it fails once you implement CreateProjectGroup —
// replace it then with Check / WantErr rows. Depth: `forge skill load testing/patterns`.
package project_group_test

import (
	"testing"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/tdd"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"

	project_group "github.com/reliant-labs/reliant/internal/handlers/project_group"
)

// TestCreateProjectGroup_Generated runs the canonical scaffold rows for CreateProjectGroup.
// Add more rows by appending tdd.RPCCase entries — never write a new
// Test<X> function for what is really a new row in this table.
func TestCreateProjectGroup_Generated(t *testing.T) {
	t.Parallel()

	// project_group.NewTestProjectGroup (helpers_gen_test.go) returns the
	// project_group *Service wired with stubbed dependencies. Override one
	// with project_group.WithProjectGroupDeps(...), or per-row via Case.Setup.
	svc := project_group.NewTestProjectGroup(t)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.CreateProjectGroupRequest, pb.CreateProjectGroupResponse]{
		{
			Name: "unimplemented_scaffold", // delete this row once you implement CreateProjectGroup; it only asserts nobody has
			Req:  connect.NewRequest(&pb.CreateProjectGroupRequest{}),
			Ctx:  project_group.AuthedContext(t), // authenticated test claims (UserID "test-user", role "admin")
			// replace with Check: func(t *testing.T, resp *connect.Response[pb.CreateProjectGroupResponse]) {...}, or WantErr: connect.CodeInvalidArgument
			WantScaffoldStub: true,
		},
	}, svc.CreateProjectGroup)
}
