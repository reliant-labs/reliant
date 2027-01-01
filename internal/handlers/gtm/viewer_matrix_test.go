// Copyright (c) 2026 Reliant Labs

package gtm_test

import (
	"context"
	"errors"
	"slices"
	"sort"
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/featuregate"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/gtm/library"
	gtm "github.com/reliant-labs/reliant/internal/handlers/gtm"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// The viewer matrix for GtmService: the real handler over the real domain
// service, its Postgres store and the static featuregate, with a membership
// the test controls. orgA (tenant zero) and orgB are allowlisted; orgC is
// not. alice is a member of orgA, bob of orgB, carol of orgC, dave of orgA and
// orgB.
const (
	orgA = "55949942-3ee9-4cfc-bb7c-817bdba75186"
	orgB = "6a3c1f8e-0b7d-4e5a-9c2f-1d4e8b7a6c50"
	orgC = "7b4d2a9f-1c8e-4f6b-8d3a-2e5f9c8b7d61"
	// missing is a well-formed id no row has.
	missing = "00000000-0000-4000-8000-000000000000"
)

func matrixService(t *testing.T) (*gtm.Service, gtmsvc.Service) {
	t.Helper()
	members := map[string][]string{"alice": {orgA}, "bob": {orgB}, "carol": {orgC}, "dave": {orgA, orgB}}
	membership := &featuregate.MockMembership{IsMemberFunc: func(_ context.Context, userID, orgID string) (bool, bool, error) {
		for _, o := range members[userID] {
			if o == orgID {
				return true, true, nil
			}
		}
		return false, true, nil
	}}
	gate := featuregate.NewStatic(&configv1.GtmConfig{AllowedOrgIds: []string{orgA, orgB}}, membership)
	env := storetest.New(t)
	domain := gtmsvc.New(gtmsvc.Deps{Store: gtmsvc.NewStore(env.ORM), Gate: gate})
	return gtm.NewTestGtm(t, gtm.WithGtmDeps(gtm.Deps{Logger: testkit.Logger(t), Config: config.Defaults(), Service: domain})), domain
}

// rpcCall is one rpc called with a request valid by its rules, naming org
// and, where it takes one, the row id.
type rpcCall func(ctx context.Context, s *gtm.Service, org, id string) error

// everyRPC is every GtmService rpc but the ungated ones (ungatedRPCs).
// TestGtmViewerMatrixCoversEveryRPC holds it to the proto.
func everyRPC() map[string]rpcCall {
	return map[string]rpcCall{
		"GetGtmAttention": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.GetGtmAttention(ctx, connect.NewRequest(&pb.GetGtmAttentionRequest{OrgId: org}))
			return err
		},
		"ListStrategies": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.ListStrategies(ctx, connect.NewRequest(&pb.ListStrategiesRequest{OrgId: org}))
			return err
		},
		"GetStrategy": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.GetStrategy(ctx, connect.NewRequest(&pb.GetStrategyRequest{OrgId: org, Id: id}))
			return err
		},
		"CreateStrategy": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.CreateStrategy(ctx, connect.NewRequest(&pb.CreateStrategyRequest{OrgId: org, Name: "S"}))
			return err
		},
		"UpdateStrategy": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.UpdateStrategy(ctx, connect.NewRequest(&pb.UpdateStrategyRequest{OrgId: org, Id: id, ExpectedRevision: 1, Name: proto.String("S2")}))
			return err
		},
		"ListChannels": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.ListChannels(ctx, connect.NewRequest(&pb.ListChannelsRequest{OrgId: org}))
			return err
		},
		"GetChannel": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.GetChannel(ctx, connect.NewRequest(&pb.GetChannelRequest{OrgId: org, Id: id}))
			return err
		},
		"CreateChannel": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.CreateChannel(ctx, connect.NewRequest(&pb.CreateChannelRequest{
				OrgId: org, Key: "forum", Name: "Forum", Mode: pb.GtmChannelMode_GTM_CHANNEL_MODE_MANUAL,
			}))
			return err
		},
		"UpdateChannel": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.UpdateChannel(ctx, connect.NewRequest(&pb.UpdateChannelRequest{OrgId: org, Id: id, ExpectedRevision: 1, Name: proto.String("N")}))
			return err
		},
		"ListAssets": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.ListAssets(ctx, connect.NewRequest(&pb.ListAssetsRequest{OrgId: org, ItemId: proto.String(id)}))
			return err
		},
		"GetAsset": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.GetAsset(ctx, connect.NewRequest(&pb.GetAssetRequest{OrgId: org, Id: id}))
			return err
		},
		"CreateAssetUpload": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.CreateAssetUpload(ctx, connect.NewRequest(&pb.CreateAssetUploadRequest{
				OrgId: org, Target: &pb.CreateAssetUploadRequest_ItemId{ItemId: id}, Filename: "a.png", ContentType: "image/png", SizeBytes: 1,
			}))
			return err
		},
		"ConfirmAssetUpload": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.ConfirmAssetUpload(ctx, connect.NewRequest(&pb.ConfirmAssetUploadRequest{OrgId: org, AssetId: id}))
			return err
		},
		"GetAssetDownload": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.GetAssetDownload(ctx, connect.NewRequest(&pb.GetAssetDownloadRequest{OrgId: org, AssetId: id}))
			return err
		},
		"ListStrategyLibrary": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.ListStrategyLibrary(ctx, connect.NewRequest(&pb.ListStrategyLibraryRequest{OrgId: org}))
			return err
		},
		"GetStrategyLibraryEntry": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.GetStrategyLibraryEntry(ctx, connect.NewRequest(&pb.GetStrategyLibraryEntryRequest{OrgId: org, Key: bankKey()}))
			return err
		},
		"UseLibraryStrategy": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.UseLibraryStrategy(ctx, connect.NewRequest(&pb.UseLibraryStrategyRequest{OrgId: org, LibraryKey: bankKey()}))
			return err
		},
		"ListIdeas": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.ListIdeas(ctx, connect.NewRequest(&pb.ListIdeasRequest{OrgId: org}))
			return err
		},
		"GetIdea": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.GetIdea(ctx, connect.NewRequest(&pb.GetIdeaRequest{OrgId: org, Id: id}))
			return err
		},
		"CreateIdea": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.CreateIdea(ctx, connect.NewRequest(&pb.CreateIdeaRequest{OrgId: org, Kind: pb.GtmIdeaKind_GTM_IDEA_KIND_PRODUCT, Title: "I"}))
			return err
		},
		"UpdateIdea": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.UpdateIdea(ctx, connect.NewRequest(&pb.UpdateIdeaRequest{OrgId: org, Id: id, ExpectedRevision: 1, Title: proto.String("I2")}))
			return err
		},
		"SetIdeaStatus": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.SetIdeaStatus(ctx, connect.NewRequest(&pb.SetIdeaStatusRequest{
				OrgId: org, Id: id, ExpectedRevision: 1, Status: pb.GtmIdeaStatus_GTM_IDEA_STATUS_ACCEPTED,
			}))
			return err
		},
		"ListCampaigns": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.ListCampaigns(ctx, connect.NewRequest(&pb.ListCampaignsRequest{OrgId: org}))
			return err
		},
		"GetCampaign": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.GetCampaign(ctx, connect.NewRequest(&pb.GetCampaignRequest{OrgId: org, Id: id}))
			return err
		},
		"GetCampaignAttribution": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.GetCampaignAttribution(ctx, connect.NewRequest(&pb.GetCampaignAttributionRequest{OrgId: org, CampaignId: id}))
			return err
		},
		"CreateCampaign": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.CreateCampaign(ctx, connect.NewRequest(&pb.CreateCampaignRequest{OrgId: org, Name: "C", StrategyId: id}))
			return err
		},
		"UpdateCampaign": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.UpdateCampaign(ctx, connect.NewRequest(&pb.UpdateCampaignRequest{OrgId: org, Id: id, ExpectedRevision: 1, Name: proto.String("C2")}))
			return err
		},
		"ListItems": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.ListItems(ctx, connect.NewRequest(&pb.ListItemsRequest{OrgId: org}))
			return err
		},
		"GetItem": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.GetItem(ctx, connect.NewRequest(&pb.GetItemRequest{OrgId: org, Id: id}))
			return err
		},
		"CreateItem": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.CreateItem(ctx, connect.NewRequest(&pb.CreateItemRequest{OrgId: org, Format: pb.GtmItemFormat_GTM_ITEM_FORMAT_LONG_POST, Title: "T"}))
			return err
		},
		"UpdateItem": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.UpdateItem(ctx, connect.NewRequest(&pb.UpdateItemRequest{OrgId: org, Id: id, ExpectedRevision: 1, Title: proto.String("T2")}))
			return err
		},
		"CreateShareLink": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.CreateShareLink(ctx, connect.NewRequest(&pb.CreateShareLinkRequest{OrgId: org, Target: &pb.CreateShareLinkRequest_ItemId{ItemId: id}}))
			return err
		},
		"ActivateShareLink": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.ActivateShareLink(ctx, connect.NewRequest(&pb.ActivateShareLinkRequest{OrgId: org, Id: id, ExpectedRevision: 1}))
			return err
		},
		"RevokeShareLink": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.RevokeShareLink(ctx, connect.NewRequest(&pb.RevokeShareLinkRequest{OrgId: org, Id: id, ExpectedRevision: 1}))
			return err
		},
		"UpdateShareLink": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.UpdateShareLink(ctx, connect.NewRequest(&pb.UpdateShareLinkRequest{OrgId: org, Id: id, ExpectedRevision: 1}))
			return err
		},
		"ListShareLinks": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.ListShareLinks(ctx, connect.NewRequest(&pb.ListShareLinksRequest{OrgId: org, ItemId: proto.String(id)}))
			return err
		},
		"ListShareViews": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.ListShareViews(ctx, connect.NewRequest(&pb.ListShareViewsRequest{OrgId: org, LinkId: id}))
			return err
		},
		"RecordItemPublication": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.RecordItemPublication(ctx, connect.NewRequest(&pb.RecordItemPublicationRequest{OrgId: org, Id: id, ChannelId: id, PostUrl: "https://x.com/a/status/1"}))
			return err
		},
		"MarkItemEmailSent": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.MarkItemEmailSent(ctx, connect.NewRequest(&pb.MarkItemEmailSentRequest{OrgId: org, Id: id, ExpectedRevision: 1}))
			return err
		},
		"ResolveItemSend": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.ResolveItemSend(ctx, connect.NewRequest(&pb.ResolveItemSendRequest{OrgId: org, Id: id, ApprovalHash: "h"}))
			return err
		},
		"GetPositioning": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.GetPositioning(ctx, connect.NewRequest(&pb.GetPositioningRequest{OrgId: org}))
			return err
		},
		"UpdatePositioning": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.UpdatePositioning(ctx, connect.NewRequest(&pb.UpdatePositioningRequest{OrgId: org, PositioningMd: "p"}))
			return err
		},
		"ListPositioningRevisions": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.ListPositioningRevisions(ctx, connect.NewRequest(&pb.ListPositioningRevisionsRequest{OrgId: org}))
			return err
		},
		"RestorePositioningRevision": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.RestorePositioningRevision(ctx, connect.NewRequest(&pb.RestorePositioningRevisionRequest{OrgId: org, Revision: 1, ExpectedRevision: 1}))
			return err
		},
		"GetFirstPartySources": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.GetFirstPartySources(ctx, connect.NewRequest(&pb.GetFirstPartySourcesRequest{OrgId: org}))
			return err
		},
		"UpdateFirstPartySources": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.UpdateFirstPartySources(ctx, connect.NewRequest(&pb.UpdateFirstPartySourcesRequest{OrgId: org, Domains: []string{"acme.dev"}}))
			return err
		},
		"ListClaims": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.ListClaims(ctx, connect.NewRequest(&pb.ListClaimsRequest{OrgId: org}))
			return err
		},
		"UpsertClaim": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.UpsertClaim(ctx, connect.NewRequest(&pb.UpsertClaimRequest{
				OrgId: org, Text: proto.String("Free forever"), Category: pb.GtmClaimCategory_GTM_CLAIM_CATEGORY_PRICING.Enum(),
			}))
			return err
		},
		"ListCampaignWorkflows": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.ListCampaignWorkflows(ctx, connect.NewRequest(&pb.ListCampaignWorkflowsRequest{OrgId: org, CampaignId: id}))
			return err
		},
		"ListGtmWorkflows": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.ListGtmWorkflows(ctx, connect.NewRequest(&pb.ListGtmWorkflowsRequest{OrgId: org}))
			return err
		},
		"ListMetricSnapshots": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.ListMetricSnapshots(ctx, connect.NewRequest(&pb.ListMetricSnapshotsRequest{OrgId: org}))
			return err
		},
		"UpsertMetricSnapshot": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.UpsertMetricSnapshot(ctx, connect.NewRequest(&pb.UpsertMetricSnapshotRequest{
				OrgId: org, MetricKey: proto.String("mau"), PeriodStart: proto.String("2026-11-01"), PeriodEnd: proto.String("2026-11-30"), Value: proto.Float64(120),
			}))
			return err
		},
		"RenderDeck": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.RenderDeck(ctx, connect.NewRequest(&pb.RenderDeckRequest{OrgId: org, Title: "Seed", BodyMd: "# One\n\n---\n\n## Two"}))
			return err
		},
		"LinkCampaignWorkflow": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.LinkCampaignWorkflow(ctx, connect.NewRequest(&pb.LinkCampaignWorkflowRequest{
				OrgId: org, CampaignId: id, WorkflowId: id, Purpose: pb.GtmWorkflowPurpose_GTM_WORKFLOW_PURPOSE_DRAFTER,
			}))
			return err
		},
		"UnlinkCampaignWorkflow": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.UnlinkCampaignWorkflow(ctx, connect.NewRequest(&pb.UnlinkCampaignWorkflowRequest{OrgId: org, CampaignId: id, WorkflowId: id}))
			return err
		},
		"ListWorkflowTemplates": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.ListWorkflowTemplates(ctx, connect.NewRequest(&pb.ListWorkflowTemplatesRequest{OrgId: org}))
			return err
		},
		"GetWorkflowTemplate": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.GetWorkflowTemplate(ctx, connect.NewRequest(&pb.GetWorkflowTemplateRequest{OrgId: org, Key: "drafter"}))
			return err
		},
		"UpsertWorkflowTemplate": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.UpsertWorkflowTemplate(ctx, connect.NewRequest(&pb.UpsertWorkflowTemplateRequest{
				OrgId: org, Id: id, ExpectedRevision: 1, DefaultMachinePoolId: proto.String("pool-1"),
			}))
			return err
		},
		"CheckClaims": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.CheckClaims(ctx, connect.NewRequest(&pb.CheckClaimsRequest{OrgId: org, Text: "It is free."}))
			return err
		},
		"DeleteAsset": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.DeleteAsset(ctx, connect.NewRequest(&pb.DeleteAssetRequest{OrgId: org, AssetId: id}))
			return err
		},
		"GetApprovalSettings": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.GetApprovalSettings(ctx, connect.NewRequest(&pb.GetApprovalSettingsRequest{OrgId: org}))
			return err
		},
		"SetAutoRulesPaused": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.SetAutoRulesPaused(ctx, connect.NewRequest(&pb.SetAutoRulesPausedRequest{OrgId: org, Paused: true}))
			return err
		},
		"SetAutoSendCaps": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.SetAutoSendCaps(ctx, connect.NewRequest(&pb.SetAutoSendCapsRequest{OrgId: org, HourlyCap: 1, DailyCap: 1}))
			return err
		},
		"CreateAutoRule": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.CreateAutoRule(ctx, connect.NewRequest(&pb.CreateAutoRuleRequest{
				OrgId: org, Kind: pb.GtmAutoRuleKind_GTM_AUTO_RULE_KIND_ITEM_APPROVE, Settings: autoRuleSettings(),
			}))
			return err
		},
		"UpdateAutoRule": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.UpdateAutoRule(ctx, connect.NewRequest(&pb.UpdateAutoRuleRequest{OrgId: org, Id: id, ExpectedRevision: 1, Settings: autoRuleSettings()}))
			return err
		},
		"DeleteAutoRule": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.DeleteAutoRule(ctx, connect.NewRequest(&pb.DeleteAutoRuleRequest{OrgId: org, Id: id}))
			return err
		},
		"ListSuppressions": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.ListSuppressions(ctx, connect.NewRequest(&pb.ListSuppressionsRequest{OrgId: org}))
			return err
		},
		"AddSuppression": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.AddSuppression(ctx, connect.NewRequest(&pb.AddSuppressionRequest{OrgId: org, Entry: "optout@example.com"}))
			return err
		},
		"RemoveSuppression": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.RemoveSuppression(ctx, connect.NewRequest(&pb.RemoveSuppressionRequest{OrgId: org, Entry: "optout@example.com"}))
			return err
		},
		"ListAutoActions": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.ListAutoActions(ctx, connect.NewRequest(&pb.ListAutoActionsRequest{OrgId: org}))
			return err
		},
		"ListGmailSendAs": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.ListGmailSendAs(ctx, connect.NewRequest(&pb.ListGmailSendAsRequest{OrgId: org}))
			return err
		},
		// A sent email's thread (gtm_outcomes.proto).
		"GetItemThread": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.GetItemThread(ctx, connect.NewRequest(&pb.GetItemThreadRequest{OrgId: org, ItemId: id, Refresh: true}))
			return err
		},
		"DismissItemResponse": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.DismissItemResponse(ctx, connect.NewRequest(&pb.DismissItemResponseRequest{OrgId: org, ItemId: id}))
			return err
		},
		// Campaign steps and templates (gtm_steps.proto).
		"ListCampaignTemplates": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.ListCampaignTemplates(ctx, connect.NewRequest(&pb.ListCampaignTemplatesRequest{OrgId: org}))
			return err
		},
		"UpsertCampaignTemplate": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.UpsertCampaignTemplate(ctx, connect.NewRequest(&pb.UpsertCampaignTemplateRequest{
				OrgId: org, Key: "launch", Name: "Launch",
				Steps: []*pb.GtmCampaignTemplateStep{{Title: "Announce", Kind: pb.GtmCampaignStepKind_GTM_CAMPAIGN_STEP_KIND_PUBLISH}},
			}))
			return err
		},
		"ApplyCampaignTemplate": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.ApplyCampaignTemplate(ctx, connect.NewRequest(&pb.ApplyCampaignTemplateRequest{OrgId: org, CampaignId: id, TemplateKey: "outreach"}))
			return err
		},
		"ListCampaignSteps": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.ListCampaignSteps(ctx, connect.NewRequest(&pb.ListCampaignStepsRequest{OrgId: org, CampaignId: id}))
			return err
		},
		"UpdateCampaignStep": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.UpdateCampaignStep(ctx, connect.NewRequest(&pb.UpdateCampaignStepRequest{
				OrgId: org, Id: id, ExpectedRevision: 1, Status: pb.GtmCampaignStepStatus_GTM_CAMPAIGN_STEP_STATUS_DOING.Enum(),
			}))
			return err
		},
		"ReorderCampaignSteps": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.ReorderCampaignSteps(ctx, connect.NewRequest(&pb.ReorderCampaignStepsRequest{
				OrgId: org, CampaignId: id, Steps: []*pb.GtmCampaignStepRef{{Id: id, ExpectedRevision: 1}},
			}))
			return err
		},
		"AddCampaignStep": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.AddCampaignStep(ctx, connect.NewRequest(&pb.AddCampaignStepRequest{OrgId: org, CampaignId: id, Title: "Retro"}))
			return err
		},
		// Prospects (gtm_prospects.proto).
		"ListAccounts": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.ListAccounts(ctx, connect.NewRequest(&pb.ListAccountsRequest{OrgId: org}))
			return err
		},
		"UpsertAccount": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.UpsertAccount(ctx, connect.NewRequest(&pb.UpsertAccountRequest{OrgId: org, Id: id, ExpectedRevision: 1, Name: "Acme"}))
			return err
		},
		"ListContacts": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.ListContacts(ctx, connect.NewRequest(&pb.ListContactsRequest{OrgId: org, CampaignId: proto.String(id)}))
			return err
		},
		"UpsertContact": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.UpsertContact(ctx, connect.NewRequest(&pb.UpsertContactRequest{OrgId: org, Id: id, ExpectedRevision: 1, Name: "Ann"}))
			return err
		},
		"DeleteContact": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.DeleteContact(ctx, connect.NewRequest(&pb.DeleteContactRequest{OrgId: org, Id: id, Suppress: true}))
			return err
		},
		"ResetWorkAttempt": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.ResetWorkAttempt(ctx, connect.NewRequest(&pb.ResetWorkAttemptRequest{OrgId: org, WorkflowKey: "teardown-outreach", SubjectKind: pb.GtmWorkSubjectKind_GTM_WORK_SUBJECT_KIND_CONTACT, SubjectId: id}))
			return err
		},
		"AddContactsToCampaign": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.AddContactsToCampaign(ctx, connect.NewRequest(&pb.AddContactsToCampaignRequest{OrgId: org, CampaignId: id, ContactIds: []string{id}}))
			return err
		},
		"SetCampaignContactStatus": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.SetCampaignContactStatus(ctx, connect.NewRequest(&pb.SetCampaignContactStatusRequest{
				OrgId: org, CampaignId: id, ContactId: id, ExpectedRevision: 1, Status: pb.GtmProspectStatus_GTM_PROSPECT_STATUS_RESEARCHED,
			}))
			return err
		},
		"ImportContactsCSV": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.ImportContactsCSV(ctx, connect.NewRequest(&pb.ImportContactsCSVRequest{OrgId: org, Csv: "email,name\nann@example.com,Ann"}))
			return err
		},
		// CRM sync (gtm_crm.proto).
		"ListCrmOutbox": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.ListCrmOutbox(ctx, connect.NewRequest(&pb.ListCrmOutboxRequest{OrgId: org}))
			return err
		},
		"AckCrmSync": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.AckCrmSync(ctx, connect.NewRequest(&pb.AckCrmSyncRequest{OrgId: org, Id: id, Status: pb.GtmCrmOutboxStatus_GTM_CRM_OUTBOX_STATUS_DONE, CrmRef: "rec-1"}))
			return err
		},
		"RetryCrmSync": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.RetryCrmSync(ctx, connect.NewRequest(&pb.RetryCrmSyncRequest{OrgId: org, Id: id}))
			return err
		},
		"ListCrmConnectors": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.ListCrmConnectors(ctx, connect.NewRequest(&pb.ListCrmConnectorsRequest{OrgId: org}))
			return err
		},
		"UpsertCrmConnector": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.UpsertCrmConnector(ctx, connect.NewRequest(&pb.UpsertCrmConnectorRequest{
				OrgId: org, Id: id, ExpectedRevision: 1, Name: "CRM", Kind: pb.GtmCrmConnectorKind_GTM_CRM_CONNECTOR_KIND_MCP,
				ServerOrIntegration: "crm", CrmSystem: "crm",
			}))
			return err
		},
		"TestCrmConnector": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.TestCrmConnector(ctx, connect.NewRequest(&pb.TestCrmConnectorRequest{OrgId: org}))
			return err
		},
		"GetGtmSettings": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.GetGtmSettings(ctx, connect.NewRequest(&pb.GetGtmSettingsRequest{OrgId: org}))
			return err
		},
		"UpdateGtmSettings": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.UpdateGtmSettings(ctx, connect.NewRequest(&pb.UpdateGtmSettingsRequest{OrgId: org, ExpectedRevision: 0}))
			return err
		},
		"GetGtmBlog": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.GetGtmBlog(ctx, connect.NewRequest(&pb.GetGtmBlogRequest{OrgId: org}))
			return err
		},
		"SaveGtmBlog": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.SaveGtmBlog(ctx, connect.NewRequest(&pb.SaveGtmBlogRequest{OrgId: org, Title: "Blog", ChannelId: id}))
			return err
		},
		"PublishItemToBlog": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.PublishItemToBlog(ctx, connect.NewRequest(&pb.PublishItemToBlogRequest{OrgId: org, Id: id}))
			return err
		},
		"UnpublishItemFromBlog": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.UnpublishItemFromBlog(ctx, connect.NewRequest(&pb.UnpublishItemFromBlogRequest{OrgId: org, Id: id}))
			return err
		},
		// Ads (gtm_ads.proto).
		"ListAds": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.ListAds(ctx, connect.NewRequest(&pb.ListAdsRequest{OrgId: org}))
			return err
		},
		"SaveAdDraft": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.SaveAdDraft(ctx, connect.NewRequest(&pb.SaveAdDraftRequest{OrgId: org, ItemId: id}))
			return err
		},
		"CreateAdPaused": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.CreateAdPaused(ctx, connect.NewRequest(&pb.CreateAdPausedRequest{OrgId: org, Id: id, ExpectedHash: "h"}))
			return err
		},
		"ActivateAd": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.ActivateAd(ctx, connect.NewRequest(&pb.ActivateAdRequest{OrgId: org, Id: id, ExpectedHash: "h"}))
			return err
		},
		"PauseAd": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.PauseAd(ctx, connect.NewRequest(&pb.PauseAdRequest{OrgId: org, Id: id, ExpectedHash: "h"}))
			return err
		},
		"SetAdCaps": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.SetAdCaps(ctx, connect.NewRequest(&pb.SetAdCapsRequest{OrgId: org, Currency: "USD"}))
			return err
		},
		// Voice and messaging (gtm_voice.proto).
		"GetStyleGuides": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.GetStyleGuides(ctx, connect.NewRequest(&pb.GetStyleGuidesRequest{OrgId: org}))
			return err
		},
		"UpdateStyleGuide": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.UpdateStyleGuide(ctx, connect.NewRequest(&pb.UpdateStyleGuideRequest{
				OrgId: org, Scope: pb.GtmStyleScope_GTM_STYLE_SCOPE_ORG, GuideMd: "Plain words.",
			}))
			return err
		},
		"ListAngles": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.ListAngles(ctx, connect.NewRequest(&pb.ListAnglesRequest{OrgId: org}))
			return err
		},
		"GetAngle": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.GetAngle(ctx, connect.NewRequest(&pb.GetAngleRequest{OrgId: org, Id: id}))
			return err
		},
		"CreateAngle": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.CreateAngle(ctx, connect.NewRequest(&pb.CreateAngleRequest{OrgId: org, Key: "speed", Name: "Speed"}))
			return err
		},
		"UpdateAngle": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.UpdateAngle(ctx, connect.NewRequest(&pb.UpdateAngleRequest{OrgId: org, Id: id, ExpectedRevision: 1, Name: proto.String("N")}))
			return err
		},
		"SetCampaignDefaultAngle": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.SetCampaignDefaultAngle(ctx, connect.NewRequest(&pb.SetCampaignDefaultAngleRequest{OrgId: org, CampaignId: id, AngleId: id}))
			return err
		},
		"GetCampaignDefaultAngle": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.GetCampaignDefaultAngle(ctx, connect.NewRequest(&pb.GetCampaignDefaultAngleRequest{OrgId: org, CampaignId: id}))
			return err
		},
		"GetDraftingBrief": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.GetDraftingBrief(ctx, connect.NewRequest(&pb.GetDraftingBriefRequest{OrgId: org, CampaignId: id}))
			return err
		},
		// Signals (gtm_signals.proto).
		"ListSignalMonitors": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.ListSignalMonitors(ctx, connect.NewRequest(&pb.ListSignalMonitorsRequest{OrgId: org}))
			return err
		},
		"UpsertSignalMonitor": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.UpsertSignalMonitor(ctx, connect.NewRequest(&pb.UpsertSignalMonitorRequest{OrgId: org, Id: id, ExpectedRevision: 1, Name: "Deploy"}))
			return err
		},
		"DeleteSignalMonitor": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.DeleteSignalMonitor(ctx, connect.NewRequest(&pb.DeleteSignalMonitorRequest{OrgId: org, Id: id}))
			return err
		},
		"ListSignals": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.ListSignals(ctx, connect.NewRequest(&pb.ListSignalsRequest{OrgId: org, MonitorId: proto.String(id)}))
			return err
		},
		"GetSignal": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.GetSignal(ctx, connect.NewRequest(&pb.GetSignalRequest{OrgId: org, Id: id}))
			return err
		},
		"UpdateSignal": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.UpdateSignal(ctx, connect.NewRequest(&pb.UpdateSignalRequest{
				OrgId: org, Id: id, ExpectedRevision: 1, Status: pb.GtmSignalStatus_GTM_SIGNAL_STATUS_DISMISSED.Enum(),
			}))
			return err
		},
		"CreateSignal": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.CreateSignal(ctx, connect.NewRequest(&pb.CreateSignalRequest{OrgId: org, Url: "https://lobste.rs/s/abc123"}))
			return err
		},
		// Events (gtm_events.proto).
		"UpdateGtmEventPreferences": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.UpdateGtmEventPreferences(ctx, connect.NewRequest(&pb.UpdateGtmEventPreferencesRequest{
				OrgId: org, Preferences: &pb.GtmEventPreferences{HomeLabel: "Miami, FL", HomeCities: []string{"Miami"}},
			}))
			return err
		},
		"ListEvents": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.ListEvents(ctx, connect.NewRequest(&pb.ListEventsRequest{OrgId: org, CampaignId: proto.String(id)}))
			return err
		},
		"GetEvent": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.GetEvent(ctx, connect.NewRequest(&pb.GetEventRequest{OrgId: org, Id: id}))
			return err
		},
		"UpsertEvent": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.UpsertEvent(ctx, connect.NewRequest(&pb.UpsertEventRequest{OrgId: org, Name: "KCD Florida", StartsOn: "2027-02-19"}))
			return err
		},
		"SetEventStatus": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.SetEventStatus(ctx, connect.NewRequest(&pb.SetEventStatusRequest{
				OrgId: org, Id: id, ExpectedRevision: 1, Status: pb.GtmEventStatus_GTM_EVENT_STATUS_REGISTERED,
			}))
			return err
		},
		"DeleteEvent": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.DeleteEvent(ctx, connect.NewRequest(&pb.DeleteEventRequest{OrgId: org, Id: id}))
			return err
		},
		"AddEventContacts": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.AddEventContacts(ctx, connect.NewRequest(&pb.AddEventContactsRequest{
				OrgId: org, EventId: id, Contacts: []*pb.GtmEventContactInput{{ContactId: id}},
			}))
			return err
		},
		"RemoveEventContact": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.RemoveEventContact(ctx, connect.NewRequest(&pb.RemoveEventContactRequest{OrgId: org, EventId: id, ContactId: id}))
			return err
		},
		"ListEventSources": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.ListEventSources(ctx, connect.NewRequest(&pb.ListEventSourcesRequest{OrgId: org}))
			return err
		},
		"UpsertEventSource": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.UpsertEventSource(ctx, connect.NewRequest(&pb.UpsertEventSourceRequest{
				OrgId: org, Kind: pb.GtmEventSourceKind_GTM_EVENT_SOURCE_KIND_ICAL, Url: "https://example.com/miami.ics", Enabled: true,
			}))
			return err
		},
		"DeleteEventSource": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.DeleteEventSource(ctx, connect.NewRequest(&pb.DeleteEventSourceRequest{OrgId: org, Id: id}))
			return err
		},
	}
}

// autoRuleSettings is an ITEM_APPROVE rule's settings, valid by the rules.
func autoRuleSettings() *pb.GtmAutoRuleSettings {
	return &pb.GtmAutoRuleSettings{Name: "Posts", AllCampaigns: true, Formats: []pb.GtmItemFormat{pb.GtmItemFormat_GTM_ITEM_FORMAT_SHORT_POST}}
}

// badTimestamp is a Timestamp no time is: protovalidate lets it through,
// and the handler's conversion refuses it.
var badTimestamp = &timestamppb.Timestamp{Seconds: 1, Nanos: -1}

// withBadTimestamp is every rpc that converts a request Timestamp before
// the domain sees it, called with one that is not valid. Each must answer a
// refused caller the bare NotFound, never InvalidArgument.
func withBadTimestamp() map[string]rpcCall {
	return map[string]rpcCall{
		"CreateCampaign": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.CreateCampaign(ctx, connect.NewRequest(&pb.CreateCampaignRequest{OrgId: org, Name: "C", StrategyId: id, PeriodStart: badTimestamp}))
			return err
		},
		"UpdateCampaign": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.UpdateCampaign(ctx, connect.NewRequest(&pb.UpdateCampaignRequest{OrgId: org, Id: id, ExpectedRevision: 1, PeriodEnd: badTimestamp}))
			return err
		},
		"CreateItem": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.CreateItem(ctx, connect.NewRequest(&pb.CreateItemRequest{
				OrgId: org, Format: pb.GtmItemFormat_GTM_ITEM_FORMAT_LONG_POST, Title: "T", ScheduledAt: badTimestamp,
			}))
			return err
		},
		"UpdateItem": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.UpdateItem(ctx, connect.NewRequest(&pb.UpdateItemRequest{OrgId: org, Id: id, ExpectedRevision: 1, ScheduledAt: badTimestamp}))
			return err
		},
		"ListItems": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.ListItems(ctx, connect.NewRequest(&pb.ListItemsRequest{OrgId: org, ScheduledFrom: badTimestamp}))
			return err
		},
		"UpsertClaim": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.UpsertClaim(ctx, connect.NewRequest(&pb.UpsertClaimRequest{OrgId: org, Id: id, ExpectedRevision: 1, ExpiresOrRecheckAt: badTimestamp}))
			return err
		},
		"CreateStrategy": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.CreateStrategy(ctx, connect.NewRequest(&pb.CreateStrategyRequest{
				OrgId: org, Name: "S", Evidence: []*pb.GtmEvidence{{ObservedAt: badTimestamp}},
			}))
			return err
		},
		"UpdateStrategy": func(ctx context.Context, s *gtm.Service, org, id string) error {
			_, err := s.UpdateStrategy(ctx, connect.NewRequest(&pb.UpdateStrategyRequest{
				OrgId: org, Id: id, ExpectedRevision: 1, Evidence: &pb.GtmEvidenceList{Evidence: []*pb.GtmEvidence{{ObservedAt: badTimestamp}}},
			}))
			return err
		},
		"ListSignals": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.ListSignals(ctx, connect.NewRequest(&pb.ListSignalsRequest{OrgId: org, Since: badTimestamp}))
			return err
		},
		"CreateSignal": func(ctx context.Context, s *gtm.Service, org, _ string) error {
			_, err := s.CreateSignal(ctx, connect.NewRequest(&pb.CreateSignalRequest{OrgId: org, Url: "https://lobste.rs/s/abc123", PostedAt: badTimestamp}))
			return err
		},
	}
}

// ungatedRPCs are the GtmService rpcs outside the GTM gate: GetGtmAccess
// (which never errors) and the org switch, which a member of an org without
// GTM must reach (org_enablement_test.go covers who may).
var ungatedRPCs = []string{"GetGtmAccess", "GetGtmOrgEnablement", "SetGtmOrgEnabled"}

// deprecatedIdeaRPCs are the idea rpcs ideas-into-strategies deprecated: each
// answers Unimplemented to a caller GTM admits, and the bare NotFound to
// anyone else (removed in the gtm_ideas cleanup PR).
var deprecatedIdeaRPCs = []string{"ListIdeas", "GetIdea", "CreateIdea", "UpdateIdea", "SetIdeaStatus"}

// bankKey is a key of the embedded idea bank.
func bankKey() string { return library.All()[0].Key }

// TestGtmViewerMatrixCoversEveryRPC fails when an rpc is added to GtmService
// without a row in everyRPC, so the matrix below covers every rpc.
func TestGtmViewerMatrixCoversEveryRPC(t *testing.T) {
	t.Parallel()
	var want []string
	methods := pb.File_reliant_v1_gtm_proto.Services().ByName("GtmService").Methods()
	for i := 0; i < methods.Len(); i++ {
		if name := string(methods.Get(i).Name()); !slices.Contains(ungatedRPCs, name) {
			want = append(want, name)
		}
	}
	var got []string
	for name := range everyRPC() {
		got = append(got, name)
	}
	sort.Strings(want)
	sort.Strings(got)
	assert.Equal(t, want, got)
}

// requireRefused asserts err is the bare NotFound a missing row gets, byte
// for byte.
func requireRefused(t *testing.T, err error, missingRow error) {
	t.Helper()
	require.Error(t, err)
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
	assert.Equal(t, svcerr.ToConnect(missingRow).Message(), svcerr.ToConnect(err).Message())
}

func TestGtmViewerMatrix(t *testing.T) {
	svc, domain := matrixService(t)
	alice := sessionCtx(t, "alice")

	// A missing row, asked for by an entitled person: what every refusal
	// must be indistinguishable from.
	_, missingRow := svc.GetStrategy(alice, connect.NewRequest(&pb.GetStrategyRequest{OrgId: orgA, Id: missing}))
	require.Error(t, missingRow)
	require.Equal(t, connect.CodeNotFound, svcerr.Code(missingRow))

	refused := map[string]struct {
		ctx context.Context
		org string
	}{
		"a member of an org that is not allowlisted":     {sessionCtx(t, "carol"), orgC},
		"a non-member of an allowlisted org":             {sessionCtx(t, "carol"), orgA},
		"a member of org B asking for org A":             {sessionCtx(t, "bob"), orgA},
		"a member of both with a token bound to org B":   {tokenCtx("dave", orgB), orgA},
		"an allowlisted member with a token of org C":    {tokenCtx("alice", orgC), orgA},
		"a person of an unlisted org, with no org named": {sessionCtx(t, "carol"), ""},
	}
	for name, who := range refused {
		t.Run(name+": every rpc is the bare NotFound", func(t *testing.T) {
			for rpc, call := range everyRPC() {
				err := call(who.ctx, svc, who.org, missing)
				if !assert.Error(t, err, rpc) {
					continue
				}
				assert.Equal(t, connect.CodeNotFound, svcerr.Code(err), rpc)
				assert.Equal(t, svcerr.ToConnect(missingRow).Message(), svcerr.ToConnect(err).Message(), rpc)
			}
		})
		t.Run(name+": a timestamp that is not one is the bare NotFound too", func(t *testing.T) {
			for rpc, call := range withBadTimestamp() {
				err := call(who.ctx, svc, who.org, missing)
				if !assert.Error(t, err, rpc) {
					continue
				}
				assert.Equal(t, connect.CodeNotFound, svcerr.Code(err), rpc)
				assert.Equal(t, svcerr.ToConnect(missingRow).Message(), svcerr.ToConnect(err).Message(), rpc)
			}
		})
		t.Run(name+": GetGtmAccess is enabled=false, not an error", func(t *testing.T) {
			resp, err := svc.GetGtmAccess(who.ctx, connect.NewRequest(&pb.GetGtmAccessRequest{OrgId: who.org}))
			require.NoError(t, err)
			assert.False(t, resp.Msg.GetEnabled())
		})
	}

	t.Run("a refused caller breaking a request's rules still gets NotFound, never the rules", func(t *testing.T) {
		_, err := svc.CreateStrategy(sessionCtx(t, "carol"), connect.NewRequest(&pb.CreateStrategyRequest{OrgId: orgC}))
		requireRefused(t, err, missingRow)
		_, err = svc.CreateStrategy(alice, connect.NewRequest(&pb.CreateStrategyRequest{OrgId: orgA}))
		assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err))
	})

	t.Run("protovalidate runs: a rule only it enforces is InvalidArgument for an admitted caller", func(t *testing.T) {
		// size_bytes lte 64 MiB is protovalidate's alone: without it the
		// domain answers Unavailable here (no asset store is wired).
		huge := &pb.CreateAssetUploadRequest{
			OrgId: orgA, Target: &pb.CreateAssetUploadRequest_ItemId{ItemId: missing},
			Filename: "a.png", ContentType: "image/png", SizeBytes: 100 << 20,
		}
		_, err := svc.CreateAssetUpload(alice, connect.NewRequest(huge))
		assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err))
		assert.Contains(t, svcerr.ToConnect(err).Message(), "size_bytes")
		huge.OrgId = orgC
		_, err = svc.CreateAssetUpload(sessionCtx(t, "carol"), connect.NewRequest(huge))
		requireRefused(t, err, missingRow)
	})

	t.Run("an admitted caller's bad timestamp is InvalidArgument naming the field", func(t *testing.T) {
		for rpc, call := range withBadTimestamp() {
			err := call(alice, svc, orgA, missing)
			assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err), rpc)
		}
	})

	t.Run("GetGtmAccess is enabled for an allowlisted member", func(t *testing.T) {
		resp, err := svc.GetGtmAccess(alice, connect.NewRequest(&pb.GetGtmAccessRequest{OrgId: orgA}))
		require.NoError(t, err)
		assert.True(t, resp.Msg.GetEnabled())
	})

	t.Run("the deprecated idea rpcs are Unimplemented for an admitted caller, NotFound for anyone else", func(t *testing.T) {
		rpcs := everyRPC()
		for _, rpc := range deprecatedIdeaRPCs {
			err := rpcs[rpc](alice, svc, orgA, missing)
			assert.Equal(t, connect.CodeUnimplemented, svcerr.Code(err), rpc)
			assert.Contains(t, svcerr.ToConnect(err).Message(), "folded into strategies", rpc)
			for _, who := range refused {
				requireRefused(t, rpcs[rpc](who.ctx, svc, who.org, missing), missingRow)
			}
		}
	})

	// Org A's rows, made by alice.
	strategy, err := svc.CreateStrategy(alice, connect.NewRequest(&pb.CreateStrategyRequest{OrgId: orgA, Name: "Launch"}))
	require.NoError(t, err)
	assert.Equal(t, pb.GtmStrategySource_GTM_STRATEGY_SOURCE_HUMAN, strategy.Msg.GetStrategy().GetSource(), "a session is a Person")
	assert.Equal(t, pb.GtmStrategyStatus_GTM_STRATEGY_STATUS_PROPOSED, strategy.Msg.GetStrategy().GetStatus(), "unset is PROPOSED")

	t.Run("org B cannot read org A even when both are allowlisted", func(t *testing.T) {
		bob := sessionCtx(t, "bob")
		strategyID := strategy.Msg.GetStrategy().GetId()
		for _, org := range []string{orgB, orgA} {
			_, err := svc.GetStrategy(bob, connect.NewRequest(&pb.GetStrategyRequest{OrgId: org, Id: strategyID}))
			requireRefused(t, err, missingRow)
			_, err = svc.UpdateStrategy(bob, connect.NewRequest(&pb.UpdateStrategyRequest{OrgId: org, Id: strategyID, ExpectedRevision: 1, Name: proto.String("x")}))
			requireRefused(t, err, missingRow)
		}
		list, err := svc.ListStrategies(bob, connect.NewRequest(&pb.ListStrategiesRequest{OrgId: orgB}))
		require.NoError(t, err)
		assert.Empty(t, list.Msg.GetStrategies())
		// dave, a member of both, sees it in org A only.
		dave := sessionCtx(t, "dave")
		_, err = svc.GetStrategy(dave, connect.NewRequest(&pb.GetStrategyRequest{OrgId: orgB, Id: strategyID}))
		requireRefused(t, err, missingRow)
		got, err := svc.GetStrategy(dave, connect.NewRequest(&pb.GetStrategyRequest{OrgId: orgA, Id: strategyID}))
		require.NoError(t, err)
		assert.Equal(t, "Launch", got.Msg.GetStrategy().GetName())
	})

	t.Run("a revision conflict carries GtmRevisionConflict", func(t *testing.T) {
		made, err := svc.CreateStrategy(alice, connect.NewRequest(&pb.CreateStrategyRequest{OrgId: orgA, Name: "Conflict"}))
		require.NoError(t, err)
		id := made.Msg.GetStrategy().GetId()
		_, err = svc.UpdateStrategy(alice, connect.NewRequest(&pb.UpdateStrategyRequest{OrgId: orgA, Id: id, ExpectedRevision: 1, Name: proto.String("v2")}))
		require.NoError(t, err)
		_, err = svc.UpdateStrategy(alice, connect.NewRequest(&pb.UpdateStrategyRequest{OrgId: orgA, Id: id, ExpectedRevision: 1, Name: proto.String("v3")}))
		var ce *connect.Error
		require.True(t, errors.As(err, &ce))
		assert.Equal(t, connect.CodeAborted, ce.Code())
		require.Len(t, ce.Details(), 1)
		v, derr := ce.Details()[0].Value()
		require.NoError(t, derr)
		assert.True(t, proto.Equal(&pb.GtmRevisionConflict{Id: id, ExpectedRevision: 1, CurrentRevision: 2}, v), "%v", v)
	})

	t.Run("an email's thread: every member of its org reads it, nobody else; only a person dismisses", func(t *testing.T) {
		item, err := svc.CreateItem(alice, connect.NewRequest(&pb.CreateItemRequest{
			OrgId: orgA, Format: pb.GtmItemFormat_GTM_ITEM_FORMAT_EMAIL, Title: "Mail", EmailTo: []string{"ann@example.com"}, EmailSubject: "News",
		}))
		require.NoError(t, err)
		itemID := item.Msg.GetItem().GetId()
		for _, who := range []context.Context{alice, sessionCtx(t, "dave")} {
			got, err := svc.GetItemThread(who, connect.NewRequest(&pb.GetItemThreadRequest{OrgId: orgA, ItemId: itemID, Refresh: true}))
			require.NoError(t, err)
			assert.Empty(t, got.Msg.GetMessages())
			assert.False(t, got.Msg.GetCanRefresh(), "not sent: nothing to read from Gmail")
			assert.NotEmpty(t, got.Msg.GetRefreshNote())
		}
		_, err = svc.GetItemThread(sessionCtx(t, "bob"), connect.NewRequest(&pb.GetItemThreadRequest{OrgId: orgB, ItemId: itemID}))
		requireRefused(t, err, missingRow)
		_, err = svc.DismissItemResponse(tokenCtx("alice", orgA), connect.NewRequest(&pb.DismissItemResponseRequest{OrgId: orgA, ItemId: itemID}))
		assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "a token may not dismiss")
		_, err = svc.DismissItemResponse(alice, connect.NewRequest(&pb.DismissItemResponseRequest{OrgId: orgA, ItemId: itemID}))
		assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "a person gets past the person check; the item is not sent")
	})

	t.Run("the CRM sync: every member reads and acknowledges; only a person edits connectors and settings or retries", func(t *testing.T) {
		token := tokenCtx("alice", orgA)
		_, err := svc.UpsertCrmConnector(token, connect.NewRequest(&pb.UpsertCrmConnectorRequest{
			OrgId: orgA, Name: "CRM", Kind: pb.GtmCrmConnectorKind_GTM_CRM_CONNECTOR_KIND_MCP, ServerOrIntegration: "crm", CrmSystem: "crm",
		}))
		assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "a token may not edit a connector")
		_, err = svc.TestCrmConnector(token, connect.NewRequest(&pb.TestCrmConnectorRequest{OrgId: orgA}))
		assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err))
		_, err = svc.UpdateGtmSettings(token, connect.NewRequest(&pb.UpdateGtmSettingsRequest{OrgId: orgA, CrmIncludeBodies: true}))
		assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "a token may not opt bodies in")
		_, err = svc.RetryCrmSync(token, connect.NewRequest(&pb.RetryCrmSyncRequest{OrgId: orgA, Id: missing}))
		assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err))

		conn, err := svc.UpsertCrmConnector(alice, connect.NewRequest(&pb.UpsertCrmConnectorRequest{
			OrgId: orgA, Name: "CRM", Kind: pb.GtmCrmConnectorKind_GTM_CRM_CONNECTOR_KIND_MCP, ServerOrIntegration: "crm", CrmSystem: "crm",
			MappingJson: `{"contact_upsert":{"tool":"mcp__crm__upsert","args":{"email":"{{contact.email}}"}}}`, Enabled: true,
		}))
		require.NoError(t, err)
		assert.True(t, conn.Msg.GetConnector().GetEnabled())
		_, err = svc.UpsertContact(token, connect.NewRequest(&pb.UpsertContactRequest{OrgId: orgA, Name: "Crm Ann", Email: "crm-ann@example.com"}))
		require.NoError(t, err)
		list, err := svc.ListCrmOutbox(token, connect.NewRequest(&pb.ListCrmOutboxRequest{OrgId: orgA}))
		require.NoError(t, err)
		var row *pb.GtmCrmOutboxRow
		for _, r := range list.Msg.GetRows() {
			if r.GetKind() == pb.GtmCrmOutboxKind_GTM_CRM_OUTBOX_KIND_CONTACT_UPSERT && r.GetRendered().GetCall() != nil &&
				r.GetRendered().GetCall().GetArgumentsJson() == `{"email":"crm-ann@example.com"}` {
				row = r
			}
		}
		require.NotNil(t, row, "the contact's upsert, rendered")
		ack, err := svc.AckCrmSync(token, connect.NewRequest(&pb.AckCrmSyncRequest{OrgId: orgA, Id: row.GetId(), Status: pb.GtmCrmOutboxStatus_GTM_CRM_OUTBOX_STATUS_DONE, CrmRef: "rec-ann"}))
		require.NoError(t, err)
		assert.Equal(t, "crm", ack.Msg.GetRow().GetCrmSystem())
		_, err = svc.AckCrmSync(sessionCtx(t, "bob"), connect.NewRequest(&pb.AckCrmSyncRequest{OrgId: orgB, Id: row.GetId(), Status: pb.GtmCrmOutboxStatus_GTM_CRM_OUTBOX_STATUS_DONE}))
		requireRefused(t, err, missingRow)
		_, err = svc.AckCrmSync(alice, connect.NewRequest(&pb.AckCrmSyncRequest{OrgId: orgA, Id: row.GetId()}))
		assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err), "a status is required")
		set, err := svc.GetGtmSettings(sessionCtx(t, "dave"), connect.NewRequest(&pb.GetGtmSettingsRequest{OrgId: orgA}))
		require.NoError(t, err)
		assert.False(t, set.Msg.GetSettings().GetCrmIncludeBodies(), "off by default")
	})

	t.Run("an access token is an Agent; a session is a Person", func(t *testing.T) {
		token := tokenCtx("alice", orgA)
		item, err := svc.CreateItem(alice, connect.NewRequest(&pb.CreateItemRequest{OrgId: orgA, Format: pb.GtmItemFormat_GTM_ITEM_FORMAT_LONG_POST, Title: "Post"}))
		require.NoError(t, err)
		itemID := item.Msg.GetItem().GetId()
		approve := &pb.UpdateItemRequest{OrgId: orgA, Id: itemID, ExpectedRevision: 1, Status: pb.GtmItemStatus_GTM_ITEM_STATUS_APPROVED.Enum()}

		_, err = svc.UpdateItem(token, connect.NewRequest(approve))
		assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "a token may not approve")
		assert.Equal(t, "only a person can approve an item", svcerr.ToConnect(err).Message())

		claim, err := svc.UpsertClaim(alice, connect.NewRequest(&pb.UpsertClaimRequest{
			OrgId: orgA, Text: proto.String("Free forever"), Category: pb.GtmClaimCategory_GTM_CLAIM_CATEGORY_PRICING.Enum(),
		}))
		require.NoError(t, err)
		verify := &pb.UpsertClaimRequest{
			OrgId: orgA, Id: claim.Msg.GetClaim().GetId(), ExpectedRevision: 1, Status: pb.GtmClaimStatus_GTM_CLAIM_STATUS_VERIFIED.Enum(),
			SourceUrl: proto.String("https://example.com/pricing"), SourceKind: pb.GtmClaimSourceKind_GTM_CLAIM_SOURCE_KIND_PRICING_CATALOG.Enum(),
		}
		_, err = svc.UpsertClaim(token, connect.NewRequest(verify))
		assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "a token may not verify a fact a person added")

		_, err = svc.ResolveItemSend(token, connect.NewRequest(&pb.ResolveItemSendRequest{OrgId: orgA, Id: itemID, ApprovalHash: "h"}))
		assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "a token may not resolve a send")

		// The same acts in a session: a Person.
		approved, err := svc.UpdateItem(alice, connect.NewRequest(approve))
		require.NoError(t, err)
		assert.Equal(t, pb.GtmItemStatus_GTM_ITEM_STATUS_APPROVED, approved.Msg.GetItem().GetStatus())
		verified, err := svc.UpsertClaim(alice, connect.NewRequest(verify))
		require.NoError(t, err)
		assert.Equal(t, pb.GtmClaimStatus_GTM_CLAIM_STATUS_VERIFIED, verified.Msg.GetClaim().GetStatus())
		assert.Equal(t, "alice", verified.Msg.GetClaim().GetVerifiedBy())
		assert.Equal(t, pb.GtmActorKind_GTM_ACTOR_KIND_PERSON, verified.Msg.GetClaim().GetVerifiedByKind())
		assert.Equal(t, pb.GtmVerificationMethod_GTM_VERIFICATION_METHOD_PERSON, verified.Msg.GetClaim().GetVerificationMethod())
		_, err = svc.ResolveItemSend(alice, connect.NewRequest(&pb.ResolveItemSendRequest{OrgId: orgA, Id: itemID, ApprovalHash: "h"}))
		assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "a person gets past the person check; the item is not held")
	})

	t.Run("metric snapshots: a token records unverified values with a source, a session verifies", func(t *testing.T) {
		token := tokenCtx("alice", orgA)
		record := &pb.UpsertMetricSnapshotRequest{
			OrgId: orgA, MetricKey: proto.String("Revenue USD"), PeriodStart: proto.String("2026-11-01"), PeriodEnd: proto.String("2026-11-30"),
			Value: proto.Float64(4200.5), Unit: proto.String("USD"),
		}
		_, err := svc.UpsertMetricSnapshot(token, connect.NewRequest(record))
		assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err), "an agent's value names its source")
		record.Source = proto.String("Stripe export, 2026-12-01")
		rec, err := svc.UpsertMetricSnapshot(token, connect.NewRequest(record))
		require.NoError(t, err)
		got := rec.Msg.GetSnapshot()
		assert.True(t, rec.Msg.GetCreated())
		assert.Equal(t, "revenue_usd", got.GetMetricKey())
		assert.Equal(t, "2026-11-01", got.GetPeriodStart(), "a DATE round-trips as the day it was")
		assert.Equal(t, "2026-11-30", got.GetPeriodEnd())
		assert.InDelta(t, 4200.5, got.GetValue(), 0)
		assert.Equal(t, pb.GtmMetricSnapshotStatus_GTM_METRIC_SNAPSHOT_STATUS_UNVERIFIED, got.GetStatus())
		assert.Equal(t, pb.GtmActorKind_GTM_ACTOR_KIND_AGENT, got.GetRecordedByKind())

		_, err = svc.UpsertMetricSnapshot(alice, connect.NewRequest(record))
		assert.Equal(t, connect.CodeAlreadyExists, svcerr.Code(err), "one live value per metric and period")

		verify := &pb.UpsertMetricSnapshotRequest{OrgId: orgA, Id: got.GetId(), ExpectedRevision: 1, Status: pb.GtmMetricSnapshotStatus_GTM_METRIC_SNAPSHOT_STATUS_VERIFIED.Enum()}
		_, err = svc.UpsertMetricSnapshot(token, connect.NewRequest(verify))
		assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "a token may not verify")
		verified, err := svc.UpsertMetricSnapshot(alice, connect.NewRequest(verify))
		require.NoError(t, err)
		assert.Equal(t, pb.GtmMetricSnapshotStatus_GTM_METRIC_SNAPSHOT_STATUS_VERIFIED, verified.Msg.GetSnapshot().GetStatus())
		assert.Equal(t, "alice", verified.Msg.GetSnapshot().GetVerifiedBy())

		list, err := svc.ListMetricSnapshots(alice, connect.NewRequest(&pb.ListMetricSnapshotsRequest{OrgId: orgA, From: "2026-11-30", To: "2026-12-31"}))
		require.NoError(t, err)
		require.Len(t, list.Msg.GetSnapshots(), 1, "a period ending on from overlaps the window")
		none, err := svc.ListMetricSnapshots(alice, connect.NewRequest(&pb.ListMetricSnapshotsRequest{OrgId: orgA, From: "2026-12-01"}))
		require.NoError(t, err)
		assert.Empty(t, none.Msg.GetSnapshots())
		other, err := svc.ListMetricSnapshots(sessionCtx(t, "bob"), connect.NewRequest(&pb.ListMetricSnapshotsRequest{OrgId: orgB}))
		require.NoError(t, err)
		assert.Empty(t, other.Msg.GetSnapshots(), "org A's values are never org B's")
	})

	t.Run("a DECK item is stored (the widened format CHECKs) and renders for a token", func(t *testing.T) {
		token := tokenCtx("alice", orgA)
		body := "# Seed\n\nNote: open with it\n\n---\n\n## Traction\n\nSource: analytics"
		item, err := svc.CreateItem(token, connect.NewRequest(&pb.CreateItemRequest{OrgId: orgA, Format: pb.GtmItemFormat_GTM_ITEM_FORMAT_DECK, Title: "Seed deck", BodyMd: body}))
		require.NoError(t, err)
		assert.Equal(t, pb.GtmItemFormat_GTM_ITEM_FORMAT_DECK, item.Msg.GetItem().GetFormat())
		got, err := svc.GetItem(alice, connect.NewRequest(&pb.GetItemRequest{OrgId: orgA, Id: item.Msg.GetItem().GetId()}))
		require.NoError(t, err)
		assert.Equal(t, pb.GtmItemFormat_GTM_ITEM_FORMAT_DECK, got.Msg.GetItem().GetFormat())
		page, err := svc.RenderDeck(token, connect.NewRequest(&pb.RenderDeckRequest{OrgId: orgA, Title: "Seed deck", BodyMd: body, OmitNotes: true}))
		require.NoError(t, err)
		assert.EqualValues(t, 2, page.Msg.GetSlideCount())
		assert.NotContains(t, page.Msg.GetHtml(), "open with it")
		_, err = svc.RenderDeck(alice, connect.NewRequest(&pb.RenderDeckRequest{OrgId: orgA, BodyMd: "\n---\n"}))
		assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err))
	})

	t.Run("the strategy library, positioning and a strategy from it, mapped both ways", func(t *testing.T) {
		pos, err := svc.UpdatePositioning(alice, connect.NewRequest(&pb.UpdatePositioningRequest{
			OrgId: orgA, PositioningMd: "We help teams ship.",
			BusinessType:   pb.GtmBusinessType_GTM_BUSINESS_TYPE_DEVELOPER_TOOLS,
			BusinessModels: []pb.GtmBusinessModel{pb.GtmBusinessModel_GTM_BUSINESS_MODEL_FREEMIUM},
		}))
		require.NoError(t, err)
		assert.Equal(t, pb.GtmBusinessType_GTM_BUSINESS_TYPE_DEVELOPER_TOOLS, pos.Msg.GetPositioning().GetBusinessType())
		assert.Equal(t, []pb.GtmBusinessModel{pb.GtmBusinessModel_GTM_BUSINESS_MODEL_FREEMIUM}, pos.Msg.GetPositioning().GetBusinessModels())

		diverse, err := svc.ListStrategyLibrary(alice, connect.NewRequest(&pb.ListStrategyLibraryRequest{
			OrgId: orgA, Diverse: proto.Bool(true), FitsMyBusiness: proto.Bool(true), PageSize: 12,
		}))
		require.NoError(t, err)
		require.NotEmpty(t, diverse.Msg.GetEntries())
		assert.LessOrEqual(t, len(diverse.Msg.GetEntries()), 12)
		assert.Empty(t, diverse.Msg.GetNextPageToken(), "diverse is unpaged")
		categories := map[pb.GtmStrategyCategory]bool{}
		for _, e := range diverse.Msg.GetEntries() {
			categories[e.GetCategory()] = true
			assert.NotEqual(t, pb.GtmStrategyCategory_GTM_STRATEGY_CATEGORY_UNSPECIFIED, e.GetCategory(), e.GetKey())
		}
		assert.Greater(t, len(categories), 1, "diverse spans categories")

		filtered, err := svc.ListStrategyLibrary(alice, connect.NewRequest(&pb.ListStrategyLibraryRequest{
			OrgId:      orgA,
			Categories: []pb.GtmStrategyCategory{pb.GtmStrategyCategory_GTM_STRATEGY_CATEGORY_COMMUNITY_EVENTS},
		}))
		require.NoError(t, err)
		require.NotEmpty(t, filtered.Msg.GetEntries())
		for _, e := range filtered.Msg.GetEntries() {
			assert.Equal(t, pb.GtmStrategyCategory_GTM_STRATEGY_CATEGORY_COMMUNITY_EVENTS, e.GetCategory())
		}

		_, err = svc.ListStrategyLibrary(alice, connect.NewRequest(&pb.ListStrategyLibraryRequest{OrgId: orgA, Effort: proto.String("LOW")}))
		assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err), "the bank's vocabularies are lowercase")

		key := bankKey()
		entry, err := svc.GetStrategyLibraryEntry(alice, connect.NewRequest(&pb.GetStrategyLibraryEntryRequest{OrgId: orgA, Key: key}))
		require.NoError(t, err)
		require.NotEmpty(t, entry.Msg.GetEntry().GetTailorQuestions())
		question := entry.Msg.GetEntry().GetTailorQuestions()[0]

		made, err := svc.CreateStrategy(alice, connect.NewRequest(&pb.CreateStrategyRequest{
			OrgId: orgA, Name: "From the bank", LibraryKey: key, BodyMd: "Why now.",
			Evidence:            []*pb.GtmEvidence{{Kind: "note", Title: "asked"}},
			TailorAnswers:       []*pb.GtmTailorAnswer{{Question: question, Answer: "Developers at small teams."}},
			SuggestedWorkflowMd: "Weekly digest.",
		}))
		require.NoError(t, err)
		got := made.Msg.GetStrategy()
		assert.Equal(t, key, got.GetLibraryKey())
		assert.Equal(t, "Why now.", got.GetBodyMd())
		assert.Equal(t, "asked", got.GetEvidence()[0].GetTitle())
		assert.Equal(t, "Developers at small teams.", got.GetTailorAnswers()[0].GetAnswer())
		assert.Equal(t, "Weekly digest.", got.GetSuggestedWorkflowMd())

		cleared, err := svc.UpdateStrategy(alice, connect.NewRequest(&pb.UpdateStrategyRequest{
			OrgId: orgA, Id: got.GetId(), ExpectedRevision: got.GetRevision(),
			TailorAnswers: &pb.GtmTailorAnswerList{}, LibraryKey: proto.String(""), Evidence: &pb.GtmEvidenceList{},
		}))
		require.NoError(t, err)
		assert.Empty(t, cleared.Msg.GetStrategy().GetTailorAnswers())
		assert.Empty(t, cleared.Msg.GetStrategy().GetLibraryKey())
		assert.Empty(t, cleared.Msg.GetStrategy().GetEvidence())
		assert.Equal(t, "Weekly digest.", cleared.Msg.GetStrategy().GetSuggestedWorkflowMd(), "unset is left alone")

		used, err := svc.UseLibraryStrategy(alice, connect.NewRequest(&pb.UseLibraryStrategyRequest{
			OrgId: orgA, LibraryKey: key, TailorAnswers: []*pb.GtmTailorAnswer{{Question: question, Answer: "Founders."}},
		}))
		require.NoError(t, err)
		assert.Equal(t, pb.GtmStrategyStatus_GTM_STRATEGY_STATUS_PROPOSED, used.Msg.GetStrategy().GetStatus())
		assert.Equal(t, "Founders.", used.Msg.GetStrategy().GetTailorAnswers()[0].GetAnswer())

		_, err = svc.CreateStrategy(alice, connect.NewRequest(&pb.CreateStrategyRequest{OrgId: orgA, Name: "x", LibraryKey: "no-such-entry"}))
		assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err), "a library key must be in the library")
	})

	t.Run("a campaign may stand without a strategy, and leave one", func(t *testing.T) {
		alone, err := svc.CreateCampaign(alice, connect.NewRequest(&pb.CreateCampaignRequest{OrgId: orgA, Name: "Standalone"}))
		require.NoError(t, err)
		assert.Empty(t, alone.Msg.GetCampaign().GetStrategyId())
		linked, err := svc.UpdateCampaign(alice, connect.NewRequest(&pb.UpdateCampaignRequest{
			OrgId: orgA, Id: alone.Msg.GetCampaign().GetId(), ExpectedRevision: 1, StrategyId: proto.String(strategy.Msg.GetStrategy().GetId()),
		}))
		require.NoError(t, err)
		assert.Equal(t, strategy.Msg.GetStrategy().GetId(), linked.Msg.GetCampaign().GetStrategyId())
		unlinked, err := svc.UpdateCampaign(alice, connect.NewRequest(&pb.UpdateCampaignRequest{
			OrgId: orgA, Id: alone.Msg.GetCampaign().GetId(), ExpectedRevision: 2, StrategyId: proto.String(""),
		}))
		require.NoError(t, err)
		assert.Empty(t, unlinked.Msg.GetCampaign().GetStrategyId())
	})

	t.Run("an access token is an Agent on every rpc, with no exception left", func(t *testing.T) {
		token := tokenCtx("alice", orgA)
		_, err := svc.DeleteAsset(token, connect.NewRequest(&pb.DeleteAssetRequest{OrgId: orgA, AssetId: missing}))
		assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err))
		_, err = svc.UpdateStrategy(token, connect.NewRequest(&pb.UpdateStrategyRequest{
			OrgId: orgA, Id: strategy.Msg.GetStrategy().GetId(), ExpectedRevision: 1,
			Status: pb.GtmStrategyStatus_GTM_STRATEGY_STATUS_ACTIVE.Enum(),
		}))
		assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "a token may not activate a strategy")
		// A token names the org's first-party sources as an agent: recorded
		// as one, and a list a person set it may not change.
		set, err := svc.UpdateFirstPartySources(token, connect.NewRequest(&pb.UpdateFirstPartySourcesRequest{OrgId: orgA, Domains: []string{"acme.dev"}}))
		require.NoError(t, err)
		assert.Equal(t, pb.GtmActorKind_GTM_ACTOR_KIND_AGENT, set.Msg.GetSources().GetUpdatedByKind())
		assert.Empty(t, set.Msg.GetSources().GetUpdatedChatId(), "a token has no chat")
		_, err = svc.UpdateFirstPartySources(alice, connect.NewRequest(&pb.UpdateFirstPartySourcesRequest{OrgId: orgA, ExpectedRevision: 1, Domains: []string{"acme.dev"}}))
		require.NoError(t, err)
		_, err = svc.UpdateFirstPartySources(token, connect.NewRequest(&pb.UpdateFirstPartySourcesRequest{OrgId: orgA, ExpectedRevision: 2, Domains: []string{"evil.example"}}))
		assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "a token may not change a list a person set")
		_, err = svc.UpdatePositioning(token, connect.NewRequest(&pb.UpdatePositioningRequest{OrgId: orgA, ExpectedRevision: 1, ConfirmedByPerson: true}))
		assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err), "no person is behind a token to confirm")
		assert.Contains(t, svcerr.ToConnect(err).Message(), "confirmed_by_person")
		for _, c := range []auth.Credential{auth.CredentialOAuthClient, auth.CredentialIdentityToken, auth.CredentialUnknown} {
			_, err = svc.DeleteAsset(credentialCtx("alice", c), connect.NewRequest(&pb.DeleteAssetRequest{OrgId: orgA, AssetId: missing}))
			assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), c.String())
		}
	})

	t.Run("campaign steps: a token is an Agent (DOING/DONE only), a session a Person", func(t *testing.T) {
		token := tokenCtx("alice", orgA)
		c, err := svc.CreateCampaign(token, connect.NewRequest(&pb.CreateCampaignRequest{
			OrgId: orgA, Name: "Outbound", StrategyId: strategy.Msg.GetStrategy().GetId(), TemplateKey: "outreach", DirectionMd: "ML teams first.",
		}))
		require.NoError(t, err, "an agent may start a campaign from a template")
		assert.Equal(t, "ML teams first.", c.Msg.GetCampaign().GetDirectionMd())
		assert.Equal(t, pb.GtmActorKind_GTM_ACTOR_KIND_AGENT, c.Msg.GetCampaign().GetDirectionUpdatedByKind())
		assert.Equal(t, "alice", c.Msg.GetCampaign().GetDirectionUpdatedBy())
		assert.NotNil(t, c.Msg.GetCampaign().GetDirectionUpdatedAt())

		// A campaign's status is a person's: a token neither creates a live
		// campaign nor moves one, so it cannot launder a direction through
		// DRAFT.
		campaignID := c.Msg.GetCampaign().GetId()
		_, err = svc.CreateCampaign(token, connect.NewRequest(&pb.CreateCampaignRequest{
			OrgId: orgA, Name: "Live", StrategyId: strategy.Msg.GetStrategy().GetId(),
			Status: pb.GtmCampaignStatus_GTM_CAMPAIGN_STATUS_ACTIVE.Enum(),
		}))
		assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "a token may not create an ACTIVE campaign")
		assert.Equal(t, "only a person can create a campaign that is not DRAFT", svcerr.ToConnect(err).Message())
		_, err = svc.UpdateCampaign(token, connect.NewRequest(&pb.UpdateCampaignRequest{
			OrgId: orgA, Id: campaignID, ExpectedRevision: c.Msg.GetCampaign().GetRevision(),
			Status: pb.GtmCampaignStatus_GTM_CAMPAIGN_STATUS_ACTIVE.Enum(),
		}))
		assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "a token may not activate a campaign")
		assert.Equal(t, "only a person can change a campaign's status", svcerr.ToConnect(err).Message())

		// Once a person makes it ACTIVE, the direction is a person's.
		live, err := svc.UpdateCampaign(alice, connect.NewRequest(&pb.UpdateCampaignRequest{
			OrgId: orgA, Id: campaignID, ExpectedRevision: c.Msg.GetCampaign().GetRevision(),
			Status: pb.GtmCampaignStatus_GTM_CAMPAIGN_STATUS_ACTIVE.Enum(),
		}))
		require.NoError(t, err)
		_, err = svc.UpdateCampaign(token, connect.NewRequest(&pb.UpdateCampaignRequest{
			OrgId: orgA, Id: campaignID, ExpectedRevision: live.Msg.GetCampaign().GetRevision(), DirectionMd: proto.String("Fintech next."),
		}))
		assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "a token may not redirect a live campaign")
		redirected, err := svc.UpdateCampaign(alice, connect.NewRequest(&pb.UpdateCampaignRequest{
			OrgId: orgA, Id: campaignID, ExpectedRevision: live.Msg.GetCampaign().GetRevision(), DirectionMd: proto.String("Fintech next."),
		}))
		require.NoError(t, err)
		assert.Equal(t, pb.GtmActorKind_GTM_ACTOR_KIND_PERSON, redirected.Msg.GetCampaign().GetDirectionUpdatedByKind())
		_, err = svc.CreateCampaign(alice, connect.NewRequest(&pb.CreateCampaignRequest{
			OrgId: orgA, Name: "x", StrategyId: strategy.Msg.GetStrategy().GetId(), TemplateKey: "Not A Key",
		}))
		assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err), "template_key has ApplyCampaignTemplate's pattern")
		steps, err := svc.ListCampaignSteps(token, connect.NewRequest(&pb.ListCampaignStepsRequest{OrgId: orgA, CampaignId: c.Msg.GetCampaign().GetId()}))
		require.NoError(t, err)
		require.Len(t, steps.Msg.GetSteps(), 11)
		step := steps.Msg.GetSteps()[0]

		doing, err := svc.UpdateCampaignStep(token, connect.NewRequest(&pb.UpdateCampaignStepRequest{
			OrgId: orgA, Id: step.GetId(), ExpectedRevision: step.GetRevision(),
			Status: pb.GtmCampaignStepStatus_GTM_CAMPAIGN_STEP_STATUS_DOING.Enum(), Note: proto.String("started"),
		}))
		require.NoError(t, err)
		assert.Equal(t, pb.GtmCampaignStepStatus_GTM_CAMPAIGN_STEP_STATUS_DOING, doing.Msg.GetStep().GetStatus())
		_, err = svc.UpdateCampaignStep(token, connect.NewRequest(&pb.UpdateCampaignStepRequest{
			OrgId: orgA, Id: step.GetId(), ExpectedRevision: doing.Msg.GetStep().GetRevision(),
			Status: pb.GtmCampaignStepStatus_GTM_CAMPAIGN_STEP_STATUS_SKIPPED.Enum(),
		}))
		assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "a token may not skip a step")

		upsert := &pb.UpsertCampaignTemplateRequest{
			OrgId: orgA, Key: "launch", Name: "Launch",
			Steps: []*pb.GtmCampaignTemplateStep{{Title: "Announce", Kind: pb.GtmCampaignStepKind_GTM_CAMPAIGN_STEP_KIND_PUBLISH}},
		}
		_, err = svc.UpsertCampaignTemplate(token, connect.NewRequest(upsert))
		assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "a token may not change a template")
		created, err := svc.UpsertCampaignTemplate(alice, connect.NewRequest(upsert))
		require.NoError(t, err)
		assert.True(t, created.Msg.GetCreated())

		bob := sessionCtx(t, "bob")
		_, err = svc.ListCampaignSteps(bob, connect.NewRequest(&pb.ListCampaignStepsRequest{OrgId: orgB, CampaignId: c.Msg.GetCampaign().GetId()}))
		requireRefused(t, err, missingRow)
		_, err = svc.UpdateCampaignStep(bob, connect.NewRequest(&pb.UpdateCampaignStepRequest{
			OrgId: orgB, Id: step.GetId(), ExpectedRevision: 2, Status: pb.GtmCampaignStepStatus_GTM_CAMPAIGN_STEP_STATUS_DONE.Enum(),
		}))
		requireRefused(t, err, missingRow)
	})

	t.Run("prospects: a token is an Agent (RESEARCHED / NOT_A_FIT, no delete, no import), a session a Person", func(t *testing.T) {
		token := tokenCtx("alice", orgA)
		c, err := svc.CreateCampaign(alice, connect.NewRequest(&pb.CreateCampaignRequest{OrgId: orgA, Name: "Prospects", StrategyId: strategy.Msg.GetStrategy().GetId()}))
		require.NoError(t, err)
		campaignID := c.Msg.GetCampaign().GetId()
		contact, err := svc.UpsertContact(token, connect.NewRequest(&pb.UpsertContactRequest{OrgId: orgA, Name: "Ann", Email: "Ann@Acme.example"}))
		require.NoError(t, err, "an agent records a contact")
		assert.Equal(t, pb.GtmProspectSource_GTM_PROSPECT_SOURCE_WEB, contact.Msg.GetContact().GetSource(), "an agent's default source")
		contactID := contact.Msg.GetContact().GetId()
		_, err = svc.UpsertContact(token, connect.NewRequest(&pb.UpsertContactRequest{OrgId: orgA, Name: "Bo", Source: pb.GtmProspectSource_GTM_PROSPECT_SOURCE_IMPORT}))
		assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err), "an agent never records an import")
		_, err = svc.UpsertContact(alice, connect.NewRequest(&pb.UpsertContactRequest{OrgId: orgA, Name: "Copy", Email: "ann@acme.example"}))
		assert.Equal(t, connect.CodeAlreadyExists, svcerr.Code(err))
		added, err := svc.AddContactsToCampaign(token, connect.NewRequest(&pb.AddContactsToCampaignRequest{OrgId: orgA, CampaignId: campaignID, ContactIds: []string{contactID}}))
		require.NoError(t, err)
		require.Len(t, added.Msg.GetAdded(), 1)
		rev := added.Msg.GetAdded()[0].GetRevision()

		setStatus := func(ctx context.Context, rev int32, st pb.GtmProspectStatus, reason string) (*connect.Response[pb.SetCampaignContactStatusResponse], error) {
			return svc.SetCampaignContactStatus(ctx, connect.NewRequest(&pb.SetCampaignContactStatusRequest{
				OrgId: orgA, CampaignId: campaignID, ContactId: contactID, ExpectedRevision: rev, Status: st, Reason: reason,
			}))
		}
		_, err = setStatus(token, rev, pb.GtmProspectStatus_GTM_PROSPECT_STATUS_MEETING, "")
		assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "MEETING is a person's")
		researched, err := setStatus(token, rev, pb.GtmProspectStatus_GTM_PROSPECT_STATUS_RESEARCHED, "")
		require.NoError(t, err)
		assert.Equal(t, pb.GtmActorKind_GTM_ACTOR_KIND_AGENT, researched.Msg.GetCampaignContact().GetStatusChangedByKind())
		met, err := setStatus(alice, researched.Msg.GetCampaignContact().GetRevision(), pb.GtmProspectStatus_GTM_PROSPECT_STATUS_MEETING, "Booked Tuesday.")
		require.NoError(t, err)
		_, err = setStatus(token, met.Msg.GetCampaignContact().GetRevision(), pb.GtmProspectStatus_GTM_PROSPECT_STATUS_NOT_A_FIT, "Changed their mind.")
		assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "never out of MEETING")

		list, err := svc.ListContacts(token, connect.NewRequest(&pb.ListContactsRequest{OrgId: orgA, CampaignId: proto.String(campaignID)}))
		require.NoError(t, err)
		require.Len(t, list.Msg.GetContacts(), 1)
		assert.Equal(t, pb.GtmProspectStatus_GTM_PROSPECT_STATUS_MEETING, list.Msg.GetContacts()[0].GetCampaign().GetStatus())
		_, err = svc.ListContacts(token, connect.NewRequest(&pb.ListContactsRequest{OrgId: orgA, Status: pb.GtmProspectStatus_GTM_PROSPECT_STATUS_NEW.Enum()}))
		assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err), "a status needs its campaign")

		_, err = svc.ImportContactsCSV(token, connect.NewRequest(&pb.ImportContactsCSVRequest{OrgId: orgA, Csv: "email\nbo@acme.example"}))
		assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "a token may not import")
		imported, err := svc.ImportContactsCSV(alice, connect.NewRequest(&pb.ImportContactsCSVRequest{OrgId: orgA, Csv: "email\nbo@acme.example\nnope"}))
		require.NoError(t, err)
		assert.Equal(t, []int32{1, 1}, []int32{imported.Msg.GetCreated(), imported.Msg.GetFailed()})
		assert.Equal(t, int32(3), imported.Msg.GetRows()[1].GetLine())
		_, err = svc.DeleteContact(token, connect.NewRequest(&pb.DeleteContactRequest{OrgId: orgA, Id: contactID}))
		assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "a token may not delete a contact")

		bob := sessionCtx(t, "bob")
		for _, org := range []string{orgA, orgB} {
			_, err = svc.DeleteContact(bob, connect.NewRequest(&pb.DeleteContactRequest{OrgId: org, Id: contactID}))
			requireRefused(t, err, missingRow)
			_, err = svc.UpsertContact(bob, connect.NewRequest(&pb.UpsertContactRequest{OrgId: org, Id: contactID, ExpectedRevision: 1, Name: "Mine"}))
			requireRefused(t, err, missingRow)
		}
		deleted, err := svc.DeleteContact(alice, connect.NewRequest(&pb.DeleteContactRequest{OrgId: orgA, Id: contactID, Suppress: true}))
		require.NoError(t, err)
		assert.Equal(t, "ann@acme.example", deleted.Msg.GetSuppressedEntry())
	})

	t.Run("voice: a token is an Agent (DRAFT angles, no guides), a session a Person", func(t *testing.T) {
		token := tokenCtx("alice", orgA)
		guide := &pb.UpdateStyleGuideRequest{OrgId: orgA, Scope: pb.GtmStyleScope_GTM_STYLE_SCOPE_FORMAT, ScopeRef: "GTM_ITEM_FORMAT_LONG_POST", GuideMd: "Blog style."}
		_, err := svc.UpdateStyleGuide(token, connect.NewRequest(guide))
		assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "a token may not write a guide")
		written, err := svc.UpdateStyleGuide(alice, connect.NewRequest(guide))
		require.NoError(t, err)
		assert.True(t, written.Msg.GetCreated())
		assert.Equal(t, pb.GtmStyleScope_GTM_STYLE_SCOPE_FORMAT, written.Msg.GetGuide().GetScope())

		_, err = svc.CreateAngle(token, connect.NewRequest(&pb.CreateAngleRequest{
			OrgId: orgA, Key: "own-infra", Name: "Own infra", Status: pb.GtmAngleStatus_GTM_ANGLE_STATUS_ACTIVE.Enum(),
		}))
		assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "a token may not create an ACTIVE angle")
		drafted, err := svc.CreateAngle(token, connect.NewRequest(&pb.CreateAngleRequest{
			OrgId: orgA, Key: "own-infra", Name: "Own infra", KeyPoints: []string{"Your machines"},
		}))
		require.NoError(t, err)
		angle := drafted.Msg.GetAngle()
		assert.Equal(t, pb.GtmAngleStatus_GTM_ANGLE_STATUS_DRAFT, angle.GetStatus())
		assert.Equal(t, pb.GtmAngleSource_GTM_ANGLE_SOURCE_AGENT, angle.GetSource())
		_, err = svc.CreateAngle(alice, connect.NewRequest(&pb.CreateAngleRequest{OrgId: orgA, Key: "own-infra", Name: "Again"}))
		assert.Equal(t, connect.CodeAlreadyExists, svcerr.Code(err))

		activate := &pb.UpdateAngleRequest{
			OrgId: orgA, Id: angle.GetId(), ExpectedRevision: angle.GetRevision(), Status: pb.GtmAngleStatus_GTM_ANGLE_STATUS_ACTIVE.Enum(),
		}
		_, err = svc.UpdateAngle(token, connect.NewRequest(activate))
		assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "a token may not activate an angle")
		active, err := svc.UpdateAngle(alice, connect.NewRequest(activate))
		require.NoError(t, err)
		_, err = svc.UpdateAngle(token, connect.NewRequest(&pb.UpdateAngleRequest{
			OrgId: orgA, Id: angle.GetId(), ExpectedRevision: active.Msg.GetAngle().GetRevision(),
			KeyPoints: &pb.GtmVoiceStringList{Values: []string{"x"}},
		}))
		assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "a token may not edit an ACTIVE angle")

		strategyID := strategy.Msg.GetStrategy().GetId()
		c, err := svc.CreateCampaign(alice, connect.NewRequest(&pb.CreateCampaignRequest{
			OrgId: orgA, Name: "Blog", StrategyId: strategyID, PlannedFormats: []pb.GtmItemFormat{pb.GtmItemFormat_GTM_ITEM_FORMAT_LONG_POST},
		}))
		require.NoError(t, err)
		campaignID := c.Msg.GetCampaign().GetId()
		set, err := svc.SetCampaignDefaultAngle(token, connect.NewRequest(&pb.SetCampaignDefaultAngleRequest{OrgId: orgA, CampaignId: campaignID, AngleId: angle.GetId()}))
		require.NoError(t, err, "a token may pick while the campaign is a DRAFT")
		assert.Equal(t, angle.GetId(), set.Msg.GetAngle().GetId())
		assert.Equal(t, int32(1), set.Msg.GetRevision())

		_, err = svc.UpdateCampaign(alice, connect.NewRequest(&pb.UpdateCampaignRequest{
			OrgId: orgA, Id: campaignID, ExpectedRevision: c.Msg.GetCampaign().GetRevision(), Status: pb.GtmCampaignStatus_GTM_CAMPAIGN_STATUS_ACTIVE.Enum(),
		}))
		require.NoError(t, err)
		_, err = svc.UpdateCampaign(token, connect.NewRequest(&pb.UpdateCampaignRequest{
			OrgId: orgA, Id: campaignID, ExpectedRevision: c.Msg.GetCampaign().GetRevision() + 1, Status: pb.GtmCampaignStatus_GTM_CAMPAIGN_STATUS_DRAFT.Enum(),
		}))
		assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "a token may not take a live campaign back to DRAFT (to repoint its angle)")
		clearPick := &pb.SetCampaignDefaultAngleRequest{OrgId: orgA, CampaignId: campaignID, ExpectedRevision: 1}
		_, err = svc.SetCampaignDefaultAngle(token, connect.NewRequest(clearPick))
		assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "a token may not change a live campaign's angle")
		_, err = svc.SetCampaignDefaultAngle(alice, connect.NewRequest(&pb.SetCampaignDefaultAngleRequest{OrgId: orgA, CampaignId: campaignID, AngleId: angle.GetId()}))
		assert.Equal(t, connect.CodeAborted, svcerr.Code(err), "a person names the pick's revision")
		reset, err := svc.SetCampaignDefaultAngle(alice, connect.NewRequest(&pb.SetCampaignDefaultAngleRequest{
			OrgId: orgA, CampaignId: campaignID, AngleId: angle.GetId(), ExpectedRevision: 1,
		}))
		require.NoError(t, err, "a person may at any time")
		pick, err := svc.GetCampaignDefaultAngle(token, connect.NewRequest(&pb.GetCampaignDefaultAngleRequest{OrgId: orgA, CampaignId: campaignID}))
		require.NoError(t, err)
		assert.Equal(t, reset.Msg.GetRevision(), pick.Msg.GetRevision())
		assert.Equal(t, int32(2), pick.Msg.GetRevision())

		brief, err := svc.GetDraftingBrief(token, connect.NewRequest(&pb.GetDraftingBriefRequest{
			OrgId: orgA, CampaignId: campaignID, Format: "GTM_ITEM_FORMAT_LONG_POST",
		}))
		require.NoError(t, err)
		b := brief.Msg.GetBrief()
		require.Len(t, b.GetGuides(), 1)
		assert.Equal(t, "Blog style.", b.GetGuides()[0].GetGuideMd())
		assert.Equal(t, "campaign", b.GetAngleFrom())
		assert.Equal(t, angle.GetId(), b.GetAngle().GetId())
		assert.NotEmpty(t, b.GetNote())
		assert.Nil(t, b.SuppressedCount, "no limits wired here")

		bob := sessionCtx(t, "bob")
		_, err = svc.GetAngle(bob, connect.NewRequest(&pb.GetAngleRequest{OrgId: orgB, Id: angle.GetId()}))
		requireRefused(t, err, missingRow)
		_, err = svc.GetDraftingBrief(bob, connect.NewRequest(&pb.GetDraftingBriefRequest{OrgId: orgB, CampaignId: campaignID}))
		requireRefused(t, err, missingRow)
		_, err = svc.SetCampaignDefaultAngle(bob, connect.NewRequest(&pb.SetCampaignDefaultAngleRequest{OrgId: orgB, CampaignId: campaignID}))
		requireRefused(t, err, missingRow)
		_, err = svc.GetCampaignDefaultAngle(bob, connect.NewRequest(&pb.GetCampaignDefaultAngleRequest{OrgId: orgB, CampaignId: campaignID}))
		requireRefused(t, err, missingRow)
	})

	t.Run("over a Connect client: the refusal, and the conflict detail on the wire", func(t *testing.T) {
		_, carol := gtm.NewTestGtmServer(t, gtm.WithGtmDeps(gtm.Deps{Logger: testkit.Logger(t), Config: config.Defaults(), Service: domain}), gtm.WithPrincipal(testkit.WithUserID("carol")))
		_, err := carol.ListStrategies(context.Background(), connect.NewRequest(&pb.ListStrategiesRequest{OrgId: orgC}))
		assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
		resp, err := carol.GetGtmAccess(context.Background(), connect.NewRequest(&pb.GetGtmAccessRequest{OrgId: orgC}))
		require.NoError(t, err)
		assert.False(t, resp.Msg.GetEnabled())

		_, aliceClient := gtm.NewTestGtmServer(t, gtm.WithGtmDeps(gtm.Deps{Logger: testkit.Logger(t), Config: config.Defaults(), Service: domain}), gtm.WithPrincipal(testkit.WithUserID("alice")))
		_, err = aliceClient.UpdateStrategy(context.Background(), connect.NewRequest(&pb.UpdateStrategyRequest{
			OrgId: orgA, Id: strategy.Msg.GetStrategy().GetId(), ExpectedRevision: 1, Name: proto.String("fresh"),
		}))
		require.NoError(t, err)
		_, err = aliceClient.UpdateStrategy(context.Background(), connect.NewRequest(&pb.UpdateStrategyRequest{
			OrgId: orgA, Id: strategy.Msg.GetStrategy().GetId(), ExpectedRevision: 1, Name: proto.String("stale"),
		}))
		var ce *connect.Error
		require.True(t, errors.As(err, &ce))
		assert.Equal(t, connect.CodeAborted, ce.Code())
		require.Len(t, ce.Details(), 1)
		v, derr := ce.Details()[0].Value()
		require.NoError(t, derr)
		assert.Equal(t, int32(1), v.(*pb.GtmRevisionConflict).GetExpectedRevision())
	})
}
