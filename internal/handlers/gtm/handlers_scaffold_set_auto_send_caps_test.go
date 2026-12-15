// yours: scaffolded once, never touched again — forge will not overwrite this file.
// Rename it freely once it holds real tests (e.g. to rpc_set_auto_send_caps_test.go, beside the handler), or delete it:
// .forge/scaffolded/ records that forge wrote it, so forge never writes it again, even if SetAutoSendCaps is re-stubbed.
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

func TestSetAutoSendCaps_Generated(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.SetAutoSendCapsRequest, pb.SetAutoSendCapsResponse]{
		{
			Name: "a person sets the org's caps (Service.SetAutoSendCaps)",
			Req:  connect.NewRequest(&pb.SetAutoSendCapsRequest{OrgId: testOrg, HourlyCap: 3, DailyCap: 12}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.SetAutoSendCapsFunc = func(_ context.Context, a gtmsvc.Actor, hourly, daily int32) (gtmsvc.ApprovalSettings, error) {
					asPerson(t, a)
					assert.Equal(t, []int32{3, 12}, []int32{hourly, daily})
					return gtmsvc.ApprovalSettings{HourlyCap: hourly, DailyCap: daily}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.SetAutoSendCapsResponse]) {
				assert.Equal(t, []int32{3, 12}, []int32{resp.Msg.GetHourlyCap(), resp.Msg.GetDailyCap()})
			},
		},
		{
			Name: "caps the domain refuses are InvalidArgument",
			Req:  connect.NewRequest(&pb.SetAutoSendCapsRequest{OrgId: testOrg, HourlyCap: 20, DailyCap: 12}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.SetAutoSendCapsFunc = func(context.Context, gtmsvc.Actor, int32, int32) (gtmsvc.ApprovalSettings, error) {
					return gtmsvc.ApprovalSettings{}, &gtmsvc.ValidationError{Field: "hourly_cap", Reason: "at most the daily cap"}
				}
			},
			WantErr: connect.CodeInvalidArgument,
		},
		{
			Name: "an API token is an Agent: PermissionDenied",
			Req:  connect.NewRequest(&pb.SetAutoSendCapsRequest{OrgId: testOrg, HourlyCap: 3, DailyCap: 12}),
			Ctx:  tokenCtx("test-user", testOrg),
			Setup: func(t *testing.T) {
				m.SetAutoSendCapsFunc = func(_ context.Context, a gtmsvc.Actor, _, _ int32) (gtmsvc.ApprovalSettings, error) {
					assert.Equal(t, gtmsvc.ActorAgent, a.Kind)
					return gtmsvc.ApprovalSettings{}, &gtmsvc.PersonOnlyError{Action: "change the auto-send caps"}
				}
			},
			WantErr: connect.CodePermissionDenied,
		},
	}, svc.SetAutoSendCaps)
}
