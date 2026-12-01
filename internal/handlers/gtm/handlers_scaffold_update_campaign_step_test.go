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

func TestUpdateCampaignStep_Generated(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.UpdateCampaignStepRequest, pb.UpdateCampaignStepResponse]{
		{
			Name: "set fields pass through, unset ones are left alone",
			Req: connect.NewRequest(&pb.UpdateCampaignStepRequest{
				OrgId: testOrg, Id: "s1", ExpectedRevision: 3,
				Status: pb.GtmCampaignStepStatus_GTM_CAMPAIGN_STEP_STATUS_DONE.Enum(), Note: proto.String("All 40 sent"),
			}),
			Ctx: gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.UpdateCampaignStepFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.UpdateCampaignStepInput) (gtmsvc.CampaignStep, error) {
					asPerson(t, a)
					assert.Equal(t, "s1", in.ID)
					assert.Equal(t, int32(3), in.ExpectedRevision)
					if assert.NotNil(t, in.Status) {
						assert.Equal(t, gtmsvc.StepDone, *in.Status)
					}
					if assert.NotNil(t, in.Note) {
						assert.Equal(t, "All 40 sent", *in.Note)
					}
					assert.Nil(t, in.Title)
					assert.Nil(t, in.DescriptionMD)
					assert.Nil(t, in.Kind)
					return gtmsvc.CampaignStep{ID: "s1", Status: gtmsvc.StepDone, Note: *in.Note, Revision: 4}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.UpdateCampaignStepResponse]) {
				assert.Equal(t, int32(4), resp.Msg.GetStep().GetRevision())
				assert.Equal(t, "All 40 sent", resp.Msg.GetStep().GetNote())
			},
		},
		{
			Name: "a revision conflict is Aborted",
			Req:  connect.NewRequest(&pb.UpdateCampaignStepRequest{OrgId: testOrg, Id: "s1", ExpectedRevision: 1}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.UpdateCampaignStepFunc = func(context.Context, gtmsvc.Actor, gtmsvc.UpdateCampaignStepInput) (gtmsvc.CampaignStep, error) {
					return gtmsvc.CampaignStep{}, &gtmsvc.RevisionConflictError{ID: "s1", Expected: 1, Current: 2}
				}
			},
			WantErr: connect.CodeAborted,
		},
		{
			Name: "a person-only change is PermissionDenied",
			Req: connect.NewRequest(&pb.UpdateCampaignStepRequest{
				OrgId: testOrg, Id: "s1", ExpectedRevision: 1, Status: pb.GtmCampaignStepStatus_GTM_CAMPAIGN_STEP_STATUS_SKIPPED.Enum(),
			}),
			Ctx: gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.UpdateCampaignStepFunc = func(context.Context, gtmsvc.Actor, gtmsvc.UpdateCampaignStepInput) (gtmsvc.CampaignStep, error) {
					return gtmsvc.CampaignStep{}, &gtmsvc.PersonOnlyError{Action: "move a campaign step to TODO or SKIPPED"}
				}
			},
			WantErr: connect.CodePermissionDenied,
		},
	}, svc.UpdateCampaignStep)
}
