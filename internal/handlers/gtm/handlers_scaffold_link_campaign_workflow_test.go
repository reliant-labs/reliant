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

func TestLinkCampaignWorkflow_Generated(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)
	req := func() *connect.Request[pb.LinkCampaignWorkflowRequest] {
		return connect.NewRequest(&pb.LinkCampaignWorkflowRequest{
			OrgId: testOrg, CampaignId: "c1", WorkflowId: "wf1", Purpose: pb.GtmWorkflowPurpose_GTM_WORKFLOW_PURPOSE_DRAFTER, Label: "Mondays",
		})
	}
	tdd.RunRPCCases(t, []tdd.RPCCase[pb.LinkCampaignWorkflowRequest, pb.LinkCampaignWorkflowResponse]{
		{
			Name: "a link maps both ways",
			Req:  req(),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.LinkCampaignWorkflowFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.LinkCampaignWorkflowInput) (gtmsvc.LinkCampaignWorkflowResult, error) {
					asPerson(t, a)
					assert.Equal(t, gtmsvc.LinkCampaignWorkflowInput{CampaignID: "c1", WorkflowID: "wf1", Purpose: gtmsvc.WorkflowDrafter, Label: "Mondays"}, in)
					return gtmsvc.LinkCampaignWorkflowResult{Created: true, Workflow: gtmsvc.CampaignWorkflow{ID: "l1", WorkflowID: "wf1", Purpose: in.Purpose}}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.LinkCampaignWorkflowResponse]) {
				assert.True(t, resp.Msg.GetCreated())
				assert.Equal(t, pb.GtmWorkflowPurpose_GTM_WORKFLOW_PURPOSE_DRAFTER, resp.Msg.GetWorkflow().GetPurpose())
			},
		},
		{
			Name: "another org's workflow is FailedPrecondition",
			Req:  req(),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.LinkCampaignWorkflowFunc = func(context.Context, gtmsvc.Actor, gtmsvc.LinkCampaignWorkflowInput) (gtmsvc.LinkCampaignWorkflowResult, error) {
					return gtmsvc.LinkCampaignWorkflowResult{}, gtmsvc.ErrWorkflowOtherOrg
				}
			},
			WantErr: connect.CodeFailedPrecondition,
		},
	}, svc.LinkCampaignWorkflow)
}
