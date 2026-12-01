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

func TestUpsertWorkflowTemplate_Generated(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)
	setPool := func() *connect.Request[pb.UpsertWorkflowTemplateRequest] {
		return connect.NewRequest(&pb.UpsertWorkflowTemplateRequest{
			OrgId: testOrg, Id: "t1", ExpectedRevision: 2, DefaultMachinePoolId: proto.String("pool-1"), NeedsMcp: proto.Bool(true),
		})
	}
	tdd.RunRPCCases(t, []tdd.RPCCase[pb.UpsertWorkflowTemplateRequest, pb.UpsertWorkflowTemplateResponse]{
		{
			Name: "a person sets the default pool",
			Req:  setPool(),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.UpsertWorkflowTemplateFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.UpsertWorkflowTemplateInput) (gtmsvc.UpsertWorkflowTemplateResult, error) {
					asPerson(t, a)
					assert.Equal(t, "pool-1", *in.DefaultMachinePoolID)
					assert.True(t, *in.NeedsMCP)
					assert.Nil(t, in.Definition)
					assert.Nil(t, in.Purpose)
					return gtmsvc.UpsertWorkflowTemplateResult{Template: gtmsvc.WorkflowTemplate{ID: "t1", DefaultMachinePoolID: "pool-1", NeedsMCP: true}}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.UpsertWorkflowTemplateResponse]) {
				assert.Equal(t, "pool-1", resp.Msg.GetTemplate().GetDefaultMachinePoolId())
				assert.False(t, resp.Msg.GetCreated())
			},
		},
		{
			Name: "an API token is an Agent: PermissionDenied",
			Req:  setPool(),
			Ctx:  tokenCtx("test-user", testOrg),
			Setup: func(t *testing.T) {
				m.UpsertWorkflowTemplateFunc = func(_ context.Context, a gtmsvc.Actor, _ gtmsvc.UpsertWorkflowTemplateInput) (gtmsvc.UpsertWorkflowTemplateResult, error) {
					assert.Equal(t, gtmsvc.ActorAgent, a.Kind)
					return gtmsvc.UpsertWorkflowTemplateResult{}, &gtmsvc.PersonOnlyError{Action: "edit a workflow template"}
				}
			},
			WantErr: connect.CodePermissionDenied,
		},
	}, svc.UpsertWorkflowTemplate)
}
