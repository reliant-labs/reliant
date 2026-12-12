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
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/tdd"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
	gtm "github.com/reliant-labs/reliant/internal/handlers/gtm"
)

func TestListShareViews_Generated(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)
	at := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.ListShareViewsRequest, pb.ListShareViewsResponse]{
		{
			Name: "a link's views: when, what and a coarse client",
			Req:  connect.NewRequest(&pb.ListShareViewsRequest{OrgId: testOrg, LinkId: "l1"}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.ListShareViewsFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.ListShareViewsInput) (gtmsvc.ListShareViewsResult, error) {
					asPerson(t, a)
					assert.Equal(t, "l1", in.LinkID)
					return gtmsvc.ListShareViewsResult{Views: []gtmsvc.ShareView{
						{ID: "v1", LinkID: "l1", ViewedAt: at, Kind: gtmsvc.ShareViewDownload, Client: gtmsvc.ShareClientMailScanner},
					}}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.ListShareViewsResponse]) {
				require.Len(t, resp.Msg.GetViews(), 1)
				v := resp.Msg.GetViews()[0]
				assert.Equal(t, pb.GtmShareViewKind_GTM_SHARE_VIEW_KIND_DOWNLOAD, v.GetKind())
				assert.Equal(t, pb.GtmShareClient_GTM_SHARE_CLIENT_MAIL_SCANNER, v.GetClient())
				assert.True(t, at.Equal(v.GetViewedAt().AsTime()))
			},
		},
		{
			Name: "another org's link is NotFound",
			Req:  connect.NewRequest(&pb.ListShareViewsRequest{OrgId: testOrg, LinkId: "l9"}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.ListShareViewsFunc = func(context.Context, gtmsvc.Actor, gtmsvc.ListShareViewsInput) (gtmsvc.ListShareViewsResult, error) {
					return gtmsvc.ListShareViewsResult{}, gtmsvc.ErrNotFound
				}
			},
			WantErr: connect.CodeNotFound,
		},
	}, svc.ListShareViews)
}
