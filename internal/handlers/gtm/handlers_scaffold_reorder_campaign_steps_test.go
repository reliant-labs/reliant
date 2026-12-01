// yours: scaffolded once, never touched again — forge will not overwrite this file.
// ONE RPC PER FILE, no package-level identifiers, so two RPCs' owners never collide; CRUD RPCs are
// tested in handlers_crud_test.go.
package gtm_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/tdd"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
	gtm "github.com/reliant-labs/reliant/internal/handlers/gtm"
)

func TestReorderCampaignSteps_Generated(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.ReorderCampaignStepsRequest, pb.ReorderCampaignStepsResponse]{
		{
			Name: "the order and revisions pass through",
			Req: connect.NewRequest(&pb.ReorderCampaignStepsRequest{OrgId: testOrg, CampaignId: "c1", Steps: []*pb.GtmCampaignStepRef{
				{Id: "s2", ExpectedRevision: 1}, {Id: "s1", ExpectedRevision: 2},
			}}),
			Ctx: gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.ReorderCampaignStepsFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.ReorderCampaignStepsInput) ([]gtmsvc.CampaignStep, error) {
					asPerson(t, a)
					assert.Equal(t, gtmsvc.ReorderCampaignStepsInput{CampaignID: "c1", Steps: []gtmsvc.StepRef{
						{ID: "s2", ExpectedRevision: 1}, {ID: "s1", ExpectedRevision: 2},
					}}, in)
					return []gtmsvc.CampaignStep{{ID: "s2", Position: 1, Revision: 2}, {ID: "s1", Position: 2, Revision: 3}}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.ReorderCampaignStepsResponse]) {
				require.Len(t, resp.Msg.GetSteps(), 2)
				assert.Equal(t, "s2", resp.Msg.GetSteps()[0].GetId())
			},
		},
		{
			Name: "a step that moved on is Aborted",
			Req: connect.NewRequest(&pb.ReorderCampaignStepsRequest{OrgId: testOrg, CampaignId: "c1", Steps: []*pb.GtmCampaignStepRef{
				{Id: "s1", ExpectedRevision: 1},
			}}),
			Ctx: gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.ReorderCampaignStepsFunc = func(context.Context, gtmsvc.Actor, gtmsvc.ReorderCampaignStepsInput) ([]gtmsvc.CampaignStep, error) {
					return nil, &gtmsvc.RevisionConflictError{ID: "s1", Expected: 1, Current: 2}
				}
			},
			WantErr: connect.CodeAborted,
		},
	}, svc.ReorderCampaignSteps)
}
