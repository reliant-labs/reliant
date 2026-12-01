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

func TestUpdateStyleGuide_Generated(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.UpdateStyleGuideRequest, pb.UpdateStyleGuideResponse]{
		{
			Name: "the scope, ref and guide pass through; the guide comes back",
			Req: connect.NewRequest(&pb.UpdateStyleGuideRequest{
				OrgId: testOrg, Scope: pb.GtmStyleScope_GTM_STYLE_SCOPE_FORMAT, ScopeRef: "GTM_ITEM_FORMAT_LONG_POST",
				ExpectedRevision: 2, GuideMd: "Blog style.",
			}),
			Ctx: gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.UpdateStyleGuideFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.UpdateStyleGuideInput) (gtmsvc.UpdateStyleGuideResult, error) {
					asPerson(t, a)
					assert.Equal(t, gtmsvc.UpdateStyleGuideInput{
						Scope: gtmsvc.ScopeFormat, ScopeRef: "GTM_ITEM_FORMAT_LONG_POST", ExpectedRevision: 2, GuideMD: "Blog style.",
					}, in)
					return gtmsvc.UpdateStyleGuideResult{Guide: gtmsvc.StyleGuide{
						ID: "g1", Scope: in.Scope, ScopeRef: in.ScopeRef, GuideMD: in.GuideMD, Revision: 3,
					}}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.UpdateStyleGuideResponse]) {
				assert.Equal(t, pb.GtmStyleScope_GTM_STYLE_SCOPE_FORMAT, resp.Msg.GetGuide().GetScope())
				assert.Equal(t, int32(3), resp.Msg.GetGuide().GetRevision())
				assert.False(t, resp.Msg.GetCreated())
			},
		},
		{
			Name: "an agent is PermissionDenied",
			Req:  connect.NewRequest(&pb.UpdateStyleGuideRequest{OrgId: testOrg, Scope: pb.GtmStyleScope_GTM_STYLE_SCOPE_ORG}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.UpdateStyleGuideFunc = func(context.Context, gtmsvc.Actor, gtmsvc.UpdateStyleGuideInput) (gtmsvc.UpdateStyleGuideResult, error) {
					return gtmsvc.UpdateStyleGuideResult{}, &gtmsvc.PersonOnlyError{Action: "write a style guide"}
				}
			},
			WantErr: connect.CodePermissionDenied,
		},
		{
			Name: "a scope is required",
			Req:  connect.NewRequest(&pb.UpdateStyleGuideRequest{OrgId: testOrg}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.GetAccessFunc = func(context.Context, gtmsvc.Actor) (gtmsvc.Access, error) { return gtmsvc.Access{Enabled: true}, nil }
			},
			WantErr: connect.CodeInvalidArgument,
		},
	}, svc.UpdateStyleGuide)
}
