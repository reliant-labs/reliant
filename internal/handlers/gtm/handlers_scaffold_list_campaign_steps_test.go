// yours: scaffolded once, never touched again — forge will not overwrite this file.
// ONE RPC PER FILE, no package-level identifiers, so two RPCs' owners never collide; CRUD RPCs are
// tested in handlers_crud_test.go.
package gtm_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/tdd"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
	gtm "github.com/reliant-labs/reliant/internal/handlers/gtm"
)

func TestListCampaignSteps_Generated(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)
	done := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.ListCampaignStepsRequest, pb.ListCampaignStepsResponse]{
		{
			Name: "steps map out with their status, done record and derived counter",
			Req:  connect.NewRequest(&pb.ListCampaignStepsRequest{OrgId: testOrg, CampaignId: "c1"}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.ListCampaignStepsFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.ListCampaignStepsInput) ([]gtmsvc.CampaignStep, error) {
					asPerson(t, a)
					assert.Equal(t, "c1", in.CampaignID)
					return []gtmsvc.CampaignStep{
						{ID: "s1", Position: 1, Kind: gtmsvc.StepKindApprove, Status: gtmsvc.StepDone, DoneBy: "u", DoneAt: &done, Revision: 2,
							Progress: &gtmsvc.StepProgress{Done: 12, Total: 40, Unit: "approved"}},
						{ID: "s2", Position: 2, Kind: gtmsvc.StepKindCustom, Status: gtmsvc.StepTodo, Revision: 1},
					}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.ListCampaignStepsResponse]) {
				require.Len(t, resp.Msg.GetSteps(), 2)
				s := resp.Msg.GetSteps()[0]
				assert.Equal(t, pb.GtmCampaignStepKind_GTM_CAMPAIGN_STEP_KIND_APPROVE, s.GetKind())
				assert.Equal(t, pb.GtmCampaignStepStatus_GTM_CAMPAIGN_STEP_STATUS_DONE, s.GetStatus())
				assert.Equal(t, done, s.GetDoneAt().AsTime())
				assert.Equal(t, &pb.GtmCampaignStepProgress{Done: 12, Total: 40, Unit: "approved"}, s.GetProgress())
				assert.Nil(t, resp.Msg.GetSteps()[1].GetProgress(), "no counter for a kind with none")
				assert.Nil(t, resp.Msg.GetSteps()[1].GetDoneAt())
			},
		},
		{
			Name: "a campaign id is required",
			Req:  connect.NewRequest(&pb.ListCampaignStepsRequest{OrgId: testOrg}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.GetAccessFunc = func(context.Context, gtmsvc.Actor) (gtmsvc.Access, error) { return gtmsvc.Access{Enabled: true}, nil }
			},
			WantErr: connect.CodeInvalidArgument,
		},
	}, svc.ListCampaignSteps)
}
