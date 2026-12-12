// Copyright (c) 2026 Reliant Labs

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

// The link tagging fields cross the wire both ways: the settings' links (an
// update's unset fields kept, a set list replacing), an item's switch, count
// and note, a campaign's key and a channel's overrides.
func TestLinkTaggingOverTheWire(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)
	links := gtmsvc.LinkSettings{TaggingEnabled: true, SkipChannelTypes: []string{"forum"}, EmailContent: gtmsvc.UTMEmailContentOff}

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.UpdateGtmSettingsRequest, pb.UpdateGtmSettingsResponse]{
		{
			Name: "an update's links reach the service; unset fields stay nil",
			Req: connect.NewRequest(&pb.UpdateGtmSettingsRequest{OrgId: testOrg, ExpectedRevision: 2, CrmIncludeBodies: true, Links: &pb.GtmLinkSettingsUpdate{
				TaggingEnabled: ptrOf(true), SkipChannelTypes: &pb.GtmSkipChannelTypes{Types: []string{}},
			}}),
			Ctx: gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.UpdateGtmSettingsFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.UpdateGtmSettingsInput) (gtmsvc.Settings, error) {
					asPerson(t, a)
					require.NotNil(t, in.Links)
					assert.Equal(t, ptrOf(true), in.Links.TaggingEnabled)
					require.NotNil(t, in.Links.SkipChannelTypes, "an empty list is set, not unset")
					assert.Empty(t, *in.Links.SkipChannelTypes)
					assert.Nil(t, in.Links.EmailContent)
					assert.True(t, in.CRMIncludeBodies)
					return gtmsvc.Settings{OrgID: testOrg, Revision: 3, Links: links}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.UpdateGtmSettingsResponse]) {
				got := resp.Msg.GetSettings().GetLinks()
				assert.True(t, got.GetTaggingEnabled())
				assert.Equal(t, []string{"forum"}, got.GetSkipChannelTypes())
				assert.Equal(t, pb.GtmUtmEmailContent_GTM_UTM_EMAIL_CONTENT_OFF, got.GetEmailContent())
			},
		},
		{
			Name: "an update with no links keeps them (nil)",
			Req:  connect.NewRequest(&pb.UpdateGtmSettingsRequest{OrgId: testOrg, ExpectedRevision: 2}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.UpdateGtmSettingsFunc = func(_ context.Context, _ gtmsvc.Actor, in gtmsvc.UpdateGtmSettingsInput) (gtmsvc.Settings, error) {
					assert.Nil(t, in.Links)
					return gtmsvc.Settings{OrgID: testOrg}, nil
				}
			},
		},
	}, svc.UpdateGtmSettings)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.UpdateItemRequest, pb.UpdateItemResponse]{
		{
			Name: "an item's switch reaches the service; its count and note come back",
			Req:  connect.NewRequest(&pb.UpdateItemRequest{OrgId: testOrg, Id: "it-1", ExpectedRevision: 4, UtmTagging: pb.GtmUtmTagging_GTM_UTM_TAGGING_OFF.Enum()}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.UpdateItemFunc = func(_ context.Context, _ gtmsvc.Actor, in gtmsvc.UpdateItemInput) (gtmsvc.Item, error) {
					require.NotNil(t, in.UTMTagging)
					assert.Equal(t, gtmsvc.UTMTaggingOff, *in.UTMTagging)
					return gtmsvc.Item{ID: "it-1", UTMTagging: gtmsvc.UTMTaggingOff, TaggedLinks: 2, LinkNote: "link tagging is off for this item"}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.UpdateItemResponse]) {
				it := resp.Msg.GetItem()
				assert.Equal(t, pb.GtmUtmTagging_GTM_UTM_TAGGING_OFF, it.GetUtmTagging())
				assert.Equal(t, int32(2), it.GetTaggedLinks())
				assert.Equal(t, "link tagging is off for this item", it.GetLinkNote())
			},
		},
	}, svc.UpdateItem)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.UpdateCampaignRequest, pb.UpdateCampaignResponse]{
		{
			Name: "a campaign's key is renamed",
			Req:  connect.NewRequest(&pb.UpdateCampaignRequest{OrgId: testOrg, Id: "c-1", ExpectedRevision: 1, UtmCampaign: ptrOf("spring")}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.UpdateCampaignFunc = func(_ context.Context, _ gtmsvc.Actor, in gtmsvc.UpdateCampaignInput) (gtmsvc.Campaign, error) {
					assert.Equal(t, ptrOf("spring"), in.UTMCampaign)
					return gtmsvc.Campaign{ID: "c-1", UTMCampaign: "spring"}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.UpdateCampaignResponse]) {
				assert.Equal(t, "spring", resp.Msg.GetCampaign().GetUtmCampaign())
			},
		},
	}, svc.UpdateCampaign)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.UpdateChannelRequest, pb.UpdateChannelResponse]{
		{
			Name: "a channel's overrides and tagging reach the service",
			Req: connect.NewRequest(&pb.UpdateChannelRequest{OrgId: testOrg, Id: "ch-1", ExpectedRevision: 1, UtmSource: ptrOf("hn"),
				LinkTagging: pb.GtmChannelLinkTagging_GTM_CHANNEL_LINK_TAGGING_TAG.Enum()}),
			Ctx: gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.UpdateChannelFunc = func(_ context.Context, _ gtmsvc.Actor, in gtmsvc.UpdateChannelInput) (gtmsvc.Channel, error) {
					assert.Equal(t, ptrOf("hn"), in.UTMSource)
					assert.Nil(t, in.UTMMedium)
					require.NotNil(t, in.LinkTagging)
					assert.Equal(t, gtmsvc.ChannelLinkTaggingTag, *in.LinkTagging)
					return gtmsvc.Channel{ID: "ch-1", UTMSource: "hn", LinkTagging: gtmsvc.ChannelLinkTaggingTag}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.UpdateChannelResponse]) {
				assert.Equal(t, "hn", resp.Msg.GetChannel().GetUtmSource())
				assert.Equal(t, pb.GtmChannelLinkTagging_GTM_CHANNEL_LINK_TAGGING_TAG, resp.Msg.GetChannel().GetLinkTagging())
			},
		},
	}, svc.UpdateChannel)
}

func ptrOf[T any](v T) *T { return &v }
