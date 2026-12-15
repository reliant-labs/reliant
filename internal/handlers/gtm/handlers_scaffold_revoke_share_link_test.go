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

func TestRevokeShareLink_Generated(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.RevokeShareLinkRequest, pb.RevokeShareLinkResponse]{
		{
			Name: "a person revokes a link (Service.RevokeShareLink)",
			Req:  connect.NewRequest(&pb.RevokeShareLinkRequest{OrgId: testOrg, Id: "l1", ExpectedRevision: 2}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.RevokeShareLinkFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.ShareLinkRef) (gtmsvc.ShareLink, error) {
					asPerson(t, a)
					assert.Equal(t, gtmsvc.ShareLinkRef{ID: "l1", ExpectedRevision: 2}, in)
					return gtmsvc.ShareLink{ID: "l1", Status: gtmsvc.ShareLinkRevoked, RevokedBy: a.UserID}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.RevokeShareLinkResponse]) {
				assert.Equal(t, pb.GtmShareLinkStatus_GTM_SHARE_LINK_STATUS_REVOKED, resp.Msg.GetLink().GetStatus())
				assert.Equal(t, "test-user", resp.Msg.GetLink().GetRevokedBy())
			},
		},
		{
			Name: "an agent is PermissionDenied",
			Req:  connect.NewRequest(&pb.RevokeShareLinkRequest{OrgId: testOrg, Id: "l1", ExpectedRevision: 2}),
			Ctx:  tokenCtx("test-user", testOrg),
			Setup: func(t *testing.T) {
				m.RevokeShareLinkFunc = func(context.Context, gtmsvc.Actor, gtmsvc.ShareLinkRef) (gtmsvc.ShareLink, error) {
					return gtmsvc.ShareLink{}, &gtmsvc.PersonOnlyError{Action: "revoke a share link"}
				}
			},
			WantErr: connect.CodePermissionDenied,
		},
	}, svc.RevokeShareLink)
}
