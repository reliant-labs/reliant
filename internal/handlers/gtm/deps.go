// forge:deps — consumer-declared interfaces for this package's Deps.
// The interfaces below are this package's own declarations of what it
// needs from its Deps; mock_gen.go mocks them.
package gtm

import (
	"context"
	"net/http"

	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/orgfeatures"
)

// OrgFeatures is the part of orgfeatures.Service this package uses through
// Deps.OrgFeatures: an org's GTM switch.
type OrgFeatures interface {
	Get(ctx context.Context, f featuregate.Feature, orgID string) (orgfeatures.OptIn, error)
	Set(ctx context.Context, in orgfeatures.SetInput) (orgfeatures.OptIn, error)
}

// ServiceService is the part of gtm.Service that this package uses through Deps.Service:
// declared here, by its consumer, so the package knows only what it uses
// (forge fix narrow-deps). Add a method when the package calls one.
type ServiceService interface {
	ListSignalMonitors(ctx context.Context, actor gtm.Actor, in gtm.ListSignalMonitorsInput) ([]gtm.SignalMonitor, error)
	UpsertSignalMonitor(ctx context.Context, actor gtm.Actor, in gtm.UpsertSignalMonitorInput) (gtm.SignalMonitor, error)
	DeleteSignalMonitor(ctx context.Context, actor gtm.Actor, id string) error
	ListSignals(ctx context.Context, actor gtm.Actor, in gtm.ListSignalsInput) (gtm.ListSignalsResult, error)
	GetSignal(ctx context.Context, actor gtm.Actor, id string) (gtm.Signal, error)
	UpdateSignal(ctx context.Context, actor gtm.Actor, in gtm.UpdateSignalInput) (gtm.Signal, error)
	CreateSignal(ctx context.Context, actor gtm.Actor, in gtm.CreateSignalInput) (gtm.CreateSignalResult, error)
	UpdateEventPreferences(ctx context.Context, actor gtm.Actor, in gtm.UpdateEventPreferencesInput) (gtm.Settings, error)
	ListEvents(ctx context.Context, actor gtm.Actor, in gtm.ListEventsInput) (gtm.ListEventsResult, error)
	GetEvent(ctx context.Context, actor gtm.Actor, id string) (gtm.EventDetail, error)
	UpsertEvent(ctx context.Context, actor gtm.Actor, in gtm.UpsertEventInput) (gtm.UpsertEventResult, error)
	SetEventStatus(ctx context.Context, actor gtm.Actor, in gtm.SetEventStatusInput) (gtm.Event, error)
	DeleteEvent(ctx context.Context, actor gtm.Actor, id string) error
	AddEventContacts(ctx context.Context, actor gtm.Actor, in gtm.AddEventContactsInput) ([]gtm.EventContact, error)
	RemoveEventContact(ctx context.Context, actor gtm.Actor, eventID, contactID string) error
	ListEventSources(ctx context.Context, actor gtm.Actor) ([]gtm.EventSource, error)
	UpsertEventSource(ctx context.Context, actor gtm.Actor, in gtm.UpsertEventSourceInput) (gtm.EventSource, error)
	DeleteEventSource(ctx context.Context, actor gtm.Actor, id string) error
	CheckClaims(ctx context.Context, actor gtm.Actor, in gtm.CheckClaimsInput) (gtm.CheckClaimsResult, error)
	ListPositioningRevisions(ctx context.Context, actor gtm.Actor, in gtm.ListPositioningRevisionsInput) (gtm.ListPositioningRevisionsResult, error)
	RestorePositioningRevision(ctx context.Context, actor gtm.Actor, in gtm.RestorePositioningRevisionInput) (gtm.Positioning, error)
	GetFirstPartySources(ctx context.Context, actor gtm.Actor) (gtm.FirstPartySources, error)
	UpdateFirstPartySources(ctx context.Context, actor gtm.Actor, in gtm.UpdateFirstPartySourcesInput) (gtm.FirstPartySources, error)
	ConfirmAssetUpload(ctx context.Context, actor gtm.Actor, in gtm.ConfirmAssetUploadInput) (gtm.Asset, error)
	CreateAssetUpload(ctx context.Context, actor gtm.Actor, in gtm.CreateAssetUploadInput) (gtm.AssetUpload, error)
	CreateCampaign(ctx context.Context, actor gtm.Actor, in gtm.CreateCampaignInput) (gtm.Campaign, error)
	CreateChannel(ctx context.Context, actor gtm.Actor, in gtm.CreateChannelInput) (gtm.Channel, error)
	CreateItem(ctx context.Context, actor gtm.Actor, in gtm.CreateItemInput) (gtm.Item, error)
	CreateStrategy(ctx context.Context, actor gtm.Actor, in gtm.CreateStrategyInput) (gtm.Strategy, error)
	DeleteAsset(ctx context.Context, actor gtm.Actor, in gtm.DeleteAssetInput) error
	GetAccess(ctx context.Context, actor gtm.Actor) (gtm.Access, error)
	GetAttention(ctx context.Context, actor gtm.Actor) (gtm.Attention, error)
	GetAsset(ctx context.Context, actor gtm.Actor, in gtm.GetAssetInput) (gtm.Asset, error)
	GetAssetDownload(ctx context.Context, actor gtm.Actor, in gtm.GetAssetDownloadInput) (gtm.AssetDownload, error)
	GetCampaign(ctx context.Context, actor gtm.Actor, in gtm.GetCampaignInput) (gtm.CampaignDetail, error)
	GetCampaignAttribution(ctx context.Context, actor gtm.Actor, in gtm.GetCampaignAttributionInput) (gtm.CampaignAttribution, error)
	GetChannel(ctx context.Context, actor gtm.Actor, in gtm.GetChannelInput) (gtm.Channel, error)
	GetItem(ctx context.Context, actor gtm.Actor, in gtm.GetItemInput) (gtm.Item, error)
	ItemSender(ctx context.Context, actor gtm.Actor, itemID string) (gtm.ItemSender, error)
	ItemDrafter(ctx context.Context, actor gtm.Actor, itemID string) (gtm.ItemDrafter, error)
	GetPositioning(ctx context.Context, actor gtm.Actor) (gtm.Positioning, error)
	GetStrategy(ctx context.Context, actor gtm.Actor, in gtm.GetStrategyInput) (gtm.StrategyDetail, error)
	GetStrategyLibraryEntry(ctx context.Context, actor gtm.Actor, in gtm.GetStrategyLibraryEntryInput) (gtm.LibraryEntry, error)
	GetWorkflowTemplate(ctx context.Context, actor gtm.Actor, in gtm.GetWorkflowTemplateInput) (gtm.WorkflowTemplate, error)
	LinkCampaignWorkflow(ctx context.Context, actor gtm.Actor, in gtm.LinkCampaignWorkflowInput) (gtm.LinkCampaignWorkflowResult, error)
	ListAssets(ctx context.Context, actor gtm.Actor, in gtm.ListAssetsInput) (gtm.ListAssetsResult, error)
	ListCampaignWorkflows(ctx context.Context, actor gtm.Actor, in gtm.ListCampaignWorkflowsInput) (gtm.ListCampaignWorkflowsResult, error)
	ListCampaigns(ctx context.Context, actor gtm.Actor, in gtm.ListCampaignsInput) (gtm.ListCampaignsResult, error)
	ListChannels(ctx context.Context, actor gtm.Actor, in gtm.ListChannelsInput) (gtm.ListChannelsResult, error)
	ListClaims(ctx context.Context, actor gtm.Actor, in gtm.ListClaimsInput) (gtm.ListClaimsResult, error)
	ListItems(ctx context.Context, actor gtm.Actor, in gtm.ListItemsInput) (gtm.ListItemsResult, error)
	ListStrategies(ctx context.Context, actor gtm.Actor, in gtm.ListStrategiesInput) (gtm.ListStrategiesResult, error)
	ListStrategyLibrary(ctx context.Context, actor gtm.Actor, in gtm.ListStrategyLibraryInput) (gtm.ListStrategyLibraryResult, error)
	ListWorkflows(ctx context.Context, actor gtm.Actor) (gtm.ListWorkflowsResult, error)
	ListWorkflowTemplates(ctx context.Context, actor gtm.Actor, in gtm.ListWorkflowTemplatesInput) (gtm.ListWorkflowTemplatesResult, error)
	ResolveInDoubtSend(ctx context.Context, actor gtm.Actor, in gtm.ResolveInDoubtSendInput) (gtm.Item, error)
	RecordItemPublication(ctx context.Context, actor gtm.Actor, in gtm.RecordItemPublicationInput) (gtm.Item, gtm.Publication, error)
	CreateShareLink(ctx context.Context, actor gtm.Actor, in gtm.CreateShareLinkInput) (gtm.ShareLink, error)
	ActivateShareLink(ctx context.Context, actor gtm.Actor, in gtm.ShareLinkRef) (gtm.ShareLink, error)
	RevokeShareLink(ctx context.Context, actor gtm.Actor, in gtm.ShareLinkRef) (gtm.ShareLink, error)
	UpdateShareLink(ctx context.Context, actor gtm.Actor, in gtm.UpdateShareLinkInput) (gtm.ShareLink, error)
	ListShareLinks(ctx context.Context, actor gtm.Actor, in gtm.ListShareLinksInput) (gtm.ListShareLinksResult, error)
	ListShareViews(ctx context.Context, actor gtm.Actor, in gtm.ListShareViewsInput) (gtm.ListShareViewsResult, error)
	GetBlog(ctx context.Context, actor gtm.Actor) (gtm.BlogStatus, error)
	SaveBlog(ctx context.Context, actor gtm.Actor, in gtm.SaveBlogInput) (gtm.Blog, error)
	PublishItemToBlog(ctx context.Context, actor gtm.Actor, in gtm.PublishItemToBlogInput) (gtm.Item, gtm.Publication, gtm.Blog, error)
	UnpublishItemFromBlog(ctx context.Context, actor gtm.Actor, itemID string) (gtm.Item, gtm.Publication, gtm.Blog, error)
	MarkItemEmailSent(ctx context.Context, actor gtm.Actor, in gtm.MarkItemEmailSentInput) (gtm.Item, error)
	GetApprovalSettings(ctx context.Context, actor gtm.Actor) (gtm.ApprovalSettings, error)
	SetAutoRulesPaused(ctx context.Context, actor gtm.Actor, paused bool) (gtm.ApprovalSettings, error)
	SetAutoSendCaps(ctx context.Context, actor gtm.Actor, hourly, daily int32) (gtm.ApprovalSettings, error)
	ListGmailSendAs(ctx context.Context, actor gtm.Actor, in gtm.ListGmailSendAsInput) (gtm.SendAsList, error)
	GetItemThread(ctx context.Context, actor gtm.Actor, in gtm.GetItemThreadInput) (gtm.ItemThread, error)
	DismissItemResponse(ctx context.Context, actor gtm.Actor, in gtm.DismissItemResponseInput) (gtm.ThreadState, error)
	CreateAutoRule(ctx context.Context, actor gtm.Actor, in gtm.CreateAutoRuleInput) (gtm.AutoRule, error)
	UpdateAutoRule(ctx context.Context, actor gtm.Actor, in gtm.UpdateAutoRuleInput) (gtm.AutoRule, error)
	DeleteAutoRule(ctx context.Context, actor gtm.Actor, in gtm.DeleteAutoRuleInput) error
	ListSuppressions(ctx context.Context, actor gtm.Actor) ([]gtm.Suppression, error)
	AddSuppression(ctx context.Context, actor gtm.Actor, entry string) (gtm.Suppression, error)
	RemoveSuppression(ctx context.Context, actor gtm.Actor, entry string) error
	ListCrmOutbox(ctx context.Context, actor gtm.Actor, in gtm.ListCrmOutboxInput) (gtm.ListCrmOutboxResult, error)
	AckCrmSync(ctx context.Context, actor gtm.Actor, in gtm.AckCrmSyncInput) (gtm.AckCrmSyncResult, error)
	RetryCrmSync(ctx context.Context, actor gtm.Actor, in gtm.RetryCrmSyncInput) (gtm.CRMOutboxRow, error)
	ListCrmConnectors(ctx context.Context, actor gtm.Actor) ([]gtm.CRMConnector, error)
	UpsertCrmConnector(ctx context.Context, actor gtm.Actor, in gtm.UpsertCrmConnectorInput) (gtm.CRMConnector, error)
	TestCrmConnector(ctx context.Context, actor gtm.Actor, in gtm.TestCrmConnectorInput) (gtm.TestCrmConnectorResult, error)
	GetGtmSettings(ctx context.Context, actor gtm.Actor) (gtm.Settings, error)
	UpdateGtmSettings(ctx context.Context, actor gtm.Actor, in gtm.UpdateGtmSettingsInput) (gtm.Settings, error)
	ListAutoActions(ctx context.Context, actor gtm.Actor, in gtm.ListAutoActionsInput) (gtm.ListAutoActionsResult, error)
	UnlinkCampaignWorkflow(ctx context.Context, actor gtm.Actor, in gtm.UnlinkCampaignWorkflowInput) error
	UpdateCampaign(ctx context.Context, actor gtm.Actor, in gtm.UpdateCampaignInput) (gtm.Campaign, error)
	UpdateChannel(ctx context.Context, actor gtm.Actor, in gtm.UpdateChannelInput) (gtm.Channel, error)
	UpdateItem(ctx context.Context, actor gtm.Actor, in gtm.UpdateItemInput) (gtm.Item, error)
	UpdatePositioning(ctx context.Context, actor gtm.Actor, in gtm.UpdatePositioningInput) (gtm.Positioning, error)
	UpdateStrategy(ctx context.Context, actor gtm.Actor, in gtm.UpdateStrategyInput) (gtm.Strategy, error)
	UpsertClaim(ctx context.Context, actor gtm.Actor, in gtm.UpsertClaimInput) (gtm.UpsertClaimResult, error)
	ListMetricSnapshots(ctx context.Context, actor gtm.Actor, in gtm.ListMetricSnapshotsInput) (gtm.ListMetricSnapshotsResult, error)
	UpsertMetricSnapshot(ctx context.Context, actor gtm.Actor, in gtm.UpsertMetricSnapshotInput) (gtm.UpsertMetricSnapshotResult, error)
	RenderDeck(ctx context.Context, actor gtm.Actor, in gtm.RenderDeckInput) (gtm.RenderedDeck, error)
	UpsertWorkflowTemplate(ctx context.Context, actor gtm.Actor, in gtm.UpsertWorkflowTemplateInput) (gtm.UpsertWorkflowTemplateResult, error)
	UseLibraryStrategy(ctx context.Context, actor gtm.Actor, in gtm.UseLibraryStrategyInput) (gtm.UseLibraryStrategyResult, error)
	ListCampaignTemplates(ctx context.Context, actor gtm.Actor) (gtm.ListCampaignTemplatesResult, error)
	UpsertCampaignTemplate(ctx context.Context, actor gtm.Actor, in gtm.UpsertCampaignTemplateInput) (gtm.UpsertCampaignTemplateResult, error)
	ApplyCampaignTemplate(ctx context.Context, actor gtm.Actor, in gtm.ApplyCampaignTemplateInput) ([]gtm.CampaignStep, error)
	ListCampaignSteps(ctx context.Context, actor gtm.Actor, in gtm.ListCampaignStepsInput) ([]gtm.CampaignStep, error)
	UpdateCampaignStep(ctx context.Context, actor gtm.Actor, in gtm.UpdateCampaignStepInput) (gtm.CampaignStep, error)
	ReorderCampaignSteps(ctx context.Context, actor gtm.Actor, in gtm.ReorderCampaignStepsInput) ([]gtm.CampaignStep, error)
	AddCampaignStep(ctx context.Context, actor gtm.Actor, in gtm.AddCampaignStepInput) (gtm.CampaignStep, error)
	ListAccounts(ctx context.Context, actor gtm.Actor, in gtm.ListAccountsInput) (gtm.ListAccountsResult, error)
	UpsertAccount(ctx context.Context, actor gtm.Actor, in gtm.UpsertAccountInput) (gtm.UpsertAccountResult, error)
	ListContacts(ctx context.Context, actor gtm.Actor, in gtm.ListContactsInput) (gtm.ListContactsResult, error)
	UpsertContact(ctx context.Context, actor gtm.Actor, in gtm.UpsertContactInput) (gtm.UpsertContactResult, error)
	DeleteContact(ctx context.Context, actor gtm.Actor, in gtm.DeleteContactInput) (gtm.DeleteContactResult, error)
	ResetWorkAttempt(ctx context.Context, actor gtm.Actor, in gtm.ResetWorkAttemptInput) error
	AddContactsToCampaign(ctx context.Context, actor gtm.Actor, in gtm.AddContactsToCampaignInput) (gtm.AddContactsToCampaignResult, error)
	SetCampaignContactStatus(ctx context.Context, actor gtm.Actor, in gtm.SetCampaignContactStatusInput) (gtm.CampaignContact, error)
	ImportContactsCSV(ctx context.Context, actor gtm.Actor, in gtm.ImportContactsCSVInput) (gtm.ImportContactsCSVResult, error)
	GetStyleGuides(ctx context.Context, actor gtm.Actor, in gtm.GetStyleGuidesInput) ([]gtm.StyleGuide, error)
	UpdateStyleGuide(ctx context.Context, actor gtm.Actor, in gtm.UpdateStyleGuideInput) (gtm.UpdateStyleGuideResult, error)
	ListAngles(ctx context.Context, actor gtm.Actor, in gtm.ListAnglesInput) ([]gtm.Angle, error)
	GetAngle(ctx context.Context, actor gtm.Actor, in gtm.GetAngleInput) (gtm.Angle, error)
	CreateAngle(ctx context.Context, actor gtm.Actor, in gtm.CreateAngleInput) (gtm.Angle, error)
	UpdateAngle(ctx context.Context, actor gtm.Actor, in gtm.UpdateAngleInput) (gtm.Angle, error)
	SetCampaignDefaultAngle(ctx context.Context, actor gtm.Actor, in gtm.SetCampaignDefaultAngleInput) (gtm.CampaignDefaultAngle, error)
	GetCampaignDefaultAngle(ctx context.Context, actor gtm.Actor, in gtm.GetCampaignDefaultAngleInput) (gtm.CampaignDefaultAngle, error)
	GetDraftingBrief(ctx context.Context, actor gtm.Actor, in gtm.GetDraftingBriefInput) (gtm.DraftingBrief, error)
	ListAds(ctx context.Context, actor gtm.Actor, in gtm.ListAdsInput) (gtm.ListAdsResult, error)
	SaveAdDraft(ctx context.Context, actor gtm.Actor, in gtm.SaveAdDraftInput) (gtm.Ad, error)
	CreateAdPaused(ctx context.Context, actor gtm.Actor, in gtm.AdPressInput) (gtm.Ad, error)
	ActivateAd(ctx context.Context, actor gtm.Actor, in gtm.AdPressInput) (gtm.Ad, error)
	PauseAd(ctx context.Context, actor gtm.Actor, in gtm.AdPressInput) (gtm.Ad, error)
	SetAdCaps(ctx context.Context, actor gtm.Actor, in gtm.SetAdCapsInput) (gtm.AdCaps, error)
}

// SharePageRoutes mounts the public share-link page (internal/gtm/sharepage)
// on the API's plain-HTTP mux.
type SharePageRoutes interface {
	Register(mux *http.ServeMux, stack func(http.Handler) http.Handler)
}
