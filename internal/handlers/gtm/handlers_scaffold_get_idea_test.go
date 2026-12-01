// yours: scaffolded once, never touched again — forge will not overwrite this file.
// ONE RPC PER FILE, no package-level identifiers, so two RPCs' owners never collide; CRUD RPCs are
// tested in handlers_crud_test.go.
package gtm_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/tdd"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
	gtm "github.com/reliant-labs/reliant/internal/handlers/gtm"
)

// GetIdea is deprecated (ideas are folded into strategies): Unimplemented
// for a caller GTM admits, the bare NotFound for anyone else.
func TestGetIdea_Generated(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.GetIdeaRequest, pb.GetIdeaResponse]{
		{
			Name: "an admitted caller gets Unimplemented",
			Req:  connect.NewRequest(&pb.GetIdeaRequest{OrgId: testOrg, Id: "i1"}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.GetIdeaFunc = func(context.Context, gtmsvc.Actor, gtmsvc.GetIdeaInput) (gtmsvc.Idea, error) {
					return gtmsvc.Idea{ID: "i1"}, nil
				}
			},
		},
		{
			Name: "a caller GTM refuses gets NotFound",
			Req:  connect.NewRequest(&pb.GetIdeaRequest{OrgId: testOrg, Id: "i1"}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.GetIdeaFunc = func(context.Context, gtmsvc.Actor, gtmsvc.GetIdeaInput) (gtmsvc.Idea, error) {
					return gtmsvc.Idea{}, gtmsvc.ErrNotFound
				}
			},
			WantErr: connect.CodeNotFound,
		},
	}, svc.GetIdea)
}
