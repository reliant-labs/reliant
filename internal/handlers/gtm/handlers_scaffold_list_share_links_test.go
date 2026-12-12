// yours: scaffolded once, never touched again — forge will not overwrite this file.
// ONE RPC PER FILE, no package-level identifiers, so two RPCs' owners never collide; CRUD RPCs are
// tested in handlers_crud_test.go.
package gtm_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/reliant-labs/forge/pkg/tdd"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

func TestListShareLinks_Generated(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.ListShareLinksRequest, pb.ListShareLinksResponse]{
		{
			Name: "an item's links, newest first, with no urls",
			Req:  connect.NewRequest(&pb.ListShareLinksRequest{OrgId: testOrg, ItemId: proto.String("it1"), PageSize: 10, PageToken: "p"}),
			Ctx:  tokenCtx("test-user", testOrg),
			Setup: func(t *testing.T) {
				m.ListShareLinksFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.ListShareLinksInput) (gtmsvc.ListShareLinksResult, error) {
					assert.Equal(t, gtmsvc.ActorAgent, a.Kind)
					assert.Equal(t, gtmsvc.ListShareLinksInput{ItemID: "it1", PageSize: 10, PageToken: "p"}, in)
					return gtmsvc.ListShareLinksResult{Links: []gtmsvc.ShareLink{{ID: "l2", ViewCount: 3}, {ID: "l1"}}, NextPageToken: "n"}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.ListShareLinksResponse]) {
				require.Len(t, resp.Msg.GetLinks(), 2)
				assert.Equal(t, int32(3), resp.Msg.GetLinks()[0].GetViewCount())
				assert.Equal(t, "n", resp.Msg.GetNextPageToken())
			},
		},
	}, svc.ListShareLinks)
}
