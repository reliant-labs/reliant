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

func TestRecordItemPublication_Generated(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.RecordItemPublicationRequest, pb.RecordItemPublicationResponse]{
		{
			Name: "a person records the post they made on the compose page (Service.RecordItemPublication)",
			Req: connect.NewRequest(&pb.RecordItemPublicationRequest{
				OrgId: testOrg, Id: "it1", ChannelId: "ch1", PostUrl: "https://x.com/me/status/1", ExpectedRevision: proto.Int32(3),
			}),
			Ctx: gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.RecordItemPublicationFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.RecordItemPublicationInput) (gtmsvc.Item, gtmsvc.Publication, error) {
					asPerson(t, a)
					assert.Equal(t, "it1", in.ItemID)
					assert.Equal(t, "ch1", in.ChannelID)
					assert.Equal(t, "https://x.com/me/status/1", in.PostURL)
					assert.Equal(t, int32(3), *in.ExpectedRevision)
					pub := gtmsvc.Publication{ID: "p1", ItemID: "it1", ChannelID: "ch1", IntegrationKind: "x", Status: gtmsvc.PublicationPublished,
						Source: gtmsvc.PublicationSourceCompose, PostURL: in.PostURL, ApprovedBy: a.UserID}
					return gtmsvc.Item{ID: "it1", Status: gtmsvc.ItemPublished, PublishedURL: in.PostURL, LatestPublication: &pub}, pub, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.RecordItemPublicationResponse]) {
				item, pub := resp.Msg.GetItem(), resp.Msg.GetPublication()
				assert.Equal(t, pb.GtmItemStatus_GTM_ITEM_STATUS_PUBLISHED, item.GetStatus())
				assert.Equal(t, "https://x.com/me/status/1", item.GetPublishedUrl())
				assert.Equal(t, "p1", item.GetLatestPublication().GetId())
				assert.Equal(t, pb.GtmPublicationSource_GTM_PUBLICATION_SOURCE_COMPOSE, pub.GetSource())
				assert.Equal(t, pb.GtmPublicationStatus_GTM_PUBLICATION_STATUS_PUBLISHED, pub.GetStatus())
				assert.Equal(t, "x", pub.GetIntegrationKind())
			},
		},
		{
			Name: "a second record on the channel is FailedPrecondition",
			Req:  connect.NewRequest(&pb.RecordItemPublicationRequest{OrgId: testOrg, Id: "it1", ChannelId: "ch1", PostUrl: "https://x.com/me/status/1"}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.RecordItemPublicationFunc = func(context.Context, gtmsvc.Actor, gtmsvc.RecordItemPublicationInput) (gtmsvc.Item, gtmsvc.Publication, error) {
					return gtmsvc.Item{}, gtmsvc.Publication{}, gtmsvc.ErrPublicationLive
				}
			},
			WantErr: connect.CodeFailedPrecondition,
		},
		{
			Name: "an API token is an Agent: recording is PermissionDenied",
			Req:  connect.NewRequest(&pb.RecordItemPublicationRequest{OrgId: testOrg, Id: "it1", ChannelId: "ch1", PostUrl: "https://x.com/me/status/1"}),
			Ctx:  tokenCtx("test-user", testOrg),
			Setup: func(t *testing.T) {
				m.RecordItemPublicationFunc = func(_ context.Context, a gtmsvc.Actor, _ gtmsvc.RecordItemPublicationInput) (gtmsvc.Item, gtmsvc.Publication, error) {
					assert.Equal(t, gtmsvc.ActorAgent, a.Kind)
					return gtmsvc.Item{}, gtmsvc.Publication{}, &gtmsvc.PersonOnlyError{Action: "record where a post was published"}
				}
			},
			WantErr: connect.CodePermissionDenied,
		},
	}, svc.RecordItemPublication)
}
