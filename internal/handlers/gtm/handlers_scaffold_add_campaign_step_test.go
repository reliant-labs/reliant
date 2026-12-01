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

func TestAddCampaignStep_Generated(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.AddCampaignStepRequest, pb.AddCampaignStepResponse]{
		{
			Name: "an unset kind is left for the domain (CUSTOM)",
			Req:  connect.NewRequest(&pb.AddCampaignStepRequest{OrgId: testOrg, CampaignId: "c1", Title: "Retro", DescriptionMd: "What worked"}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.AddCampaignStepFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.AddCampaignStepInput) (gtmsvc.CampaignStep, error) {
					asPerson(t, a)
					assert.Equal(t, gtmsvc.AddCampaignStepInput{CampaignID: "c1", Title: "Retro", DescriptionMD: "What worked"}, in)
					return gtmsvc.CampaignStep{ID: "s9", Position: 9, Title: in.Title, Kind: gtmsvc.StepKindCustom, Status: gtmsvc.StepTodo, Revision: 1}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.AddCampaignStepResponse]) {
				assert.Equal(t, int32(9), resp.Msg.GetStep().GetPosition())
				assert.Equal(t, pb.GtmCampaignStepKind_GTM_CAMPAIGN_STEP_KIND_CUSTOM, resp.Msg.GetStep().GetKind())
			},
		},
		{
			Name: "a set kind passes through",
			Req: connect.NewRequest(&pb.AddCampaignStepRequest{
				OrgId: testOrg, CampaignId: "c1", Title: "Sync", Kind: pb.GtmCampaignStepKind_GTM_CAMPAIGN_STEP_KIND_CRM.Enum(),
			}),
			Ctx: gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.AddCampaignStepFunc = func(_ context.Context, _ gtmsvc.Actor, in gtmsvc.AddCampaignStepInput) (gtmsvc.CampaignStep, error) {
					assert.Equal(t, gtmsvc.StepKindCRM, in.Kind)
					return gtmsvc.CampaignStep{ID: "s10", Kind: in.Kind}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.AddCampaignStepResponse]) {
				assert.Equal(t, pb.GtmCampaignStepKind_GTM_CAMPAIGN_STEP_KIND_CRM, resp.Msg.GetStep().GetKind())
			},
		},
		{
			Name: "past the cap is ResourceExhausted",
			Req:  connect.NewRequest(&pb.AddCampaignStepRequest{OrgId: testOrg, CampaignId: "c1", Title: "One more"}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.AddCampaignStepFunc = func(context.Context, gtmsvc.Actor, gtmsvc.AddCampaignStepInput) (gtmsvc.CampaignStep, error) {
					return gtmsvc.CampaignStep{}, gtmsvc.ErrTooManySteps
				}
			},
			WantErr: connect.CodeResourceExhausted,
		},
	}, svc.AddCampaignStep)
}
