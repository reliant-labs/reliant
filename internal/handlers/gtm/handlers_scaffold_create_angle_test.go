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

func TestCreateAngle_Generated(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.CreateAngleRequest, pb.CreateAngleResponse]{
		{
			Name: "the fields pass through; unset status is DRAFT",
			Req: connect.NewRequest(&pb.CreateAngleRequest{
				OrgId: testOrg, Key: "own-infra", Name: "Own infra", AudienceMd: "Teams.",
				KeyPoints: []string{"Yours"}, Dos: []string{"Concrete"}, Donts: []string{"Hype"}, ClaimIds: []string{"c1"},
			}),
			Ctx: gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.CreateAngleFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.CreateAngleInput) (gtmsvc.Angle, error) {
					asPerson(t, a)
					assert.Equal(t, gtmsvc.CreateAngleInput{
						Key: "own-infra", Name: "Own infra", AudienceMD: "Teams.",
						KeyPoints: []string{"Yours"}, Dos: []string{"Concrete"}, Donts: []string{"Hype"}, ClaimIDs: []string{"c1"},
					}, in)
					return gtmsvc.Angle{ID: "a1", Key: in.Key, Status: gtmsvc.AngleDraft, Source: gtmsvc.AngleSourcePerson, Revision: 1}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.CreateAngleResponse]) {
				assert.Equal(t, pb.GtmAngleStatus_GTM_ANGLE_STATUS_DRAFT, resp.Msg.GetAngle().GetStatus())
				assert.Equal(t, pb.GtmAngleSource_GTM_ANGLE_SOURCE_PERSON, resp.Msg.GetAngle().GetSource())
			},
		},
		{
			Name: "an agent's non-DRAFT angle is PermissionDenied",
			Req: connect.NewRequest(&pb.CreateAngleRequest{
				OrgId: testOrg, Key: "own-infra", Name: "Own infra", Status: pb.GtmAngleStatus_GTM_ANGLE_STATUS_ACTIVE.Enum(),
			}),
			Ctx: gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.CreateAngleFunc = func(_ context.Context, _ gtmsvc.Actor, in gtmsvc.CreateAngleInput) (gtmsvc.Angle, error) {
					assert.Equal(t, gtmsvc.AngleActive, in.Status)
					return gtmsvc.Angle{}, &gtmsvc.PersonOnlyError{Action: "create an angle that is not a draft"}
				}
			},
			WantErr: connect.CodePermissionDenied,
		},
		{
			Name: "a key the org holds is AlreadyExists",
			Req:  connect.NewRequest(&pb.CreateAngleRequest{OrgId: testOrg, Key: "own-infra", Name: "Again"}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.CreateAngleFunc = func(context.Context, gtmsvc.Actor, gtmsvc.CreateAngleInput) (gtmsvc.Angle, error) {
					return gtmsvc.Angle{}, gtmsvc.ErrAngleExists
				}
			},
			WantErr: connect.CodeAlreadyExists,
		},
		{
			Name: "another org's claim is NotFound",
			Req:  connect.NewRequest(&pb.CreateAngleRequest{OrgId: testOrg, Key: "speed", Name: "Speed", ClaimIds: []string{"foreign"}}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.CreateAngleFunc = func(context.Context, gtmsvc.Actor, gtmsvc.CreateAngleInput) (gtmsvc.Angle, error) {
					return gtmsvc.Angle{}, &gtmsvc.LinkError{Field: "claim_ids", ID: "foreign"}
				}
			},
			WantErr: connect.CodeNotFound,
		},
	}, svc.CreateAngle)
}
