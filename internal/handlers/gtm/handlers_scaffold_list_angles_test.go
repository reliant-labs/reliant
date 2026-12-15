// yours: scaffolded once, never touched again — forge will not overwrite this file.
// ONE RPC PER FILE, no package-level identifiers, so two RPCs' owners never collide; CRUD RPCs are
// tested in handlers_crud_test.go.
package gtm_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"

	"github.com/reliant-labs/forge/pkg/tdd"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
	gtm "github.com/reliant-labs/reliant/internal/handlers/gtm"
)

func TestListAngles_Generated(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.ListAnglesRequest, pb.ListAnglesResponse]{
		{
			Name: "the domain's order (by key) is kept, with each angle's proof facts",
			Req:  connect.NewRequest(&pb.ListAnglesRequest{OrgId: testOrg, Status: pb.GtmAngleStatus_GTM_ANGLE_STATUS_ACTIVE.Enum()}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.ListAnglesFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.ListAnglesInput) ([]gtmsvc.Angle, error) {
					asPerson(t, a)
					assert.Equal(t, gtmsvc.AngleActive, in.Status)
					return []gtmsvc.Angle{
						{ID: "a2", Key: "alpha", Status: gtmsvc.AngleActive},
						{ID: "a1", Key: "beta", Status: gtmsvc.AngleActive, Proofs: []gtmsvc.AngleProof{{ClaimID: "c1", Text: "t", Status: gtmsvc.ClaimUnverified}}},
					}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.ListAnglesResponse]) {
				angles := resp.Msg.GetAngles()
				assert.Equal(t, []string{"alpha", "beta"}, []string{angles[0].GetKey(), angles[1].GetKey()})
				assert.Equal(t, "GTM_CLAIM_STATUS_UNVERIFIED", angles[1].GetProofs()[0].GetStatus())
			},
		},
	}, svc.ListAngles)
}
