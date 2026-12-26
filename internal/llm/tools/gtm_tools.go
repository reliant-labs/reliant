// Copyright (c) 2026 Reliant Labs
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/automationpolicy"
	"github.com/reliant-labs/reliant/internal/ctxkeys"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/gtm/claimcheck"
	"github.com/reliant-labs/reliant/internal/llm/tools/names"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/rctx"
)

// The GTM tools are an agent's hands on an org's go-to-market workspace
// (internal/gtm): strategies and the strategy library (the idea bank), campaigns, the
// calendar of items, channels, positioning, claims and product analytics.
//
// Every tool resolves the calling chat (resolveRunCaller) and acts as
// gtm.Actor{Kind: Agent} for the chat's user, in the chat's org. Access,
// validation and the agent's limits are gtm.Service's, decided once for the
// agent and the web app alike: an agent proposes strategies, drafts
// campaigns and items, adds manual channels, and never activates a strategy, approves, publishes,
// verifies a claim or touches an integration. A refusal at the GTM gate is
// the bare gtm.ErrNotFound, which these tools word exactly as a missing row.
// The tools themselves are feature-gated (feature_gated.go), so to a caller
// not entitled to GTM they do not exist at all.
//
// They are server-placed and need no machine. The only one that leaves
// Reliant is send_gtm_email, which needs the owner's approval card for every
// send and is refused in an unattended run.

const (
	ToolListGtmStrategies        = names.ToolListGtmStrategies
	ToolSaveGtmStrategy          = names.ToolSaveGtmStrategy
	ToolListGtmStrategyLibrary   = names.ToolListGtmStrategyLibrary
	ToolListGtmCampaigns         = names.ToolListGtmCampaigns
	ToolSaveGtmCampaign          = names.ToolSaveGtmCampaign
	ToolListGtmCalendar          = names.ToolListGtmCalendar
	ToolSaveGtmItem              = names.ToolSaveGtmItem
	ToolListGtmChannels          = names.ToolListGtmChannels
	ToolSaveGtmChannel           = names.ToolSaveGtmChannel
	ToolGetGtmPositioning        = names.ToolGetGtmPositioning
	ToolCheckGtmClaims           = names.ToolCheckGtmClaims
	ToolReadProductAnalytics     = names.ToolReadProductAnalytics
	ToolAttachGtmAsset           = names.ToolAttachGtmAsset
	ToolSendGtmEmail             = names.ToolSendGtmEmail
	ToolSaveGtmPositioning       = names.ToolSaveGtmPositioning
	ToolSaveGtmFirstPartySources = names.ToolSaveGtmFirstPartySources
	ToolListGtmFacts             = names.ToolListGtmFacts
	ToolSaveGtmFact              = names.ToolSaveGtmFact
)

// GTMService is the part of gtm.Service the GTM tools call; gtm.Service
// satisfies it. Optional on the factory: nil makes every GTM tool report
// that GTM is unavailable here.
type GTMService interface {
	// GetReviewQueue is list_inbox's.
	inboxGtmReviews
	ClaimWork(ctx context.Context, actor gtm.Actor, in gtm.ClaimWorkInput) (gtm.ClaimWorkResult, error)
	FinishWork(ctx context.Context, actor gtm.Actor, in gtm.FinishWorkInput) (gtm.FinishWorkResult, error)
	FilterNewProspects(ctx context.Context, actor gtm.Actor, in gtm.FilterNewProspectsInput) ([]string, error)
	RunBlogPublisher(ctx context.Context, actor gtm.Actor) (gtm.BlogPublisherRun, error)
	SaveAdDraft(ctx context.Context, actor gtm.Actor, in gtm.SaveAdDraftInput) (gtm.Ad, error)
	ListAds(ctx context.Context, actor gtm.Actor, in gtm.ListAdsInput) (gtm.ListAdsResult, error)
	SyncAdResults(ctx context.Context, actor gtm.Actor, in gtm.SyncAdResultsInput) (gtm.SyncAdResultsResult, error)
	ListStrategies(ctx context.Context, actor gtm.Actor, in gtm.ListStrategiesInput) (gtm.ListStrategiesResult, error)
	GetStrategy(ctx context.Context, actor gtm.Actor, in gtm.GetStrategyInput) (gtm.StrategyDetail, error)
	CreateStrategy(ctx context.Context, actor gtm.Actor, in gtm.CreateStrategyInput) (gtm.Strategy, error)
	UpdateStrategy(ctx context.Context, actor gtm.Actor, in gtm.UpdateStrategyInput) (gtm.Strategy, error)
	UseLibraryStrategy(ctx context.Context, actor gtm.Actor, in gtm.UseLibraryStrategyInput) (gtm.UseLibraryStrategyResult, error)
	ListStrategyLibrary(ctx context.Context, actor gtm.Actor, in gtm.ListStrategyLibraryInput) (gtm.ListStrategyLibraryResult, error)
	GetStrategyLibraryEntry(ctx context.Context, actor gtm.Actor, in gtm.GetStrategyLibraryEntryInput) (gtm.LibraryEntry, error)

	ListCampaigns(ctx context.Context, actor gtm.Actor, in gtm.ListCampaignsInput) (gtm.ListCampaignsResult, error)
	GetCampaign(ctx context.Context, actor gtm.Actor, in gtm.GetCampaignInput) (gtm.CampaignDetail, error)
	CreateCampaign(ctx context.Context, actor gtm.Actor, in gtm.CreateCampaignInput) (gtm.Campaign, error)
	UpdateCampaign(ctx context.Context, actor gtm.Actor, in gtm.UpdateCampaignInput) (gtm.Campaign, error)

	ListItems(ctx context.Context, actor gtm.Actor, in gtm.ListItemsInput) (gtm.ListItemsResult, error)
	GetItem(ctx context.Context, actor gtm.Actor, in gtm.GetItemInput) (gtm.Item, error)
	CreateItem(ctx context.Context, actor gtm.Actor, in gtm.CreateItemInput) (gtm.Item, error)
	UpdateItem(ctx context.Context, actor gtm.Actor, in gtm.UpdateItemInput) (gtm.Item, error)

	ListChannels(ctx context.Context, actor gtm.Actor, in gtm.ListChannelsInput) (gtm.ListChannelsResult, error)
	GetChannel(ctx context.Context, actor gtm.Actor, in gtm.GetChannelInput) (gtm.Channel, error)
	CreateChannel(ctx context.Context, actor gtm.Actor, in gtm.CreateChannelInput) (gtm.Channel, error)
	UpdateChannel(ctx context.Context, actor gtm.Actor, in gtm.UpdateChannelInput) (gtm.Channel, error)

	GetPositioning(ctx context.Context, actor gtm.Actor) (gtm.Positioning, error)
	UpdatePositioning(ctx context.Context, actor gtm.Actor, in gtm.UpdatePositioningInput) (gtm.Positioning, error)
	GetPositioningAuthorship(ctx context.Context, actor gtm.Actor, in gtm.GetPositioningAuthorshipInput) (gtm.PositioningAuthorship, error)
	GetFirstPartySources(ctx context.Context, actor gtm.Actor) (gtm.FirstPartySources, error)
	UpdateFirstPartySources(ctx context.Context, actor gtm.Actor, in gtm.UpdateFirstPartySourcesInput) (gtm.FirstPartySources, error)
	ListClaims(ctx context.Context, actor gtm.Actor, in gtm.ListClaimsInput) (gtm.ListClaimsResult, error)
	UpsertClaim(ctx context.Context, actor gtm.Actor, in gtm.UpsertClaimInput) (gtm.UpsertClaimResult, error)
	CheckClaims(ctx context.Context, actor gtm.Actor, in gtm.CheckClaimsInput) (gtm.CheckClaimsResult, error)
	ReadProductAnalytics(ctx context.Context, actor gtm.Actor, q gtm.AnalyticsQuery) (gtm.AnalyticsResult, error)
	// Manual metric snapshots (gtm_metric_tools.go).
	ListMetricSnapshots(ctx context.Context, actor gtm.Actor, in gtm.ListMetricSnapshotsInput) (gtm.ListMetricSnapshotsResult, error)
	UpsertMetricSnapshot(ctx context.Context, actor gtm.Actor, in gtm.UpsertMetricSnapshotInput) (gtm.UpsertMetricSnapshotResult, error)
	AttachFromAttachment(ctx context.Context, actor gtm.Actor, in gtm.AttachFromAttachmentInput) (gtm.Asset, error)
	AttachText(ctx context.Context, actor gtm.Actor, in gtm.AttachTextInput) (gtm.Asset, error)

	// Campaign steps (gtm_outreach_tools.go).
	ListCampaignSteps(ctx context.Context, actor gtm.Actor, in gtm.ListCampaignStepsInput) ([]gtm.CampaignStep, error)
	UpdateCampaignStep(ctx context.Context, actor gtm.Actor, in gtm.UpdateCampaignStepInput) (gtm.CampaignStep, error)

	// Prospects (gtm_outreach_tools.go).
	SaveProspects(ctx context.Context, actor gtm.Actor, in gtm.SaveProspectsInput) (gtm.SaveProspectsResult, error)
	ListContacts(ctx context.Context, actor gtm.Actor, in gtm.ListContactsInput) (gtm.ListContactsResult, error)
	GetContact(ctx context.Context, actor gtm.Actor, in gtm.GetContactInput) (gtm.Contact, error)
	SetCampaignContactStatus(ctx context.Context, actor gtm.Actor, in gtm.SetCampaignContactStatusInput) (gtm.CampaignContact, error)

	// Voice: the briefs and angles (gtm_voice_tools.go).
	GetDraftingBrief(ctx context.Context, actor gtm.Actor, in gtm.GetDraftingBriefInput) (gtm.DraftingBrief, error)
	GetCampaignBrief(ctx context.Context, actor gtm.Actor, in gtm.GetCampaignBriefInput) (gtm.CampaignBrief, error)
	ListAngles(ctx context.Context, actor gtm.Actor, in gtm.ListAnglesInput) ([]gtm.Angle, error)
	CreateAngle(ctx context.Context, actor gtm.Actor, in gtm.CreateAngleInput) (gtm.Angle, error)
	UpdateAngle(ctx context.Context, actor gtm.Actor, in gtm.UpdateAngleInput) (gtm.Angle, error)
	// A sent email's stored thread (gtm_thread_tools.go).
	GetItemThread(ctx context.Context, actor gtm.Actor, in gtm.GetItemThreadInput) (gtm.ItemThread, error)
	ListCrmOutbox(ctx context.Context, actor gtm.Actor, in gtm.ListCrmOutboxInput) (gtm.ListCrmOutboxResult, error)
	AckCrmSync(ctx context.Context, actor gtm.Actor, in gtm.AckCrmSyncInput) (gtm.AckCrmSyncResult, error)
	PlanCrmSetup(ctx context.Context, actor gtm.Actor, in gtm.PlanCrmSetupInput) (gtm.CRMSetupPlan, error)
	ResolveCrmStage(ctx context.Context, actor gtm.Actor, in gtm.ResolveCrmStageInput) (gtm.CRMStageResolution, error)
	// The reply watcher's step (gtm_reply_tools.go).
	RecordReply(ctx context.Context, actor gtm.Actor, in gtm.RecordReplyInput) (gtm.RecordReplyResult, error)
	// A DRAFT share link (gtm_share_tools.go).
	CreateShareLink(ctx context.Context, actor gtm.Actor, in gtm.CreateShareLinkInput) (gtm.ShareLink, error)
	// Signals (gtm_signal_tools.go).
	ListSignalMonitors(ctx context.Context, actor gtm.Actor, in gtm.ListSignalMonitorsInput) ([]gtm.SignalMonitor, error)
	UpsertSignalMonitor(ctx context.Context, actor gtm.Actor, in gtm.UpsertSignalMonitorInput) (gtm.SignalMonitor, error)
	ListSignals(ctx context.Context, actor gtm.Actor, in gtm.ListSignalsInput) (gtm.ListSignalsResult, error)
	FilterNewSignals(ctx context.Context, actor gtm.Actor, in gtm.FilterNewSignalsInput) ([]string, error)
	SaveSignals(ctx context.Context, actor gtm.Actor, in gtm.SaveSignalsInput) (gtm.SaveSignalsResult, error)
	MarkSignalsDigested(ctx context.Context, actor gtm.Actor, ids []string) (int64, error)
	// Events (gtm_event_tools.go).
	ListEvents(ctx context.Context, actor gtm.Actor, in gtm.ListEventsInput) (gtm.ListEventsResult, error)
	GetEvent(ctx context.Context, actor gtm.Actor, id string) (gtm.EventDetail, error)
	UpsertEvent(ctx context.Context, actor gtm.Actor, in gtm.UpsertEventInput) (gtm.UpsertEventResult, error)
	SetEventStatus(ctx context.Context, actor gtm.Actor, in gtm.SetEventStatusInput) (gtm.Event, error)
	AddEventContacts(ctx context.Context, actor gtm.Actor, in gtm.AddEventContactsInput) ([]gtm.EventContact, error)
	GetEventFinderConfig(ctx context.Context, actor gtm.Actor) (gtm.EventFinderConfig, error)
	SaveEvents(ctx context.Context, actor gtm.Actor, in gtm.SaveEventsInput) (gtm.SaveEventsResult, error)
	ParseEventFeed(ctx context.Context, actor gtm.Actor, in gtm.ParseEventFeedInput) (gtm.ParseEventFeedResult, error)
}

// GTMEmailSender is send_gtm_email's logic: internal/gtm/email's *Approver,
// which this package cannot import (that package reaches it through the
// Gmail integration). Optional on the factory: nil makes send_gtm_email
// refuse every call.
type GTMEmailSender interface {
	// PrepareSend is what sending itemID at expectedRevision in run's call
	// needs: the approval card (title and the hash an approval binds,
	// opaque here) with needsApproval true, or, when one of the org's
	// auto-send rules covers it, needsApproval false (the rule's evaluation
	// is recorded for run's call). Unattended and not covered, it refuses.
	PrepareSend(ctx context.Context, actor gtm.Actor, itemID string, expectedRevision int32, unattended bool, run gtm.EmailRun) (title, hash string, needsApproval bool, err error)
	// SendApproved sends the item if the owner approved a card for exactly
	// this call (the runtime's approvals, keyed by run.ToolCallID, on ctx)
	// whose hash still matches the item as it is now, or under the auto-send
	// rule evaluated for this call, re-checked at the moment of the send.
	// approvedBy is the approver-of-record line of an auto-send ("" for a
	// card).
	SendApproved(ctx context.Context, actor gtm.Actor, itemID string, expectedRevision int32, run gtm.EmailRun) (sent gtm.Item, approvedBy string, err error)
}

// gtmAgentLimits ends every GTM tool's description: what an agent cannot do,
// so it says so instead of trying.
const gtmAgentLimits = " You can't approve or publish anything, mark an item scheduled or published, vouch for a claim (you verify one only on evidence the server checks itself: save_gtm_fact), activate, reject or finish a strategy, or connect an integration or set one up on a channel: those are a person's, in the GTM pages of the Reliant web app."

const gtmUnavailable = "GTM is not available on this server."

// List sizes the tools return: compact, with ids and revisions to follow up.
const (
	gtmDefaultPage = 20
	gtmMaxPage     = 50
	// gtmDetailCap caps the lists inside one record (a campaign's items, a
	// strategy's campaigns, a check's findings).
	gtmDetailCap = 50
	// gtmPreviewRunes is how much of a body a list shows.
	gtmPreviewRunes = 240
)

// =============================================================================
// Shared plumbing
// =============================================================================

// gtmDeps is what every GTM tool holds: the chat store the caller is
// resolved from, and the service.
type gtmDeps struct {
	repo runCallerStore
	svc  GTMService
}

// gtmActor is the agent actor for the calling chat: its user, in its org.
// A chat with no org gets an actor the service refuses as not found.
func gtmActor(ctx *rctx.ToolContext, repo runCallerStore) (gtm.Actor, *ToolResponse) {
	caller, failure := resolveRunCaller(ctx, repo)
	if failure != nil {
		return gtm.Actor{}, failure
	}
	return gtm.Actor{Kind: gtm.ActorAgent, UserID: caller.userID, OrgID: ptr.From(caller.chat.OrgID), ChatID: caller.chat.ID}, nil
}

// gtmTool is one GTM tool: its name, description and the call it makes.
// Every GTM tool but send_gtm_email is one of these.
type gtmTool[P any] struct {
	gtmDeps
	name        string
	description string
	run         func(ctx context.Context, svc GTMService, actor gtm.Actor, p P) ToolResponse
	// guard, when set, may refuse a call before run, from the call's own
	// context (its run and thread), which run does not see.
	guard func(ctx *rctx.ToolContext, d gtmDeps, actor gtm.Actor, p P) *ToolResponse
	// exec, when set, runs instead of run, for a call that needs its own
	// context (save_gtm_signals records the run it executes in).
	exec func(ctx *rctx.ToolContext, svc GTMService, actor gtm.Actor, p P) ToolResponse
}

func newGTMTool[P any](d gtmDeps, name, description string, run func(context.Context, GTMService, gtm.Actor, P) ToolResponse) Tool {
	return NewToolWrapper[P, ToolResponse](&gtmTool[P]{gtmDeps: d, name: name, description: description, run: run})
}

func (t *gtmTool[P]) Name() string        { return t.name }
func (t *gtmTool[P]) Description() string { return t.description + gtmAgentLimits }

// RequiresPermission is false: a GTM tool reads the org's workspace or saves
// a draft in it, and nothing it saves leaves Reliant or goes live.
func (t *gtmTool[P]) RequiresPermission(P) (bool, error) { return false, nil }

func (t *gtmTool[P]) Execute(ctx *rctx.ToolContext, p P) (ToolResponse, error) {
	actor, failure := gtmActor(ctx, t.repo)
	if failure != nil {
		return *failure, nil
	}
	if t.svc == nil {
		return NewTextErrorResponse(gtmUnavailable), nil
	}
	if t.guard != nil {
		if refused := t.guard(ctx, t.gtmDeps, actor, p); refused != nil {
			return *refused, nil
		}
	}
	if t.exec != nil {
		return t.exec(ctx, t.svc, actor, p), nil
	}
	return t.run(ctx.Context, t.svc, actor, p), nil
}

// gtmJSON is a result for the model: compact JSON.
func gtmJSON(v any) ToolResponse {
	b, err := json.Marshal(v)
	if err != nil {
		return NewTextErrorResponse("Could not encode the result: " + err.Error())
	}
	return NewTextResponse(string(b))
}

// gtmFailure words a service error for the model. notFound is what a
// missing row reads as, and a refusal at the GTM gate is the same bare
// gtm.ErrNotFound, so it reads exactly the same: the tool cannot be used to
// tell "no GTM" from "no such row". A write appends that nothing was saved.
func gtmFailure(err error, notFound string, write bool) ToolResponse {
	msg := gtmErrorText(err, notFound)
	if write {
		msg = strings.TrimSuffix(msg, ".") + ". Nothing was saved."
	}
	return NewTextErrorResponse(msg)
}

func gtmErrorText(err error, notFound string) string {
	var (
		link        *gtm.LinkError
		invalid     *gtm.ValidationError
		conflict    *gtm.RevisionConflictError
		personOnly  *gtm.PersonOnlyError
		personWrote *gtm.PersonWrittenError
	)
	switch {
	case errors.As(err, &link):
		// Only an entitled caller gets this far: the gate is checked first.
		return link.Error() + "; use an id a list_gtm_* tool returned"
	case errors.Is(err, gtm.ErrNotFound):
		return notFound
	case errors.As(err, &invalid):
		return "Invalid " + invalid.Field + ": " + invalid.Reason
	case errors.As(err, &conflict):
		return fmt.Sprintf("%s changed since you read it: it is at revision %d, not %d. Read it again, and if your change still applies send it with expected_revision %d", conflict.ID, conflict.Current, conflict.Expected, conflict.Current)
	case errors.Is(err, gtm.ErrClaimExists):
		return "The org already has this fact: the same words, ignoring case, spacing and a trailing period. Find it with list_gtm_facts (search) and edit it by its id instead"
	case errors.As(err, &personOnly):
		return "Only a person can " + personOnly.Action + ", in the GTM pages of the Reliant web app; tell the user what you would like them to do"
	case errors.Is(err, gtm.ErrNoFirstPartySources):
		return "The org's first-party domains and repos are not set, so no evidence is first-party yet. Set them with save_gtm_first_party_sources (the org's own site, docs domain and repos, from the product's repo and site), then save the fact again; or save it as UNVERIFIED with its source"
	case errors.As(err, &personWrote):
		fields := make([]string, 0, len(personWrote.Fields))
		for _, f := range personWrote.Fields {
			fields = append(fields, string(f))
		}
		return "A person wrote " + strings.Join(fields, ", ") + ". Show the user the current and proposed text in this chat and ask whether to save it; only if they say yes, save again with confirmed_by_person true. Or leave those fields out and save the rest"
	}
	// A gtm.CallerDetailError's detail is fixed text written for the
	// caller, so it follows the sentinel it wraps.
	var detailed gtm.CallerDetailError
	if errors.As(err, &detailed) {
		for _, safe := range gtmSafeSentinels {
			if errors.Is(detailed, safe) {
				return svcerr.ToConnect(safe).Message() + ": " + detailed.CallerDetail()
			}
		}
	}
	// Otherwise only return the known sentinel's fixed message, never a
	// wrapper's text: dependencies may wrap domain errors with internal
	// details.
	for _, safe := range gtmSafeSentinels {
		if errors.Is(err, safe) {
			return svcerr.ToConnect(safe).Message()
		}
	}
	logging.Error("GTM tool service failed", "error", fmt.Errorf("GTM operation: %w", err))
	return svcerr.InternalMessage
}

// gtmSafeSentinels are the gtm sentinels whose fixed message a tool may
// return as is.
var gtmSafeSentinels = []error{
	gtm.ErrInvalidArgument, gtm.ErrRevisionConflict, gtm.ErrPersonOnly, gtm.ErrLinkNotFound,
	gtm.ErrNotApproved, gtm.ErrAlreadySent, gtm.ErrSendInDoubt, gtm.ErrSendMayBeInFlight,
	gtm.ErrNotHeld, gtm.ErrApprovalMismatch, gtm.ErrSentUnrecorded, gtm.ErrEmailNotSent,
	gtm.ErrEmailNotNormalized, gtm.ErrAnalyticsFailed, gtm.ErrInvalidTransition, gtm.ErrSentIsFinal,
	gtm.ErrClaimExists, gtm.ErrMetricSnapshotExists, gtm.ErrPersonWritten, gtm.ErrEvidenceNotFound, gtm.ErrEvidenceUnavailable, gtm.ErrNoFirstPartySources, gtm.ErrAnalyticsUnavailable, gtm.ErrEmailUnavailable, gtm.ErrNoGmailAccount,
	gtm.ErrChannelExists, gtm.ErrTooManyChannels, gtm.ErrChannelNotSendable,
	gtm.ErrThreadsUnavailable, gtm.ErrReplyReadFailed,
	gtm.ErrAssetsUnavailable, gtm.ErrAttachmentsUnavailable, gtm.ErrAssetTooLarge,
	gtm.ErrAssetQuota, gtm.ErrAssetRejected, gtm.ErrAssetNotPending, gtm.ErrAssetNotUploaded,
	gtm.ErrAssetUploadExpired, gtm.ErrAssetNotReady, gtm.ErrAssetStorageFailed, gtm.ErrObjectNotFound,
	gtm.ErrCRMAlreadySettled, gtm.ErrCRMNotRetryable,
	gtm.ErrCRMNoSetup, gtm.ErrCRMOwnerUnset, gtm.ErrCRMOwnerNotFound, gtm.ErrCRMSetupIncomplete, gtm.ErrCRMNotHTTPStage,
	gtm.ErrAutoNotApplied, gtm.ErrRecipientSuppressed, gtm.ErrContactSuppressed, gtm.ErrFromNotSendable,
	gtm.ErrShareLinksUnavailable, gtm.ErrShareLinkNotDraft, gtm.ErrShareLinkRevoked, gtm.ErrShareLinkNotActive, gtm.ErrShareLinkExpired, gtm.ErrShareLinkNotSendable,
	gtm.ErrUnfinishedDraft, gtm.ErrNotReviewer, gtm.ErrMembersUnavailable,
}

func gtmNotFound(entity, id, lister string) string {
	if id == "" {
		return "Not found."
	}
	return fmt.Sprintf("No GTM %s %q. %s lists them; never guess ids.", entity, id, lister)
}

// Enum values travel as their short names ("DRAFT"); the service stores
// the proto value names ("GTM_ITEM_STATUS_DRAFT").
const (
	gtmCampaignStatus = "GTM_CAMPAIGN_STATUS_"
	gtmItemStatus     = "GTM_ITEM_STATUS_"
	gtmItemFormat     = "GTM_ITEM_FORMAT_"
	gtmStrategyStatus = "GTM_STRATEGY_STATUS_"
	gtmStrategySource = "GTM_STRATEGY_SOURCE_"
	gtmCategory       = "GTM_STRATEGY_CATEGORY_"
	gtmChannelMode    = "GTM_CHANNEL_MODE_"
	gtmChannelStatus  = "GTM_CHANNEL_STATUS_"
	gtmChannelSource  = "GTM_CHANNEL_SOURCE_"
	gtmConnection     = "GTM_CONNECTION_STATE_"
	gtmFindingKind    = "GTM_CLAIM_FINDING_KIND_"
	gtmAssetStatus    = "GTM_ASSET_STATUS_"
	gtmAssetSource    = "GTM_ASSET_SOURCE_"
)

// gtmLong is v as the service's enum value: "" stays "" (unset), and a
// value already prefixed is kept.
func gtmLong(prefix, v string) string {
	v = strings.ToUpper(strings.TrimSpace(v))
	if v == "" || strings.HasPrefix(v, prefix) {
		return v
	}
	return prefix + v
}

func gtmShort(prefix, v string) string { return strings.TrimPrefix(v, prefix) }

func gtmShorts[T ~string](prefix string, vs []T) []string {
	out := make([]string, 0, len(vs))
	for _, v := range vs {
		out = append(out, gtmShort(prefix, string(v)))
	}
	return out
}

func gtmFormats(vs []string) []gtm.ItemFormat {
	out := make([]gtm.ItemFormat, 0, len(vs))
	for _, v := range vs {
		out = append(out, gtm.ItemFormat(gtmLong(gtmItemFormat, v)))
	}
	return out
}

// gtmTime reads a time an agent wrote: RFC 3339, or a YYYY-MM-DD date
// (midnight UTC). "" is nil.
func gtmTime(field, s string) (*time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			t = t.UTC()
			return &t, nil
		}
	}
	return nil, fmt.Errorf("%s %q is not an RFC 3339 time or a YYYY-MM-DD date", field, s)
}

func gtmTimeOut(t *time.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// gtmPreview is a list's view of a body: its first gtmPreviewRunes runes.
func gtmPreview(s string) (string, bool) {
	if utf8.RuneCountInString(s) <= gtmPreviewRunes {
		return s, false
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:gtmPreviewRunes])) + "…", true
}

// gtmPage is a tool page size as the service's: 0 is the tools' default,
// above gtmMaxPage is capped.
func gtmPage(n int) int {
	switch {
	case n <= 0:
		return gtmDefaultPage
	case n > gtmMaxPage:
		return gtmMaxPage
	}
	return n
}

func gtmIDList(ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if id = strings.TrimSpace(id); id != "" {
			out = append(out, id)
		}
	}
	return out
}

func gtmInvalid(msg string) ToolResponse { return NewTextErrorResponse(msg + ". Nothing was saved.") }

// =============================================================================
// Views: what the model reads
// =============================================================================

type gtmEvidenceView struct {
	Kind      string `json:"kind,omitempty"`
	Title     string `json:"title,omitempty"`
	URL       string `json:"url,omitempty"`
	SummaryMD string `json:"summary_md,omitempty"`
}

type gtmStrategyView struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Status        string `json:"status"`
	Source        string `json:"source,omitempty"`
	Category      string `json:"category,omitempty"`
	LibraryKey    string `json:"library_key,omitempty"`
	GoalMD        string `json:"goal_md,omitempty"`
	TargetMetric  string `json:"target_metric,omitempty"`
	PeriodStart   string `json:"period_start,omitempty"`
	PeriodEnd     string `json:"period_end,omitempty"`
	BodyMD        string `json:"body_md,omitempty"`
	BodyTruncated bool   `json:"body_truncated,omitempty"`
	// Evidence, TailorAnswers and SuggestedWorkflowMD are on a full read
	// only.
	Evidence            []gtmEvidenceView  `json:"evidence,omitempty"`
	TailorAnswers       []gtm.TailorAnswer `json:"tailor_answers,omitempty"`
	SuggestedWorkflowMD string             `json:"suggested_workflow_md,omitempty"`
	Revision            int32              `json:"revision"`
	UpdatedAt           string             `json:"updated_at"`
}

func gtmStrategy(s gtm.Strategy, full bool) gtmStrategyView {
	v := gtmStrategyView{
		ID: s.ID, Name: s.Name, Status: gtmShort(gtmStrategyStatus, string(s.Status)), Source: gtmShort(gtmStrategySource, string(s.Source)),
		Category: gtmShort(gtmCategory, string(s.Category)), LibraryKey: s.LibraryKey, GoalMD: s.GoalMD, TargetMetric: s.TargetMetric,
		PeriodStart: s.PeriodStart, PeriodEnd: s.PeriodEnd, BodyMD: s.BodyMD, Revision: s.Revision, UpdatedAt: gtmTimeOut(&s.UpdatedAt),
	}
	if !full {
		v.BodyMD, v.BodyTruncated = gtmPreview(s.BodyMD)
		v.GoalMD, _ = gtmPreview(s.GoalMD)
		return v
	}
	for _, e := range s.Evidence {
		v.Evidence = append(v.Evidence, gtmEvidenceView{Kind: e.Kind, Title: e.Title, URL: e.URL, SummaryMD: e.SummaryMD})
	}
	v.TailorAnswers, v.SuggestedWorkflowMD = s.TailorAnswers, s.SuggestedWorkflowMD
	return v
}

type gtmCampaignView struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	Goal              string   `json:"goal,omitempty"`
	Status            string   `json:"status"`
	StrategyID        string   `json:"strategy_id,omitempty"`
	PeriodStart       string   `json:"period_start,omitempty"`
	PeriodEnd         string   `json:"period_end,omitempty"`
	PlannedChannelIDs []string `json:"planned_channel_ids,omitempty"`
	PlannedFormats    []string `json:"planned_formats,omitempty"`
	Revision          int32    `json:"revision"`
	// HasDirection says the campaign has an agent direction. Its text is
	// org-written guidance, read only from get_gtm_campaign_brief's fenced,
	// attributed block, never inline with the campaign's fields.
	HasDirection bool `json:"has_direction,omitempty"`
}

func gtmCampaign(c gtm.Campaign) gtmCampaignView {
	return gtmCampaignView{
		ID: c.ID, Name: c.Name, Goal: c.Goal, Status: gtmShort(gtmCampaignStatus, string(c.Status)), StrategyID: c.StrategyID,
		PeriodStart: gtmTimeOut(c.PeriodStart), PeriodEnd: gtmTimeOut(c.PeriodEnd),
		PlannedChannelIDs: c.PlannedChannelIDs, PlannedFormats: gtmShorts(gtmItemFormat, c.PlannedFormats), Revision: c.Revision,
		HasDirection: strings.TrimSpace(c.DirectionMD) != "",
	}
}

type gtmItemView struct {
	ID string `json:"id"`
	// Existing: a create's idempotency_key named an item the org already
	// held, which this is; nothing was saved.
	Existing      bool     `json:"existing,omitempty"`
	Title         string   `json:"title"`
	Format        string   `json:"format"`
	ChannelID     string   `json:"channel_id,omitempty"`
	Status        string   `json:"status"`
	ScheduledAt   string   `json:"scheduled_at,omitempty"`
	CampaignID    string   `json:"campaign_id,omitempty"`
	BodyMD        string   `json:"body_md,omitempty"`
	BodyTruncated bool     `json:"body_truncated,omitempty"`
	EmailTo       []string `json:"email_to,omitempty"`
	EmailSubject  string   `json:"email_subject,omitempty"`
	PublishedURL  string   `json:"published_url,omitempty"`
	SentAt        string   `json:"sent_at,omitempty"`
	Revision      int32    `json:"revision"`
	ContactID     string   `json:"contact_id,omitempty"`
	// ContactNote says why a save did not move the contact's status.
	ContactNote string `json:"contact_note,omitempty"`
	// A follow-up's first email, days and whether it replies in thread.
	FollowUpOfItemID  string `json:"follow_up_of_item_id,omitempty"`
	FollowUpAfterDays int32  `json:"follow_up_after_days,omitempty"`
	InThread          *bool  `json:"in_thread,omitempty"`
	NeedsResponse     bool   `json:"needs_response,omitempty"`
	PublishPRURL      string `json:"publish_pr_url,omitempty"`
	// TaggedLinks and LinkNote are a save's (and get's) link tagging: how
	// many links to the org's sites carry utm_* parameters, and why its
	// links are not tagged.
	TaggedLinks int    `json:"tagged_links,omitempty"`
	LinkNote    string `json:"link_note,omitempty"`
	EventID     string `json:"event_id,omitempty"`
	// ReviewerUserID is the member who reviews it, as stored.
	ReviewerUserID string `json:"reviewer_user_id,omitempty"`
}

func gtmItem(i gtm.Item, full bool) gtmItemView {
	v := gtmItemView{
		ID: i.ID, Title: i.Title, Format: gtmShort(gtmItemFormat, string(i.Format)), ChannelID: i.ChannelID,
		Status: gtmShort(gtmItemStatus, string(i.Status)), ScheduledAt: gtmTimeOut(i.ScheduledAt),
		CampaignID: i.CampaignID, BodyMD: i.BodyMD, EmailTo: i.EmailTo, EmailSubject: i.EmailSubject,
		PublishedURL: i.PublishedURL, SentAt: gtmTimeOut(i.SentAt), Revision: i.Revision, ContactID: i.ContactID,
		ContactNote: i.ContactNote, FollowUpOfItemID: i.FollowUpOfItemID, FollowUpAfterDays: i.FollowUpAfterDays,
		NeedsResponse: i.NeedsResponse, PublishPRURL: i.PublishPRURL, EventID: i.EventID,
		TaggedLinks: i.TaggedLinks, LinkNote: i.LinkNote, Existing: i.Existing, ReviewerUserID: i.ReviewerUserID,
	}
	if i.FollowUpOfItemID != "" {
		v.InThread = &i.InThread
	}
	if !full {
		v.BodyMD, v.BodyTruncated = gtmPreview(i.BodyMD)
	}
	return v
}

// gtmMaxChannels caps list_gtm_channels (the service reads channels
// unpaged, up to gtm.MaxChannels).
const gtmMaxChannels = gtmMaxPage

type gtmChannelView struct {
	ID                    string   `json:"id"`
	Key                   string   `json:"key"`
	Name                  string   `json:"name"`
	Mode                  string   `json:"mode"`
	IntegrationKind       string   `json:"integration_kind,omitempty"`
	ConnectionState       string   `json:"connection_state,omitempty"`
	ManualInstructionsMD  string   `json:"manual_instructions_md,omitempty"`
	InstructionsTruncated bool     `json:"manual_instructions_truncated,omitempty"`
	ChannelTypes          []string `json:"channel_types,omitempty"`
	Status                string   `json:"status"`
	Source                string   `json:"source,omitempty"`
	Revision              int32    `json:"revision"`
}

func gtmChannel(c gtm.Channel, full bool) gtmChannelView {
	v := gtmChannelView{
		ID: c.ID, Key: c.Key, Name: c.Name, Mode: gtmShort(gtmChannelMode, string(c.Mode)), IntegrationKind: c.IntegrationKind,
		ConnectionState: gtmShort(gtmConnection, string(c.ConnectionState)), ManualInstructionsMD: c.ManualInstructionsMD,
		ChannelTypes: c.ChannelTypes, Status: gtmShort(gtmChannelStatus, string(c.Status)),
		Source: gtmShort(gtmChannelSource, string(c.Source)), Revision: c.Revision,
	}
	if !full {
		v.ManualInstructionsMD, v.InstructionsTruncated = gtmPreview(c.ManualInstructionsMD)
	}
	return v
}

type GtmEvidenceParam struct {
	Kind      string `json:"kind,omitempty" jsonschema:"description=What it is: analytics or link or note."`
	Title     string `json:"title,omitempty"`
	URL       string `json:"url,omitempty"`
	SummaryMD string `json:"summary_md,omitempty" jsonschema:"description=What it shows\\, in markdown."`
}

type GtmTailorAnswer struct {
	Question string `json:"question" jsonschema:"required,description=The entry's tailor question\\, as the entry words it."`
	Answer   string `json:"answer" jsonschema:"required,description=The answer for this business."`
}

func gtmTailorAnswers(in *[]GtmTailorAnswer) *[]gtm.TailorAnswer {
	if in == nil {
		return nil
	}
	out := make([]gtm.TailorAnswer, 0, len(*in))
	for _, a := range *in {
		out = append(out, gtm.TailorAnswer{Question: strings.TrimSpace(a.Question), Answer: a.Answer})
	}
	return &out
}

// gtmEvidence is the evidence params as the service's; nil stays nil.
func gtmEvidence(in *[]GtmEvidenceParam) *[]gtm.Evidence {
	if in == nil {
		return nil
	}
	ev := make([]gtm.Evidence, 0, len(*in))
	for _, e := range *in {
		ev = append(ev, gtm.Evidence{Kind: e.Kind, Title: e.Title, URL: e.URL, SummaryMD: e.SummaryMD})
	}
	return &ev
}

// =============================================================================
// Strategies and the strategy library
// =============================================================================

type ListGtmStrategiesParams struct {
	ID        string `json:"id,omitempty" jsonschema:"description=One strategy's id: returns it whole (body\\, evidence\\, tailor answers\\, suggested workflow) with its campaigns. Omit to list."`
	Status    string `json:"status,omitempty" jsonschema:"enum=PROPOSED,enum=ACTIVE,enum=DONE,enum=REJECTED,enum=ARCHIVED,description=Only strategies in this status."`
	PageSize  int    `json:"page_size,omitempty" jsonschema:"description=Strategies per page: default 20; at most 50."`
	PageToken string `json:"page_token,omitempty" jsonschema:"description=next_page_token from the previous page."`
}

const listGtmStrategiesDescription = "List the org's GTM strategies, newest first, or read one whole with id together with its campaigns. A strategy is the org's own play: a goal with a target metric over a period and the evidence behind it, proposed by an agent or a person, usually from a strategy library entry (library_key), and pursued by campaigns. Its status is PROPOSED (waiting for a person), ACTIVE, DONE, REJECTED or ARCHIVED. A list shows each one's id, name, status, source (AGENT or HUMAN), category, library_key, the start of its goal and body, and revision; save_gtm_strategy needs the id and revision to edit one. Check the existing strategies, whatever their status, before proposing new ones, so you never propose a duplicate."

func listGtmStrategies(ctx context.Context, svc GTMService, actor gtm.Actor, p ListGtmStrategiesParams) ToolResponse {
	if id := strings.TrimSpace(p.ID); id != "" {
		d, err := svc.GetStrategy(ctx, actor, gtm.GetStrategyInput{ID: id})
		if err != nil {
			return gtmFailure(err, gtmNotFound("strategy", id, ToolListGtmStrategies), false)
		}
		out := struct {
			gtmStrategyView
			Campaigns          []gtmCampaignView `json:"campaigns"`
			CampaignsTruncated bool              `json:"campaigns_truncated,omitempty"`
		}{gtmStrategyView: gtmStrategy(d.Strategy, true), Campaigns: []gtmCampaignView{}, CampaignsTruncated: d.Truncated}
		for i, c := range d.Campaigns {
			if i == gtmDetailCap {
				out.CampaignsTruncated = true
				break
			}
			out.Campaigns = append(out.Campaigns, gtmCampaign(c))
		}
		return gtmJSON(out)
	}
	res, err := svc.ListStrategies(ctx, actor, gtm.ListStrategiesInput{
		Status: gtm.StrategyStatus(gtmLong(gtmStrategyStatus, p.Status)), PageSize: gtmPage(p.PageSize), PageToken: p.PageToken,
	})
	if err != nil {
		return gtmFailure(err, "Not found.", false)
	}
	out := struct {
		Strategies    []gtmStrategyView `json:"strategies"`
		NextPageToken string            `json:"next_page_token,omitempty"`
	}{Strategies: []gtmStrategyView{}, NextPageToken: res.NextPageToken}
	for _, s := range res.Strategies {
		out.Strategies = append(out.Strategies, gtmStrategy(s, false))
	}
	return gtmJSON(out)
}

type SaveGtmStrategyParams struct {
	ID                  string              `json:"id,omitempty" jsonschema:"description=The strategy to edit (one still PROPOSED). Omit to propose one."`
	ExpectedRevision    int32               `json:"expected_revision,omitempty" jsonschema:"description=The revision you read. Required to edit."`
	FromLibraryKey      string              `json:"from_library_key,omitempty" jsonschema:"description=Propose the strategy straight from this strategy library entry (list_gtm_strategy_library key; never guess one): its name\\, goal\\, target metric\\, category and suggested workflow come from the entry. Create only; with it you may also send tailor_answers\\, create_first_campaign and campaign_name\\, and nothing else (edit the proposal it creates for the rest)."`
	CreateFirstCampaign bool                `json:"create_first_campaign,omitempty" jsonschema:"description=With from_library_key: also create its first DRAFT campaign\\, planning the org's channels that match the entry."`
	CampaignName        *string             `json:"campaign_name,omitempty" jsonschema:"description=With create_first_campaign: the campaign's name. Default: the entry's name."`
	Name                *string             `json:"name,omitempty" jsonschema:"description=Required to create (unless from_library_key): specific to this business\\, not an entry's generic name."`
	GoalMD              *string             `json:"goal_md,omitempty" jsonschema:"description=The goal or north star\\, in markdown."`
	TargetMetric        *string             `json:"target_metric,omitempty" jsonschema:"description=What success is measured by\\, e.g. 200 weekly active orgs."`
	PeriodStart         *string             `json:"period_start,omitempty" jsonschema:"description=YYYY-MM-DD. On an edit an empty string clears it."`
	PeriodEnd           *string             `json:"period_end,omitempty" jsonschema:"description=YYYY-MM-DD\\, not before period_start. On an edit an empty string clears it."`
	Category            *string             `json:"category,omitempty" jsonschema:"description=One of PRICING_OFFERS_INCENTIVES REFERRAL_VIRAL_GROWTH PAID_ACQUISITION ORGANIC_CONTENT_SEO OUTBOUND_SALES_PROSPECTING PARTNERSHIPS_DISTRIBUTION LAUNCHES_PR COMMUNITY_EVENTS PRODUCT_LED_GROWTH CONVERSION_OPTIMIZATION RETENTION_EXPANSION TRUST_REPUTATION MARKET_RESEARCH_POSITIONING. On an edit an empty string clears it."`
	BodyMD              *string             `json:"body_md,omitempty" jsonschema:"description=The strategy in markdown: what to do\\, why it fits now\\, the first concrete step and how to measure it."`
	Evidence            *[]GtmEvidenceParam `json:"evidence,omitempty" jsonschema:"description=What backs it (read_product_analytics readouts\\, links\\, notes). On an edit it replaces the whole list."`
	LibraryKey          *string             `json:"library_key,omitempty" jsonschema:"description=The strategy library entry it comes from (list_gtm_strategy_library key). Never guess one. On an edit an empty string clears it."`
	TailorAnswers       *[]GtmTailorAnswer  `json:"tailor_answers,omitempty" jsonschema:"description=That entry's tailor_questions\\, each answered for this business (at most 20; each answer at most 2000 characters). On an edit it replaces the whole list."`
	SuggestedWorkflowMD *string             `json:"suggested_workflow_md,omitempty" jsonschema:"description=How the strategy could run as an automation\\, in markdown\\, tool-agnostic: the entry's suggested workflow tailored to this business. When the person asks for it\\, build it with create_workflow as their own user workflow: it needs no repo or machine sync\\, it is left as a draft\\, and you never enable it. On an edit an empty string clears it."`
}

const saveGtmStrategyDescription = `Propose a GTM strategy, or edit one you can still edit. A strategy is the org's own play, usually drawn from the strategy library (list_gtm_strategy_library). Every strategy you create is PROPOSED with source AGENT, and you create and edit PROPOSED strategies only: a person activates it (ACTIVE), rejects it or marks it DONE, and edits it after that. You never set a status.
Propose from the library: call list_gtm_strategy_library with diverse=true first, and propose strategies from AT LEAST 4 different categories, including in-person and community ones (meetups, conferences, hackathons, networking) and founder-led, high-touch outreach, unless the business makes them impossible; when you skip one, say why. Check list_gtm_strategies first so you never propose a duplicate.
A strategy drawn from a library entry cites it and answers that entry's tailor_questions in tailor_answers, one answer per question, for this business. Either propose it in one call with name, library_key, tailor_answers, body_md (and goal_md, target_metric, category, evidence, suggested_workflow_md, the entry's suggested automation tailored to this business; when the person asks for it, build it with create_workflow as their own user workflow, which needs no repo or machine sync, is left as a draft, and is never enabled by you), or with from_library_key (plus tailor_answers, optionally its first campaign) and then edit the proposal it returns. Back a strategy with evidence (read_product_analytics readouts, links). Edit with id and expected_revision; fields you omit are left alone.`

func saveGtmStrategy(ctx context.Context, svc GTMService, actor gtm.Actor, p SaveGtmStrategyParams) ToolResponse {
	id, key := strings.TrimSpace(p.ID), strings.TrimSpace(p.FromLibraryKey)
	category := func() *gtm.StrategyCategory {
		if p.Category == nil {
			return nil
		}
		c := gtm.StrategyCategory(gtmLong(gtmCategory, *p.Category))
		return &c
	}
	evidence, answers := gtmEvidence(p.Evidence), gtmTailorAnswers(p.TailorAnswers)
	switch {
	case key != "":
		if id != "" || p.Name != nil || p.GoalMD != nil || p.TargetMetric != nil || p.PeriodStart != nil || p.PeriodEnd != nil || p.Category != nil ||
			p.BodyMD != nil || p.Evidence != nil || p.LibraryKey != nil || p.SuggestedWorkflowMD != nil {
			return gtmInvalid("from_library_key proposes a strategy from the entry, with tailor_answers and an optional first campaign only; omit id and the other strategy fields, then edit the proposal it creates (or propose in one call with name and library_key instead)")
		}
		in := gtm.UseLibraryStrategyInput{LibraryKey: key, CreateFirstCampaign: p.CreateFirstCampaign, CampaignName: p.CampaignName}
		if answers != nil {
			in.TailorAnswers = *answers
		}
		res, err := svc.UseLibraryStrategy(ctx, actor, in)
		if err != nil {
			return gtmFailure(err, fmt.Sprintf("No strategy library entry %q. %s lists them; never guess keys.", key, ToolListGtmStrategyLibrary), true)
		}
		out := struct {
			Strategy gtmStrategyView  `json:"strategy"`
			Campaign *gtmCampaignView `json:"campaign,omitempty"`
		}{Strategy: gtmStrategy(res.Strategy, true)}
		if res.Campaign != nil {
			c := gtmCampaign(*res.Campaign)
			out.Campaign = &c
		}
		return gtmJSON(out)
	case p.CreateFirstCampaign || p.CampaignName != nil:
		return gtmInvalid("create_first_campaign and campaign_name go with from_library_key; save_gtm_campaign creates a campaign for any strategy")
	case id == "":
		if p.Name == nil {
			return gtmInvalid("A new strategy needs name (or from_library_key)")
		}
		in := gtm.CreateStrategyInput{Name: *p.Name, GoalMD: ptr.From(p.GoalMD), TargetMetric: ptr.From(p.TargetMetric),
			PeriodStart: ptr.From(p.PeriodStart), PeriodEnd: ptr.From(p.PeriodEnd), Status: gtm.StrategyProposed,
			BodyMD: ptr.From(p.BodyMD), LibraryKey: strings.TrimSpace(ptr.From(p.LibraryKey)), SuggestedWorkflowMD: ptr.From(p.SuggestedWorkflowMD)}
		if c := category(); c != nil {
			in.Category = *c
		}
		if evidence != nil {
			in.Evidence = *evidence
		}
		if answers != nil {
			in.TailorAnswers = *answers
		}
		s, err := svc.CreateStrategy(ctx, actor, in)
		if err != nil {
			return gtmFailure(err, "Not found.", true)
		}
		return gtmJSON(gtmStrategy(s, true))
	}
	s, err := svc.UpdateStrategy(ctx, actor, gtm.UpdateStrategyInput{
		ID: id, ExpectedRevision: p.ExpectedRevision, Name: p.Name, GoalMD: p.GoalMD, TargetMetric: p.TargetMetric,
		PeriodStart: p.PeriodStart, PeriodEnd: p.PeriodEnd, Category: category(),
		BodyMD: p.BodyMD, Evidence: evidence, LibraryKey: trimPtr(p.LibraryKey), TailorAnswers: answers, SuggestedWorkflowMD: p.SuggestedWorkflowMD,
	})
	if err != nil {
		return gtmFailure(err, gtmNotFound("strategy", id, ToolListGtmStrategies), true)
	}
	return gtmJSON(gtmStrategy(s, true))
}

type ListGtmStrategyLibraryParams struct {
	Key            string   `json:"key,omitempty" jsonschema:"description=One entry's key: returns it whole (why it works\\, suggested workflow\\, KPIs\\, channel types). Omit to list."`
	Diverse        bool     `json:"diverse,omitempty" jsonschema:"description=Return a spread across categories instead of a page: call with diverse=true first when proposing strategies."`
	Categories     []string `json:"categories,omitempty" jsonschema:"description=Only these categories (at most 13): PRICING_OFFERS_INCENTIVES REFERRAL_VIRAL_GROWTH PAID_ACQUISITION ORGANIC_CONTENT_SEO OUTBOUND_SALES_PROSPECTING PARTNERSHIPS_DISTRIBUTION LAUNCHES_PR COMMUNITY_EVENTS PRODUCT_LED_GROWTH CONVERSION_OPTIMIZATION RETENTION_EXPANSION TRUST_REPUTATION MARKET_RESEARCH_POSITIONING."`
	BusinessTypes  []string `json:"business_types,omitempty" jsonschema:"description=Only entries that fit one of these business types (or any): B2B_SAAS B2C_APP DEVELOPER_TOOLS ECOMMERCE MARKETPLACE AGENCY_SERVICES CREATOR_MEDIA LOCAL_BUSINESS OPEN_SOURCE HARDWARE."`
	BusinessModels []string `json:"business_models,omitempty" jsonschema:"description=Only entries that fit one of these business models (or any): SUBSCRIPTION USAGE_BASED ONE_TIME FREEMIUM FREE_OSS MARKETPLACE SERVICES AD_SUPPORTED."`
	Stage          string   `json:"stage,omitempty" jsonschema:"enum=pre_launch,enum=launch,enum=early_traction,enum=growth,enum=scale,description=Only entries that fit this stage (or any)."`
	Objective      string   `json:"objective,omitempty" jsonschema:"enum=awareness,enum=acquisition,enum=activation,enum=conversion,enum=retention,enum=expansion,enum=referral,enum=research,description=Only entries with this objective."`
	Effort         string   `json:"effort,omitempty" jsonschema:"enum=low,enum=medium,enum=high,description=Only entries of this effort."`
	Cost           string   `json:"cost,omitempty" jsonschema:"enum=free,enum=low,enum=medium,enum=high,description=Only entries of this cost."`
	Query          string   `json:"query,omitempty" jsonschema:"description=Words that must all appear in the name or summary."`
	FitsMyBusiness *bool    `json:"fits_my_business,omitempty" jsonschema:"description=Keep only entries that fit the org's business type and models (get_gtm_positioning). Default true; false browses the whole bank."`
	Limit          int      `json:"limit,omitempty" jsonschema:"description=Entries to return: default 20; at most 50."`
	PageToken      string   `json:"page_token,omitempty" jsonschema:"description=next_page_token from the previous page (not with diverse)."`
}

const listGtmStrategyLibraryDescription = `Browse the GTM strategy library (the idea bank): generic go-to-market plays across 13 categories, filtered by default to the ones that fit the org's business (fits_my_business, from get_gtm_positioning's business type and models). The entries are generic jumping-off points to tailor to this business, not scripts to follow. Read one whole with key. If the org has not set its business type and business models in Positioning (get_gtm_positioning shows neither), fits_my_business filters nothing, so ask the person to set them.
When proposing strategies, call it with diverse=true first, then narrow with categories, business_types, business_models, stage, objective, effort, cost or query. Propose strategies from AT LEAST 4 different categories, including in-person and community ones (meetups, conferences, hackathons, networking) and founder-led, high-touch outreach, unless the business makes them impossible; when you skip one, say why. Each strategy you propose (save_gtm_strategy, PROPOSED for a person to activate) cites the entry's library_key (or from_library_key) and answers that entry's tailor_questions in tailor_answers, one answer per question, for this business. Read-only.`

type gtmLibraryView struct {
	Key              string   `json:"key"`
	Name             string   `json:"name"`
	Category         string   `json:"category"`
	SummaryMD        string   `json:"summary_md,omitempty"`
	SummaryTruncated bool     `json:"summary_truncated,omitempty"`
	BusinessTypes    []string `json:"business_types,omitempty"`
	BusinessModels   []string `json:"business_models,omitempty"`
	Stages           []string `json:"stages,omitempty"`
	Objective        string   `json:"objective,omitempty"`
	Effort           string   `json:"effort,omitempty"`
	Cost             string   `json:"cost,omitempty"`
	SignalDays       int      `json:"signal_days,omitempty"`
	TailorQuestions  []string `json:"tailor_questions,omitempty"`
}

type gtmLibraryEntryView struct {
	gtmLibraryView
	WhyItWorksMD        string   `json:"why_it_works_md,omitempty"`
	SuggestedWorkflowMD string   `json:"suggested_workflow_md,omitempty"`
	ChannelTypes        []string `json:"channel_types,omitempty"`
	KPIs                []string `json:"kpis,omitempty"`
}

const (
	gtmBusinessType  = "GTM_BUSINESS_TYPE_"
	gtmBusinessModel = "GTM_BUSINESS_MODEL_"
)

func gtmLibrary(e gtm.LibraryEntry, full bool) gtmLibraryView {
	v := gtmLibraryView{
		Key: e.Key, Name: e.Name, Category: gtmShort(gtmCategory, string(e.Category)), SummaryMD: e.SummaryMD,
		BusinessTypes: gtmShorts(gtmBusinessType, e.BusinessTypes), BusinessModels: gtmShorts(gtmBusinessModel, e.BusinessModels),
		Stages: e.Stages, Objective: e.Objective, Effort: e.Effort, Cost: e.Cost, SignalDays: e.SignalDays,
		TailorQuestions: e.TailorQuestions,
	}
	if !full {
		v.SummaryMD, v.SummaryTruncated = gtmPreview(e.SummaryMD)
	}
	return v
}

// gtmLongs is vs as the service's enum values, prefixed.
func gtmLongs[T ~string](prefix string, vs []string) []T {
	out := make([]T, 0, len(vs))
	for _, v := range vs {
		if l := gtmLong(prefix, v); l != "" {
			out = append(out, T(l))
		}
	}
	return out
}

func listGtmStrategyLibrary(ctx context.Context, svc GTMService, actor gtm.Actor, p ListGtmStrategyLibraryParams) ToolResponse {
	if key := strings.TrimSpace(p.Key); key != "" {
		e, err := svc.GetStrategyLibraryEntry(ctx, actor, gtm.GetStrategyLibraryEntryInput{Key: key})
		if err != nil {
			return gtmFailure(err, fmt.Sprintf("No strategy library entry %q. %s lists them; never guess keys.", key, ToolListGtmStrategyLibrary), false)
		}
		return gtmJSON(gtmLibraryEntryView{
			gtmLibraryView: gtmLibrary(e, true), WhyItWorksMD: e.WhyItWorksMD, SuggestedWorkflowMD: e.SuggestedWorkflowMD,
			ChannelTypes: e.ChannelTypes, KPIs: e.KPIs,
		})
	}
	if p.Diverse && p.PageToken != "" {
		return NewTextErrorResponse("page_token does not apply to diverse: a diverse call returns one spread.")
	}
	fits := p.FitsMyBusiness == nil || *p.FitsMyBusiness
	res, err := svc.ListStrategyLibrary(ctx, actor, gtm.ListStrategyLibraryInput{
		Categories:     gtmLongs[gtm.StrategyCategory](gtmCategory, p.Categories),
		BusinessTypes:  gtmLongs[gtm.BusinessType](gtmBusinessType, p.BusinessTypes),
		BusinessModels: gtmLongs[gtm.BusinessModel](gtmBusinessModel, p.BusinessModels),
		Stage:          strings.ToLower(strings.TrimSpace(p.Stage)), Objective: strings.ToLower(strings.TrimSpace(p.Objective)),
		Effort: strings.ToLower(strings.TrimSpace(p.Effort)),
		Cost:   strings.ToLower(strings.TrimSpace(p.Cost)), Query: strings.TrimSpace(p.Query),
		FitsMyBusiness: fits, Diverse: p.Diverse, PageSize: gtmPage(p.Limit), PageToken: p.PageToken,
	})
	if err != nil {
		return gtmFailure(err, "Not found.", false)
	}
	out := struct {
		Entries        []gtmLibraryView `json:"entries"`
		FitsMyBusiness bool             `json:"fits_my_business"`
		NextPageToken  string           `json:"next_page_token,omitempty"`
	}{Entries: []gtmLibraryView{}, FitsMyBusiness: fits, NextPageToken: res.NextPageToken}
	for i, e := range res.Entries {
		if i == gtmMaxPage {
			break
		}
		out.Entries = append(out.Entries, gtmLibrary(e, false))
	}
	return gtmJSON(out)
}

// =============================================================================
// Campaigns
// =============================================================================

type ListGtmCampaignsParams struct {
	ID         string `json:"id,omitempty" jsonschema:"description=One campaign's id: returns it with its items and coverage. Omit to list."`
	Status     string `json:"status,omitempty" jsonschema:"enum=DRAFT,enum=ACTIVE,enum=DONE,enum=ARCHIVED,description=Only campaigns in this status."`
	StrategyID string `json:"strategy_id,omitempty" jsonschema:"description=Only this strategy's campaigns."`
	PageSize   int    `json:"page_size,omitempty" jsonschema:"description=Campaigns per page: default 20; at most 50."`
	PageToken  string `json:"page_token,omitempty" jsonschema:"description=next_page_token from the previous page."`
}

const listGtmCampaignsDescription = "List the org's GTM campaigns, newest first, or read one with id: its linked items and its coverage, one row per planned or used (channel, format) pair with its items counted by status, so you can see what is planned but not drafted (\"reddit SHORT_POST planned, nothing drafted\"). has_direction says a campaign has an agent direction: read it with get_gtm_campaign_brief."

type gtmCoverageView struct {
	ChannelID string         `json:"channel_id,omitempty"`
	Format    string         `json:"format,omitempty"`
	Planned   bool           `json:"planned"`
	Counts    map[string]int `json:"counts,omitempty"`
	Total     int            `json:"total"`
}

func listGtmCampaigns(ctx context.Context, svc GTMService, actor gtm.Actor, p ListGtmCampaignsParams) ToolResponse {
	if id := strings.TrimSpace(p.ID); id != "" {
		d, err := svc.GetCampaign(ctx, actor, gtm.GetCampaignInput{ID: id})
		if err != nil {
			return gtmFailure(err, gtmNotFound("campaign", id, ToolListGtmCampaigns), false)
		}
		out := struct {
			gtmCampaignView
			Items             []gtmItemView     `json:"items"`
			Truncated         bool              `json:"truncated,omitempty"`
			Coverage          []gtmCoverageView `json:"coverage"`
			CoverageTruncated bool              `json:"coverage_truncated,omitempty"`
		}{gtmCampaignView: gtmCampaign(d.Campaign), Items: []gtmItemView{}, Truncated: d.Truncated, Coverage: []gtmCoverageView{}}
		for i, it := range d.Items {
			if i == gtmDetailCap {
				out.Truncated = true
				break
			}
			out.Items = append(out.Items, gtmItem(it, false))
		}
		for i, c := range d.Coverage {
			if i == gtmDetailCap {
				out.CoverageTruncated = true
				break
			}
			row := gtmCoverageView{ChannelID: c.ChannelID, Format: gtmShort(gtmItemFormat, string(c.Format)), Planned: c.Planned, Total: c.Total}
			if len(c.Counts) > 0 {
				row.Counts = map[string]int{}
				for _, n := range c.Counts {
					row.Counts[gtmShort(gtmItemStatus, string(n.Status))] = n.Count
				}
			}
			out.Coverage = append(out.Coverage, row)
		}
		return gtmJSON(out)
	}
	in := gtm.ListCampaignsInput{Status: gtm.CampaignStatus(gtmLong(gtmCampaignStatus, p.Status)), PageSize: gtmPage(p.PageSize), PageToken: p.PageToken}
	if s := strings.TrimSpace(p.StrategyID); s != "" {
		in.StrategyID = &s
	}
	res, err := svc.ListCampaigns(ctx, actor, in)
	if err != nil {
		return gtmFailure(err, gtmNotFound("strategy", strings.TrimSpace(p.StrategyID), ToolListGtmStrategies), false)
	}
	out := struct {
		Campaigns     []gtmCampaignView `json:"campaigns"`
		NextPageToken string            `json:"next_page_token,omitempty"`
	}{Campaigns: []gtmCampaignView{}, NextPageToken: res.NextPageToken}
	for _, c := range res.Campaigns {
		out.Campaigns = append(out.Campaigns, gtmCampaign(c))
	}
	return gtmJSON(out)
}

type SaveGtmCampaignParams struct {
	ID                string    `json:"id,omitempty" jsonschema:"description=The campaign to edit. Omit to create one."`
	ExpectedRevision  int32     `json:"expected_revision,omitempty" jsonschema:"description=The revision you read. Required to edit."`
	StrategyID        *string   `json:"strategy_id,omitempty" jsonschema:"description=The strategy it belongs to (list_gtm_strategies); a campaign may also stand alone. On an edit it moves the campaign to that strategy\\, and an empty string takes it off its strategy."`
	Name              *string   `json:"name,omitempty" jsonschema:"description=Required to create."`
	Goal              *string   `json:"goal,omitempty"`
	PeriodStart       string    `json:"period_start,omitempty" jsonschema:"description=YYYY-MM-DD or an RFC 3339 time."`
	PeriodEnd         string    `json:"period_end,omitempty" jsonschema:"description=YYYY-MM-DD or an RFC 3339 time."`
	ClearPeriodStart  bool      `json:"clear_period_start,omitempty"`
	ClearPeriodEnd    bool      `json:"clear_period_end,omitempty"`
	PlannedChannelIDs *[]string `json:"planned_channel_ids,omitempty" jsonschema:"description=The channels it plans to use (list_gtm_channels ids). On an edit it replaces the list."`
	PlannedFormats    *[]string `json:"planned_formats,omitempty" jsonschema:"description=The formats it plans: SHORT_POST LONG_POST EMAIL COLD_OUTREACH VIDEO MEDIA_PITCH AD OTHER or DECK. On an edit it replaces the list."`
	DirectionMD       *string   `json:"direction_md,omitempty" jsonschema:"description=The agent direction (markdown): what the campaign's agents and linked workflows should do now. You may set it only while the campaign is DRAFT; on an edit it replaces it and empty clears it."`
	TemplateKey       string    `json:"template_key,omitempty" jsonschema:"description=Create only: start the campaign with this template's steps (outreach or blog-post\\, or another template of the org) and its default formats when planned_formats is omitted."`
}

const saveGtmCampaignDescription = "Create a GTM campaign, under a strategy or on its own, or edit one: name, goal, period, the channels and formats it plans (which list_gtm_campaigns' coverage checks the items against), and its agent direction (direction_md). You may set or change direction_md only while the campaign is DRAFT; to edit it, read the current direction first with get_gtm_campaign_brief (the campaign views say only has_direction), since direction_md replaces it whole. Once a person has made it ACTIVE (or DONE or ARCHIVED) every linked workflow runs on it, so propose the new direction in the chat and let a person apply it. A campaign you create is a DRAFT; a person moves it to ACTIVE, DONE or ARCHIVED. On create, template_key gives it a template's steps (list_gtm_campaign_steps reads them). Edit with id and expected_revision; fields you omit are left alone. Link items to it with save_gtm_item campaign_id."

func saveGtmCampaign(ctx context.Context, svc GTMService, actor gtm.Actor, p SaveGtmCampaignParams) ToolResponse {
	start, err := gtmTime("period_start", p.PeriodStart)
	if err != nil {
		return gtmInvalid(err.Error())
	}
	end, err := gtmTime("period_end", p.PeriodEnd)
	if err != nil {
		return gtmInvalid(err.Error())
	}
	var formats *[]gtm.ItemFormat
	if p.PlannedFormats != nil {
		f := gtmFormats(*p.PlannedFormats)
		formats = &f
	}
	var channels *[]string
	if p.PlannedChannelIDs != nil {
		c := gtmIDList(*p.PlannedChannelIDs)
		channels = &c
	}
	id := strings.TrimSpace(p.ID)
	if id == "" {
		if p.Name == nil {
			return gtmInvalid("A new campaign needs name")
		}
		if p.ClearPeriodStart || p.ClearPeriodEnd {
			return gtmInvalid("clear_period_start and clear_period_end apply to an edit")
		}
		in := gtm.CreateCampaignInput{Name: *p.Name, Goal: ptr.From(p.Goal), PeriodStart: start, PeriodEnd: end, Status: gtm.CampaignDraft, StrategyID: strings.TrimSpace(ptr.From(p.StrategyID)),
			DirectionMD: ptr.From(p.DirectionMD), TemplateKey: strings.TrimSpace(p.TemplateKey)}
		if channels != nil {
			in.PlannedChannelIDs = *channels
		}
		if formats != nil {
			in.PlannedFormats = *formats
		}
		c, err := svc.CreateCampaign(ctx, actor, in)
		if err != nil {
			return gtmFailure(err, "Not found.", true)
		}
		return gtmJSON(gtmCampaign(c))
	}
	in := gtm.UpdateCampaignInput{
		ID: id, ExpectedRevision: p.ExpectedRevision, Name: p.Name, Goal: p.Goal, PeriodStart: start, PeriodEnd: end,
		ClearPeriodStart: p.ClearPeriodStart, ClearPeriodEnd: p.ClearPeriodEnd, PlannedChannelIDs: channels, PlannedFormats: formats,
		DirectionMD: p.DirectionMD,
	}
	if strings.TrimSpace(p.TemplateKey) != "" {
		return gtmInvalid("template_key applies to a new campaign only")
	}
	if p.StrategyID != nil {
		s := strings.TrimSpace(*p.StrategyID)
		in.StrategyID = &s
	}
	c, err := svc.UpdateCampaign(ctx, actor, in)
	if err != nil {
		return gtmFailure(err, gtmNotFound("campaign", id, ToolListGtmCampaigns), true)
	}
	return gtmJSON(gtmCampaign(c))
}

// =============================================================================
// Calendar items
// =============================================================================

type ListGtmCalendarParams struct {
	ID         string `json:"id,omitempty" jsonschema:"description=One item's id: returns it whole. Omit to list."`
	From       string `json:"from,omitempty" jsonschema:"description=Only items scheduled at or after this (YYYY-MM-DD or RFC 3339)."`
	To         string `json:"to,omitempty" jsonschema:"description=Only items scheduled before this (YYYY-MM-DD or RFC 3339)."`
	Format     string `json:"format,omitempty" jsonschema:"enum=SHORT_POST,enum=LONG_POST,enum=EMAIL,enum=COLD_OUTREACH,enum=VIDEO,enum=MEDIA_PITCH,enum=AD,enum=OTHER,enum=DECK,description=Only items of this format."`
	ChannelID  string `json:"channel_id,omitempty" jsonschema:"description=Only items on this channel."`
	CampaignID string `json:"campaign_id,omitempty" jsonschema:"description=Only this campaign's items."`
	Status     string `json:"status,omitempty" jsonschema:"enum=DRAFT,enum=REVIEW,enum=APPROVED,enum=SCHEDULED,enum=SENT,enum=PUBLISHED,enum=PAUSED,description=Only items in this status."`
	PageSize   int    `json:"page_size,omitempty" jsonschema:"description=Items per page: default 20; at most 50."`
	PageToken  string `json:"page_token,omitempty" jsonschema:"description=next_page_token from the previous page."`
	DueBefore  string `json:"due_before,omitempty" jsonschema:"description=Only follow-ups due before this (YYYY-MM-DD or RFC 3339; now for the ones due now): not yet sent\\, dated before it."`
	FollowUpOf string `json:"follow_up_of,omitempty" jsonschema:"description=Only this email's follow-ups."`
	// NeedsResponse filters on the thread's reply state.
	NeedsResponse *bool  `json:"needs_response,omitempty" jsonschema:"description=true: only sent emails whose thread waits on a response from us; false: only the others."`
	ContactID     string `json:"contact_id,omitempty" jsonschema:"description=Only the items for this contact (list_gtm_prospects id)."`
	EventID       string `json:"event_id,omitempty" jsonschema:"description=Only the items drafted for this event (list_gtm_events id)."`
}

const listGtmCalendarDescription = "List the org's GTM items (posts, emails, videos, pitches, ads), the content calendar: scheduled ones soonest first, then the rest newest first. from and to make it a calendar range (from inclusive, to exclusive; either one lists only scheduled items). Filter by format, channel, campaign, status or contact, list an email's follow-ups (follow_up_of), the follow-ups due (due_before, e.g. now) or the sent emails waiting on our response (needs_response), or read one whole with id. Each item shows its id, title, format, channel, status, scheduled_at and revision; save_gtm_item needs the id and revision to edit one."

func listGtmCalendar(ctx context.Context, svc GTMService, actor gtm.Actor, p ListGtmCalendarParams) ToolResponse {
	if id := strings.TrimSpace(p.ID); id != "" {
		it, err := svc.GetItem(ctx, actor, gtm.GetItemInput{ID: id})
		if err != nil {
			return gtmFailure(err, gtmNotFound("item", id, ToolListGtmCalendar), false)
		}
		return gtmJSON(gtmItem(it, true))
	}
	from, err := gtmTime("from", p.From)
	if err != nil {
		return NewTextErrorResponse(err.Error())
	}
	to, err := gtmTime("to", p.To)
	if err != nil {
		return NewTextErrorResponse(err.Error())
	}
	due, err := gtmDueBefore(p.DueBefore)
	if err != nil {
		return NewTextErrorResponse(err.Error())
	}
	in := gtm.ListItemsInput{
		Format: gtm.ItemFormat(gtmLong(gtmItemFormat, p.Format)), Status: gtm.ItemStatus(gtmLong(gtmItemStatus, p.Status)),
		ScheduledFrom: from, ScheduledTo: to, PageSize: gtmPage(p.PageSize), PageToken: p.PageToken,
		DueBefore: due, NeedsResponse: p.NeedsResponse,
	}
	if c := strings.TrimSpace(p.FollowUpOf); c != "" {
		in.FollowUpOf = &c
	}
	if c := strings.TrimSpace(p.ContactID); c != "" {
		in.ContactID = &c
	}
	if c := strings.TrimSpace(p.EventID); c != "" {
		in.EventID = &c
	}
	if c := strings.TrimSpace(p.CampaignID); c != "" {
		in.CampaignID = &c
	}
	if c := strings.TrimSpace(p.ChannelID); c != "" {
		in.ChannelID = &c
	}
	res, err := svc.ListItems(ctx, actor, in)
	if err != nil {
		return gtmFailure(err, "Not found.", false)
	}
	out := struct {
		Items         []gtmItemView `json:"items"`
		NextPageToken string        `json:"next_page_token,omitempty"`
	}{Items: []gtmItemView{}, NextPageToken: res.NextPageToken}
	for _, it := range res.Items {
		out.Items = append(out.Items, gtmItem(it, false))
	}
	return gtmJSON(out)
}

type SaveGtmItemParams struct {
	ID                string    `json:"id,omitempty" jsonschema:"description=The item to edit. Omit to create one."`
	ExpectedRevision  int32     `json:"expected_revision,omitempty" jsonschema:"description=The revision you read. Required to edit."`
	Status            string    `json:"status,omitempty" jsonschema:"enum=DRAFT,enum=REVIEW,description=DRAFT (the default) or REVIEW: ready for a person to review. Nothing else."`
	Format            string    `json:"format,omitempty" jsonschema:"enum=SHORT_POST,enum=LONG_POST,enum=EMAIL,enum=COLD_OUTREACH,enum=VIDEO,enum=MEDIA_PITCH,enum=AD,enum=OTHER,enum=DECK,description=What it is. Required to create. EMAIL and COLD_OUTREACH are emails: they need email_to and email_subject and are sent only with send_gtm_email. DECK is a slide deck: body_md is one slide per section\\, separated by a line that is exactly ---; a line Note: starts the slide's speaker notes; a line Source: is its footnote (where its numbers come from)."`
	Title             *string   `json:"title,omitempty" jsonschema:"description=Required to create."`
	BodyMD            *string   `json:"body_md,omitempty" jsonschema:"description=The content in markdown: the post\\, the email body\\, the script."`
	ChannelID         *string   `json:"channel_id,omitempty" jsonschema:"description=Where it goes out (list_gtm_channels id). On an edit an empty string takes it off its channel."`
	CampaignID        *string   `json:"campaign_id,omitempty" jsonschema:"description=The campaign it is part of. On an edit an empty string unlinks it."`
	ScheduledAt       string    `json:"scheduled_at,omitempty" jsonschema:"description=When it is planned to go out (RFC 3339 or YYYY-MM-DD): a date on the calendar\\, which never publishes it."`
	ClearScheduledAt  bool      `json:"clear_scheduled_at,omitempty" jsonschema:"description=Take it off the calendar date."`
	EmailTo           *[]string `json:"email_to,omitempty" jsonschema:"description=An email's recipients (bare addresses). On an edit it replaces the list."`
	EmailSubject      *string   `json:"email_subject,omitempty" jsonschema:"description=An email's subject."`
	ContactID         *string   `json:"contact_id,omitempty" jsonschema:"description=The contact it is for (list_gtm_prospects id). An EMAIL or COLD_OUTREACH item with no email_to goes to the contact's address\\, and saving it moves the contact to DRAFTED in the item's campaign. An email for a suppressed contact is refused. On an edit an empty string unlinks it."`
	FollowUpOfItemID  *string   `json:"follow_up_of_item_id,omitempty" jsonschema:"description=Makes this email a follow-up of that email (its id). Needs follow_up_after_days. A new follow-up takes the first email's channel\\, campaign\\, contact and recipients when you give none; its date is set for you (the first email's send date plus the days)\\, so give no scheduled_at. On an edit an empty string makes it no follow-up."`
	FollowUpAfterDays *int32    `json:"follow_up_after_days,omitempty" jsonschema:"minimum=1,maximum=60,description=A follow-up's days after its first email is sent (1 to 60)."`
	InThread          *bool     `json:"in_thread,omitempty" jsonschema:"description=Whether a follow-up replies in its first email's Gmail thread (the default: true). In thread its subject is the first email's as Re: <subject>\\, set for you: give no email_subject. false sends it as a new email."`
	PublishPRURL      *string   `json:"publish_pr_url,omitempty" jsonschema:"description=The pull request you opened for this post on the site repo (http or https). You may record it alone on an approved post. Not for emails. On an edit an empty string clears it."`
	EventID           *string   `json:"event_id,omitempty" jsonschema:"description=The event it is drafted for (list_gtm_events id): a CFP proposal\\, a see-you-there post\\, a follow-up to someone met there. Not content: it never sends an item back to review. On an edit an empty string unlinks it."`
	ReviewerUserID    *string   `json:"reviewer_user_id,omitempty" jsonschema:"description=The member who reviews it (a user id\\, as another item's reviewer_user_id gives it). Leave it out unless a person asked for someone: a new email's reviewer is the person you act for\\, and a follow-up's is whoever sent or reviews its first email. On an edit an empty string takes the reviewer off."`
	IdempotencyKey    string    `json:"idempotency_key,omitempty" jsonschema:"description=On a create only: a key naming this save (at most 200 characters\\, such as event-follow-up:<event id>:<contact id>). When the organization already holds an item saved with it\\, nothing is saved and that item comes back (existing: true)\\, so a retried workflow finds what it saved."`
}

const saveGtmItemDescription = "Draft a GTM item (a post, email, video script, media pitch or ad) or edit one: format, channel_id, title, body_md, scheduled_at, its campaign link, and for an email (EMAIL or COLD_OUTREACH) email_to and email_subject, or contact_id for a prospect (its address becomes email_to when you give none). An item you save is DRAFT or REVIEW, and you edit only DRAFT and REVIEW items; set REVIEW when it is ready for a person. scheduled_at puts it on the calendar and never publishes it. This never publishes or sends anything: a person approves an item, posts it and records where it went out; an approved email goes out only through send_gtm_email with their approval card. An email may follow up another (follow_up_of_item_id and follow_up_after_days): it falls due that many days after the first one is sent, replies in its Gmail thread unless in_thread is false, and is paused when the recipient replies. A blog publisher records the pull request it opened with publish_pr_url. Link to the organization's own pages with plain https URLs and no utm_ parameters: when the organization tags links, the save adds them (tagged_links and link_note in the result say what it did). Check claims first with check_gtm_claims. Edit with id and expected_revision; fields you omit are left alone."

func saveGtmItem(ctx context.Context, svc GTMService, actor gtm.Actor, p SaveGtmItemParams) ToolResponse {
	var status *gtm.ItemStatus
	if s := gtmLong(gtmItemStatus, p.Status); s != "" {
		if s != string(gtm.ItemDraft) && s != string(gtm.ItemReview) {
			return gtmInvalid(fmt.Sprintf("status %s is a person's to set; an agent saves items as DRAFT or REVIEW", gtmShort(gtmItemStatus, s)))
		}
		st := gtm.ItemStatus(s)
		status = &st
	}
	at, err := gtmTime("scheduled_at", p.ScheduledAt)
	if err != nil {
		return gtmInvalid(err.Error())
	}
	var emailTo *[]string
	if p.EmailTo != nil {
		to := gtmIDList(*p.EmailTo)
		emailTo = &to
	}
	id := strings.TrimSpace(p.ID)
	if id == "" {
		if p.Title == nil || p.Format == "" {
			return gtmInvalid("A new item needs format and title")
		}
		if p.ClearScheduledAt {
			return gtmInvalid("clear_scheduled_at applies to an edit")
		}
		in := gtm.CreateItemInput{
			Format: gtm.ItemFormat(gtmLong(gtmItemFormat, p.Format)), Title: *p.Title, BodyMD: ptr.From(p.BodyMD),
			ChannelID: strings.TrimSpace(ptr.From(p.ChannelID)), CampaignID: strings.TrimSpace(ptr.From(p.CampaignID)),
			ScheduledAt: at, EmailSubject: ptr.From(p.EmailSubject),
			ContactID:        strings.TrimSpace(ptr.From(p.ContactID)),
			FollowUpOfItemID: strings.TrimSpace(ptr.From(p.FollowUpOfItemID)), FollowUpAfterDays: ptr.From(p.FollowUpAfterDays),
			InThread: p.InThread, PublishPRURL: strings.TrimSpace(ptr.From(p.PublishPRURL)),
			EventID:          strings.TrimSpace(ptr.From(p.EventID)),
			IdempotencyKey:   strings.TrimSpace(p.IdempotencyKey),
			ReviewerUserID:   trimPtr(p.ReviewerUserID),
			ReviewerEnforced: true,
		}
		if status != nil {
			in.Status = *status
		}
		if emailTo != nil {
			in.EmailTo = *emailTo
		}
		it, err := svc.CreateItem(ctx, actor, in)
		if err != nil {
			return gtmFailure(err, "Not found.", true)
		}
		return gtmJSON(gtmItem(it, true))
	}
	if strings.TrimSpace(p.IdempotencyKey) != "" {
		return gtmInvalid("idempotency_key names a create; an edit has id and expected_revision")
	}
	in := gtm.UpdateItemInput{
		ID: id, ExpectedRevision: p.ExpectedRevision, Title: p.Title, BodyMD: p.BodyMD, ChannelID: trimPtr(p.ChannelID),
		CampaignID: trimPtr(p.CampaignID), ScheduledAt: at, ClearScheduledAt: p.ClearScheduledAt,
		EmailTo: emailTo, EmailSubject: p.EmailSubject, Status: status, ContactID: trimPtr(p.ContactID),
		FollowUpOfItemID: trimPtr(p.FollowUpOfItemID), FollowUpAfterDays: p.FollowUpAfterDays, InThread: p.InThread,
		PublishPRURL: trimPtr(p.PublishPRURL), EventID: trimPtr(p.EventID), ReviewerUserID: trimPtr(p.ReviewerUserID),
	}
	if p.Format != "" {
		f := gtm.ItemFormat(gtmLong(gtmItemFormat, p.Format))
		in.Format = &f
	}
	it, err := svc.UpdateItem(ctx, actor, in)
	if err != nil {
		return gtmFailure(err, gtmNotFound("item", id, ToolListGtmCalendar), true)
	}
	return gtmJSON(gtmItem(it, true))
}

// gtmDueBefore is due_before: "now", a date or a time; nil for none.
func gtmDueBefore(s string) (*time.Time, error) {
	if strings.EqualFold(strings.TrimSpace(s), "now") {
		now := time.Now().UTC()
		return &now, nil
	}
	return gtmTime("due_before", s)
}

func trimPtr(s *string) *string {
	if s == nil {
		return nil
	}
	t := strings.TrimSpace(*s)
	return &t
}

// =============================================================================
// Channels
// =============================================================================

type ListGtmChannelsParams struct {
	ID     string `json:"id,omitempty" jsonschema:"description=One channel's id. Omit to list."`
	Status string `json:"status,omitempty" jsonschema:"enum=ACTIVE,enum=PAUSED,enum=ARCHIVED,description=Only channels in this status."`
	Mode   string `json:"mode,omitempty" jsonschema:"enum=INTEGRATED,enum=MANUAL,description=Only INTEGRATED channels (sent through a Reliant integration\\, e.g. gmail) or MANUAL ones (a person posts by hand)."`
}

const listGtmChannelsDescription = "List the org's GTM channels, the places items go out (blog, email, hacker-news, reddit, linkedin, x, youtube and any the org added), by key, or read one with id (a list shows at most 50, with the start of each one's instructions; status and mode filter it). Each shows its id, key, name, mode (INTEGRATED through a Reliant integration such as gmail, or MANUAL: a person posts by hand following manual_instructions_md), connection_state for an integrated one (whether the user's integration is connected now), status and revision."

func listGtmChannels(ctx context.Context, svc GTMService, actor gtm.Actor, p ListGtmChannelsParams) ToolResponse {
	if id := strings.TrimSpace(p.ID); id != "" {
		c, err := svc.GetChannel(ctx, actor, gtm.GetChannelInput{ID: id})
		if err != nil {
			return gtmFailure(err, gtmNotFound("channel", id, ToolListGtmChannels), false)
		}
		return gtmJSON(gtmChannel(c, true))
	}
	res, err := svc.ListChannels(ctx, actor, gtm.ListChannelsInput{
		Status: gtm.ChannelStatus(gtmLong(gtmChannelStatus, p.Status)), Mode: gtm.ChannelMode(gtmLong(gtmChannelMode, p.Mode)),
	})
	if err != nil {
		return gtmFailure(err, "Not found.", false)
	}
	out := struct {
		Channels  []gtmChannelView `json:"channels"`
		Truncated bool             `json:"truncated,omitempty"`
	}{Channels: []gtmChannelView{}}
	for i, c := range res.Channels {
		if i == gtmMaxChannels {
			out.Truncated = true
			break
		}
		out.Channels = append(out.Channels, gtmChannel(c, false))
	}
	return gtmJSON(out)
}

type SaveGtmChannelParams struct {
	ID                   string    `json:"id,omitempty" jsonschema:"description=The channel to edit. Omit to add one."`
	ExpectedRevision     int32     `json:"expected_revision,omitempty" jsonschema:"description=The revision you read. Required to edit."`
	Key                  *string   `json:"key,omitempty" jsonschema:"description=A slug unique in the org: lowercase letters\\, digits and hyphens\\, at most 32. Required to add."`
	Name                 *string   `json:"name,omitempty" jsonschema:"description=Required to add."`
	ManualInstructionsMD *string   `json:"manual_instructions_md,omitempty" jsonschema:"description=How a person posts on it by hand\\, in markdown."`
	ChannelTypes         *[]string `json:"channel_types,omitempty" jsonschema:"description=The generic kinds of place it is (e.g. forum or social)\\, which idea-bank entries match on. On an edit it replaces the list."`
	Status               string    `json:"status,omitempty" jsonschema:"enum=ACTIVE,enum=PAUSED,enum=ARCHIVED,description=ACTIVE (the default for a new channel)\\, PAUSED or ARCHIVED."`
}

const saveGtmChannelDescription = "Add a MANUAL GTM channel (a place a person posts by hand, such as a forum or a newsletter), or edit a MANUAL one: key, name, manual_instructions_md, channel_types and status. Every channel you add is MANUAL. You cannot make a channel INTEGRATED, set its integration or connection, or edit an integrated channel: connecting an integration is a person's, through Reliant's connect flow. Edit with id and expected_revision; fields you omit are left alone."

func saveGtmChannel(ctx context.Context, svc GTMService, actor gtm.Actor, p SaveGtmChannelParams) ToolResponse {
	var status *gtm.ChannelStatus
	if s := gtmLong(gtmChannelStatus, p.Status); s != "" {
		st := gtm.ChannelStatus(s)
		status = &st
	}
	id := strings.TrimSpace(p.ID)
	if id == "" {
		if p.Key == nil || p.Name == nil {
			return gtmInvalid("A new channel needs key and name")
		}
		in := gtm.CreateChannelInput{Key: strings.TrimSpace(*p.Key), Name: *p.Name, Mode: gtm.ChannelManual, ManualInstructionsMD: ptr.From(p.ManualInstructionsMD)}
		if p.ChannelTypes != nil {
			in.ChannelTypes = *p.ChannelTypes
		}
		if status != nil {
			in.Status = *status
		}
		c, err := svc.CreateChannel(ctx, actor, in)
		if err != nil {
			return gtmFailure(err, "Not found.", true)
		}
		return gtmJSON(gtmChannel(c, true))
	}
	c, err := svc.UpdateChannel(ctx, actor, gtm.UpdateChannelInput{
		ID: id, ExpectedRevision: p.ExpectedRevision, Key: trimPtr(p.Key), Name: p.Name,
		ManualInstructionsMD: p.ManualInstructionsMD, ChannelTypes: p.ChannelTypes, Status: status,
	})
	if err != nil {
		return gtmFailure(err, gtmNotFound("channel", id, ToolListGtmChannels), true)
	}
	return gtmJSON(gtmChannel(c, true))
}

// =============================================================================
// Positioning and claims
// =============================================================================

type GetGtmPositioningParams struct {
	History     int  `json:"history,omitempty" jsonschema:"description=How many of the latest revisions to return in recent_revisions\\, newest first: 0 for 5\\, at most 20."`
	HistoryText bool `json:"history_text,omitempty" jsonschema:"description=Include each recent revision's full fields (positioning_md\\, audiences\\, business type and models)\\, to see what a person or agent changed. Off by default: the fields each revision changed are always listed."`
}

const getGtmPositioningDescription = "Read the org's positioning (what the product is, for whom, and why, in markdown), its audiences, and its business type and business models (what list_gtm_strategy_library's fits_my_business matches entries against): the brief every GTM draft starts from. Its revision is what save_gtm_positioning needs as expected_revision. fields says, for each field, whether it is empty and who last changed it (written_by PERSON or AGENT, their user id, the revision and when); recent_revisions lists the latest revisions, newest first, with who wrote each and the fields it changed (history for more, history_text for their contents). Draft only empty fields and refine only fields an agent wrote; for a field a person wrote, propose the change to the user as a before and after in this chat and save it only once they say yes."

// gtmFieldAuthorOut is one field's authorship, for the model.
type gtmFieldAuthorOut struct {
	Field     string `json:"field"`
	Empty     bool   `json:"empty,omitempty"`
	WrittenBy string `json:"written_by,omitempty"`
	UserID    string `json:"user_id,omitempty"`
	Revision  int32  `json:"revision,omitempty"`
	At        string `json:"at,omitempty"`
}

// gtmRevisionOut is one recent revision, for the model.
type gtmRevisionOut struct {
	Revision             int32     `json:"revision"`
	WrittenBy            string    `json:"written_by"`
	UserID               string    `json:"user_id"`
	At                   string    `json:"at"`
	RestoredFromRevision int32     `json:"restored_from_revision,omitempty"`
	ChangedFields        *[]string `json:"changed_fields,omitempty"`
	PositioningMD        *string   `json:"positioning_md,omitempty"`
	Audiences            []string  `json:"audiences,omitempty"`
	BusinessType         string    `json:"business_type,omitempty"`
	BusinessModels       []string  `json:"business_models,omitempty"`
}

func getGtmPositioning(ctx context.Context, svc GTMService, actor gtm.Actor, p GetGtmPositioningParams) ToolResponse {
	if p.History < 0 || p.History > gtm.MaxRecentPositioningRevisions {
		return gtmInvalid(fmt.Sprintf("history is 0 to %d", gtm.MaxRecentPositioningRevisions))
	}
	a, err := svc.GetPositioningAuthorship(ctx, actor, gtm.GetPositioningAuthorshipInput{Recent: p.History})
	if err != nil {
		return gtmFailure(err, "Not found.", false)
	}
	sources, err := svc.GetFirstPartySources(ctx, actor)
	if err != nil {
		return gtmFailure(err, "Not found.", false)
	}
	pos := a.Positioning
	out := struct {
		PositioningMD   string              `json:"positioning_md"`
		Audiences       []string            `json:"audiences"`
		BusinessType    string              `json:"business_type,omitempty"`
		BusinessModels  []string            `json:"business_models,omitempty"`
		Revision        int32               `json:"revision"`
		UpdatedByKind   string              `json:"updated_by_kind,omitempty"`
		UpdatedAt       string              `json:"updated_at,omitempty"`
		Fields          []gtmFieldAuthorOut `json:"fields"`
		RecentRevisions []gtmRevisionOut    `json:"recent_revisions"`
		FirstParty      gtmFirstPartyOut    `json:"first_party_sources"`
		Note            string              `json:"note,omitempty"`
	}{FirstParty: gtmFirstParty(sources), PositioningMD: pos.PositioningMD, Audiences: pos.Audiences, Revision: pos.Revision, UpdatedAt: gtmTimeOut(&pos.UpdatedAt),
		BusinessType: gtmShort(gtmBusinessType, string(pos.BusinessType)), BusinessModels: gtmShorts(gtmBusinessModel, pos.BusinessModels),
		UpdatedByKind: gtmShort(gtmActorKind, string(pos.UpdatedByKind)), RecentRevisions: []gtmRevisionOut{}}
	if out.Audiences == nil {
		out.Audiences = []string{}
	}
	for _, f := range a.Fields {
		fo := gtmFieldAuthorOut{Field: string(f.Field), Empty: f.Empty}
		if pos.Revision > 0 && !f.Empty {
			fo.WrittenBy, fo.UserID, fo.Revision = gtmShort(gtmActorKind, string(f.Kind)), f.UserID, f.Revision
			if f.Revision > 0 {
				fo.At = gtmTimeOut(&f.At)
			}
		}
		out.Fields = append(out.Fields, fo)
	}
	for _, r := range a.Recent {
		ro := gtmRevisionOut{Revision: r.Revision, WrittenBy: gtmShort(gtmActorKind, string(r.ActorKind)), UserID: r.ActorUserID,
			At: gtmTimeOut(&r.CreatedAt), RestoredFromRevision: r.RestoredFromRevision}
		if r.Changed != nil {
			changed := make([]string, 0, len(r.Changed))
			for _, f := range r.Changed {
				changed = append(changed, string(f))
			}
			ro.ChangedFields = &changed
		}
		if p.HistoryText {
			ro.PositioningMD, ro.Audiences = &r.PositioningMD, r.Audiences
			ro.BusinessType, ro.BusinessModels = gtmShort(gtmBusinessType, string(r.BusinessType)), gtmShorts(gtmBusinessModel, r.BusinessModels)
		}
		out.RecentRevisions = append(out.RecentRevisions, ro)
	}
	switch {
	case pos.Revision == 0:
		out.Note = "The org has no positioning yet: draft one with save_gtm_positioning (expected_revision 0) from the product's code, docs and site, or ask the user to write it in the GTM settings."
	case slices.ContainsFunc(out.Fields, func(f gtmFieldAuthorOut) bool { return f.WrittenBy == "PERSON" }):
		out.Note = "Fields written_by PERSON are the person's: change one only after proposing a before and after in this chat and hearing yes, then save with confirmed_by_person true. Empty fields and fields written_by AGENT you may draft."
	}
	return gtmJSON(out)
}

const (
	gtmActorKind          = "GTM_ACTOR_KIND_"
	gtmVerificationMethod = "GTM_VERIFICATION_METHOD_"
)

// gtmFirstPartyOut is the org's first-party sources, for the model: where a
// SOURCED fact's evidence must be.
type gtmFirstPartyOut struct {
	Domains      []string `json:"domains"`
	Repos        []string `json:"repos"`
	ProductNames []string `json:"product_names"`
	// Revision is what save_gtm_first_party_sources needs as
	// expected_revision; WrittenBy who set the latest (PERSON or AGENT).
	Revision  int32  `json:"revision"`
	WrittenBy string `json:"written_by,omitempty"`
	Note      string `json:"note,omitempty"`
}

func gtmFirstParty(f gtm.FirstPartySources) gtmFirstPartyOut {
	out := gtmFirstPartyOut{
		Domains: append([]string{}, f.Domains...), Repos: append([]string{}, f.Repos...), ProductNames: append([]string{}, f.ProductNames...),
		Revision: f.Revision, WrittenBy: strings.TrimPrefix(string(f.UpdatedByKind), gtmActorKind),
	}
	if f.Empty() {
		out.Note = "None set: no fact can be SOURCED until the org's first-party domains and repos are set. Set them with save_gtm_first_party_sources (the org's own domains and repos, from its repo and site), or save facts as UNVERIFIED with their source."
	} else {
		out.Note = "A SOURCED fact's page must be on one of these domains (or a subdomain), and its code permalink under one of these repos."
		if f.UpdatedByKind != gtm.WrittenByAgent {
			out.Note += " A person set them: change a non-empty list only after the user says yes in this chat (save_gtm_first_party_sources with confirmed_by_person true)."
		}
	}
	if len(f.ProductNames) == 0 {
		out.Note += " No product names are set, so check_gtm_claims treats a number in any sentence that names the product as someone else's: write those facts and copy without the name (\"Deploys finish in 2 minutes\"), or set the product names with save_gtm_first_party_sources."
	}
	return out
}

type SaveGtmPositioningParams struct {
	ExpectedRevision  int32     `json:"expected_revision" jsonschema:"required,description=The revision get_gtm_positioning returned (0 when the org has none yet). A positioning changed since is refused\\, never overwritten."`
	PositioningMD     *string   `json:"positioning_md,omitempty" jsonschema:"description=What the product is\\, for whom\\, and why\\, in markdown. Omit to keep it."`
	Audiences         *[]string `json:"audiences,omitempty" jsonschema:"description=Who the org sells to\\, one audience per entry (at most 50). Replaces the list; omit to keep it."`
	BusinessType      *string   `json:"business_type,omitempty" jsonschema:"description=One of B2B_SAAS B2C_APP DEVELOPER_TOOLS ECOMMERCE MARKETPLACE AGENCY_SERVICES CREATOR_MEDIA LOCAL_BUSINESS OPEN_SOURCE HARDWARE; an empty string clears it. Omit to keep it."`
	BusinessModels    *[]string `json:"business_models,omitempty" jsonschema:"description=Each of SUBSCRIPTION USAGE_BASED ONE_TIME FREEMIUM FREE_OSS MARKETPLACE SERVICES AD_SUPPORTED at most once. Replaces the list; omit to keep it."`
	ConfirmedByPerson bool      `json:"confirmed_by_person,omitempty" jsonschema:"description=Set true only when the user said yes in this chat to exactly this change of a field a person wrote\\, after you showed them the before and after. Never set it on your own judgement\\, and never in an unattended run."`
}

const saveGtmPositioningDescription = "Write the org's positioning: positioning_md (what the product is, for whom, and why, in markdown), audiences, business_type and business_models. Read it first with get_gtm_positioning and pass its revision as expected_revision: if anyone (a person, most likely) changed it since, the save is refused as a conflict and nothing is overwritten; read it again, fold your change into theirs, and save with the new revision. Fields you omit keep their current values; a list you send replaces the list. You may fill empty fields and change fields an agent wrote; a save that changes a non-empty field a person wrote (get_gtm_positioning's fields, written_by PERSON) is refused unless confirmed_by_person is true. Set it only after you showed the user the before and after in this chat and they said yes to it. In an unattended run (a schedule, a trigger, another run) or from a sub-agent it is refused: nobody there heard the person say yes. Every save is a new revision in the positioning's history, marked as drafted by an agent: a person sees the diff on GTM › Positioning & facts and can restore any earlier revision. Ground it in the product itself: read the repo (cite files at a pinned commit), the docs and the product's own site, and the org's facts (list_gtm_facts); state no capability, price or number the facts do not hold, and save new ones with save_gtm_fact."

// save_gtm_positioning's refusals of confirmed_by_person where no person
// can have said yes to the agent making the call.
const (
	gtmUnattendedConfirm = "confirmed_by_person needs the person to say yes in this chat, and nobody is attending this run. Save only empty fields and fields an agent wrote, or ask the user in an interactive chat"
	gtmSubAgentConfirm   = "confirmed_by_person is for the chat's own agent, the one the person talks to; a sub-agent cannot have heard their yes. Save only empty fields and fields an agent wrote, and report the proposed change to your parent agent"
)

// gtmConfirmGuard refuses confirmed_by_person unless the person can have
// said yes to this agent: the run is attended, and the call is the chat's
// top-level agent's. That is its root thread (origin main) or a fork of it
// the person continues (origin fork): the threads a person types into. A
// spawned sub-agent (origin spawn), a workflow node's thread (origin node),
// and a thread that cannot be read or is not this chat's are refused: it
// fails closed.
func gtmConfirmGuard(ctx *rctx.ToolContext, d gtmDeps, actor gtm.Actor, p SaveGtmPositioningParams) *ToolResponse {
	return gtmConfirmedGuard(ctx, d, actor, p.ConfirmedByPerson)
}

// gtmConfirmedGuard is gtmConfirmGuard for any tool's confirmed_by_person.
func gtmConfirmedGuard(ctx *rctx.ToolContext, d gtmDeps, actor gtm.Actor, confirmed bool) *ToolResponse {
	if !confirmed {
		return nil
	}
	refuse := func(msg string) *ToolResponse { r := gtmInvalid(msg); return &r }
	if automationpolicy.From(ctx.Context).Unattended || actor.ChatID == "" {
		return refuse(gtmUnattendedConfirm)
	}
	if !gtmTopLevelThread(ctx, d.repo) {
		return refuse(gtmSubAgentConfirm)
	}
	return nil
}

// gtmTopLevelThread reports whether the call is on a thread a person types
// into: this chat's root (origin main, or a legacy thread with no parent)
// or a fork of it.
func gtmTopLevelThread(ctx *rctx.ToolContext, repo runCallerStore) bool {
	threads, ok := repo.(threadReader)
	if !ok || ctx.Thread == "" {
		return false
	}
	th, err := threads.GetThread(ctx.Context, ctx.Thread)
	if err != nil || th == nil || th.ChatID != ctx.ChatID {
		return false
	}
	switch th.Origin {
	case db.ThreadOriginMain, db.ThreadOriginFork:
		return true
	case "":
		return th.ParentThreadID == nil
	}
	return false
}

func saveGtmPositioning(ctx context.Context, svc GTMService, actor gtm.Actor, p SaveGtmPositioningParams) ToolResponse {
	if p.ExpectedRevision < 0 {
		return gtmInvalid("expected_revision is 0 or more")
	}
	cur, err := svc.GetPositioning(ctx, actor)
	if err != nil {
		return gtmFailure(err, "Not found.", true)
	}
	if cur.Revision != p.ExpectedRevision {
		return gtmInvalid(fmt.Sprintf("The positioning changed since you read it: it is at revision %d, not %d. Read it again with get_gtm_positioning, fold your change into what is there now, and save with expected_revision %d", cur.Revision, p.ExpectedRevision, cur.Revision))
	}
	// UpdatePositioning replaces the record whole: what the agent did not
	// send is carried over from the revision it read.
	in := gtm.UpdatePositioningInput{
		ExpectedRevision: p.ExpectedRevision,
		PositioningMD:    cur.PositioningMD,
		Audiences:        cur.Audiences,
		BusinessType:     cur.BusinessType,
		BusinessModels:   cur.BusinessModels,
		// The domain refuses changing a person's field without it.
		ConfirmedByPerson: p.ConfirmedByPerson,
	}
	if p.PositioningMD != nil {
		in.PositioningMD = *p.PositioningMD
	}
	if p.Audiences != nil {
		in.Audiences = gtmIDList(*p.Audiences)
	}
	if p.BusinessType != nil {
		in.BusinessType = gtm.BusinessType(gtmLong(gtmBusinessType, *p.BusinessType))
	}
	if p.BusinessModels != nil {
		in.BusinessModels = gtmLongs[gtm.BusinessModel](gtmBusinessModel, *p.BusinessModels)
	}
	pos, err := svc.UpdatePositioning(ctx, actor, in)
	if err != nil {
		return gtmFailure(err, "Not found.", true)
	}
	return gtmJSON(struct {
		PositioningMD  string   `json:"positioning_md"`
		Audiences      []string `json:"audiences"`
		BusinessType   string   `json:"business_type,omitempty"`
		BusinessModels []string `json:"business_models,omitempty"`
		Revision       int32    `json:"revision"`
		Note           string   `json:"note"`
	}{pos.PositioningMD, append([]string{}, pos.Audiences...), gtmShort(gtmBusinessType, string(pos.BusinessType)), gtmShorts(gtmBusinessModel, pos.BusinessModels), pos.Revision,
		"Saved as a new revision drafted by an agent; a person can review the diff and restore an earlier one on GTM › Positioning & facts."})
}

type SaveGtmFirstPartySourcesParams struct {
	ExpectedRevision  int32     `json:"expected_revision" jsonschema:"required,description=The first_party_sources revision get_gtm_positioning or list_gtm_facts returned (0 when none are set). Sources changed since are refused\\, never overwritten."`
	Domains           *[]string `json:"domains,omitempty" jsonschema:"description=The org's own domains\\, each a bare host (example.com) covering its subdomains; not a code host\\, an IP address or a public suffix such as github.io. At most 50. Replaces the list; omit to keep it."`
	Repos             *[]string `json:"repos,omitempty" jsonschema:"description=The org's own repos\\, each github.com/<owner>/ or github.com/<owner>/<repo>/ (or on gitlab.com or bitbucket.org). At most 50. Replaces the list; omit to keep it."`
	ProductNames      *[]string `json:"product_names,omitempty" jsonschema:"description=The org's own product names (Acme\\, Acme Cloud). At most 20. Replaces the list; omit to keep it."`
	ConfirmedByPerson bool      `json:"confirmed_by_person,omitempty" jsonschema:"description=Set true only when the user said yes in this chat to exactly this change of a list a person set\\, after you showed them the before and after. Never set it on your own judgement\\, and never in an unattended run."`
}

const saveGtmFirstPartySourcesDescription = "Set the org's first-party sources: its own domains, repos and product names. A SOURCED fact's evidence must be on them (a docs, pricing or product page on one of the domains or a subdomain, a commit-pinned permalink under one of the repos), and check_gtm_claims treats a number said of any name but the product names as someone else's. Read them first (first_party_sources and its revision, in get_gtm_positioning or list_gtm_facts) and pass the revision as expected_revision: sources changed since are refused as a conflict, never overwritten. A list you omit keeps its current entries; a list you send replaces it. List only what the org itself owns and runs, found in its own repo and site (the product's website and docs domain, its GitHub organization or repos): never a third party's, a customer's, a code host, a hosting suffix such as vercel.app, or a domain the org only links to. You may set lists that are empty or that an agent set; a save that changes a non-empty list a person set (written_by PERSON) is refused unless confirmed_by_person is true. Set it only after you showed the user the before and after in this chat and they said yes. Every save records that an agent set them, in this chat: a person sees that on GTM › Positioning & facts and can change or clear them. Tell the user what you set."

func saveGtmFirstPartySources(ctx context.Context, svc GTMService, actor gtm.Actor, p SaveGtmFirstPartySourcesParams) ToolResponse {
	if p.ExpectedRevision < 0 {
		return gtmInvalid("expected_revision is 0 or more")
	}
	cur, err := svc.GetFirstPartySources(ctx, actor)
	if err != nil {
		return gtmFailure(err, "Not found.", true)
	}
	if cur.Revision != p.ExpectedRevision {
		return gtmInvalid(fmt.Sprintf("The first-party sources changed since you read them: they are at revision %d, not %d. Read them again with get_gtm_positioning, fold your change into what is there now, and save with expected_revision %d", cur.Revision, p.ExpectedRevision, cur.Revision))
	}
	// UpdateFirstPartySources replaces every list: what the agent did not
	// send is carried over from the revision it read.
	in := gtm.UpdateFirstPartySourcesInput{
		ExpectedRevision: p.ExpectedRevision,
		Domains:          cur.Domains,
		Repos:            cur.Repos,
		ProductNames:     cur.ProductNames,
		// The domain refuses changing a person's list without it.
		ConfirmedByPerson: p.ConfirmedByPerson,
	}
	if p.Domains != nil {
		in.Domains = *p.Domains
	}
	if p.Repos != nil {
		in.Repos = *p.Repos
	}
	if p.ProductNames != nil {
		in.ProductNames = *p.ProductNames
	}
	got, err := svc.UpdateFirstPartySources(ctx, actor, in)
	if err != nil {
		return gtmFailure(err, "Not found.", true)
	}
	// The lists before stay in this chat, so a person can put them back.
	return gtmJSON(struct {
		FirstParty gtmFirstPartyOut `json:"first_party_sources"`
		Previous   gtmFirstPartyOut `json:"previous"`
		Revision   int32            `json:"revision"`
		Note       string           `json:"note"`
	}{gtmFirstParty(got), gtmFirstPartyOut{Domains: cur.Domains, Repos: cur.Repos, ProductNames: cur.ProductNames, Revision: cur.Revision, WrittenBy: strings.TrimPrefix(string(cur.UpdatedByKind), gtmActorKind)}, got.Revision,
		"Saved as a new revision set by an agent in this chat; a person sees that on GTM › Positioning & facts and can change or clear them."})
}

// =============================================================================
// Facts (the claims registry)
// =============================================================================

const (
	gtmClaimStatus     = "GTM_CLAIM_STATUS_"
	gtmClaimCategory   = "GTM_CLAIM_CATEGORY_"
	gtmClaimSourceKind = "GTM_CLAIM_SOURCE_KIND_"
)

type ListGtmFactsParams struct {
	Status    string `json:"status,omitempty" jsonschema:"enum=UNVERIFIED,enum=SOURCED,enum=VERIFIED,enum=RETIRED,description=Only facts in this status."`
	Category  string `json:"category,omitempty" jsonschema:"enum=PRICING,enum=CAPABILITY,enum=LIMIT,enum=LICENSE,enum=TIMING,enum=COMPARISON,description=Only facts of this category."`
	Search    string `json:"search,omitempty" jsonschema:"description=Only facts whose text contains this (case-insensitive). Search before saving a fact\\, so you never add one the org holds."`
	PageSize  int    `json:"page_size,omitempty" jsonschema:"description=Facts per page: default 20; at most 50."`
	PageToken string `json:"page_token,omitempty" jsonschema:"description=next_page_token from the previous page."`
}

const listGtmFactsDescription = "List the org's GTM facts (the claims registry copy is checked against), newest first: each fact's id, text, category, status (UNVERIFIED: proposed; SOURCED: backed by first-party evidence and an excerpt; VERIFIED: a person vouched for it; RETIRED: no longer true), its source (source_url, source_kind, excerpt), who added it (created_by_kind PERSON or AGENT) and its revision, which save_gtm_fact needs to edit it. Search it before saving a fact, so you never propose one the org already holds."

type gtmFactView struct {
	ID               string `json:"id"`
	Text             string `json:"text"`
	Category         string `json:"category"`
	Status           string `json:"status"`
	SourceURL        string `json:"source_url,omitempty"`
	SourceKind       string `json:"source_kind,omitempty"`
	Excerpt          string `json:"excerpt,omitempty"`
	ExcerptTruncated bool   `json:"excerpt_truncated,omitempty"`
	Notes            string `json:"notes,omitempty"`
	NotesTruncated   bool   `json:"notes_truncated,omitempty"`
	CreatedByKind    string `json:"created_by_kind,omitempty"`
	VerifiedBy       string `json:"verified_by,omitempty"`
	// VerifiedByKind and VerificationMethod say who verified it (PERSON or
	// AGENT) and how (PERSON, QUOTE_FOUND or CODE_PERMALINK).
	VerifiedByKind     string `json:"verified_by_kind,omitempty"`
	VerificationMethod string `json:"verification_method,omitempty"`
	Revision           int32  `json:"revision"`
	// SourceNote says a SOURCED fact no longer backs anything.
	SourceNote string `json:"source_note,omitempty"`
}

func gtmFact(c gtm.Claim, full bool) gtmFactView {
	v := gtmFactView{
		ID: c.ID, Text: c.Text, Category: gtmShort(gtmClaimCategory, string(c.Category)), Status: gtmShort(gtmClaimStatus, string(c.Status)),
		SourceURL: c.SourceURL, Excerpt: c.Excerpt, Notes: c.Notes, CreatedByKind: gtmShort(gtmActorKind, string(c.CreatedByKind)),
		VerifiedBy: c.VerifiedBy, Revision: c.Revision,
		VerifiedByKind: gtmShort(gtmActorKind, string(c.VerifiedByKind)), VerificationMethod: gtmShort(gtmVerificationMethod, string(c.VerificationMethod)),
	}
	if c.Status == gtm.ClaimVerified && c.VerifiedByKind == "" {
		// Verified before who and how were recorded: a person's.
		v.VerifiedByKind, v.VerificationMethod = "PERSON", "PERSON"
	}
	if c.SourceKind != gtm.ClaimSourceNone {
		v.SourceKind = gtmShort(gtmClaimSourceKind, string(c.SourceKind))
	}
	if c.SourceRevoked {
		v.SourceNote = claimcheck.ReasonSourceRevoked + ": check_gtm_claims treats it as unverified until it is re-sourced on a first-party source or a person verifies it"
	}
	if !full {
		v.Excerpt, v.ExcerptTruncated = gtmPreview(c.Excerpt)
		v.Notes, v.NotesTruncated = gtmPreview(c.Notes)
	}
	return v
}

func listGtmFacts(ctx context.Context, svc GTMService, actor gtm.Actor, p ListGtmFactsParams) ToolResponse {
	res, err := svc.ListClaims(ctx, actor, gtm.ListClaimsInput{
		Status: gtm.ClaimStatus(gtmLong(gtmClaimStatus, p.Status)), Category: gtm.ClaimCategory(gtmLong(gtmClaimCategory, p.Category)),
		Search: strings.TrimSpace(p.Search), PageSize: gtmPage(p.PageSize), PageToken: p.PageToken,
	})
	if err != nil {
		return gtmFailure(err, "Not found.", false)
	}
	sources, err := svc.GetFirstPartySources(ctx, actor)
	if err != nil {
		return gtmFailure(err, "Not found.", false)
	}
	out := struct {
		Facts         []gtmFactView    `json:"facts"`
		NextPageToken string           `json:"next_page_token,omitempty"`
		FirstParty    gtmFirstPartyOut `json:"first_party_sources"`
	}{Facts: []gtmFactView{}, NextPageToken: res.NextPageToken, FirstParty: gtmFirstParty(sources)}
	for _, c := range res.Claims {
		out.Facts = append(out.Facts, gtmFact(c, false))
	}
	return gtmJSON(out)
}

type SaveGtmFactParams struct {
	ID               string  `json:"id,omitempty" jsonschema:"description=The fact to edit (list_gtm_facts). Omit to propose a new one."`
	ExpectedRevision int32   `json:"expected_revision,omitempty" jsonschema:"description=The revision you read. Required to edit."`
	Text             *string `json:"text,omitempty" jsonschema:"description=The fact\\, one plain sentence (at most 500 characters)\\, e.g. Hosting costs $5 a month. Required to create; it never changes."`
	Category         string  `json:"category,omitempty" jsonschema:"enum=PRICING,enum=CAPABILITY,enum=LIMIT,enum=LICENSE,enum=TIMING,enum=COMPARISON,description=Required to create; it never changes."`
	Status           string  `json:"status,omitempty" jsonschema:"enum=UNVERIFIED,enum=SOURCED,enum=VERIFIED,description=UNVERIFIED (the default for a new fact)\\, SOURCED (needs source_url\\, source_kind and excerpt)\\, or VERIFIED (needs source_url\\, source_kind and an excerpt the server finds at source_url itself). RETIRED is a person's."`
	SourceURL        *string `json:"source_url,omitempty" jsonschema:"description=Where the fact comes from. For SOURCED: https\\, and a repo link must be a commit-pinned permalink with a line range (https://github.com/<owner>/<repo>/blob/<40-hex commit sha>/<path>#L10-L20)."`
	SourceKind       string  `json:"source_kind,omitempty" jsonschema:"enum=CODE,enum=DOCS,enum=PRICING_CATALOG,enum=PRODUCT_PAGE,enum=PRIMARY_THIRD_PARTY,description=What source_url is: CODE (a repo permalink)\\, DOCS\\, PRICING_CATALOG (the pricing page)\\, PRODUCT_PAGE\\, or PRIMARY_THIRD_PARTY (another company's own page\\, for VERIFIED only: a comparison needs it). Required for SOURCED and VERIFIED."`
	Excerpt          *string `json:"excerpt,omitempty" jsonschema:"description=The exact words quoted from source_url that state the fact (at most 2000 characters): plain words as the page shows them\\, no markdown or link syntax. Required for SOURCED and VERIFIED; for VERIFIED at least 12 characters\\, with every number the fact states."`
	Citation         *string `json:"citation,omitempty" jsonschema:"description=For a source with no URL: where it comes from (a document\\, a talk\\, a page and section). Stored as the fact's notes."`
}

const saveGtmFactDescription = `Propose a GTM fact for the org's facts registry (what copy may claim: prices, capabilities, integrations, limits, licenses, timings, comparisons), or edit one an agent added that is still UNVERIFIED or SOURCED, or that an agent verified. Research first: read the product's code (the repo, at a pinned commit), its docs and its own site with your fetch and web tools, and the org's positioning (get_gtm_positioning); search list_gtm_facts so you never propose a duplicate.
Facts have tiers:
- UNVERIFIED: a proposal. It still needs its source: source_url, or for a source with no URL a citation.
- SOURCED: backed by concrete first-party evidence: source_url, source_kind and excerpt, the exact words quoted from the source. The evidence is a commit-pinned repo permalink (https://github.com/<owner>/<repo>/blob/<40-hex commit sha>/<path>#L10-L20, source_kind CODE; a branch link such as /blob/main/ is refused), a docs page (DOCS), the pricing page (PRICING_CATALOG) or a product page (PRODUCT_PAGE), all https. The evidence must be on the org's first-party sources (first_party_sources in get_gtm_positioning and list_gtm_facts; set them with save_gtm_first_party_sources): a docs, pricing or product page on one of its domains (or a subdomain), or a permalink under one of its repos. Any other repo, gist, blame, wiki or branch link, a third-party site, an IP address or a URL with a user name is refused. With no first-party sources set, SOURCED is refused: set them first with save_gtm_first_party_sources, or save the fact as UNVERIFIED with its source. Prefer reading the repo and the docs and citing a permalink plus an excerpt.
- VERIFIED: you may set it only on evidence the server checks itself. Give source_url (public https), source_kind (a COMPARISON needs PRIMARY_THIRD_PARTY: the other company's own page) and excerpt: the exact words on that page that state the fact, at least 12 characters, holding every number the fact states. The server fetches the page and saves the fact VERIFIED only if it finds the excerpt there (spacing aside; case counts); a repo permalink pinned to a full commit SHA (…/blob/<40-hex sha>/path#L10-L20) is checked in that file at that commit. A page that renders its text with JavaScript, needs a sign-in or is not public cannot be checked: the refusal says why, and nothing is saved; save the fact as UNVERIFIED (or SOURCED) for a person instead. The fact records that an agent verified it and how, and is due for a recheck in 90 days (verify it again then). The server checks that the words are at the source, not that your fact follows from them: write the fact to say only what the excerpt says.
- RETIRED is a person's, and so is a fact a person verified: you cannot edit either.
You may edit only facts an agent added; a fact a person added is theirs (its notes and evidence too): propose the change to the user instead.
check_gtm_claims accepts a SOURCED fact for first-party product claims only: features, "supports X", "works with Y", licenses, and quantities tied to the product's own unit, limit or price ("up to 10 GB", "the Pro plan costs $20/month", "supports 50 concurrent builds"). Everything else needs a VERIFIED fact: comparisons (a competitor, a superlative, or "unlike", "compared to", "than" (but not "more than"), "vs", "instead of", "replaces", "faster"), customer counts and outcomes ("10,000 developers", "40% shorter builds", "5x more often"), any number, price or duration in a sentence that names another company or product (or the product itself when the org has set no product names: see first_party_sources), certifications (SOC 2, ISO 27001, HIPAA, GDPR, PCI DSS, FedRAMP), and any bare count, percent or multiplier not tied to the product's own unit, limit or price. Verify those on the source's own words (VERIFIED, above), or save them as UNVERIFIED with your source, for a person to verify. Never say or imply a fact is verified unless the server verified it, and tell the user which facts you saved and at which tier. A fact's text and category never change; a text the org already holds is refused.`

func saveGtmFact(ctx context.Context, svc GTMService, actor gtm.Actor, p SaveGtmFactParams) ToolResponse {
	var status *gtm.ClaimStatus
	if v := gtmLong(gtmClaimStatus, p.Status); v != "" {
		st := gtm.ClaimStatus(v)
		if st != gtm.ClaimUnverified && st != gtm.ClaimSourced && st != gtm.ClaimVerified {
			return gtmInvalid(fmt.Sprintf("status %s is a person's to set; an agent saves facts as UNVERIFIED, SOURCED or (on evidence the server checks) VERIFIED", gtmShort(gtmClaimStatus, v)))
		}
		status = &st
	}
	in := gtm.UpsertClaimInput{
		ID: strings.TrimSpace(p.ID), ExpectedRevision: p.ExpectedRevision, Status: status,
		SourceURL: trimPtr(p.SourceURL), Excerpt: p.Excerpt, Notes: p.Citation,
	}
	if p.SourceKind != "" {
		k := gtm.ClaimSourceKind(gtmLong(gtmClaimSourceKind, p.SourceKind))
		in.SourceKind = &k
	}
	if in.ID == "" {
		if p.Text == nil || p.Category == "" {
			return gtmInvalid("A new fact needs text and category")
		}
		if strings.TrimSpace(ptr.From(p.SourceURL)) == "" && strings.TrimSpace(ptr.From(p.Citation)) == "" {
			return gtmInvalid("A new fact needs its source: source_url, or a citation for a source with no URL")
		}
		c := gtm.ClaimCategory(gtmLong(gtmClaimCategory, p.Category))
		in.Text, in.Category = p.Text, &c
	} else if p.Text != nil || p.Category != "" {
		return gtmInvalid("A fact's text and category never change; propose a new fact instead")
	}
	res, err := svc.UpsertClaim(ctx, actor, in)
	if err != nil {
		return gtmFailure(err, gtmNotFound("fact", in.ID, ToolListGtmFacts), true)
	}
	note := "This fact is " + gtmShort(gtmClaimStatus, string(res.Claim.Status)) + ", not verified: verify it on the source's own words (status VERIFIED), or a person verifies it on GTM › Positioning & facts."
	if res.Claim.Status == gtm.ClaimVerified && res.Claim.VerifiedByKind == gtm.WrittenByAgent {
		note = "The server found the excerpt at the source, so this fact is VERIFIED, marked as an agent's verification (" + gtmShort(gtmVerificationMethod, string(res.Claim.VerificationMethod)) + "): a person sees that on GTM › Positioning & facts and can demote or retire it."
	}
	return gtmJSON(struct {
		Created bool `json:"created"`
		gtmFactView
		Note string `json:"note"`
	}{res.Created, gtmFact(res.Claim, true), note})
}

type CheckGtmClaimsParams struct {
	Text   string `json:"text,omitempty" jsonschema:"description=The markdown to check. Give text or item_id."`
	ItemID string `json:"item_id,omitempty" jsonschema:"description=Check this item's title and body instead."`
}

const checkGtmClaimsDescription = "Check a draft's factual claims (prices, capabilities, limits, licenses, timings, comparisons) against the org's claims registry before it goes to review. Each finding is MATCHED_VERIFIED (backed by a verified claim), MATCHED_SOURCED (a first-party product claim backed by a SOURCED fact), MATCHED_UNVERIFIED (matches a fact nobody verified yet, or a SOURCED fact whose claim class needs a person's verification: comparisons, superlatives, customer counts and outcomes, third-party numbers; reason says which) or UNMATCHED_RISKY (no fact backs it); every finding but MATCHED_VERIFIED and MATCHED_SOURCED blocks approval. Propose a missing fact with save_gtm_fact. Fix or soften each blocking claim, or flag it for the person reviewing. It stores nothing, and it cannot make a claim verified: verify a fact with save_gtm_fact (on evidence the server checks), or a person verifies it."

func checkGtmClaims(ctx context.Context, svc GTMService, actor gtm.Actor, p CheckGtmClaimsParams) ToolResponse {
	text, itemID := p.Text, strings.TrimSpace(p.ItemID)
	switch {
	case strings.TrimSpace(text) != "" && itemID != "":
		return NewTextErrorResponse("Give text or item_id, not both.")
	case itemID != "":
		it, err := svc.GetItem(ctx, actor, gtm.GetItemInput{ID: itemID})
		if err != nil {
			return gtmFailure(err, gtmNotFound("item", itemID, ToolListGtmCalendar), false)
		}
		text = it.Title + "\n\n" + it.BodyMD
	case strings.TrimSpace(text) == "":
		return NewTextErrorResponse("Give text or item_id.")
	}
	res, err := svc.CheckClaims(ctx, actor, gtm.CheckClaimsInput{Text: text})
	if err != nil {
		return gtmFailure(err, "Not found.", false)
	}
	type finding struct {
		Kind      string `json:"kind"`
		Mention   string `json:"mention"`
		Context   string `json:"context,omitempty"`
		ClaimID   string `json:"claim_id,omitempty"`
		ClaimText string `json:"claim_text,omitempty"`
		Reason    string `json:"reason,omitempty"`
		Class     string `json:"claim_class,omitempty"`
		// VerifiedBy, on MATCHED_VERIFIED, is who verified the fact: PERSON,
		// or AGENT (a quote the server found at its source).
		VerifiedBy string `json:"claim_verified_by,omitempty"`
		Blocking   bool   `json:"blocking"`
	}
	out := struct {
		Blocking  bool      `json:"blocking"`
		Findings  []finding `json:"findings"`
		Truncated bool      `json:"truncated,omitempty"`
	}{Blocking: res.Blocking, Findings: []finding{}}
	for i, f := range res.Findings {
		if i == gtmDetailCap {
			out.Truncated = true
			break
		}
		out.Findings = append(out.Findings, finding{
			Kind: gtmShort(gtmFindingKind, string(f.Kind)), Mention: f.Mention, Context: f.Context,
			ClaimID: f.ClaimID, ClaimText: f.ClaimText, Reason: f.Reason, Class: f.ClaimClass, Blocking: f.Blocking,
			VerifiedBy: gtmShort(gtmActorKind, string(f.ClaimVerifiedByKind)),
		})
	}
	return gtmJSON(out)
}

// =============================================================================
// Product analytics
// =============================================================================

type ReadProductAnalyticsParams struct {
	Template    string   `json:"template" jsonschema:"required,enum=event_counts,enum=event_trend,enum=property_breakdown,enum=funnel,enum=active_users,enum=retention,enum=campaign_attribution,description=Which aggregate to read; see the tool description."`
	Events      []string `json:"events,omitempty" jsonschema:"description=Event names (letters\\, digits and _ . : - only). event_counts: optional\\, at most 10. event_trend: 1 to 10. property_breakdown: exactly one. funnel: the 2 to 10 steps in order. active_users and retention: optional\\, at most 10: only these events count as activity. campaign_attribution: optional\\, the sign-up events that carry utm_* (default user_signed_up)."`
	CampaignID  string   `json:"campaign_id,omitempty" jsonschema:"description=campaign_attribution only: the GTM campaign whose tagged links to read (list_gtm_campaigns id)."`
	Property    string   `json:"property,omitempty" jsonschema:"description=property_breakdown only: the property to group the event by."`
	Period      string   `json:"period,omitempty" jsonschema:"enum=day,enum=week,enum=month,description=active_users (day\\, week or month) and retention (week or month) only: the period length. A month is 30 days. Periods are counted back from to."`
	From        string   `json:"from,omitempty" jsonschema:"description=Window start (RFC 3339 or YYYY-MM-DD). Default: 7 days before to (active_users and retention: 30 days\\, 12 weeks or 6 months)."`
	To          string   `json:"to,omitempty" jsonschema:"description=Window end\\, exclusive (RFC 3339 or YYYY-MM-DD). Default: now."`
	Days        int      `json:"days,omitempty" jsonschema:"description=Instead of from: the window is the days before to."`
	Limit       int      `json:"limit,omitempty" jsonschema:"description=Rows: default 50; at most 200 (active_users and retention return every period: leave it unset)."`
	Environment string   `json:"environment,omitempty" jsonschema:"description=Only this deploy environment\\, by name (e.g. prod)\\, matched exactly. Default: all environments."`
	ProjectID   string   `json:"project_id,omitempty" jsonschema:"description=Only this project's events (with environment: that project's environment of that name). Default: every project."`
}

// gtmAllEnvironments labels a result read across every environment.
const gtmAllEnvironments = "all environments"

const readProductAnalyticsDescription = `Read aggregate product analytics for the org's own product: server-built templates over its product events, never raw SQL and never another org. Templates:
- event_counts: the top events by count in the window (optionally only the events named).
- event_trend: daily counts of 1 to 10 events.
- property_breakdown: one event's count grouped by the values of one property.
- funnel: how many accounts reached each of 2 to 10 steps in order, with each step's rate of step 1.
- active_users: distinct signed-in users active in each period (day, week or month: DAU, WAU, MAU), one row per period with users.
- retention: for each week or month period, users (active in it), retained (active in it and in the period before), churned (active in the period before, not in it) and new (active in it, not in the period before: first seen, or back after a gap).
- campaign_attribution: what one GTM campaign's tagged links brought (campaign_id): per utm_campaign, utm_content (the item id; an email's step-1, step-2...; (other) for a link GTM did not tag) and utm_source, the visitor-days that arrived on them and the signed-in users whose sign-up carried them. Only links tagged by GTM link tagging count, and only visitors who allowed analytics: the numbers are a floor, not a census. A count under 3 is null and named in hidden; a group with both under 3 is hidden. At most 30 days.
active_users and retention: periods are whole days, weeks or 30-day months counted back from to; from is moved to the first period's start, each row has period_start and period_end. They exclude internal (staff and test) users and, unless events names them, billing and other events that carry a user id without the user acting. Up to 90 days, 52 weeks or 13 months.
Limits: event_counts, event_trend and property_breakdown read at most 30 days, a funnel at most 90 days; at most 200 rows (truncated says when rows were cut). Groups seen by fewer than 3 signed-in people are hidden and counted in hidden_groups; in active_users and retention a count of 1 or 2 people is null and named in the row's hidden, and 0 means no one.
Scope: environment (a deploy environment's name, e.g. "prod") and project_id narrow the read. Without them, results cover all environments and are labelled "all environments": that includes preview and local environments and events with no environment, so name environment "prod" for production numbers. An environment name is matched exactly, across all of the org's projects unless project_id is given; a name that matches nothing is refused with the list of available environment names. Results are aggregates only: there are no user ids or other identifiers. Cite what you read as evidence on a strategy (save_gtm_strategy evidence).
When it is unavailable (not configured) or the product sends no events, the org may have recorded its numbers by hand: read them with list_gtm_metrics, and label each as recorded, not measured.`

func readProductAnalytics(ctx context.Context, svc GTMService, actor gtm.Actor, p ReadProductAnalyticsParams) ToolResponse {
	from, err := gtmTime("from", p.From)
	if err != nil {
		return NewTextErrorResponse(err.Error())
	}
	to, err := gtmTime("to", p.To)
	if err != nil {
		return NewTextErrorResponse(err.Error())
	}
	q := gtm.AnalyticsQuery{
		Template: gtm.AnalyticsTemplate(strings.ToLower(strings.TrimSpace(p.Template))), Events: p.Events, Property: strings.TrimSpace(p.Property), Limit: p.Limit,
		Period:      gtm.AnalyticsPeriod(strings.ToLower(strings.TrimSpace(p.Period))),
		Environment: strings.TrimSpace(p.Environment), ProjectID: strings.TrimSpace(p.ProjectID),
		CampaignID: strings.TrimSpace(p.CampaignID),
	}
	if to != nil {
		q.To = *to
	}
	switch {
	case p.Days < 0:
		return NewTextErrorResponse("days must be positive.")
	case p.Days > 0 && from != nil:
		return NewTextErrorResponse("Give from or days, not both.")
	case p.Days > 0:
		end := q.To
		if end.IsZero() {
			end = time.Now().UTC()
			q.To = end
		}
		q.From = end.AddDate(0, 0, -p.Days)
	case from != nil:
		q.From = *from
	}
	res, err := svc.ReadProductAnalytics(ctx, actor, q)
	if errors.Is(err, gtm.ErrAnalyticsUnavailable) {
		return NewTextErrorResponse(gtmErrorText(err, "Not found.") + ". Numbers the org recorded by hand may be in list_gtm_metrics: label any you use as recorded, not measured.")
	}
	if err != nil {
		return gtmFailure(err, "Not found.", false)
	}
	type row struct {
		Event string  `json:"event,omitempty"`
		Day   string  `json:"day,omitempty"`
		Value *string `json:"value,omitempty"`
		Step  int     `json:"step,omitempty"`
		Count int64   `json:"count"`
		Rate  float64 `json:"rate,omitempty"`
	}
	out := struct {
		Template     string `json:"template"`
		Period       string `json:"period,omitempty"`
		From         string `json:"from"`
		To           string `json:"to"`
		Rows         []any  `json:"rows"`
		Environment  string `json:"environment"`
		ProjectID    string `json:"project_id,omitempty"`
		Truncated    bool   `json:"truncated,omitempty"`
		HiddenGroups int    `json:"hidden_groups"`
	}{Template: string(res.Template), From: gtmTimeOut(&res.From), To: gtmTimeOut(&res.To), Rows: []any{}, Environment: res.Environment, ProjectID: res.ProjectID, Truncated: res.Truncated, HiddenGroups: res.HiddenGroups}
	if out.Environment == "" {
		out.Environment = gtmAllEnvironments
	}
	if res.Template == gtm.AnalyticsCampaignAttribution {
		for _, r := range res.Rows {
			out.Rows = append(out.Rows, analyticsAttributionRow(r))
		}
		return gtmJSON(out)
	}
	if res.Template.PeriodTemplate() {
		out.Period = string(q.Period)
		for _, r := range res.Rows {
			out.Rows = append(out.Rows, analyticsPeriodRow(res.Template, r))
		}
		return gtmJSON(out)
	}
	for _, r := range res.Rows {
		v := row{Event: r.Event, Step: r.Step, Count: r.Count, Rate: r.Rate}
		if !r.Day.IsZero() {
			v.Day = r.Day.UTC().Format("2006-01-02")
		}
		if res.Template == gtm.AnalyticsPropertyBreakdown {
			val := r.Value
			v.Value = &val
		}
		out.Rows = append(out.Rows, v)
	}
	return gtmJSON(out)
}

// analyticsAttributionRow is one campaign_attribution row: its campaign,
// content and source, and each count, or null and named in hidden when it
// was withheld (1 or 2).
func analyticsAttributionRow(r gtm.AnalyticsRow) any {
	var hidden []string
	count := func(v int64, flag gtm.HiddenCounts, name string) *int64 {
		if r.Hidden.Has(flag) {
			hidden = append(hidden, name)
			return nil
		}
		return &v
	}
	return struct {
		Campaign    string   `json:"utm_campaign"`
		Content     string   `json:"utm_content"`
		Source      string   `json:"utm_source"`
		VisitorDays *int64   `json:"visitor_days"`
		Signups     *int64   `json:"signups"`
		Hidden      []string `json:"hidden,omitempty"`
	}{r.Campaign, r.Content, r.Source, count(r.Visitors, gtm.HiddenVisitors, "visitor_days"), count(r.Signups, gtm.HiddenSignups, "signups"), hidden}
}

// analyticsPeriodRow is one active_users or retention row: each count, or
// null and named in hidden when it was withheld (1 or 2 people).
func analyticsPeriodRow(t gtm.AnalyticsTemplate, r gtm.AnalyticsRow) any {
	var hidden []string
	count := func(v int64, flag gtm.HiddenCounts, name string) *int64 {
		if r.Hidden.Has(flag) {
			hidden = append(hidden, name)
			return nil
		}
		return &v
	}
	start, end := r.PeriodStart.UTC().Format(time.RFC3339), r.PeriodEnd.UTC().Format(time.RFC3339)
	users := count(r.Count, gtm.HiddenCount, "users")
	if t != gtm.AnalyticsRetention {
		return struct {
			PeriodStart string   `json:"period_start"`
			PeriodEnd   string   `json:"period_end"`
			Users       *int64   `json:"users"`
			Hidden      []string `json:"hidden,omitempty"`
		}{start, end, users, hidden}
	}
	retained := count(r.Retained, gtm.HiddenRetained, "retained")
	churned := count(r.Churned, gtm.HiddenChurned, "churned")
	fresh := count(r.New, gtm.HiddenNew, "new")
	return struct {
		PeriodStart string   `json:"period_start"`
		PeriodEnd   string   `json:"period_end"`
		Users       *int64   `json:"users"`
		Retained    *int64   `json:"retained"`
		Churned     *int64   `json:"churned"`
		New         *int64   `json:"new"`
		Hidden      []string `json:"hidden,omitempty"`
	}{start, end, users, retained, churned, fresh, hidden}
}

// =============================================================================
// Assets
// =============================================================================

type AttachGtmAssetParams struct {
	AttachmentID string `json:"attachment_id,omitempty" jsonschema:"description=A chat attachment's id: a file the user attached\\, or an image or video generate_image or generate_video made. Give attachment_id or text."`
	Text         string `json:"text,omitempty" jsonschema:"description=Instead of an attachment: a plain text you wrote (evidence\\, notes)\\, stored as a text file. Give attachment_id or text."`
	Filename     string `json:"filename,omitempty" jsonschema:"description=With text: the file's name (teardown-example.com.md)."`
	ItemID       string `json:"item_id,omitempty" jsonschema:"description=The item to attach it to. Give item_id or campaign_id."`
	CampaignID   string `json:"campaign_id,omitempty" jsonschema:"description=The campaign to attach it to."`
}

const attachGtmAssetDescription = "Copy a chat attachment (a file the user attached, or media generate_image or generate_video made) onto a GTM item or campaign as an asset, so the person reviewing it sees it there; or, with text and filename instead of attachment_id, store a plain text you wrote (a teardown's evidence, say) as a text file there. The file is checked (size and type) and copied; the attachment itself is unchanged. You cannot delete an asset: a person does."

func attachGtmAsset(ctx context.Context, svc GTMService, actor gtm.Actor, p AttachGtmAssetParams) ToolResponse {
	itemID, campaignID := strings.TrimSpace(p.ItemID), strings.TrimSpace(p.CampaignID)
	if (itemID == "") == (campaignID == "") {
		return gtmInvalid("Give item_id or campaign_id, exactly one")
	}
	attachmentID := strings.TrimSpace(p.AttachmentID)
	if (attachmentID == "") == (strings.TrimSpace(p.Text) == "") {
		return gtmInvalid("Give attachment_id or text, exactly one")
	}
	var a gtm.Asset
	var err error
	if attachmentID != "" {
		a, err = svc.AttachFromAttachment(ctx, actor, gtm.AttachFromAttachmentInput{AttachmentID: attachmentID, ItemID: itemID, CampaignID: campaignID})
	} else {
		a, err = svc.AttachText(ctx, actor, gtm.AttachTextInput{Filename: strings.TrimSpace(p.Filename), Text: p.Text, ItemID: itemID, CampaignID: campaignID})
	}
	if err != nil {
		if attachmentID == "" {
			return gtmFailure(err, "No such item or campaign; use ids you were given, never guess them.", true)
		}
		return gtmFailure(err, fmt.Sprintf("No attachment %q, or no such item or campaign; use ids you were given, never guess them.", attachmentID), true)
	}
	return gtmJSON(struct {
		ID          string `json:"id"`
		ItemID      string `json:"item_id,omitempty"`
		CampaignID  string `json:"campaign_id,omitempty"`
		Filename    string `json:"filename,omitempty"`
		ContentType string `json:"content_type"`
		SizeBytes   int64  `json:"size_bytes"`
		Status      string `json:"status"`
		Source      string `json:"source,omitempty"`
	}{a.ID, a.ItemID, a.CampaignID, a.Filename, a.ContentType, a.SizeBytes, gtmShort(gtmAssetStatus, string(a.Status)), gtmShort(gtmAssetSource, string(a.Source))})
}

// =============================================================================
// send_gtm_email
// =============================================================================

type SendGtmEmailParams struct {
	ItemID           string `json:"item_id" jsonschema:"required,description=The APPROVED email item to send (list_gtm_calendar)."`
	ExpectedRevision int32  `json:"expected_revision" jsonschema:"required,description=The item's revision as you read it: the one the owner approved."`
}

const sendGtmEmailDescription = "Send an APPROVED GTM email item (format EMAIL or COLD_OUTREACH) through the owner's Gmail, once. A send shows the owner an approval card with exactly what goes out: recipients, subject, body and the sending account. It is sent only if they approve that card and the item has not changed since. When an auto-send rule a person set in GTM Settings > Approvals covers the email (its campaign, format, recipients, caps, sending account, claims and suppression list), it goes out without a card, and the result says which rule approved it; such a rule can also cover an email still in review. You cannot approve the item yourself: a person sets it to APPROVED in the GTM pages of the Reliant web app. The email is built from the stored item, so edit it with save_gtm_item (which takes it back to review) rather than here. Refused in an unattended run, for an item that is not APPROVED, already SENT, or at another revision, and when no Gmail account is connected; you cannot connect one. A send that may have gone out without being recorded holds the item until a person checks the sent mail. A share link in the body (create_gtm_share_link) is activated by the owner's approval of the card, with the send: an email naming a DRAFT link always needs the card (no auto-send rule covers it), and one naming a revoked, expired or unknown link is refused."

// gtmUnattendedSend is send_gtm_email's refusal in an unattended run that
// no auto-send rule covers.
const gtmUnattendedSend = "sending a GTM email needs the owner's approval card, and an unattended run cannot show one; nothing was sent"

// sendGtmEmailTool is send_gtm_email: an AutomationApprovalTool whose
// PrepareAutomation raises the owner's card for every attended call and
// refuses an unattended one, and whose execution sends only what the card
// the owner approved for this exact call shows.
type sendGtmEmailTool struct {
	Tool
	repo   runCallerStore
	sender GTMEmailSender
}

// Preserve the approval hook when a workflow/global setting binds parameters.
func (t *sendGtmEmailTool) Bindings() Bindings { return t.Tool.(BindableTool).Bindings() }
func (t *sendGtmEmailTool) WithBindings(bindings Bindings) (Tool, error) {
	bound, err := t.Tool.(BindableTool).WithBindings(bindings)
	if err != nil {
		return t, err
	}
	clone := *t
	clone.Tool = bound
	return &clone, nil
}

type sendGtmEmailTypedTool struct{ outer *sendGtmEmailTool }

func (t *sendGtmEmailTypedTool) Name() string        { return ToolSendGtmEmail }
func (t *sendGtmEmailTypedTool) Description() string { return sendGtmEmailDescription }
func (t *sendGtmEmailTypedTool) RequiresPermission(SendGtmEmailParams) (bool, error) {
	return true, nil
}

func NewSendGtmEmailTool(repo runCallerStore, sender GTMEmailSender) Tool {
	t := &sendGtmEmailTool{repo: repo, sender: sender}
	t.Tool = NewToolWrapper[SendGtmEmailParams, ToolResponse](&sendGtmEmailTypedTool{outer: t})
	return t
}

// decode parses a call's input as the tool would, bindings applied.
func (t *sendGtmEmailTool) decode(call ToolCall) (SendGtmEmailParams, error) {
	input := normalizeModelInput(call.Input, t.ParamSchema())
	if bindings := t.Bindings(); len(bindings) > 0 {
		var err error
		if input, err = ApplyBindings(ToolSendGtmEmail, input, bindings); err != nil {
			return SendGtmEmailParams{}, RefuseActivation("tool bindings could not be applied", err)
		}
	}
	var p SendGtmEmailParams
	decoder := json.NewDecoder(strings.NewReader(input))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&p); err != nil {
		return SendGtmEmailParams{}, RefuseActivation("tool input is not a valid send_gtm_email call", err)
	}
	return p, nil
}

// PrepareAutomation implements AutomationApprovalTool. A send needs the
// owner's card unless one of the org's auto-send rules covers it (the
// sender evaluates them, server-side, and records the grant for this call):
// covered, it answers "no approval needed" (attended or not, and the
// execution re-checks everything at the moment of the send); not covered,
// an attended call returns the card with needsApproval true and an
// unattended one is refused. Anything the sender refuses is the refusal, in
// sanitized words.
func (t *sendGtmEmailTool) PrepareAutomation(ctx *rctx.ToolContext, call ToolCall, unattended bool) (ActivationPreview, bool, error) {
	actor, failure := gtmActor(ctx, t.repo)
	if failure != nil {
		return ActivationPreview{}, false, RefuseActivation("the calling chat could not be resolved", fmt.Errorf("%s", failure.Content))
	}
	if t.sender == nil {
		if unattended {
			err := errors.New(gtmUnattendedSend)
			return ActivationPreview{}, false, RefuseActivation(gtmUnattendedSend, err)
		}
		return ActivationPreview{}, false, RefuseActivation("GTM email is unavailable on this server", errors.New("no GTM email sender"))
	}
	p, err := t.decode(call)
	if err != nil {
		return ActivationPreview{}, false, err
	}
	itemID := strings.TrimSpace(p.ItemID)
	// The call id is the runtime's (call.ID), never a model value: it keys
	// an auto-send rule's evaluation, which the execution reads back.
	run := gtm.EmailRun{RunID: integrationRunID(ctx.ChatID, ctx.Thread), ToolCallID: call.ID}
	if unattended && strings.TrimSpace(call.ID) == "" {
		// Nothing to bind a rule's evaluation to, and nobody to show a card.
		err := errors.New(gtmUnattendedSend)
		return ActivationPreview{}, false, RefuseActivation(gtmUnattendedSend, err)
	}
	title, hash, needsApproval, err := t.sender.PrepareSend(ctx.Context, actor, itemID, p.ExpectedRevision, unattended, run)
	var refusal *gtm.AutoRefusalError
	if unattended && errors.As(err, &refusal) {
		// No rule covers it, and nobody can see a card: say which guardrail
		// held it (fixed text, never the email's content).
		return ActivationPreview{}, false, RefuseActivation(gtmUnattendedSend+". No auto-send rule covers it: "+refusal.CallerDetail(), err)
	}
	if err != nil {
		// The reason is shown to the agent and the owner: the domain's own
		// words, never raw store or driver text (gtmErrorText).
		return ActivationPreview{}, false, RefuseActivation(gtmErrorText(err, gtmNotFound("item", itemID, ToolListGtmCalendar)), err)
	}
	if hash == "" {
		err := errors.New("the send could not be bound to an approval")
		return ActivationPreview{}, false, RefuseActivation(err.Error(), err)
	}
	if !needsApproval {
		// An auto-send rule covers it; the execution re-checks everything
		// at the moment of the send.
		return ActivationPreview{Title: title, Hash: hash}, false, nil
	}
	if unattended {
		err := errors.New(gtmUnattendedSend)
		return ActivationPreview{}, false, RefuseActivation(gtmUnattendedSend, err)
	}
	return ActivationPreview{Title: title, Hash: hash}, true, nil
}

func (t *sendGtmEmailTypedTool) Execute(ctx *rctx.ToolContext, p SendGtmEmailParams) (ToolResponse, error) {
	o := t.outer
	actor, failure := gtmActor(ctx, o.repo)
	if failure != nil {
		return *failure, nil
	}
	if o.sender == nil {
		return NewTextErrorResponse("GTM email is unavailable on this server. Nothing was sent."), nil
	}
	// The call id keys the approval the owner gave this call's card. It is
	// the runtime's, never the model's.
	callID := ""
	if call, ok := ctx.Value(ctxkeys.ToolCallContextKey).(*ctxkeys.ToolCallContext); ok && call != nil {
		callID = call.CurrentToolCallID
	}
	run := gtm.EmailRun{RunID: integrationRunID(ctx.ChatID, ctx.Thread), ToolCallID: callID}
	itemID := strings.TrimSpace(p.ItemID)
	it, approvedBy, err := o.sender.SendApproved(ctx.Context, actor, itemID, p.ExpectedRevision, run)
	if err != nil {
		return NewTextErrorResponse(strings.TrimSuffix(gtmErrorText(err, gtmNotFound("item", itemID, ToolListGtmCalendar)), ".") + "."), nil
	}
	return gtmJSON(struct {
		Sent       bool   `json:"sent"`
		ApprovedBy string `json:"approved_by,omitempty"`
		gtmItemView
	}{true, approvedBy, gtmItem(it, false)}), nil
}

// =============================================================================
// Constructors
// =============================================================================

func NewListGtmStrategiesTool(repo runCallerStore, svc GTMService) Tool {
	return newGTMTool(gtmDeps{repo, svc}, ToolListGtmStrategies, listGtmStrategiesDescription, listGtmStrategies)
}

func NewSaveGtmStrategyTool(repo runCallerStore, svc GTMService) Tool {
	return newGTMTool(gtmDeps{repo, svc}, ToolSaveGtmStrategy, saveGtmStrategyDescription, saveGtmStrategy)
}

func NewListGtmStrategyLibraryTool(repo runCallerStore, svc GTMService) Tool {
	return newGTMTool(gtmDeps{repo, svc}, ToolListGtmStrategyLibrary, listGtmStrategyLibraryDescription, listGtmStrategyLibrary)
}

func NewListGtmCampaignsTool(repo runCallerStore, svc GTMService) Tool {
	return newGTMTool(gtmDeps{repo, svc}, ToolListGtmCampaigns, listGtmCampaignsDescription, listGtmCampaigns)
}

func NewSaveGtmCampaignTool(repo runCallerStore, svc GTMService) Tool {
	return newGTMTool(gtmDeps{repo, svc}, ToolSaveGtmCampaign, saveGtmCampaignDescription, saveGtmCampaign)
}

func NewListGtmCalendarTool(repo runCallerStore, svc GTMService) Tool {
	return newGTMTool(gtmDeps{repo, svc}, ToolListGtmCalendar, listGtmCalendarDescription, listGtmCalendar)
}

func NewSaveGtmItemTool(repo runCallerStore, svc GTMService) Tool {
	return newGTMTool(gtmDeps{repo, svc}, ToolSaveGtmItem, saveGtmItemDescription, saveGtmItem)
}

func NewListGtmChannelsTool(repo runCallerStore, svc GTMService) Tool {
	return newGTMTool(gtmDeps{repo, svc}, ToolListGtmChannels, listGtmChannelsDescription, listGtmChannels)
}

func NewSaveGtmChannelTool(repo runCallerStore, svc GTMService) Tool {
	return newGTMTool(gtmDeps{repo, svc}, ToolSaveGtmChannel, saveGtmChannelDescription, saveGtmChannel)
}

func NewGetGtmPositioningTool(repo runCallerStore, svc GTMService) Tool {
	return newGTMTool(gtmDeps{repo, svc}, ToolGetGtmPositioning, getGtmPositioningDescription, getGtmPositioning)
}

func NewSaveGtmPositioningTool(repo runCallerStore, svc GTMService) Tool {
	return NewToolWrapper[SaveGtmPositioningParams, ToolResponse](&gtmTool[SaveGtmPositioningParams]{
		gtmDeps: gtmDeps{repo, svc}, name: ToolSaveGtmPositioning, description: saveGtmPositioningDescription,
		run: saveGtmPositioning, guard: gtmConfirmGuard,
	})
}

func NewSaveGtmFirstPartySourcesTool(repo runCallerStore, svc GTMService) Tool {
	return NewToolWrapper[SaveGtmFirstPartySourcesParams, ToolResponse](&gtmTool[SaveGtmFirstPartySourcesParams]{
		gtmDeps: gtmDeps{repo, svc}, name: ToolSaveGtmFirstPartySources, description: saveGtmFirstPartySourcesDescription,
		run: saveGtmFirstPartySources,
		guard: func(ctx *rctx.ToolContext, d gtmDeps, actor gtm.Actor, p SaveGtmFirstPartySourcesParams) *ToolResponse {
			return gtmConfirmedGuard(ctx, d, actor, p.ConfirmedByPerson)
		},
	})
}

func NewListGtmFactsTool(repo runCallerStore, svc GTMService) Tool {
	return newGTMTool(gtmDeps{repo, svc}, ToolListGtmFacts, listGtmFactsDescription, listGtmFacts)
}

func NewSaveGtmFactTool(repo runCallerStore, svc GTMService) Tool {
	return newGTMTool(gtmDeps{repo, svc}, ToolSaveGtmFact, saveGtmFactDescription, saveGtmFact)
}

func NewCheckGtmClaimsTool(repo runCallerStore, svc GTMService) Tool {
	return newGTMTool(gtmDeps{repo, svc}, ToolCheckGtmClaims, checkGtmClaimsDescription, checkGtmClaims)
}

func NewReadProductAnalyticsTool(repo runCallerStore, svc GTMService) Tool {
	return newGTMTool(gtmDeps{repo, svc}, ToolReadProductAnalytics, readProductAnalyticsDescription, readProductAnalytics)
}

func NewAttachGtmAssetTool(repo runCallerStore, svc GTMService) Tool {
	return newGTMTool(gtmDeps{repo, svc}, ToolAttachGtmAsset, attachGtmAssetDescription, attachGtmAsset)
}

func (f *ToolsFactory) gtm() GTMService {
	if f.opts == nil || f.opts.GTM == nil {
		return nil
	}
	return f.opts.GTM
}

func (f *ToolsFactory) gtmEmail() GTMEmailSender {
	if f.opts == nil || f.opts.GTMEmail == nil {
		return nil
	}
	return f.opts.GTMEmail
}

func (f *ToolsFactory) ListGtmStrategies() Tool { return NewListGtmStrategiesTool(f.store(), f.gtm()) }
func (f *ToolsFactory) SaveGtmStrategy() Tool   { return NewSaveGtmStrategyTool(f.store(), f.gtm()) }
func (f *ToolsFactory) ListGtmStrategyLibrary() Tool {
	return NewListGtmStrategyLibraryTool(f.store(), f.gtm())
}
func (f *ToolsFactory) ListGtmCampaigns() Tool  { return NewListGtmCampaignsTool(f.store(), f.gtm()) }
func (f *ToolsFactory) SaveGtmCampaign() Tool   { return NewSaveGtmCampaignTool(f.store(), f.gtm()) }
func (f *ToolsFactory) ListGtmCalendar() Tool   { return NewListGtmCalendarTool(f.store(), f.gtm()) }
func (f *ToolsFactory) SaveGtmItem() Tool       { return NewSaveGtmItemTool(f.store(), f.gtm()) }
func (f *ToolsFactory) ListGtmChannels() Tool   { return NewListGtmChannelsTool(f.store(), f.gtm()) }
func (f *ToolsFactory) SaveGtmChannel() Tool    { return NewSaveGtmChannelTool(f.store(), f.gtm()) }
func (f *ToolsFactory) GetGtmPositioning() Tool { return NewGetGtmPositioningTool(f.store(), f.gtm()) }
func (f *ToolsFactory) SaveGtmPositioning() Tool {
	return NewSaveGtmPositioningTool(f.store(), f.gtm())
}
func (f *ToolsFactory) SaveGtmFirstPartySources() Tool {
	return NewSaveGtmFirstPartySourcesTool(f.store(), f.gtm())
}
func (f *ToolsFactory) ListGtmFacts() Tool   { return NewListGtmFactsTool(f.store(), f.gtm()) }
func (f *ToolsFactory) SaveGtmFact() Tool    { return NewSaveGtmFactTool(f.store(), f.gtm()) }
func (f *ToolsFactory) CheckGtmClaims() Tool { return NewCheckGtmClaimsTool(f.store(), f.gtm()) }
func (f *ToolsFactory) ReadProductAnalytics() Tool {
	return NewReadProductAnalyticsTool(f.store(), f.gtm())
}
func (f *ToolsFactory) AttachGtmAsset() Tool { return NewAttachGtmAssetTool(f.store(), f.gtm()) }
func (f *ToolsFactory) SendGtmEmail() Tool   { return NewSendGtmEmailTool(f.store(), f.gtmEmail()) }
