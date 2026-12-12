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

func TestMarkItemEmailSent_Generated(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.MarkItemEmailSentRequest, pb.MarkItemEmailSentResponse]{
		{
			Name: "a person marks the email they sent from their mail app (Service.MarkItemEmailSent)",
			Req:  connect.NewRequest(&pb.MarkItemEmailSentRequest{OrgId: testOrg, Id: "it1", ExpectedRevision: 4}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.MarkItemEmailSentFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.MarkItemEmailSentInput) (gtmsvc.Item, error) {
					asPerson(t, a)
					assert.Equal(t, gtmsvc.MarkItemEmailSentInput{ItemID: "it1", ExpectedRevision: 4}, in)
					return gtmsvc.Item{ID: "it1", Status: gtmsvc.ItemSent, SentVia: gtmsvc.SendMailApp, SentBy: a.UserID}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.MarkItemEmailSentResponse]) {
				item := resp.Msg.GetItem()
				assert.Equal(t, pb.GtmItemStatus_GTM_ITEM_STATUS_SENT, item.GetStatus())
				assert.Equal(t, pb.GtmSendMethod_GTM_SEND_METHOD_MAIL_APP, item.GetSentVia())
			},
		},
		{
			Name: "an email not approved is FailedPrecondition",
			Req:  connect.NewRequest(&pb.MarkItemEmailSentRequest{OrgId: testOrg, Id: "it1", ExpectedRevision: 4}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.MarkItemEmailSentFunc = func(context.Context, gtmsvc.Actor, gtmsvc.MarkItemEmailSentInput) (gtmsvc.Item, error) {
					return gtmsvc.Item{}, gtmsvc.ErrNotApproved
				}
			},
			WantErr: connect.CodeFailedPrecondition,
		},
		{
			Name: "an API token is an Agent: marking is PermissionDenied",
			Req:  connect.NewRequest(&pb.MarkItemEmailSentRequest{OrgId: testOrg, Id: "it1", ExpectedRevision: 4}),
			Ctx:  tokenCtx("test-user", testOrg),
			Setup: func(t *testing.T) {
				m.MarkItemEmailSentFunc = func(_ context.Context, a gtmsvc.Actor, _ gtmsvc.MarkItemEmailSentInput) (gtmsvc.Item, error) {
					assert.Equal(t, gtmsvc.ActorAgent, a.Kind)
					return gtmsvc.Item{}, &gtmsvc.PersonOnlyError{Action: "mark an email sent"}
				}
			},
			WantErr: connect.CodePermissionDenied,
		},
	}, svc.MarkItemEmailSent)
}
