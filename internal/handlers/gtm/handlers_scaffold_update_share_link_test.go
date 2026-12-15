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

func TestUpdateShareLink_Generated(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.UpdateShareLinkRequest, pb.UpdateShareLinkResponse]{
		{
			Name: "a person relabels a link, clears its expiry and re-snapshots it",
			Req: connect.NewRequest(&pb.UpdateShareLinkRequest{
				OrgId: testOrg, Id: "l1", ExpectedRevision: 3, Label: proto.String("Partners"), ClearExpiresAt: true, Resnapshot: true,
			}),
			Ctx: gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.UpdateShareLinkFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.UpdateShareLinkInput) (gtmsvc.ShareLink, error) {
					asPerson(t, a)
					assert.Equal(t, "l1", in.ID)
					assert.Equal(t, int32(3), in.ExpectedRevision)
					assert.Equal(t, "Partners", *in.Label)
					assert.Nil(t, in.ExpiresAt)
					assert.True(t, in.ClearExpiresAt)
					assert.True(t, in.Resnapshot)
					return gtmsvc.ShareLink{ID: "l1", Label: "Partners", Revision: 4}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.UpdateShareLinkResponse]) {
				assert.Equal(t, "Partners", resp.Msg.GetLink().GetLabel())
				assert.Equal(t, int32(4), resp.Msg.GetLink().GetRevision())
			},
		},
		{
			Name: "a revoked link is FailedPrecondition",
			Req:  connect.NewRequest(&pb.UpdateShareLinkRequest{OrgId: testOrg, Id: "l1", ExpectedRevision: 3, Resnapshot: true}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.UpdateShareLinkFunc = func(context.Context, gtmsvc.Actor, gtmsvc.UpdateShareLinkInput) (gtmsvc.ShareLink, error) {
					return gtmsvc.ShareLink{}, gtmsvc.ErrShareLinkRevoked
				}
			},
			WantErr: connect.CodeFailedPrecondition,
		},
	}, svc.UpdateShareLink)
}
