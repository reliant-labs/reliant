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

func TestActivateShareLink_Generated(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.ActivateShareLinkRequest, pb.ActivateShareLinkResponse]{
		{
			Name: "a person activates a draft (Service.ActivateShareLink)",
			Req:  connect.NewRequest(&pb.ActivateShareLinkRequest{OrgId: testOrg, Id: "l1", ExpectedRevision: 1}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.ActivateShareLinkFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.ShareLinkRef) (gtmsvc.ShareLink, error) {
					asPerson(t, a)
					assert.Equal(t, gtmsvc.ShareLinkRef{ID: "l1", ExpectedRevision: 1}, in)
					return gtmsvc.ShareLink{ID: "l1", Status: gtmsvc.ShareLinkActive, SnapshotTitle: "Update", SnapshotRevision: 4, Revision: 2}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.ActivateShareLinkResponse]) {
				l := resp.Msg.GetLink()
				assert.Equal(t, pb.GtmShareLinkStatus_GTM_SHARE_LINK_STATUS_ACTIVE, l.GetStatus())
				assert.Equal(t, int32(4), l.GetSnapshotRevision())
				assert.Empty(t, l.GetUrl())
			},
		},
		{
			Name: "a link that is not a draft is FailedPrecondition",
			Req:  connect.NewRequest(&pb.ActivateShareLinkRequest{OrgId: testOrg, Id: "l1", ExpectedRevision: 2}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.ActivateShareLinkFunc = func(context.Context, gtmsvc.Actor, gtmsvc.ShareLinkRef) (gtmsvc.ShareLink, error) {
					return gtmsvc.ShareLink{}, gtmsvc.ErrShareLinkNotDraft
				}
			},
			WantErr: connect.CodeFailedPrecondition,
		},
	}, svc.ActivateShareLink)
}
