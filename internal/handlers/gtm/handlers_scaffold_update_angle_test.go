// yours: scaffolded once, never touched again — forge will not overwrite this file.
// ONE RPC PER FILE, no package-level identifiers, so two RPCs' owners never collide; CRUD RPCs are
// tested in handlers_crud_test.go.
package gtm_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"google.golang.org/protobuf/proto"

	"github.com/reliant-labs/forge/pkg/tdd"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
	gtm "github.com/reliant-labs/reliant/internal/handlers/gtm"
)

func TestUpdateAngle_Generated(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.UpdateAngleRequest, pb.UpdateAngleResponse]{
		{
			Name: "a set list replaces (an empty one clears); unset fields are left alone",
			Req: connect.NewRequest(&pb.UpdateAngleRequest{
				OrgId: testOrg, Id: "a1", ExpectedRevision: 2, Name: proto.String("Speed"),
				KeyPoints: &pb.GtmVoiceStringList{Values: []string{"Fast"}}, ClaimIds: &pb.GtmVoiceStringList{},
			}),
			Ctx: gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.UpdateAngleFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.UpdateAngleInput) (gtmsvc.Angle, error) {
					asPerson(t, a)
					assert.Equal(t, "a1", in.ID)
					assert.Equal(t, "Speed", *in.Name)
					assert.Equal(t, []string{"Fast"}, *in.KeyPoints)
					if assert.NotNil(t, in.ClaimIDs) {
						assert.Empty(t, *in.ClaimIDs)
					}
					assert.Nil(t, in.Dos)
					assert.Nil(t, in.Donts)
					assert.Nil(t, in.AudienceMD)
					assert.Nil(t, in.Status)
					return gtmsvc.Angle{ID: "a1", Name: "Speed", Status: gtmsvc.AngleActive, Revision: 3,
						Proofs: []gtmsvc.AngleProof{{ClaimID: "c1", Text: "Fast", Status: gtmsvc.ClaimVerified}}}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.UpdateAngleResponse]) {
				a := resp.Msg.GetAngle()
				assert.Equal(t, pb.GtmAngleStatus_GTM_ANGLE_STATUS_ACTIVE, a.GetStatus())
				assert.Equal(t, "GTM_CLAIM_STATUS_VERIFIED", a.GetProofs()[0].GetStatus())
			},
		},
		{
			Name: "an agent activating is PermissionDenied",
			Req: connect.NewRequest(&pb.UpdateAngleRequest{
				OrgId: testOrg, Id: "a1", ExpectedRevision: 1, Status: pb.GtmAngleStatus_GTM_ANGLE_STATUS_ACTIVE.Enum(),
			}),
			Ctx: gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.UpdateAngleFunc = func(_ context.Context, _ gtmsvc.Actor, in gtmsvc.UpdateAngleInput) (gtmsvc.Angle, error) {
					assert.Equal(t, gtmsvc.AngleActive, *in.Status)
					return gtmsvc.Angle{}, &gtmsvc.PersonOnlyError{Action: "make an angle active"}
				}
			},
			WantErr: connect.CodePermissionDenied,
		},
	}, svc.UpdateAngle)
}
