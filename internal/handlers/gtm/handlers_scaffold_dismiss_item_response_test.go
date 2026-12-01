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

func TestDismissItemResponse_Generated(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.DismissItemResponseRequest, pb.DismissItemResponseResponse]{
		{
			Name: "a person's no response needed (Service.DismissItemResponse)",
			Req:  connect.NewRequest(&pb.DismissItemResponseRequest{OrgId: testOrg, ItemId: "it1"}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.DismissItemResponseFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.DismissItemResponseInput) (gtmsvc.ThreadState, error) {
					asPerson(t, a)
					assert.Equal(t, "it1", in.ItemID)
					return gtmsvc.ThreadState{ItemID: "it1", ResponseDismissedAt: &at, ResponseDismissedBy: "test-user"}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.DismissItemResponseResponse]) {
				assert.False(t, resp.Msg.GetState().GetNeedsResponse())
				assert.Equal(t, "test-user", resp.Msg.GetState().GetResponseDismissedBy())
				assert.Equal(t, at, resp.Msg.GetState().GetResponseDismissedAt().AsTime())
			},
		},
		{
			Name: "an API token is an Agent: PermissionDenied",
			Req:  connect.NewRequest(&pb.DismissItemResponseRequest{OrgId: testOrg, ItemId: "it1"}),
			Ctx:  tokenCtx("test-user", testOrg),
			Setup: func(t *testing.T) {
				m.DismissItemResponseFunc = func(context.Context, gtmsvc.Actor, gtmsvc.DismissItemResponseInput) (gtmsvc.ThreadState, error) {
					return gtmsvc.ThreadState{}, &gtmsvc.PersonOnlyError{Action: "mark an email as needing no response"}
				}
			},
			WantErr: connect.CodePermissionDenied,
		},
		{
			Name: "an item not sent is FailedPrecondition",
			Req:  connect.NewRequest(&pb.DismissItemResponseRequest{OrgId: testOrg, ItemId: "it1"}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.DismissItemResponseFunc = func(context.Context, gtmsvc.Actor, gtmsvc.DismissItemResponseInput) (gtmsvc.ThreadState, error) {
					return gtmsvc.ThreadState{}, gtmsvc.ErrNotSentEmail
				}
			},
			WantErr: connect.CodeFailedPrecondition,
		},
	}, svc.DismissItemResponse)
}
