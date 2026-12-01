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

func TestApplyCampaignTemplate_Generated(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.ApplyCampaignTemplateRequest, pb.ApplyCampaignTemplateResponse]{
		{
			Name: "the campaign's new steps map out",
			Req:  connect.NewRequest(&pb.ApplyCampaignTemplateRequest{OrgId: testOrg, CampaignId: "c1", TemplateKey: "outreach"}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.ApplyCampaignTemplateFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.ApplyCampaignTemplateInput) ([]gtmsvc.CampaignStep, error) {
					asPerson(t, a)
					assert.Equal(t, gtmsvc.ApplyCampaignTemplateInput{CampaignID: "c1", TemplateKey: "outreach"}, in)
					return []gtmsvc.CampaignStep{{ID: "s1", CampaignID: "c1", Position: 1, Kind: gtmsvc.StepKindFind, Status: gtmsvc.StepTodo, Revision: 1}}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.ApplyCampaignTemplateResponse]) {
				require.Len(t, resp.Msg.GetSteps(), 1)
				assert.Equal(t, pb.GtmCampaignStepStatus_GTM_CAMPAIGN_STEP_STATUS_TODO, resp.Msg.GetSteps()[0].GetStatus())
			},
		},
		{
			Name: "a campaign that has steps is FailedPrecondition",
			Req:  connect.NewRequest(&pb.ApplyCampaignTemplateRequest{OrgId: testOrg, CampaignId: "c1", TemplateKey: "outreach"}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.ApplyCampaignTemplateFunc = func(context.Context, gtmsvc.Actor, gtmsvc.ApplyCampaignTemplateInput) ([]gtmsvc.CampaignStep, error) {
					return nil, gtmsvc.ErrCampaignHasSteps
				}
			},
			WantErr: connect.CodeFailedPrecondition,
		},
		{
			Name: "a template key the org does not hold is NotFound",
			Req:  connect.NewRequest(&pb.ApplyCampaignTemplateRequest{OrgId: testOrg, CampaignId: "c1", TemplateKey: "nope"}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.ApplyCampaignTemplateFunc = func(context.Context, gtmsvc.Actor, gtmsvc.ApplyCampaignTemplateInput) ([]gtmsvc.CampaignStep, error) {
					return nil, &gtmsvc.LinkError{Field: "template_key", ID: "nope"}
				}
			},
			WantErr: connect.CodeNotFound,
		},
	}, svc.ApplyCampaignTemplate)
}
