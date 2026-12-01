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

	"github.com/reliant-labs/forge/pkg/tdd"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
	gtm "github.com/reliant-labs/reliant/internal/handlers/gtm"
)

func TestGetDraftingBrief_Generated(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.GetDraftingBriefRequest, pb.GetDraftingBriefResponse]{
		{
			Name: "the brief, in order, with its limits",
			Req: connect.NewRequest(&pb.GetDraftingBriefRequest{
				OrgId: testOrg, ItemId: "i1", ChannelId: "ch1", Format: "GTM_ITEM_FORMAT_LONG_POST",
			}),
			Ctx: gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.GetDraftingBriefFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.GetDraftingBriefInput) (gtmsvc.DraftingBrief, error) {
					asPerson(t, a)
					assert.Equal(t, gtmsvc.GetDraftingBriefInput{ItemID: "i1", ChannelID: "ch1", Format: gtmsvc.FormatLongPost}, in)
					n := 3
					return gtmsvc.DraftingBrief{
						Note: "data",
						Guides: []gtmsvc.BriefGuide{
							{Scope: gtmsvc.ScopeOrg, Label: "Org voice", GuideMD: "Plain."},
							{Scope: gtmsvc.ScopeFormat, ScopeRef: "GTM_ITEM_FORMAT_LONG_POST", Label: "Format: LONG_POST", GuideMD: "Long…", Truncated: true},
						},
						Angle: &gtmsvc.Angle{ID: "a1", Status: gtmsvc.AngleActive}, AngleFrom: gtmsvc.AngleFromItem,
						Channel: &gtmsvc.BriefChannel{ID: "ch1", Name: "Blog"}, Format: gtmsvc.FormatLongPost,
						SuppressedCount: &n, Caps: []gtmsvc.BriefCap{{Name: "daily", Value: "20"}}, Truncated: true,
					}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.GetDraftingBriefResponse]) {
				b := resp.Msg.GetBrief()
				require.Len(t, b.GetGuides(), 2)
				assert.Equal(t, pb.GtmStyleScope_GTM_STYLE_SCOPE_ORG, b.GetGuides()[0].GetScope())
				assert.True(t, b.GetGuides()[1].GetTruncated())
				assert.Equal(t, "item", b.GetAngleFrom())
				assert.Equal(t, "Blog", b.GetChannel().GetName())
				assert.Equal(t, int32(3), b.GetSuppressedCount())
				assert.Equal(t, "20", b.GetCaps()[0].GetValue())
				assert.True(t, b.GetTruncated())
			},
		},
		{
			Name: "a format that is not a format name is InvalidArgument",
			Req:  connect.NewRequest(&pb.GetDraftingBriefRequest{OrgId: testOrg, Format: "blog"}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.GetAccessFunc = func(context.Context, gtmsvc.Actor) (gtmsvc.Access, error) { return gtmsvc.Access{Enabled: true}, nil }
			},
			WantErr: connect.CodeInvalidArgument,
		},
		{
			Name: "a missing item is NotFound",
			Req:  connect.NewRequest(&pb.GetDraftingBriefRequest{OrgId: testOrg, ItemId: "nope"}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.GetDraftingBriefFunc = func(context.Context, gtmsvc.Actor, gtmsvc.GetDraftingBriefInput) (gtmsvc.DraftingBrief, error) {
					return gtmsvc.DraftingBrief{}, gtmsvc.ErrNotFound
				}
			},
			WantErr: connect.CodeNotFound,
		},
	}, svc.GetDraftingBrief)
}
