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

func TestUnlinkCampaignWorkflow_Generated(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)
	tdd.RunRPCCases(t, []tdd.RPCCase[pb.UnlinkCampaignWorkflowRequest, pb.UnlinkCampaignWorkflowResponse]{
		{
			Name: "an unlink names the campaign and workflow",
			Req:  connect.NewRequest(&pb.UnlinkCampaignWorkflowRequest{OrgId: testOrg, CampaignId: "c1", WorkflowId: "wf1"}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.UnlinkCampaignWorkflowFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.UnlinkCampaignWorkflowInput) error {
					asPerson(t, a)
					assert.Equal(t, gtmsvc.UnlinkCampaignWorkflowInput{CampaignID: "c1", WorkflowID: "wf1"}, in)
					return nil
				}
			},
		},
		{
			Name: "a link that is not there is NotFound",
			Req:  connect.NewRequest(&pb.UnlinkCampaignWorkflowRequest{OrgId: testOrg, CampaignId: "c1", WorkflowId: "wf2"}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.UnlinkCampaignWorkflowFunc = func(context.Context, gtmsvc.Actor, gtmsvc.UnlinkCampaignWorkflowInput) error {
					return gtmsvc.ErrNotFound
				}
			},
			WantErr: connect.CodeNotFound,
		},
	}, svc.UnlinkCampaignWorkflow)
}
