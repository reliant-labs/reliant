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

	"github.com/reliant-labs/forge/pkg/tdd"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
	gtm "github.com/reliant-labs/reliant/internal/handlers/gtm"
)

func TestListCampaignWorkflows_Generated(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)
	fired := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	tdd.RunRPCCases(t, []tdd.RPCCase[pb.ListCampaignWorkflowsRequest, pb.ListCampaignWorkflowsResponse]{
		{
			Name: "a link maps with its status",
			Req:  connect.NewRequest(&pb.ListCampaignWorkflowsRequest{OrgId: testOrg, CampaignId: "c1"}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.ListCampaignWorkflowsFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.ListCampaignWorkflowsInput) (gtmsvc.ListCampaignWorkflowsResult, error) {
					asPerson(t, a)
					assert.Equal(t, "c1", in.CampaignID)
					return gtmsvc.ListCampaignWorkflowsResult{Workflows: []gtmsvc.CampaignWorkflow{{
						ID: "l1", CampaignID: "c1", WorkflowID: "wf1", WorkflowName: "Prospects", Purpose: gtmsvc.WorkflowProspectFinder,
						Activity: gtmsvc.WorkflowActivity{Activations: 1, Enabled: true, LastFiredAt: &fired, LastRunState: gtmsvc.WorkflowRunSucceeded, LastRunChatID: "chat-1"},
					}}}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.ListCampaignWorkflowsResponse]) {
				w := resp.Msg.GetWorkflows()[0]
				assert.Equal(t, pb.GtmWorkflowPurpose_GTM_WORKFLOW_PURPOSE_PROSPECT_FINDER, w.GetPurpose())
				assert.Equal(t, pb.GtmWorkflowRunState_GTM_WORKFLOW_RUN_STATE_SUCCEEDED, w.GetLastRunState())
				assert.True(t, w.GetEnabled())
				assert.Equal(t, int32(1), w.GetActivationCount())
				assert.Equal(t, fired, w.GetLastFiredAt().AsTime())
				assert.Equal(t, "chat-1", w.GetLastRunChatId())
			},
		},
		{
			Name: "a campaign is required",
			Req:  connect.NewRequest(&pb.ListCampaignWorkflowsRequest{OrgId: testOrg}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.GetAccessFunc = func(context.Context, gtmsvc.Actor) (gtmsvc.Access, error) { return gtmsvc.Access{Enabled: true}, nil }
			},
			WantErr: connect.CodeInvalidArgument,
		},
	}, svc.ListCampaignWorkflows)
}
