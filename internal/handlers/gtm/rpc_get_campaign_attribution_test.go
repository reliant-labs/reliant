// Copyright (c) 2026 Reliant Labs

package gtm_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/reliant-labs/forge/pkg/tdd"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
	gtm "github.com/reliant-labs/reliant/internal/handlers/gtm"
)

func TestGetCampaignAttribution(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)
	from := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.GetCampaignAttributionRequest, pb.GetCampaignAttributionResponse]{
		{
			Name: "the window and environment reach the service; rows, channels and withheld counts come back",
			Req:  connect.NewRequest(&pb.GetCampaignAttributionRequest{OrgId: testOrg, CampaignId: "c-1", From: timestamppb.New(from), Environment: "prod"}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.GetCampaignAttributionFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.GetCampaignAttributionInput) (gtmsvc.CampaignAttribution, error) {
					asPerson(t, a)
					assert.Equal(t, gtmsvc.GetCampaignAttributionInput{CampaignID: "c-1", From: from, Environment: "prod"}, in)
					return gtmsvc.CampaignAttribution{
						CampaignID: "c-1", From: from, To: from.AddDate(0, 0, 14), Environment: "prod", HiddenGroups: 2, Caveat: gtmsvc.AttributionCaveat,
						Rows: []gtmsvc.AttributionRow{
							{UTMCampaign: "launch", UTMContent: "it-1", UTMSource: "linkedin", ItemID: "it-1", ItemTitle: "Launch post", ItemFormat: gtmsvc.FormatShortPost, ChannelID: "ch-1", VisitorDays: 40, Signups: 3},
							{UTMCampaign: "launch", UTMContent: "step-2", UTMSource: "email", EmailStep: 2, VisitorDays: 5, SignupsHidden: true},
						},
						Channels: []gtmsvc.AttributionChannel{{UTMSource: "linkedin", ChannelID: "ch-1", VisitorDays: 40, Signups: 3}, {UTMSource: "email", VisitorDays: 5, Partial: true}},
					}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.GetCampaignAttributionResponse]) {
				got := resp.Msg
				require.Len(t, got.GetRows(), 2)
				assert.Equal(t, "Launch post", got.GetRows()[0].GetItemTitle())
				assert.Equal(t, pb.GtmItemFormat_GTM_ITEM_FORMAT_SHORT_POST, got.GetRows()[0].GetItemFormat())
				assert.Equal(t, int64(40), got.GetRows()[0].GetVisitorDays())
				assert.Equal(t, int32(2), got.GetRows()[1].GetEmailStep())
				assert.True(t, got.GetRows()[1].GetSignupsHidden())
				assert.Zero(t, got.GetRows()[1].GetSignups())
				assert.True(t, got.GetChannels()[1].GetPartial())
				assert.Equal(t, int32(2), got.GetHiddenGroups())
				assert.Equal(t, gtmsvc.AttributionCaveat, got.GetCaveat())
				assert.Equal(t, "prod", got.GetEnvironment())
				assert.False(t, got.GetNotTagged())
			},
		},
		{
			Name: "a campaign never tagged says so",
			Req:  connect.NewRequest(&pb.GetCampaignAttributionRequest{OrgId: testOrg, CampaignId: "c-2"}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.GetCampaignAttributionFunc = func(context.Context, gtmsvc.Actor, gtmsvc.GetCampaignAttributionInput) (gtmsvc.CampaignAttribution, error) {
					return gtmsvc.CampaignAttribution{CampaignID: "c-2", NotTagged: true}, nil
				}
			},
			Check: func(t *testing.T, resp *connect.Response[pb.GetCampaignAttributionResponse]) {
				assert.True(t, resp.Msg.GetNotTagged())
				assert.Empty(t, resp.Msg.GetRows())
			},
		},
		{
			Name: "analytics not configured is Unavailable",
			Req:  connect.NewRequest(&pb.GetCampaignAttributionRequest{OrgId: testOrg, CampaignId: "c-1"}),
			Ctx:  gtm.AuthedContext(t),
			Setup: func(t *testing.T) {
				m.GetCampaignAttributionFunc = func(context.Context, gtmsvc.Actor, gtmsvc.GetCampaignAttributionInput) (gtmsvc.CampaignAttribution, error) {
					return gtmsvc.CampaignAttribution{}, gtmsvc.ErrAnalyticsUnavailable
				}
			},
			WantErr: connect.CodeUnavailable,
		},
	}, svc.GetCampaignAttribution)
}
