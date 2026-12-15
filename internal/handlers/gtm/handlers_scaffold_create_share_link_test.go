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
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/reliant-labs/forge/pkg/tdd"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
	gtm "github.com/reliant-labs/reliant/internal/handlers/gtm"
)

func TestCreateShareLink_Generated(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)
	expires := time.Date(2027, 1, 31, 0, 0, 0, 0, time.UTC)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.CreateShareLinkRequest, pb.CreateShareLinkResponse]{
		{
			Name: "a person makes and activates a link to an item; the url comes back once",
			Req: connect.NewRequest(&pb.CreateShareLinkRequest{
				OrgId: testOrg, Target: &pb.CreateShareLinkRequest_ItemId{ItemId: "it1"}, RecipientContactId: "c1",
				Label: "Acme", ExpiresAt: timestamppb.New(expires), NotifyOnView: proto.Bool(false), Activate: true,
			}),
			Ctx: gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.CreateShareLinkFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.CreateShareLinkInput) (gtmsvc.ShareLink, error) {
					asPerson(t, a)
					assert.Equal(t, "it1", in.ItemID)
					assert.Empty(t, in.AssetID)
					assert.Equal(t, "c1", in.RecipientContactID)
					assert.Equal(t, "Acme", in.Label)
					require.NotNil(t, in.ExpiresAt)
					assert.True(t, expires.Equal(*in.ExpiresAt))
					assert.Nil(t, in.AllowDownload)
					assert.False(t, *in.NotifyOnView)
					assert.True(t, in.Activate)
					return gtmsvc.ShareLink{ID: "l1", TargetKind: gtmsvc.ShareTargetItem, ItemID: "it1", Status: gtmsvc.ShareLinkActive,
						CreatedByKind: gtmsvc.WrittenByPerson, URL: "https://share.example.com/s/tok", Live: true}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.CreateShareLinkResponse]) {
				l := resp.Msg.GetLink()
				assert.Equal(t, "https://share.example.com/s/tok", l.GetUrl())
				assert.Equal(t, pb.GtmShareLinkStatus_GTM_SHARE_LINK_STATUS_ACTIVE, l.GetStatus())
				assert.Equal(t, pb.GtmShareTargetKind_GTM_SHARE_TARGET_KIND_ITEM, l.GetTargetKind())
				assert.Equal(t, pb.GtmActorKind_GTM_ACTOR_KIND_PERSON, l.GetCreatedByKind())
				assert.True(t, l.GetLive())
			},
		},
		{
			Name: "an API token is an Agent: activating is PermissionDenied",
			Req:  connect.NewRequest(&pb.CreateShareLinkRequest{OrgId: testOrg, Target: &pb.CreateShareLinkRequest_AssetId{AssetId: "a1"}, Activate: true}),
			Ctx:  tokenCtx("test-user", testOrg),
			Setup: func(t *testing.T) {
				m.CreateShareLinkFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.CreateShareLinkInput) (gtmsvc.ShareLink, error) {
					assert.Equal(t, gtmsvc.ActorAgent, a.Kind)
					assert.Equal(t, "a1", in.AssetID)
					return gtmsvc.ShareLink{}, &gtmsvc.PersonOnlyError{Action: "activate a share link"}
				}
			},
			WantErr: connect.CodePermissionDenied,
		},
		{
			Name: "share links off on the server is Unavailable",
			Req:  connect.NewRequest(&pb.CreateShareLinkRequest{OrgId: testOrg, Target: &pb.CreateShareLinkRequest_ItemId{ItemId: "it1"}}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.CreateShareLinkFunc = func(context.Context, gtmsvc.Actor, gtmsvc.CreateShareLinkInput) (gtmsvc.ShareLink, error) {
					return gtmsvc.ShareLink{}, gtmsvc.ErrShareLinksUnavailable
				}
			},
			WantErr: connect.CodeUnavailable,
		},
	}, svc.CreateShareLink)
}
