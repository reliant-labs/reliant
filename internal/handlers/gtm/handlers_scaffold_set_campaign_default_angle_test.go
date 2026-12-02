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

func TestSetCampaignDefaultAngle_Generated(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.SetCampaignDefaultAngleRequest, pb.SetCampaignDefaultAngleResponse]{
		{
			Name: "the pick and its revision pass through",
			Req:  connect.NewRequest(&pb.SetCampaignDefaultAngleRequest{OrgId: testOrg, CampaignId: "c1", AngleId: "a1", ExpectedRevision: 2}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.SetCampaignDefaultAngleFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.SetCampaignDefaultAngleInput) (gtmsvc.CampaignDefaultAngle, error) {
					asPerson(t, a)
					assert.Equal(t, gtmsvc.SetCampaignDefaultAngleInput{CampaignID: "c1", AngleID: "a1", ExpectedRevision: 2}, in)
					return gtmsvc.CampaignDefaultAngle{CampaignID: "c1", Angle: &gtmsvc.Angle{ID: "a1"}, Revision: 3}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.SetCampaignDefaultAngleResponse]) {
				assert.Equal(t, "a1", resp.Msg.GetAngle().GetId())
				assert.Equal(t, int32(3), resp.Msg.GetRevision())
			},
		},
		{
			Name: "an agent on a campaign past DRAFT is PermissionDenied",
			Req:  connect.NewRequest(&pb.SetCampaignDefaultAngleRequest{OrgId: testOrg, CampaignId: "c1", AngleId: "a1", ExpectedRevision: 1}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.SetCampaignDefaultAngleFunc = func(context.Context, gtmsvc.Actor, gtmsvc.SetCampaignDefaultAngleInput) (gtmsvc.CampaignDefaultAngle, error) {
					return gtmsvc.CampaignDefaultAngle{}, &gtmsvc.PersonOnlyError{Action: "change the default angle of a campaign that is active"}
				}
			},
			WantErr: connect.CodePermissionDenied,
		},
		{
			Name: "an ARCHIVED angle is FailedPrecondition",
			Req:  connect.NewRequest(&pb.SetCampaignDefaultAngleRequest{OrgId: testOrg, CampaignId: "c1", AngleId: "old"}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.SetCampaignDefaultAngleFunc = func(context.Context, gtmsvc.Actor, gtmsvc.SetCampaignDefaultAngleInput) (gtmsvc.CampaignDefaultAngle, error) {
					return gtmsvc.CampaignDefaultAngle{}, gtmsvc.ErrAngleArchived
				}
			},
			WantErr: connect.CodeFailedPrecondition,
		},
		{
			Name: "a stale revision is Aborted",
			Req:  connect.NewRequest(&pb.SetCampaignDefaultAngleRequest{OrgId: testOrg, CampaignId: "c1", AngleId: "a1"}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.SetCampaignDefaultAngleFunc = func(context.Context, gtmsvc.Actor, gtmsvc.SetCampaignDefaultAngleInput) (gtmsvc.CampaignDefaultAngle, error) {
					return gtmsvc.CampaignDefaultAngle{}, &gtmsvc.RevisionConflictError{ID: "c1", Expected: 0, Current: 1}
				}
			},
			WantErr: connect.CodeAborted,
		},
	}, svc.SetCampaignDefaultAngle)
}
