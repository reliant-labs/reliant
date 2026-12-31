// yours: scaffolded once, never touched again — forge will not overwrite this file.
// Rename it freely once it holds real tests (e.g. to rpc_get_work_access_test.go, beside the handler), or delete it:
// .forge/scaffolded/ records that forge wrote it, so forge never writes it again, even if GetWorkAccess is re-stubbed.
// ONE RPC PER FILE, no package-level identifiers, so two RPCs' owners never collide; CRUD RPCs are
// tested in handlers_crud_test.go.
// TestGetWorkAccess_Generated: rows for `tdd.RunRPCCases`. The scaffold row is SELF-DESTRUCTING: it matches only
// forge's stub sentinel (not a bare CodeUnimplemented), so it fails once you implement GetWorkAccess —
// replace it then with Check / WantErr rows. Depth: `forge skill load testing/patterns`.
package work_test

import (
	"testing"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/tdd"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"

	work "github.com/reliant-labs/reliant/internal/handlers/work"
)

// TestGetWorkAccess_Generated runs the canonical scaffold rows for GetWorkAccess.
// Add more rows by appending tdd.RPCCase entries — never write a new
// Test<X> function for what is really a new row in this table.
func TestGetWorkAccess_Generated(t *testing.T) {
	t.Parallel()

	// work.NewTestWork (helpers_gen_test.go) returns the
	// work *Service wired with stubbed dependencies. Override one
	// with work.WithWorkDeps(...), or per-row via Case.Setup.
	svc := work.NewTestWork(t)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.GetWorkAccessRequest, pb.GetWorkAccessResponse]{
		{
			Name: "unimplemented_scaffold", // delete this row once you implement GetWorkAccess; it only asserts nobody has
			Req:  connect.NewRequest(&pb.GetWorkAccessRequest{}),
			Ctx:  work.AuthedContext(t), // authenticated test claims (UserID "test-user", role "admin")
			// replace with Check: func(t *testing.T, resp *connect.Response[pb.GetWorkAccessResponse]) {...}, or WantErr: connect.CodeInvalidArgument
			WantScaffoldStub: true,
		},
	}, svc.GetWorkAccess)
}
