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

func TestGetWorkflowTemplate_Generated(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)
	tdd.RunRPCCases(t, []tdd.RPCCase[pb.GetWorkflowTemplateRequest, pb.GetWorkflowTemplateResponse]{
		{
			Name: "by key",
			Req:  connect.NewRequest(&pb.GetWorkflowTemplateRequest{OrgId: testOrg, Key: "drafter"}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.GetWorkflowTemplateFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.GetWorkflowTemplateInput) (gtmsvc.WorkflowTemplate, error) {
					asPerson(t, a)
					assert.Equal(t, "drafter", in.Key)
					return gtmsvc.WorkflowTemplate{Key: "drafter", Purpose: gtmsvc.WorkflowDrafter, DefaultMachinePoolName: "p"}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.GetWorkflowTemplateResponse]) {
				assert.Equal(t, pb.GtmWorkflowPurpose_GTM_WORKFLOW_PURPOSE_DRAFTER, resp.Msg.GetTemplate().GetPurpose())
				assert.Equal(t, "p", resp.Msg.GetTemplate().GetDefaultMachinePoolName())
			},
		},
	}, svc.GetWorkflowTemplate)
}
