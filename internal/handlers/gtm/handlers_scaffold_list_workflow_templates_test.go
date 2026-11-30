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

func TestListWorkflowTemplates_Generated(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)
	tdd.RunRPCCases(t, []tdd.RPCCase[pb.ListWorkflowTemplatesRequest, pb.ListWorkflowTemplatesResponse]{
		{
			Name: "a purpose filter maps both ways",
			Req:  connect.NewRequest(&pb.ListWorkflowTemplatesRequest{OrgId: testOrg, Purpose: pb.GtmWorkflowPurpose_GTM_WORKFLOW_PURPOSE_CRM_SYNC.Enum()}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.ListWorkflowTemplatesFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.ListWorkflowTemplatesInput) (gtmsvc.ListWorkflowTemplatesResult, error) {
					asPerson(t, a)
					assert.Equal(t, gtmsvc.WorkflowCRMSync, in.Purpose)
					return gtmsvc.ListWorkflowTemplatesResult{Templates: []gtmsvc.WorkflowTemplate{{
						Key: "crm-sync", Purpose: gtmsvc.WorkflowCRMSync, Source: gtmsvc.WorkflowTemplateSeed, NeedsMCP: true, NeedsMachine: true, DefaultMachinePoolID: "pool-1",
						MissingTools: []string{"list_gtm_crm_outbox"},
					}}}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.ListWorkflowTemplatesResponse]) {
				tpl := resp.Msg.GetTemplates()[0]
				assert.Equal(t, pb.GtmWorkflowTemplateSource_GTM_WORKFLOW_TEMPLATE_SOURCE_SEED, tpl.GetSource())
				assert.True(t, tpl.GetNeedsMcp())
				assert.Equal(t, "pool-1", tpl.GetDefaultMachinePoolId())
				assert.True(t, tpl.GetNeedsMachine())
				assert.False(t, tpl.GetAvailable())
				assert.Equal(t, []string{"list_gtm_crm_outbox"}, tpl.GetMissingTools())
			},
		},
	}, svc.ListWorkflowTemplates)
}
