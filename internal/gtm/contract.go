// Copyright (c) 2026 Reliant Labs

// Package gtm is the GTM domain: an org's strategies (its own plays, proposed
// by an agent or a person, usually from the library) and the campaigns under
// them, items (posts, emails, videos: the calendar) in a format and on
// a channel, the assets attached to items and campaigns, positioning and
// claims registry, and the strategy library (the embedded, read-only idea
// bank of internal/gtm/library). Both the Connect
// handler (internal/handlers/gtm) and the agent tools call it, so access and
// validation are decided here, once.
//
// Every method applies the same rules, in this order:
//
//  1. The actor's org must be entitled to GTM and the actor a live member of
//     it (featuregate.GTM). Anything else, a gate outage included, is
//     ErrNotFound: a caller outside GTM cannot tell it exists.
//  2. Every row is read and written WHERE org_id = the actor's org. A link to
//     a strategy or campaign is checked to be the same org inside the write's
//     transaction (and the composite foreign keys hold it too).
//  3. A write names the revision it read; a row that moved on is a
//     *RevisionConflictError carrying the current revision.
//  4. Only a Person moves a strategy to ACTIVE, REJECTED or DONE, approves,
//     schedules, publishes or pauses an item, retires a claim, or verifies
//     one by vouching for it; an Agent verifies a claim only on evidence the
//     server checks itself (EvidenceChecker). An Agent creates and edits PROPOSED strategies (and may
//     withdraw an agent's proposal, ARCHIVED), DRAFT / REVIEW items (content, status between
//     the two, and scheduled_at, which records a date and never publishes)
//     and UNVERIFIED claims, and touches nothing else. The item lifecycle is
//     checkTransition's. An agent creates and edits MANUAL channels;
//     integrations and published URLs are a person's.
//  5. Nothing here publishes. SENT is written only by the approved email
//     path: SendItemEmail, or a person's ResolveInDoubtSend for a send that
//     left without its record.
//
// Built by internal/app's GTM provider (PR-12), which wires the gate, the
// store over the ORM (NewStore) and the analytics and email clients.
//
//forge:provided
package gtm

import (
	"context"
	"encoding/json"
	"io"
	"time"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/store"
)

// Service is the GTM domain boundary. Every method takes the Actor it acts
// for; see the package doc for the rules each applies.
type Service interface {
	// GetAccess reports whether the actor may use GTM at all. A refusal, and a
	// gate outage, are Enabled false with a nil error.
	GetAccess(ctx context.Context, actor Actor) (Access, error)
	// GetAttention counts the org's GTM work that waits on a person: the
	// nav's badges. Counts only, in one read.
	GetAttention(ctx context.Context, actor Actor) (Attention, error)
	// GetReviewQueue is what waits on the actor to review, for their Inbox:
	// the items they review and, with unowned, those nobody does.
	GetReviewQueue(ctx context.Context, actor Actor, unowned bool) (ReviewQueue, error)

	// ListCampaigns lists the org's campaigns, newest first.
	ListCampaigns(ctx context.Context, actor Actor, in ListCampaignsInput) (ListCampaignsResult, error)
	// GetCampaign returns a campaign with the items linked to it, at most
	// MaxCampaignItems (Truncated says when they were cut).
	GetCampaign(ctx context.Context, actor Actor, in GetCampaignInput) (CampaignDetail, error)
	// CreateCampaign creates a campaign (DRAFT unless a status is given). An
	// agent creates DRAFT campaigns only (any other status is a person's),
	// and so sets DirectionMD only on a DRAFT one (checkDirectionWriter).
	CreateCampaign(ctx context.Context, actor Actor, in CreateCampaignInput) (Campaign, error)
	// UpdateCampaign changes a campaign's fields. An agent never changes its
	// status (resending the stored one is fine), and changes DirectionMD
	// only while the campaign is DRAFT; a person always may. Who changed
	// the direction, and when, is recorded.
	UpdateCampaign(ctx context.Context, actor Actor, in UpdateCampaignInput) (Campaign, error)

	// ListItems lists the org's items: scheduled ones soonest first, then the
	// rest newest first. A scheduled range makes it the calendar.
	ListItems(ctx context.Context, actor Actor, in ListItemsInput) (ListItemsResult, error)
	// GetItem returns one item.
	GetItem(ctx context.Context, actor Actor, in GetItemInput) (Item, error)
	// CreateItem creates a DRAFT or REVIEW item (unset: DRAFT). An
	// email-type item's subject and body are stored normalized as sending
	// normalizes them (NormalizeEmailText), as on every UpdateItem.
	CreateItem(ctx context.Context, actor Actor, in CreateItemInput) (Item, error)
	// UpdateItem changes an item's fields and status along the lifecycle
	// (DRAFT <-> REVIEW; a person: -> APPROVED, APPROVED -> SCHEDULED and
	// APPROVED/SCHEDULED -> PUBLISHED for non-emails, any -> PAUSED,
	// PAUSED -> DRAFT); a refused move is a *TransitionError. A content
	// change to an APPROVED or SCHEDULED item drops it to REVIEW. SENT is
	// never set here, and a SENT item is final. A held item (a send in
	// doubt) is refused whole (*SendInDoubtError) until ResolveInDoubtSend.
	// An agent touches DRAFT and REVIEW items only.
	UpdateItem(ctx context.Context, actor Actor, in UpdateItemInput) (Item, error)
	// SendItemEmail sends an APPROVED email item, at exactly the revision
	// named, through Email as the actor with the run's credential, then
	// records it SENT. The approval hash must be ApprovalHash of the item as
	// stored now, so the person approved exactly what is sent. The message is
	// built from the stored item, never from the caller. When the item's
	// channel names a Gmail connection, the send goes through that one: a
	// run naming another is ErrChannelNotSendable. A send that may
	// have left without its record landing holds the item
	// (*SendInDoubtError, *SentUnrecordedError) rather than risk a second
	// email; see the implementation for the steps. A stored subject or body
	// that sending would change (not NormalizeEmailText'd: a row written by
	// another path) is ErrEmailNotNormalized, refused before anything is
	// held or sent.
	SendItemEmail(ctx context.Context, actor Actor, in SendItemEmailInput) (Item, error)
	// ResolveInDoubtSend settles a held item: a person's call, after checking
	// the sent mail in Gmail. The approval hash must be the hold's. With a
	// Gmail message id (the person's manual marker, stored unchecked) it
	// records the item SENT. Without one it releases the hold (the email did
	// not go out): refused (*SendInFlightError) while the hold is younger than
	// twice EmailSendTimeout, and it advances the revision so every earlier
	// approval card is void. An item that is not held is ErrNotHeld.
	ResolveInDoubtSend(ctx context.Context, actor Actor, in ResolveInDoubtSendInput) (Item, error)
	// RecordItemPublication records a post a person made on its network's
	// own compose page (Channel.ComposeNetwork), with the URL they pasted
	// back: a COMPOSE publication, PUBLISHED, and the item PUBLISHED with
	// published_url, in one write. A person's act only. The item is a SHORT
	// or LONG post, APPROVED or SCHEDULED, on ChannelID (else
	// ErrChannelMoved); the URL is https on the network's host; one live
	// publication per item and channel (ErrPublicationLive). Nothing is
	// posted from here.
	RecordItemPublication(ctx context.Context, actor Actor, in RecordItemPublicationInput) (Item, Publication, error)
	// MarkItemEmailSent records an approved email a person sent from their
	// own mail app (a mailto: link with its recipients, subject and body):
	// the item SENT, sent_via MAIL_APP, under the approved text's
	// ApprovalHash, with every effect of a Gmail send (the contact SENT in
	// its campaign, follow-ups due, the CRM outbox) but no Gmail message or
	// thread. A person's act only. The item is EMAIL or COLD_OUTREACH,
	// APPROVED, at ExpectedRevision, with recipients and a subject, and not
	// held (a Gmail send in doubt is resolved with ResolveInDoubtSend).
	// Nothing is sent from here.
	MarkItemEmailSent(ctx context.Context, actor Actor, in MarkItemEmailSentInput) (Item, error)

	// GetBlog returns the org's hosted blog (Blog nil when none is set up)
	// and whether this deployment can host one, recording the blog's
	// address once the platform has minted it (blog.go).
	GetBlog(ctx context.Context, actor Actor) (BlogStatus, error)
	// SaveBlog sets the org's hosted blog up (ExpectedRevision 0) or edits
	// it, makes its channel INTEGRATED with kind hosted_blog, and publishes
	// the site again. A person's act; ErrBlogUnavailable without a
	// BlogHost.
	SaveBlog(ctx context.Context, actor Actor, in SaveBlogInput) (Blog, error)
	// PublishItemToBlog is a person's press publishing an approved long
	// post to the blog (held until its scheduled_at when that is later).
	PublishItemToBlog(ctx context.Context, actor Actor, in PublishItemToBlogInput) (Item, Publication, Blog, error)
	// UnpublishItemFromBlog takes a post off the blog: a person's act.
	UnpublishItemFromBlog(ctx context.Context, actor Actor, itemID string) (Item, Publication, Blog, error)
	// RunBlogPublisher is the blog publisher workflow's step: held posts
	// whose time came go live, a stale blog is republished, and the
	// approved posts waiting for a press are listed.
	RunBlogPublisher(ctx context.Context, actor Actor) (BlogPublisherRun, error)

	// ListAds lists the org's ads, newest first, each with the press it
	// waits for, and the org's ad caps (ads.go).
	ListAds(ctx context.Context, actor Actor, in ListAdsInput) (ListAdsResult, error)
	// SaveAdDraft drafts an AD item's platform spec (or edits a DRAFT, or a
	// FAILED one with no campaign): an agent or a person. The create call's
	// status is forced paused and its budget checked against the caps and
	// the org's (adspec). Nothing is called.
	SaveAdDraft(ctx context.Context, actor Actor, in SaveAdDraftInput) (Ad, error)
	// CreateAdPaused is a person's press creating the campaign, paused,
	// exactly as the card showed it; it approves the AD item too.
	CreateAdPaused(ctx context.Context, actor Actor, in AdPressInput) (Ad, error)
	// ActivateAd is an org owner or admin's press starting a PAUSED
	// campaign after a read-back; it arms one pause at the lifetime cap.
	ActivateAd(ctx context.Context, actor Actor, in AdPressInput) (Ad, error)
	// PauseAd is a person's press pausing a campaign.
	PauseAd(ctx context.Context, actor Actor, in AdPressInput) (Ad, error)
	// SetAdCaps sets the org's ad caps: an org owner or admin's act.
	SetAdCaps(ctx context.Context, actor Actor, in SetAdCapsInput) (AdCaps, error)
	// SyncAdResults is the ads-results workflow's step: each ad's daily
	// spend, impressions and clicks read from its platform (read tools
	// only) into gtm_ad_results, and the armed pause run for an ad whose
	// spend reached its lifetime cap (ads_results.go).
	SyncAdResults(ctx context.Context, actor Actor, in SyncAdResultsInput) (SyncAdResultsResult, error)

	// EvaluateAutoSend reports the auto-send rule that covers sending the
	// item at the revision named from the account named, and records what it
	// bound (the rule and its revision, the item revision and the card hash)
	// for in.Run's call, which SendItemEmail's auto path re-checks. Every
	// guardrail is evaluated on the current row: the kill switch, the rule
	// on, its campaign, format and recipient scope, the item's status (and
	// the rule's send-from-review toggle), the suppression list, a COLD
	// OUTREACH unsubscribe line, no blocking claim finding, the bound
	// account, and the caps. A send no rule covers is *AutoRefusalError
	// (ErrAutoNotApplied) naming why: the caller falls back to the card.
	EvaluateAutoSend(ctx context.Context, actor Actor, in EvaluateAutoSendInput) (AutoSendDecision, error)
	// GetAutoSendGrant is what EvaluateAutoSend recorded for run's call;
	// ErrNotFound when none.
	GetAutoSendGrant(ctx context.Context, actor Actor, run EmailRun) (AutoSendGrant, error)
	// CheckSuppression refuses an email-type item one of whose recipients
	// is on the org's suppression list (ErrRecipientSuppressed), or whose
	// linked contact is suppressed by its address or its account's domain
	// (ErrContactSuppressed): no send reaches one, card or auto, until a
	// person removes the entry. The approval card asks it before it is
	// raised.
	CheckSuppression(ctx context.Context, actor Actor, itemID string) error
	// CheckReviewer refuses an email-type item that is not the actor's to
	// review (*ReviewerError): only its reviewer approves and sends it. The
	// approval card asks it before it is raised; the hold checks it again.
	CheckReviewer(ctx context.Context, actor Actor, itemID string) error
	// ItemSender is the mailbox an email-type item would leave from if the
	// actor sent it: what "Assign to me" shows first.
	ItemSender(ctx context.Context, actor Actor, itemID string) (ItemSender, error)
	// ItemDrafter is the agent that drafted an item, as far as the actor may
	// see it: the zero value when there is nothing to tell.
	ItemDrafter(ctx context.Context, actor Actor, itemID string) (ItemDrafter, error)
	// ListGmailSendAs lists the addresses a Gmail connection can send as,
	// for a person choosing a channel's from_address: the channel's
	// connection (in.ChannelID), else in.ConnectionID, else the actor's
	// default. It reads the actor's OWN connection with the actor's own
	// credential (SendAs), read-only. A person's (*PersonOnlyError);
	// ErrSendAsUnavailable without a SendAs. With aliases off
	// (Deps.Cfg send_as_alias_enabled) it reads nothing and says so (AliasesEnabled
	// false).
	ListGmailSendAs(ctx context.Context, actor Actor, in ListGmailSendAsInput) (SendAsList, error)

	// GetItemThread returns a sent email's stored thread, oldest first, and
	// its reply state; every member GTM admits reads it. With in.Refresh,
	// and only for the person who sent it (a Person actor whose user is the
	// item's sent_by), it first reads the thread from the Gmail it went
	// out from (Threads), stores the messages it has not seen and recomputes
	// needs_response; anyone else gets the stored copy and a RefreshNote. A
	// view by that person also backfills the thread id of an email sent
	// before threads were recorded. A Gmail failure is a RefreshNote, never
	// an error: the stored copy is always returned.
	GetItemThread(ctx context.Context, actor Actor, in GetItemThreadInput) (ItemThread, error)
	// DismissItemResponse is a person's "no response needed" on a SENT
	// email (*PersonOnlyError for an agent; ErrNotSentEmail otherwise):
	// needs_response clears until a reply newer than it is stored.
	DismissItemResponse(ctx context.Context, actor Actor, in DismissItemResponseInput) (ThreadState, error)
	// ResolveEmailThread is the Gmail thread an email item would go out in
	// through in.ConnectionID (followups.go): a follow-up in thread replies
	// in its first email's thread, a zero EmailThread is a new thread. A
	// follow-up whose first email is not sent is ErrFollowUpParentNotSent,
	// one sent through another connection than that email
	// ErrThreadMailbox, and one whose reply headers cannot be told
	// ErrThreadNotResolved. The approval card binds what it returns, and
	// SendItemEmail refuses a send whose EmailRun.Thread is not it.
	ResolveEmailThread(ctx context.Context, actor Actor, in ResolveEmailThreadInput) (EmailThread, error)
	// RecordReply records a new Gmail message (the reply watcher's
	// record_gtm_reply) when it belongs to the thread of an email the actor
	// sent: the actor's own SENT items in that thread are the only match,
	// and no match stores nothing (Matched false). On a match it reads the
	// thread from Gmail as the actor, as N1's refresh does, through the
	// connection the send went out on, stores the messages not stored yet
	// (idempotent on the Gmail message id), recomputes needs_response
	// (auto-replies never set it) and moves the item's contact in its
	// campaign to REPLIED on a reply that is not an auto-reply. A Gmail
	// read that fails is ErrReplyReadFailed; nothing is stored.
	RecordReply(ctx context.Context, actor Actor, in RecordReplyInput) (RecordReplyResult, error)

	// Approvals settings. Every one is a person's: an agent is
	// *PersonOnlyError (there is no agent tool for any of them).
	//
	// GetApprovalSettings returns the kill switch and every rule.
	GetApprovalSettings(ctx context.Context, actor Actor) (ApprovalSettings, error)
	// SetAutoRulesPaused flips the kill switch.
	SetAutoRulesPaused(ctx context.Context, actor Actor, paused bool) (ApprovalSettings, error)
	// SetAutoSendCaps sets the org's auto-send caps (per rolling hour and
	// day, across every rule).
	SetAutoSendCaps(ctx context.Context, actor Actor, hourly, daily int32) (ApprovalSettings, error)
	// CreateAutoRule adds a rule; its creator is its approver of record.
	CreateAutoRule(ctx context.Context, actor Actor, in CreateAutoRuleInput) (AutoRule, error)
	// UpdateAutoRule replaces a rule's settings; its kind is fixed.
	UpdateAutoRule(ctx context.Context, actor Actor, in UpdateAutoRuleInput) (AutoRule, error)
	// DeleteAutoRule removes a rule; its audit rows stay.
	DeleteAutoRule(ctx context.Context, actor Actor, in DeleteAutoRuleInput) error
	// ListSuppressions lists the suppression list.
	ListSuppressions(ctx context.Context, actor Actor) ([]Suppression, error)
	// AddSuppression adds an address or a bare domain (lower-cased).
	AddSuppression(ctx context.Context, actor Actor, entry string) (Suppression, error)
	// RemoveSuppression takes an entry off the list.
	RemoveSuppression(ctx context.Context, actor Actor, entry string) error
	// ListAutoActions lists what the rules did, newest first.
	ListAutoActions(ctx context.Context, actor Actor, in ListAutoActionsInput) (ListAutoActionsResult, error)

	// GetPositioning returns the org's positioning; revision 0 when it has none.
	GetPositioning(ctx context.Context, actor Actor) (Positioning, error)
	// UpdatePositioning replaces the org's positioning whole, its business
	// type and models included (what FitsMyBusiness reads). Expected
	// revision 0 creates it.
	UpdatePositioning(ctx context.Context, actor Actor, in UpdatePositioningInput) (Positioning, error)
	// ListPositioningRevisions lists the positioning's recorded revisions,
	// newest first, each whole with who wrote it. Every UpdatePositioning
	// and restore records one.
	ListPositioningRevisions(ctx context.Context, actor Actor, in ListPositioningRevisionsInput) (ListPositioningRevisionsResult, error)
	// RestorePositioningRevision writes a recorded revision back as a NEW
	// revision, as the actor, at ExpectedRevision: a person's act.
	RestorePositioningRevision(ctx context.Context, actor Actor, in RestorePositioningRevisionInput) (Positioning, error)
	// GetPositioningAuthorship returns the positioning, who last changed
	// each field (person or agent, the user, the revision and when), and
	// its latest revisions with the fields each changed: what an agent
	// reads to draft only empty fields and fields an agent wrote.
	GetPositioningAuthorship(ctx context.Context, actor Actor, in GetPositioningAuthorshipInput) (PositioningAuthorship, error)
	// GetFirstPartySources returns the org's own domains and repos, where a
	// SOURCED claim's evidence must be; revision 0 when none are set.
	GetFirstPartySources(ctx context.Context, actor Actor) (FirstPartySources, error)
	// UpdateFirstPartySources replaces them: a person's act.
	UpdateFirstPartySources(ctx context.Context, actor Actor, in UpdateFirstPartySourcesInput) (FirstPartySources, error)

	// ListClaims lists the org's claims registry.
	ListClaims(ctx context.Context, actor Actor, in ListClaimsInput) (ListClaimsResult, error)
	// UpsertClaim creates a claim (no ID) or changes one. VERIFIED (with a
	// source and the person as verifier) and RETIRED are a person's call; an
	// agent creates and edits UNVERIFIED claims only. Text and category never
	// change, and a text the org holds is ErrClaimExists.
	UpsertClaim(ctx context.Context, actor Actor, in UpsertClaimInput) (UpsertClaimResult, error)
	// CheckClaims checks a text against the org's claims (claimcheck). It
	// stores nothing.
	CheckClaims(ctx context.Context, actor Actor, in CheckClaimsInput) (CheckClaimsResult, error)

	// ListMetricSnapshots lists the org's manually recorded metric values,
	// latest period first (metrics.go).
	ListMetricSnapshots(ctx context.Context, actor Actor, in ListMetricSnapshotsInput) (ListMetricSnapshotsResult, error)
	// UpsertMetricSnapshot records a metric's value for a period (no ID) or
	// changes one. A person's record is VERIFIED unless they say otherwise;
	// an agent's is UNVERIFIED and names its source. VERIFIED and RETIRED
	// are a person's call; an agent edits only an UNVERIFIED value an agent
	// recorded. The metric and period never change, and a second live value
	// for the same metric and period is ErrMetricSnapshotExists.
	UpsertMetricSnapshot(ctx context.Context, actor Actor, in UpsertMetricSnapshotInput) (UpsertMetricSnapshotResult, error)

	// ReadProductAnalytics runs one aggregate product-analytics template over
	// the actor's org's product events, through Analytics.
	ReadProductAnalytics(ctx context.Context, actor Actor, q AnalyticsQuery) (AnalyticsResult, error)
	// GetCampaignAttribution reads what the campaign's tagged links brought:
	// campaign_attribution joined to its items and the org's channels
	// (attribution.go).
	GetCampaignAttribution(ctx context.Context, actor Actor, in GetCampaignAttributionInput) (CampaignAttribution, error)

	// RenderDeck renders DECK markdown as a self-contained HTML slide deck
	// (internal/gtm/deck), for a preview: the text given, saved or not. It
	// stores nothing.
	RenderDeck(ctx context.Context, actor Actor, in RenderDeckInput) (RenderedDeck, error)

	// ListStrategies lists the org's strategies, newest first.
	ListStrategies(ctx context.Context, actor Actor, in ListStrategiesInput) (ListStrategiesResult, error)
	// GetStrategy returns a strategy with its campaigns (capped, Truncated).
	GetStrategy(ctx context.Context, actor Actor, in GetStrategyInput) (StrategyDetail, error)
	// CreateStrategy creates a strategy, PROPOSED unless a person says
	// otherwise. An agent's has source AGENT and the actor's chat as its
	// source chat. One drawn from the library names its entry (LibraryKey: a
	// key the library does not hold is InvalidArgument) and answers its
	// tailor questions (TailorAnswers).
	CreateStrategy(ctx context.Context, actor Actor, in CreateStrategyInput) (Strategy, error)
	// UpdateStrategy edits a strategy or moves its status. ACTIVE, REJECTED
	// and DONE are a person's call; an agent edits PROPOSED strategies only,
	// and the only move it makes is PROPOSED -> ARCHIVED (withdrawing an
	// agent's proposal, never a person's).
	UpdateStrategy(ctx context.Context, actor Actor, in UpdateStrategyInput) (Strategy, error)

	// ListChannels lists the org's channels by key, seeding the defaults
	// (DefaultChannels()) for an org that has none, idempotently.
	ListChannels(ctx context.Context, actor Actor, in ListChannelsInput) (ListChannelsResult, error)
	// GetChannel returns one channel, seeding as ListChannels does.
	GetChannel(ctx context.Context, actor Actor, in GetChannelInput) (Channel, error)
	// CreateChannel creates a channel. An agent creates MANUAL channels
	// only; a key the org holds is ErrChannelExists, and a channel past
	// MaxChannels is ErrTooManyChannels.
	CreateChannel(ctx context.Context, actor Actor, in CreateChannelInput) (Channel, error)
	// UpdateChannel edits a channel. An agent changes name,
	// manual_instructions_md and status only, and never an integration.
	UpdateChannel(ctx context.Context, actor Actor, in UpdateChannelInput) (Channel, error)

	// ListAssets lists the assets of an item or a campaign, newest first.
	ListAssets(ctx context.Context, actor Actor, in ListAssetsInput) (ListAssetsResult, error)
	// GetAsset returns one asset's metadata.
	GetAsset(ctx context.Context, actor Actor, in GetAssetInput) (Asset, error)
	// CreateAssetUpload records a PENDING asset and returns a presigned PUT
	// of its bytes to a staging object, valid for at most AssetUploadTTL
	// (MaxAssetBytes; MaxOrgAssetBytes per org, counting READY assets and
	// PENDING ones that have not expired).
	CreateAssetUpload(ctx context.Context, actor Actor, in CreateAssetUploadInput) (AssetUpload, error)
	// ConfirmAssetUpload reads the staging object once, checks those bytes
	// (size, sniffed type, sha256), marks the asset READY and writes exactly
	// them to the asset's own key; a refusal deletes both objects and the
	// row. An expired PENDING asset is ErrAssetUploadExpired, and deleted.
	ConfirmAssetUpload(ctx context.Context, actor Actor, in ConfirmAssetUploadInput) (Asset, error)
	// CreateShareLink makes a share link to an item or a READY asset of the
	// org, and returns its URL (the only time it is returned). An agent
	// makes DRAFT links only; Activate is a person's. No share origin is
	// ErrShareLinksUnavailable.
	CreateShareLink(ctx context.Context, actor Actor, in CreateShareLinkInput) (ShareLink, error)
	// ActivateShareLink makes a DRAFT link serve, snapshotting its item. A
	// person's act.
	ActivateShareLink(ctx context.Context, actor Actor, in ShareLinkRef) (ShareLink, error)
	// RevokeShareLink stops a link for good. A person's act.
	RevokeShareLink(ctx context.Context, actor Actor, in ShareLinkRef) (ShareLink, error)
	// UpdateShareLink changes a link's label or expiry, or re-snapshots an
	// active item link. A person's act.
	UpdateShareLink(ctx context.Context, actor Actor, in UpdateShareLinkInput) (ShareLink, error)
	// ListShareLinks lists the links to one item or one asset.
	ListShareLinks(ctx context.Context, actor Actor, in ListShareLinksInput) (ListShareLinksResult, error)
	// ListShareViews lists a link's recorded opens.
	ListShareViews(ctx context.Context, actor Actor, in ListShareViewsInput) (ListShareViewsResult, error)
	// OpenShare is the public share page's read of a token, recording the
	// open: no actor. Every refusal is the bare ErrNotFound.
	OpenShare(ctx context.Context, in OpenShareInput) (SharedContent, error)

	// GetAssetDownload returns a short-lived URL for a READY asset: inline
	// for raster images and mp4/webm, an attachment otherwise. A READY row
	// whose object is missing is ErrAssetNotReady.
	GetAssetDownload(ctx context.Context, actor Actor, in GetAssetDownloadInput) (AssetDownload, error)
	// DeleteAsset deletes an asset, in any status: its row, then its
	// objects (final and staging). A person's call.
	DeleteAsset(ctx context.Context, actor Actor, in DeleteAssetInput) error
	// AttachFromAttachment copies one of the actor's chat attachments into
	// a READY asset of an item or a campaign (MaxCopiedAssetBytes), with the
	// same checks as ConfirmAssetUpload. PR-7's attach_gtm_asset calls it.
	AttachFromAttachment(ctx context.Context, actor Actor, in AttachFromAttachmentInput) (Asset, error)
	// AttachText stores a plain text an agent wrote (a teardown's evidence,
	// say) as a READY text/plain asset of an item or a campaign, source
	// WORKFLOW (at most MaxTextAssetBytes), with ConfirmAssetUpload's checks.
	// attach_gtm_asset calls it when given text instead of an attachment.
	AttachText(ctx context.Context, actor Actor, in AttachTextInput) (Asset, error)

	// ListStrategyLibrary lists the strategy library, the embedded idea
	// bank (internal/gtm/library; read-only, the same for every org): by
	// category then name, paged, or with Diverse a spread across
	// categories. FitsMyBusiness keeps the entries that fit the org's
	// positioning (business_type, business_models).
	ListStrategyLibrary(ctx context.Context, actor Actor, in ListStrategyLibraryInput) (ListStrategyLibraryResult, error)
	// GetStrategyLibraryEntry returns one bank entry by key; a key the bank
	// does not hold is ErrNotFound.
	GetStrategyLibraryEntry(ctx context.Context, actor Actor, in GetStrategyLibraryEntryInput) (LibraryEntry, error)
	// UseLibraryStrategy makes a PROPOSED strategy from a bank entry (with
	// the caller's tailor answers), and optionally a first DRAFT campaign
	// planning the matching channels.
	UseLibraryStrategy(ctx context.Context, actor Actor, in UseLibraryStrategyInput) (UseLibraryStrategyResult, error)

	// ListCampaignWorkflows lists the workflows linked to a campaign, oldest
	// first, each with its name, owner, purpose, whether an activation is
	// enabled and how its latest firing went (WorkflowCatalog,
	// TriggerStatus). The run is named for the workflow's owner only.
	ListCampaignWorkflows(ctx context.Context, actor Actor, in ListCampaignWorkflowsInput) (ListCampaignWorkflowsResult, error)
	// ListWorkflows lists the org's GTM workflows the actor may see, by name
	// (at most MaxListedWorkflows): every one linked to a campaign, and those
	// that name a GTM tool and are the actor's own or shared with the org. A
	// teammate's private workflow linked to no campaign is never listed.
	ListWorkflows(ctx context.Context, actor Actor) (ListWorkflowsResult, error)
	// LinkCampaignWorkflow links a workflow the actor may read to a campaign
	// (agent or person). A workflow with no org is given the campaign's;
	// one of another org is ErrWorkflowOtherOrg. It never enables anything.
	LinkCampaignWorkflow(ctx context.Context, actor Actor, in LinkCampaignWorkflowInput) (LinkCampaignWorkflowResult, error)
	// UnlinkCampaignWorkflow removes a link; the workflow is untouched.
	UnlinkCampaignWorkflow(ctx context.Context, actor Actor, in UnlinkCampaignWorkflowInput) error
	// ListWorkflowTemplates lists the org's workflow templates by key,
	// seeding the defaults (DefaultWorkflowTemplates()) it lacks.
	ListWorkflowTemplates(ctx context.Context, actor Actor, in ListWorkflowTemplatesInput) (ListWorkflowTemplatesResult, error)
	// GetWorkflowTemplate returns one template by key, seeding first.
	GetWorkflowTemplate(ctx context.Context, actor Actor, in GetWorkflowTemplateInput) (WorkflowTemplate, error)
	// UpsertWorkflowTemplate creates or changes a template: a person's act.
	UpsertWorkflowTemplate(ctx context.Context, actor Actor, in UpsertWorkflowTemplateInput) (UpsertWorkflowTemplateResult, error)

	// ListCampaignTemplates lists the org's campaign templates by key,
	// seeding the defaults (DefaultCampaignTemplates()) for an org with
	// none, idempotently.
	ListCampaignTemplates(ctx context.Context, actor Actor) (ListCampaignTemplatesResult, error)
	// UpsertCampaignTemplate creates a template (ExpectedRevision 0) or
	// replaces the org's template with that key whole. A person's call.
	UpsertCampaignTemplate(ctx context.Context, actor Actor, in UpsertCampaignTemplateInput) (UpsertCampaignTemplateResult, error)
	// ApplyCampaignTemplate gives a campaign with no steps the template's
	// steps, all TODO; one with steps is ErrCampaignHasSteps, and a key
	// the org does not hold a *LinkError.
	ApplyCampaignTemplate(ctx context.Context, actor Actor, in ApplyCampaignTemplateInput) ([]CampaignStep, error)
	// ListCampaignSteps lists a campaign's steps in order, each with its
	// derived progress counter.
	ListCampaignSteps(ctx context.Context, actor Actor, in ListCampaignStepsInput) ([]CampaignStep, error)
	// UpdateCampaignStep edits a step. An agent only moves a TODO or DOING
	// step forward (TODO -> DOING, TODO -> DONE, DOING -> DONE) and sets its
	// note; a DONE or SKIPPED step is a person's.
	UpdateCampaignStep(ctx context.Context, actor Actor, in UpdateCampaignStepInput) (CampaignStep, error)
	// ReorderCampaignSteps puts every step of a campaign in a new order. A
	// person's call.
	ReorderCampaignSteps(ctx context.Context, actor Actor, in ReorderCampaignStepsInput) ([]CampaignStep, error)
	// AddCampaignStep adds a TODO step at the end of a campaign's order
	// (MaxCampaignSteps). A person's call.
	AddCampaignStep(ctx context.Context, actor Actor, in AddCampaignStepInput) (CampaignStep, error)

	// Prospects (prospects.go). Every Account and Contact read carries its
	// computed Suppressed flag.
	//
	// ListAccounts lists the org's accounts, newest first.
	ListAccounts(ctx context.Context, actor Actor, in ListAccountsInput) (ListAccountsResult, error)
	// UpsertAccount creates an account (no ID) or replaces one at the
	// revision read; a domain the org holds is ErrAccountExists.
	UpsertAccount(ctx context.Context, actor Actor, in UpsertAccountInput) (UpsertAccountResult, error)
	// ListContacts lists the org's contacts, newest first; naming a
	// campaign lists its contacts, each with its status there.
	ListContacts(ctx context.Context, actor Actor, in ListContactsInput) (ListContactsResult, error)
	// GetContact returns one contact, with its row in a campaign when one
	// is named.
	GetContact(ctx context.Context, actor Actor, in GetContactInput) (Contact, error)
	// UpsertContact is UpsertAccount for a contact; an address the org
	// holds is ErrContactExists.
	UpsertContact(ctx context.Context, actor Actor, in UpsertContactInput) (UpsertContactResult, error)
	// DeleteContact hard-deletes a contact and its campaign rows, unlinks
	// its items (scrubbing its address from the unsent ones), and with
	// Suppress, or when a held item still names the address (HeldItemIDs),
	// puts the address on the suppression list. A person's call.
	DeleteContact(ctx context.Context, actor Actor, in DeleteContactInput) (DeleteContactResult, error)
	// AddContactsToCampaign adds contacts to a campaign, NEW; one already in
	// it is left alone.
	AddContactsToCampaign(ctx context.Context, actor Actor, in AddContactsToCampaignInput) (AddContactsToCampaignResult, error)
	// SetCampaignContactStatus sets a contact's status in a campaign under
	// checkProspectMove: an agent sets RESEARCHED or NOT_A_FIT (with a
	// reason) only, and never moves one out of SENT, REPLIED or MEETING.
	SetCampaignContactStatus(ctx context.Context, actor Actor, in SetCampaignContactStatusInput) (CampaignContact, error)
	// SaveProspects upserts up to MaxProspectBatch rows of accounts and
	// contacts (save_gtm_prospect), each reported created, updated,
	// unchanged or failed.
	SaveProspects(ctx context.Context, actor Actor, in SaveProspectsInput) (SaveProspectsResult, error)
	// ImportContactsCSV upserts the contacts of a CSV of at most
	// MaxImportRows rows, as SaveProspects does. A person's call.
	ImportContactsCSV(ctx context.Context, actor Actor, in ImportContactsCSVInput) (ImportContactsCSVResult, error)
	// GetStyleGuides lists the org's style guides, ORG first, then
	// CHANNEL, FORMAT and ANGLE, each by scope_ref.
	GetStyleGuides(ctx context.Context, actor Actor, in GetStyleGuidesInput) ([]StyleGuide, error)
	// UpdateStyleGuide creates (ExpectedRevision 0) or replaces the org's
	// guide for one scope. A person's call; a CHANNEL or ANGLE ref the org
	// does not hold is a *LinkError.
	UpdateStyleGuide(ctx context.Context, actor Actor, in UpdateStyleGuideInput) (UpdateStyleGuideResult, error)
	// ListAngles lists the org's angles by key (at most MaxAngles), each
	// with its proof facts.
	ListAngles(ctx context.Context, actor Actor, in ListAnglesInput) ([]Angle, error)
	// GetAngle returns one angle with its proof facts.
	GetAngle(ctx context.Context, actor Actor, in GetAngleInput) (Angle, error)
	// CreateAngle adds an angle. An agent adds DRAFT angles only; a key the
	// org holds is ErrAngleExists, a claim it does not hold a *LinkError.
	CreateAngle(ctx context.Context, actor Actor, in CreateAngleInput) (Angle, error)
	// UpdateAngle edits an angle. An agent edits DRAFT angles only and
	// never changes an angle's status.
	UpdateAngle(ctx context.Context, actor Actor, in UpdateAngleInput) (Angle, error)
	// GetCampaignDefaultAngle returns a campaign's default angle and the
	// pick's revision.
	GetCampaignDefaultAngle(ctx context.Context, actor Actor, in GetCampaignDefaultAngleInput) (CampaignDefaultAngle, error)
	// SetCampaignDefaultAngle sets or clears (AngleID "") the angle a
	// campaign's items are drafted under, at the pick's revision read; an
	// ARCHIVED angle is ErrAngleArchived. An agent may only while the
	// campaign is DRAFT (otherwise *PersonOnlyError).
	SetCampaignDefaultAngle(ctx context.Context, actor Actor, in SetCampaignDefaultAngleInput) (CampaignDefaultAngle, error)
	// GetDraftingBrief assembles what a draft is written from (brief.go),
	// within MaxBriefChars.
	GetDraftingBrief(ctx context.Context, actor Actor, in GetDraftingBriefInput) (DraftingBrief, error)
	// GetCampaignBrief is a campaign's goal, direction, steps and default angle,
	// with the drafting brief for its main channel and format: what every
	// run working on the campaign reads first (get_gtm_campaign_brief).
	GetCampaignBrief(ctx context.Context, actor Actor, in GetCampaignBriefInput) (CampaignBrief, error)

	// CRM sync (crm.go). ListCrmOutbox lists outbox rows of a status
	// (PENDING by default), oldest first, each PENDING one rendered with the
	// org's enabled connector.
	ListCrmOutbox(ctx context.Context, actor Actor, in ListCrmOutboxInput) (ListCrmOutboxResult, error)
	// AckCrmSync settles a PENDING row (DONE writes a synced upsert's CRM
	// record id back); repeating a settlement changes nothing, and another
	// on a settled row is ErrCRMAlreadySettled.
	AckCrmSync(ctx context.Context, actor Actor, in AckCrmSyncInput) (AckCrmSyncResult, error)
	// RetryCrmSync puts a FAILED or SKIPPED row back to PENDING. A person's.
	RetryCrmSync(ctx context.Context, actor Actor, in RetryCrmSyncInput) (CRMOutboxRow, error)
	// ListCrmConnectors lists the org's connectors by name, seeding the
	// defaults (disabled) first.
	ListCrmConnectors(ctx context.Context, actor Actor) ([]CRMConnector, error)
	// UpsertCrmConnector creates or replaces a connector, its mapping
	// checked (ParseCRMMapping); enabling one disables the others. A
	// person's.
	UpsertCrmConnector(ctx context.Context, actor Actor, in UpsertCrmConnectorInput) (CRMConnector, error)
	// TestCrmConnector renders a made-up sample row of every kind with a
	// mapping. A person's.
	TestCrmConnector(ctx context.Context, actor Actor, in TestCrmConnectorInput) (TestCrmConnectorResult, error)
	// PlanCrmSetup is an HTTP connector's setup, for the CRM sync
	// workflow (which calls the CRM): without the CRM's answers, whether a
	// setup is needed and which reads to make; with them, which stages to
	// create and who owns the deals, recording the setup's state (no
	// revision) when nothing is left to create.
	PlanCrmSetup(ctx context.Context, actor Actor, in PlanCrmSetupInput) (CRMSetupPlan, error)
	// ResolveCrmStage decides a deal stage row from the CRM's answer to its
	// read: the write to make, or the row settled (a stage a person set is
	// never overwritten).
	ResolveCrmStage(ctx context.Context, actor Actor, in ResolveCrmStageInput) (CRMStageResolution, error)
	// GetGtmSettings returns the org's settings (revision 0: the defaults).
	GetGtmSettings(ctx context.Context, actor Actor) (Settings, error)
	// UpdateGtmSettings writes them at the revision read. A person's.
	UpdateGtmSettings(ctx context.Context, actor Actor, in UpdateGtmSettingsInput) (Settings, error)

	// Signals (signals.go). Nothing here posts: a person replies by hand
	// and records it.
	//
	// ListSignalMonitors lists the org's monitors, oldest first.
	ListSignalMonitors(ctx context.Context, actor Actor, in ListSignalMonitorsInput) ([]SignalMonitor, error)
	// UpsertSignalMonitor creates a monitor (PAUSED unless a status is
	// given) or replaces one at the revision read. An agent creates PAUSED
	// monitors and edits only PAUSED ones an agent created; only a person
	// makes one ACTIVE.
	UpsertSignalMonitor(ctx context.Context, actor Actor, in UpsertSignalMonitorInput) (SignalMonitor, error)
	// DeleteSignalMonitor deletes a monitor; its signals stay, unlinked. A
	// person's.
	DeleteSignalMonitor(ctx context.Context, actor Actor, id string) error
	// ListSignals lists the org's signals, best score first, then newest,
	// with the org's count of NEW ones.
	ListSignals(ctx context.Context, actor Actor, in ListSignalsInput) (ListSignalsResult, error)
	// GetSignal returns one signal.
	GetSignal(ctx context.Context, actor Actor, id string) (Signal, error)
	// UpdateSignal records a person's decision on a signal (REPLIED with
	// the URL of their reply, DISMISSED, or NEW again) and sets its contact
	// and item links. An agent sets only the links.
	UpdateSignal(ctx context.Context, actor Actor, in UpdateSignalInput) (Signal, error)
	// CreateSignal stores a pasted thread as a NEW MANUAL signal; the org's
	// signal for the same URL comes back unchanged (Created false).
	CreateSignal(ctx context.Context, actor Actor, in CreateSignalInput) (CreateSignalResult, error)
	// FilterNewSignals returns the source's ids the org has not stored:
	// what a watcher still has to rank.
	FilterNewSignals(ctx context.Context, actor Actor, in FilterNewSignalsInput) ([]string, error)
	// SaveSignals stores up to MaxSaveSignals ranked matches (NEW, or
	// BELOW_THRESHOLD and stripped under the monitor's minimum score),
	// leaving the ones the org has, refusing each bad one on its own.
	SaveSignals(ctx context.Context, actor Actor, in SaveSignalsInput) (SaveSignalsResult, error)
	// MarkSignalsDigested records that a digest listed the org's ids.
	MarkSignalsDigested(ctx context.Context, actor Actor, ids []string) (int64, error)

	// The work ledger (work.go) and prospect source keys (prospects.go).
	//
	// ClaimWork claims a run's subjects in a workflow's ledger, skipping
	// those leased by another run, BLOCKED or not eligible yet, and counts
	// an attempt on each claimed.
	ClaimWork(ctx context.Context, actor Actor, in ClaimWorkInput) (ClaimWorkResult, error)
	// FinishWork closes the subjects the run claimed: DONE, or FAILED
	// (BLOCKED at the attempt limit).
	FinishWork(ctx context.Context, actor Actor, in FinishWorkInput) (FinishWorkResult, error)
	// ResetWorkAttempt clears a subject's row in a workflow's ledger: a
	// person's act.
	ResetWorkAttempt(ctx context.Context, actor Actor, in ResetWorkAttemptInput) error
	// FilterNewProspects returns those of a source's refs no contact of
	// the org holds, in their order, once each.
	FilterNewProspects(ctx context.Context, actor Actor, in FilterNewProspectsInput) ([]string, error)

	// UpdateEventPreferences writes the event preferences at the settings
	// revision read, moving it once; the other settings are kept. A
	// person's.
	UpdateEventPreferences(ctx context.Context, actor Actor, in UpdateEventPreferencesInput) (Settings, error)

	// Events (events.go). GTM never registers, pays or submits a form:
	// every status past SUGGESTED is a person's marker.
	//
	// ListEvents lists the org's events by first day, then name.
	ListEvents(ctx context.Context, actor Actor, in ListEventsInput) (ListEventsResult, error)
	// GetEvent returns an event with its contacts and its items' ids.
	GetEvent(ctx context.Context, actor Actor, id string) (EventDetail, error)
	// UpsertEvent creates an event (no ID) or replaces one at the revision
	// read; its status is never written here. An agent creates SUGGESTED
	// events, edits a SUGGESTED one whole and on any other only its notes,
	// fit, fit reason, cost note and size note (*PersonOnlyError).
	UpsertEvent(ctx context.Context, actor Actor, in UpsertEventInput) (UpsertEventResult, error)
	// SetEventStatus moves an event's status. An agent only moves
	// SUGGESTED to SKIPPED, with a reason.
	SetEventStatus(ctx context.Context, actor Actor, in SetEventStatusInput) (Event, error)
	// DeleteEvent deletes an event and its contact links; its items stay,
	// unlinked. A person's.
	DeleteEvent(ctx context.Context, actor Actor, id string) error
	// AddEventContacts links contacts to an event, or changes the links
	// they have (role, note, follow-up item).
	AddEventContacts(ctx context.Context, actor Actor, in AddEventContactsInput) ([]EventContact, error)
	// RemoveEventContact unlinks a contact from an event. A person's.
	RemoveEventContact(ctx context.Context, actor Actor, eventID, contactID string) error
	// ListEventSources lists the finder's sources, oldest first, seeding
	// the confs.tech topic files of this year and next the org lacks.
	ListEventSources(ctx context.Context, actor Actor) ([]EventSource, error)
	// UpsertEventSource adds or changes a source. A person's: a URL the
	// finder fetches is an egress decision.
	UpsertEventSource(ctx context.Context, actor Actor, in UpsertEventSourceInput) (EventSource, error)
	// DeleteEventSource deletes a source a person added
	// (ErrEventSourceSeeded for a seeded one). A person's.
	DeleteEventSource(ctx context.Context, actor Actor, id string) error
	// GetEventFinderConfig is the preferences, topics and enabled sources
	// the event finder reads first.
	GetEventFinderConfig(ctx context.Context, actor Actor) (EventFinderConfig, error)
	// SaveEvents saves up to MaxSaveEvents events as SUGGESTED, each on
	// its own, reporting what it did with each (save_gtm_events).
	SaveEvents(ctx context.Context, actor Actor, in SaveEventsInput) (SaveEventsResult, error)
	// ParseEventFeed parses a source's fetched body into placed candidates
	// (events_finder.go), dropping what the org holds unchanged, and
	// records the source's read. It saves no event.
	ParseEventFeed(ctx context.Context, actor Actor, in ParseEventFeedInput) (ParseEventFeedResult, error)
}

// BriefLimits is what the drafting brief shows of the org's sending limits:
// how many addresses and domains it suppresses, and the caps that apply to
// a channel. The auto-approve work implements it over its tables
// (gtm_suppressions, gtm_auto_rules); until then it is nil, and the brief
// leaves both out. Display only: nothing is decided on it, and sending
// enforces its own checks.
type BriefLimits interface {
	// SuppressedCount counts orgID's suppressed addresses and domains.
	SuppressedCount(ctx context.Context, orgID string) (int, error)
	// Caps are the sending caps that apply to channelID ("" for none
	// chosen) in orgID, as name and value for a reader.
	Caps(ctx context.Context, orgID, channelID string) ([]BriefCap, error)
}

// Connections reports whether the actor can reach an integration now, for
// an INTEGRATED channel's connection_state (PR-12 wires it to Reliant's
// integration connections). Display only: an error is UNKNOWN, and nothing
// is ever authorized on it.
type Connections interface {
	// State is the state of connectionID ("" is the actor's default
	// connection for integrationKind), for actor.UserID.
	State(ctx context.Context, actor Actor, integrationKind, connectionID string) (ConnectionState, error)
}

// AssetStore holds asset bytes in the org's bucket (PR-13, over
// pkg/blobstore). The Service builds every key, and an implementation never
// takes a key from a client. An asset has two:
//
//   - gtm/<org_id>/<asset_id>.upload, the staging object: the only key a
//     client ever writes, through PresignPut.
//   - gtm/<org_id>/<asset_id>, the asset's own key: written only
//     server-side, by Put, with bytes the Service read and checked. It is
//     never presigned for a PUT, so what is served is what was checked.
type AssetStore interface {
	// PresignPut returns a presigned PUT of exactly opts.Size bytes of
	// opts.ContentType to key, expiring no later than now + opts.TTL.
	PresignPut(ctx context.Context, key string, opts PutOptions) (PresignedRequest, error)
	// Open reads key; a missing object is ErrObjectNotFound.
	Open(ctx context.Context, key string) (io.ReadCloser, error)
	// Put writes key from r, which carries exactly opts.Size bytes.
	Put(ctx context.Context, key string, r io.Reader, opts PutOptions) error
	// Delete removes key; a missing object is not an error.
	Delete(ctx context.Context, key string) error
	// Stat reports key's size, without reading it (a HEAD); a missing
	// object is ErrObjectNotFound. GetAssetDownload asks it before
	// presigning, so a READY row whose bytes are gone is not served.
	Stat(ctx context.Context, key string) (size int64, err error)
	// PresignGet returns a presigned GET of key, shaped by opts. Every
	// response it signs MUST carry Content-Type opts.ContentType, and
	// X-Content-Type-Options: nosniff where the backend supports it (an
	// S3-style presigned GET overrides only the standard response headers;
	// there the Content-Type override and the attachment disposition carry
	// the guarantee), and a
	// Content-Disposition (inline or
	// attachment, per opts.Inline) whose filename is opts.Filename encoded
	// per RFC 6266 (an ASCII filename= fallback and filename*=UTF-8''
	// percent-encoded), so no stored name can break out of the header.
	PresignGet(ctx context.Context, key string, opts GetOptions) (PresignedRequest, error)
}

// Attachments reads Reliant chat attachments for AttachFromAttachment (PR-12
// wires it). An implementation MUST be owner-scoped: an attachment that is
// not actor.UserID's own, or whose chat is not in actor.OrgID, is
// ErrNotFound, indistinguishable from a missing one.
type Attachments interface {
	// Open returns the attachment's description and its bytes.
	Open(ctx context.Context, actor Actor, attachmentID string) (AttachmentFile, io.ReadCloser, error)
}

// Gate is the GTM entitlement check this package makes: the part of
// featuregate.Gate it calls. featuregate.Gate satisfies it.
type Gate interface {
	// Allowed reports whether userID is a live member of orgID and orgID is
	// entitled to f. An error is a refusal.
	Allowed(ctx context.Context, f featuregate.Feature, userID, orgID string) (bool, error)
}

// Clock is the time source; tests supply a fixed one.
type Clock interface {
	Now() time.Time
}

// Analytics runs product-analytics templates against control-plane's product
// events (internal/gtm/analytics). It is handed a query the Service already
// gated, validated (AnalyticsQuery.Validate) and resolved (no zero window or
// limit), and the org the run belongs to: it reads that org's product events
// only, never another org's, and never traces, logs or metrics.
//
// It builds every query itself from the template: a query never carries SQL,
// and names (events, the property) are emitted as escaped literals. Results
// are aggregates only, never a user id or any other identifier.
//
// ReadProductAnalytics passes three kinds of error through to the caller,
// message and all: one that wraps ErrAnalyticsFailed, one that wraps
// ErrAnalyticsUnavailable, and one that wraps a *ValidationError (the only
// ErrInvalidArgument that passes). An implementation MUST put only fixed
// text in those, its own wrappers and a ValidationError's Field and Reason
// included: never a cause's text, a host, a query or a value it read.
// Anything else, a bare svcerr.InvalidArgument included, is logged and
// becomes ErrAnalyticsFailed.
type Analytics interface {
	// Query runs q over orgID's product events, as userID: the actor the
	// Service admitted (a person, or the person an agent acts for), whose
	// own rights in orgID bound what the read may see.
	Query(ctx context.Context, userID, orgID string, q AnalyticsQuery) (AnalyticsResult, error)
}

// VerificationMethod is how a VERIFIED claim was verified, as stored
// (GtmVerificationMethod names); "" on a claim not verified, or verified
// before the method was recorded (by a person).
type VerificationMethod string

// VerificationMethod values.
const (
	// VerifiedByPerson is a person vouching for the claim.
	VerifiedByPerson VerificationMethod = "GTM_VERIFICATION_METHOD_PERSON"
	// VerifiedQuoteFound is the server finding the excerpt on the page at
	// the claim's source URL.
	VerifiedQuoteFound VerificationMethod = "GTM_VERIFICATION_METHOD_QUOTE_FOUND"
	// VerifiedCodePermalink is the server finding the excerpt in the file a
	// commit-pinned repo permalink names, at that commit.
	VerifiedCodePermalink VerificationMethod = "GTM_VERIFICATION_METHOD_CODE_PERMALINK"
)

// EvidenceChecker checks an agent's evidence for a fact itself
// (internal/gtm/evidence): it reads sourceURL, a public https page or a
// commit-pinned repo permalink, bounded in size and time and through the
// deployment's egress guard, and reports how it found excerpt there. It
// is called outside any transaction, only for an agent's verification.
//
// When excerpt is not there, or the source cannot be read, it returns an
// error wrapping ErrEvidenceNotFound whose CallerDetail (CallerDetailError)
// says why in fixed words the agent can act on: never the page's text, a
// header or a dependency's error. Any other error is logged and becomes
// ErrEvidenceNotFound with a generic reason.
type EvidenceChecker interface {
	CheckQuote(ctx context.Context, sourceURL, excerpt string) (VerificationMethod, error)
}

// Email sends one email through Gmail as the actor (internal/gtm/email). It
// is called only by SendItemEmail, for an approved item, with the actor the
// Service admitted.
//
// An implementation MUST fail closed, sending nothing, unless the run and
// the Gmail connection it would send through belong to actor.UserID and
// actor.OrgID: the run's recorded owner is actor.UserID and its org is
// actor.OrgID, and the connection (run.ConnectionID, or the owner's default)
// is that user's own. The credential is resolved from the run record
// (connauth), never from the message or the run fields alone.
type Email interface {
	// Send sends msg and returns Gmail's message id. An error that wraps
	// ErrEmailNotSent says the message certainly did not leave (a refused
	// run or connection, no connection, a request Gmail rejected); any
	// other error leaves the send in doubt, and the item is held until a
	// person resolves it. The error's text is logged, never shown.
	//
	// Send MUST return by ctx's deadline (EmailSendTimeout), abandoning any
	// request still running. ResolveInDoubtSend lets a person release a
	// hold once it is twice EmailSendTimeout old, on the premise that no
	// Send of it can still be running by then; a Send that outlives its
	// deadline could deliver after that release, and a new approval would
	// then send a second email. The hold's age is the Service clock's now
	// less the hold's updated_at, which the Service stamps from that same
	// clock, so every replica's clock must be within a small fraction of
	// EmailSendTimeout of true time (NTP-synced hosts are).
	//
	// It returns Gmail's message id and the thread the message went out in
	// (SendResult); a result with no message id is treated as in doubt.
	Send(ctx context.Context, actor Actor, run EmailRun, msg EmailMessage) (SendResult, error)
}

// Threads reads a Gmail thread through the actor's own connection, or one
// of their org's (connauth.NewMemberReads, read-only), never another
// person's. internal/gtm/email's ThreadReader implements it.
type Threads interface {
	// GetThread reads threadID through connectionID ("" is the actor's
	// default Gmail connection), each body cut to MaxThreadBodyChars. A
	// connection that is neither the actor's nor their org's, or none
	// usable, is ErrNoGmailAccount.
	GetThread(ctx context.Context, actor Actor, connectionID, threadID string) (GmailThread, error)
	// MessageThreadID reads the thread id of messageID (message.get
	// metadata), as GetThread reads.
	MessageThreadID(ctx context.Context, actor Actor, connectionID, messageID string) (string, error)
	// MessageRFC822ID reads the Message-ID header of messageID (message.get
	// metadata), as GetThread reads.
	MessageRFC822ID(ctx context.Context, actor Actor, connectionID, messageID string) (string, error)
}

// SendAs lists what the actor's own Gmail connection, or one of their org's,
// can send as (gmail/sendas.list@1, through connauth.NewMemberReads:
// read-only). internal/gtm/email's SendAsReader
// implements it.
type SendAs interface {
	// ListSendAs lists the addresses connectionID ("" is the actor's
	// default Gmail connection) can send as. A connection that is neither
	// the actor's nor their org's is ErrNoGmailAccount.
	ListSendAs(ctx context.Context, actor Actor, connectionID string) ([]SendAsAddress, error)
}

// SentHeaders is what SentHeadersReader reads back of a sent message.
type SentHeaders struct {
	// From is the From it went out with, a bare lower-cased address.
	From string
	// MessageID is its Message-ID header; "" when Gmail's copy has none.
	MessageID string
}

// SentHeadersReader reads back the headers a sent message went out with, as
// the mailbox recorded them, in one call. An Email that can implements it
// (internal/gtm/email's Gmail, by message.get metadata). SendItemEmail reads
// every sent message back with it, after SENT is recorded, through the
// send's own run and connection (the run-owner check Send makes, not a
// person's Threads read): it checks that an alias send was not rewritten to
// the primary address, and stores the Message-ID, so a follow-up in thread
// can reply to the message without anyone reading the thread from Gmail
// first. A read whose From cannot be told returns an error and, when Gmail
// returned one, the Message-ID still.
type SentHeadersReader interface {
	SentHeaders(ctx context.Context, actor Actor, run EmailRun, messageID string) (SentHeaders, error)
}

// Store is GTM's persistence, over the generated internal/store entities.
// NewStore is the implementation over the ORM.
//
// Every read and write is scoped to an org: a row of another org is absent.
// A missing row is ErrNotFound. Writes report a link to a row the org does
// not have as a *LinkError, a violated CHECK as a *ValidationError, and a
// claim text the org already holds as ErrClaimExists.
type Store interface {
	// InTx runs fn in one SERIALIZABLE transaction, re-run on a serialization
	// conflict: fn may run more than once and must do nothing outside the
	// database. Store calls with the ctx fn receives join it.
	InTx(ctx context.Context, fn func(ctx context.Context) error) error
	// WithBlogPublishLock serializes an org's rendering, hosting replacement and
	// bookkeeping across processes. It must never replay fn after an external write.
	WithBlogPublishLock(ctx context.Context, orgID string, fn func(context.Context) error) error
	// SnapshotBlogPost persists the exact text approved by this publication.
	SnapshotBlogPost(ctx context.Context, publication *store.GtmPublication, title, body string) error

	// ListCampaigns returns the campaigns f matches, newest first.
	ListCampaigns(ctx context.Context, f CampaignFilter) ([]*store.GtmCampaign, error)
	// GetCampaign returns orgID's campaign id.
	GetCampaign(ctx context.Context, orgID, id string) (*store.GtmCampaign, error)
	// CreateCampaign inserts row, assigning its ID when empty.
	CreateCampaign(ctx context.Context, row *store.GtmCampaign) error
	// UpdateCampaign is UpdateStrategy for a campaign.
	UpdateCampaign(ctx context.Context, row *store.GtmCampaign, expected int32) error
	// GetCampaignUTMKey returns the org's record of utm_campaign key: the
	// campaign that has, or had, it. ErrNotFound when no campaign has.
	GetCampaignUTMKey(ctx context.Context, orgID, key string) (*store.GtmCampaignUtmKey, error)
	// SetCampaignUTMKey assigns key to orgID's campaign campaignID while it
	// has none, without moving its revision (no person changed it), and
	// records the key (RecordCampaignUTMKey). A campaign that has a key by
	// then is ErrRevisionConflict.
	SetCampaignUTMKey(ctx context.Context, orgID, campaignID, key string, at time.Time) error
	// RecordCampaignUTMKey records that row's campaign has row's key; a key
	// already recorded is left as it is.
	RecordCampaignUTMKey(ctx context.Context, row *store.GtmCampaignUtmKey) error
	// ListCampaignUTMKeys returns every utm_campaign key orgID's campaign
	// has had, oldest first.
	ListCampaignUTMKeys(ctx context.Context, orgID, campaignID string) ([]string, error)

	// ListItems returns the items f matches: scheduled ones soonest first,
	// then the rest newest first.
	ListItems(ctx context.Context, f ItemFilter) ([]*store.GtmItem, error)
	// CountAttention counts orgID's work that waits on a person; a send is
	// in doubt when its hold was taken by heldBefore. Items notReviewers
	// review are not counted.
	CountAttention(ctx context.Context, orgID string, heldBefore time.Time, notReviewers []string) (Attention, error)
	// ReviewQueues returns, by reviewer ("" for none), what waits in
	// orgID, with the newest arrival of each and their first takeover,
	// whether or not those still wait.
	// A send is in doubt, and so arrives, doubtAfter its hold.
	ReviewQueues(ctx context.Context, orgID string, now time.Time, doubtAfter time.Duration) (map[string]ReviewQueue, error)
	// RecordArrival notes that itemID started waiting on reviewer ("" for
	// none) at at, unless a later time is noted.
	RecordArrival(ctx context.Context, orgID, itemID, reviewer string, at time.Time) error
	// RecordTakeover notes that reviewer took itemID over themselves at at,
	// which is no arrival; an arrival noted for them stays one.
	RecordTakeover(ctx context.Context, orgID, itemID, reviewer string, at time.Time) error
	// ListReviewers returns the ids that review any of orgID's items.
	ListReviewers(ctx context.Context, orgID string) ([]string, error)
	// GetItem returns orgID's item id.
	GetItem(ctx context.Context, orgID, id string) (*store.GtmItem, error)
	// HoldItemSend puts a send hold on an APPROVED, unheld item at revision:
	// approval_hash = hash and updated_at = at (the hold's time), WITHOUT
	// advancing the revision (the approval card's hash covers it). A
	// non-empty approval_hash on an item that is not SENT is a send in flight
	// or in doubt. A row not in that state is ErrRevisionConflict.
	HoldItemSend(ctx context.Context, orgID, id string, revision int32, hash string, at time.Time) error
	// ReleaseItemSend lifts the hold `hash` from an APPROVED item at
	// revision: approval_hash = '' and updated_at = at, and status = status
	// (APPROVED, or REVIEW for an auto-send that held it from REVIEW). With
	// invalidate it also advances the revision, so every card issued before
	// stops matching ApprovalHash. A row not in that state is
	// ErrRevisionConflict.
	ReleaseItemSend(ctx context.Context, orgID, id string, revision int32, hash string, at time.Time, invalidate bool, status ItemStatus) error
	// AutoHoldItemSend is HoldItemSend for an auto-send under a rule that
	// sends from review: a REVIEW or APPROVED, unheld item at revision
	// becomes APPROVED and held under hash, its revision unchanged (the hash
	// covers it). A row not in that state is ErrRevisionConflict.
	AutoHoldItemSend(ctx context.Context, orgID, id string, revision int32, hash string, at time.Time) error
	// RecordSendConnection writes the Gmail connection a held send goes out
	// on (gmail_connection_id, "" for the owner's default) on the item held
	// under hash, without moving its revision: the hold's transaction
	// records it, and SENT keeps it. An item not held under hash is
	// ErrRevisionConflict.
	RecordSendConnection(ctx context.Context, orgID, id, hash, connectionID string) error

	// GetAutoSettings returns orgID's approvals settings; an org with no row
	// gets the defaults (not paused, DefaultAutoHourlyCap, DefaultAutoDailyCap).
	GetAutoSettings(ctx context.Context, orgID string) (*store.GtmAutoSetting, error)
	// LockAutoSettings is GetAutoSettings holding the org's row lock (FOR
	// UPDATE, creating the row first) until the transaction ends: what every
	// auto-send of the org serializes on while it counts its caps.
	LockAutoSettings(ctx context.Context, orgID string) (*store.GtmAutoSetting, error)
	// PutAutoSettings writes row (insert or update).
	PutAutoSettings(ctx context.Context, row *store.GtmAutoSetting) error
	// ListAutoRules returns orgID's rules of kind ("" for all), oldest first.
	ListAutoRules(ctx context.Context, orgID string, kind AutoRuleKind) ([]*store.GtmAutoRule, error)
	// GetAutoRule returns orgID's rule id.
	GetAutoRule(ctx context.Context, orgID, id string) (*store.GtmAutoRule, error)
	// PauseAutoRule switches orgID's rule id off (enabled = false) and
	// records why (reason, naming item itemID) and when, moving its
	// revision and updated_at but not updated_by: the system paused it (an
	// auto-send it covered went out from another address than its alias).
	// It pauses the rule only while it is still at revision, the one the
	// send was claimed under: a rule a person has changed since (another
	// alias, another connection, turned back on) is theirs, and left as it
	// is. A missing rule, or one whose revision moved, is ErrNotFound.
	PauseAutoRule(ctx context.Context, orgID, id string, revision int32, at time.Time, itemID, reason string) error
	// RecordSentFrom writes the From a SENT item went out with as Gmail
	// recorded it, and a note about it, without moving its revision: the
	// read-back after the send, apart from the SENT record. An item that is
	// not SENT is ErrNotFound.
	RecordSentFrom(ctx context.Context, orgID, id, from, note string) error
	// CreateAutoRule inserts row, assigning its ID when empty.
	CreateAutoRule(ctx context.Context, row *store.GtmAutoRule) error
	// UpdateAutoRule is UpdateIdea for a rule (its kind is never written).
	UpdateAutoRule(ctx context.Context, row *store.GtmAutoRule, expected int32) error
	// DeleteAutoRule deletes orgID's rule id; a missing one is ErrNotFound.
	DeleteAutoRule(ctx context.Context, orgID, id string) error
	// ListSuppressions returns orgID's suppression list, by entry.
	ListSuppressions(ctx context.Context, orgID string, limit int) ([]*store.GtmSuppression, error)
	// AddSuppression inserts row; an entry already there is left as it is.
	AddSuppression(ctx context.Context, row *store.GtmSuppression) error
	// RemoveSuppression deletes orgID's entry; a missing one is ErrNotFound.
	RemoveSuppression(ctx context.Context, orgID, entry string) error
	// CreateAutoAction inserts an audit row, assigning its ID when empty.
	CreateAutoAction(ctx context.Context, row *store.GtmAutoAction) error
	// SettleAutoAction sets orgID's audit row id's outcome (and Gmail
	// message id when not "").
	SettleAutoAction(ctx context.Context, orgID, id string, outcome AutoActionOutcome, gmailMessageID string, at time.Time) error
	// ListAutoActions returns orgID's audit rows since, newest first.
	ListAutoActions(ctx context.Context, orgID string, since time.Time, limit int) ([]*store.GtmAutoAction, error)
	// CountAutoSends counts orgID's SEND audit rows since that may have sent
	// (every outcome but NOT_SENT).
	CountAutoSends(ctx context.Context, orgID string, since time.Time) (int, error)
	// PutAutoSendGrant writes row, replacing one for the same call.
	PutAutoSendGrant(ctx context.Context, row *store.GtmAutoSendGrant) error
	// GetAutoSendGrant returns the grant for orgID's run and call.
	GetAutoSendGrant(ctx context.Context, orgID, runID, toolCallID string) (*store.GtmAutoSendGrant, error)
	// PruneAutoSendGrants deletes at most limit of orgID's grants written
	// before before, and returns how many.
	PruneAutoSendGrants(ctx context.Context, orgID string, before time.Time, limit int) (int, error)
	// LatestAutoSend returns orgID's newest SEND audit row for item itemID
	// under contentHash (the hold's hash); ErrNotFound when none.
	LatestAutoSend(ctx context.Context, orgID, itemID, contentHash string) (*store.GtmAutoAction, error)
	// CreateItem inserts row, assigning its ID when empty.
	CreateItem(ctx context.Context, row *store.GtmItem) error
	// FindItemByIdempotencyKey returns orgID's item saved with key.
	FindItemByIdempotencyKey(ctx context.Context, orgID, key string) (*store.GtmItem, error)
	// UpdateItem is UpdateStrategy for an item.
	UpdateItem(ctx context.Context, row *store.GtmItem, expected int32) error

	// PutEmailMessages stores rows (their IDs set by the caller), each
	// skipped when the org already holds its Gmail message id: storing a
	// message again is a no-op, except that a stored row with no
	// rfc822_message_id takes the new row's. It returns how many rows it
	// wrote. A row for an item the org does not have is a *LinkError.
	PutEmailMessages(ctx context.Context, rows []*store.GtmEmailMessage) (int, error)
	// HeldEmailMessageIDs returns those of gmailIDs orgID holds a message
	// of, on any item.
	HeldEmailMessageIDs(ctx context.Context, orgID string, gmailIDs []string) ([]string, error)
	// ListEmailMessages returns orgID's item's stored messages, oldest
	// first: the newest limit of them (every one for limit 0).
	ListEmailMessages(ctx context.Context, orgID, itemID string, limit int) ([]*store.GtmEmailMessage, error)
	// ListThreadMessages returns the stored messages of every orgID item
	// sent in Gmail thread threadID, oldest first (by sent_at, then id):
	// the newest limit of them (every one for limit 0).
	ListThreadMessages(ctx context.Context, orgID, threadID string, limit int) ([]*store.GtmEmailMessage, error)
	// RecordMessageRFC822ID sets a stored message's rfc822_message_id
	// while it is ''; one already set is left.
	RecordMessageRFC822ID(ctx context.Context, orgID, gmailMessageID, rfc822ID string) error
	// RecordThreadID sets a SENT item's gmail_thread_id while it is '',
	// without moving its revision (a backfill); one already set is left.
	RecordThreadID(ctx context.Context, orgID, itemID, threadID string) error
	// ListSentItemsInThread returns orgID's SENT items in Gmail thread
	// threadID that sentBy sent, the earliest sent first.
	ListSentItemsInThread(ctx context.Context, orgID, threadID, sentBy string) ([]*store.GtmItem, error)
	// SetItemReplyState writes an item's needs_response and
	// last_inbound_at, without moving its revision.
	SetItemReplyState(ctx context.Context, orgID, itemID string, needsResponse bool, lastInboundAt *time.Time) error
	// DismissItemResponse records a person's "no response needed" on a
	// SENT item (response_dismissed_at and _by, needs_response false),
	// without moving its revision. An item that is not SENT is ErrNotFound.
	DismissItemResponse(ctx context.Context, orgID, itemID, by string, at time.Time) error

	// HoldPublication inserts row as a HELD publication (status HELD
	// whatever row says; its ID assigned when empty): the hold a publish
	// takes before it posts. An item or channel the org does not have is a
	// *LinkError. A live (HELD or PUBLISHED) publication of the same item to
	// the same channel is ErrRevisionConflict: the database holds at most
	// one, so a racing second press loses.
	HoldPublication(ctx context.Context, row *store.GtmPublication) error
	// RecordPublished moves orgID's publication id, HELD under hash, to
	// PUBLISHED with rec's post id, URL and time (updated_at = rec.At). With
	// rec.ResolvedBy it is a person's settlement of an in-doubt publish:
	// resolved_by is written and source becomes RESOLVED. A row not HELD
	// under hash is ErrRevisionConflict; a record the table refuses (a
	// direct publish without a post id) is a *ValidationError.
	RecordPublished(ctx context.Context, orgID, id, hash string, rec PublicationRecord) error
	// ReleasePublication moves orgID's publication id, HELD under hash, to
	// NOT_PUBLISHED with rel's failure code and settler (updated_at =
	// rel.At), freeing its item and channel for another publish. A row not
	// HELD under hash is ErrRevisionConflict.
	ReleasePublication(ctx context.Context, orgID, id, hash string, rel PublicationRelease) error
	// LivePublication returns orgID's HELD or PUBLISHED publication of item
	// itemID to channel channelID; ErrNotFound when none.
	LivePublication(ctx context.Context, orgID, itemID, channelID string) (*store.GtmPublication, error)
	// CreateShareLink inserts row (its ID and token hash set by the caller).
	CreateShareLink(ctx context.Context, row *store.GtmShareLink) error
	// GetShareLink returns orgID's share link id.
	GetShareLink(ctx context.Context, orgID, id string) (*store.GtmShareLink, error)
	// ShareLinkByTokenHash returns the share link whose token hashes to
	// hash, in any org; none is ErrNotFound.
	ShareLinkByTokenHash(ctx context.Context, hash string) (*store.GtmShareLink, error)
	// UpdateShareLink writes row's status, label, expiry, snapshot,
	// activation and revocation at revision expected
	// (ErrRevisionConflict otherwise), stamping revision expected+1.
	UpdateShareLink(ctx context.Context, row *store.GtmShareLink, expected int32) error
	// ListShareLinks returns the links f matches, newest first.
	ListShareLinks(ctx context.Context, f ShareLinkFilter) ([]*store.GtmShareLink, error)
	// RecordShareView records view on its ACTIVE link: counted moves the
	// link's view_count, first_viewed_at and last_viewed_at; the view row
	// is stored while the link has stored fewer than maxStored. first
	// reports that this was the link's first counted view.
	RecordShareView(ctx context.Context, view *store.GtmShareView, counted bool, maxStored int) (first bool, err error)
	// ListShareViews returns orgID's views of link linkID, newest first.
	ListShareViews(ctx context.Context, orgID, linkID string, limit, offset int) ([]*store.GtmShareView, error)
	// ListPublications returns orgID's publications of item itemID, every
	// channel and status, newest first: the newest limit of them (every one
	// for limit 0).
	ListPublications(ctx context.Context, orgID, itemID string, limit int) ([]*store.GtmPublication, error)

	// GetBlog returns orgID's hosted blog; ErrNotFound when none.
	GetBlog(ctx context.Context, orgID string) (*store.GtmBlog, error)
	// CreateBlog inserts orgID's blog; one that exists is
	// ErrRevisionConflict, a channel the org does not have a *LinkError.
	CreateBlog(ctx context.Context, row *store.GtmBlog) error
	// UpdateBlog writes the blog's settings at expected (its revision moves
	// on); ErrRevisionConflict when it is not at expected.
	UpdateBlog(ctx context.Context, row *store.GtmBlog, expected int32) error
	// BumpBlogContent moves orgID's blog's content_version on and answers
	// it.
	BumpBlogContent(ctx context.Context, orgID string, at time.Time) (int64, error)
	// RecordBlogPublish records a publish of the content at version: where
	// the site lives, published_version raised to version (never lowered,
	// never past content_version), and no publish error.
	RecordBlogPublish(ctx context.Context, orgID string, version int64, site BlogSite, at time.Time) error
	// RecordBlogPublishError records why the last publish did not go live.
	RecordBlogPublishError(ctx context.Context, orgID, code string, at time.Time) error
	// SetBlogAddress records site's hostname and custom domain, moving the
	// content on when either changed; changed reports a change.
	SetBlogAddress(ctx context.Context, orgID string, site BlogSite, at time.Time) (changed bool, err error)
	// ListBlogPosts returns orgID's PUBLISHED hosted blog posts and the held
	// ones named in also, with their items' text, newest first.
	ListBlogPosts(ctx context.Context, orgID string, also []string) ([]BlogPost, error)
	// BlogSlugTaken reports whether a live (HELD or PUBLISHED) post of
	// orgID's blog holds slug.
	BlogSlugTaken(ctx context.Context, orgID, slug string) (bool, error)
	// ListDueBlogHolds returns orgID's held blog posts whose publish_at is
	// at or before now.
	ListDueBlogHolds(ctx context.Context, orgID string, now time.Time) ([]*store.GtmPublication, error)
	// WithdrawPublication moves orgID's HELD or PUBLISHED publication id to
	// WITHDRAWN; ErrRevisionConflict when it is neither.
	WithdrawPublication(ctx context.Context, orgID, id string, at time.Time) error
	// ListBlogReady returns the APPROVED and SCHEDULED long posts on
	// channelID with no live publication there, soonest scheduled first, at
	// most limit.
	ListBlogReady(ctx context.Context, orgID, channelID string, limit int) ([]BlogReadyPost, error)

	// GetAdSpec returns orgID's ad id; ErrNotFound when none.
	GetAdSpec(ctx context.Context, orgID, id string) (*store.GtmAdSpec, error)
	// GetAdSpecByItem returns the ad of orgID's item; ErrNotFound when none.
	GetAdSpecByItem(ctx context.Context, orgID, itemID string) (*store.GtmAdSpec, error)
	// ListAdSpecs returns orgID's ads, newest first, of one campaign or one
	// item when named, at most limit.
	ListAdSpecs(ctx context.Context, orgID string, campaignID, itemID *string, limit int) ([]*store.GtmAdSpec, error)
	// ListAdSpecsToSync returns orgID's ads with a platform campaign whose
	// results a sync reads: PAUSED, UPDATING, ACTIVE or FAILED, and ENDED
	// ones updated since endedSince; all of them, however many.
	ListAdSpecsToSync(ctx context.Context, orgID string, endedSince time.Time) ([]*store.GtmAdSpec, error)
	// CreateAdSpec inserts an ad; one for the item already is
	// ErrRevisionConflict.
	CreateAdSpec(ctx context.Context, row *store.GtmAdSpec) error
	// UpdateAdSpec writes the ad at expected (its revision moves on);
	// ErrRevisionConflict when it moved.
	UpdateAdSpec(ctx context.Context, row *store.GtmAdSpec, expected int32) error
	// InsertAdAction records a press's calls before they are made.
	InsertAdAction(ctx context.Context, row *store.GtmAdAction) error
	// FinishAdAction records what the platform answered.
	FinishAdAction(ctx context.Context, orgID, id, result, errText string, at time.Time) error
	// ListAdActions returns every action recorded on the ad, oldest first.
	ListAdActions(ctx context.Context, orgID, adID string) ([]*store.GtmAdAction, error)
	// UpsertAdResults writes one ad's days, replacing the days it names.
	UpsertAdResults(ctx context.Context, rows []*store.GtmAdResult) error
	// AdSpendTotals sums each named ad's results over days in [from, to)
	// (either zero: unbounded).
	AdSpendTotals(ctx context.Context, orgID string, adIDs []string, from, to time.Time) (map[string]AdSpend, error)
	// AdDailySpend returns one ad's spend per day over [from, to), oldest
	// first.
	AdDailySpend(ctx context.Context, orgID, adID string, from, to time.Time) ([]*store.GtmAdResult, error)
	// GetAdCaps returns orgID's ad caps; ErrNotFound when none.
	GetAdCaps(ctx context.Context, orgID string) (*store.GtmAdCap, error)
	// PutAdCaps writes orgID's ad caps.
	PutAdCaps(ctx context.Context, row *store.GtmAdCap) error

	// GetPositioning returns orgID's positioning.
	GetPositioning(ctx context.Context, orgID string) (*store.GtmPositioning, error)
	// CreatePositioning inserts orgID's first positioning; one that exists is
	// ErrRevisionConflict.
	CreatePositioning(ctx context.Context, row *store.GtmPositioning) error
	// UpdatePositioning is UpdateStrategy for the positioning.
	UpdatePositioning(ctx context.Context, row *store.GtmPositioning, expected int32) error
	// CreatePositioningRevision records one revision of orgID's positioning;
	// one already recorded at that revision is ErrRevisionConflict.
	CreatePositioningRevision(ctx context.Context, row *store.GtmPositioningRevision) error
	// ListPositioningRevisions returns orgID's recorded revisions, newest
	// first.
	ListPositioningRevisions(ctx context.Context, orgID string, limit, offset int) ([]*store.GtmPositioningRevision, error)
	// GetPositioningRevision returns orgID's recorded revision; ErrNotFound
	// when it was never recorded.
	GetPositioningRevision(ctx context.Context, orgID string, revision int32) (*store.GtmPositioningRevision, error)
	// PrunePositioningRevisions deletes orgID's recorded revisions older
	// than its latest keep, except any a kept revision restored.
	PrunePositioningRevisions(ctx context.Context, orgID string, keep int) error

	// GetFirstPartySources returns orgID's first-party sources; ErrNotFound
	// when none are set.
	GetFirstPartySources(ctx context.Context, orgID string) (*store.GtmFirstPartySource, error)
	// CreateFirstPartySources inserts orgID's first row; one that exists is
	// ErrRevisionConflict.
	CreateFirstPartySources(ctx context.Context, row *store.GtmFirstPartySource) error
	// UpdateFirstPartySources is UpdateIdea for the first-party sources.
	UpdateFirstPartySources(ctx context.Context, row *store.GtmFirstPartySource, expected int32) error

	// ListClaims returns the claims f matches, newest first.
	ListClaims(ctx context.Context, f ClaimFilter) ([]*store.GtmClaim, error)
	// GetClaim returns orgID's claim id.
	GetClaim(ctx context.Context, orgID, id string) (*store.GtmClaim, error)
	// CreateClaim inserts row, assigning its ID when empty.
	CreateClaim(ctx context.Context, row *store.GtmClaim) error
	// UpdateClaim is UpdateStrategy for a claim; text and category are never
	// written.
	UpdateClaim(ctx context.Context, row *store.GtmClaim, expected int32) error

	// ListMetricSnapshots returns the metric snapshots f matches, latest
	// period first (pgstore_metrics.go).
	ListMetricSnapshots(ctx context.Context, f MetricSnapshotFilter) ([]*store.GtmMetricSnapshot, error)
	// GetMetricSnapshot returns orgID's metric snapshot id.
	GetMetricSnapshot(ctx context.Context, orgID, id string) (*store.GtmMetricSnapshot, error)
	// CreateMetricSnapshot inserts row, assigning its ID when empty. A live
	// value the org holds for the same metric and period is
	// ErrMetricSnapshotExists.
	CreateMetricSnapshot(ctx context.Context, row *store.GtmMetricSnapshot) error
	// UpdateMetricSnapshot is UpdateStrategy for a metric snapshot; its
	// metric and period are never written. Un-retiring onto a period that
	// has a live value is ErrMetricSnapshotExists.
	UpdateMetricSnapshot(ctx context.Context, row *store.GtmMetricSnapshot, expected int32) error

	// ListStrategies returns the strategies f matches, newest first.
	ListStrategies(ctx context.Context, f StrategyFilter) ([]*store.GtmStrategy, error)
	// GetStrategy returns orgID's strategy id.
	GetStrategy(ctx context.Context, orgID, id string) (*store.GtmStrategy, error)
	// CreateStrategy inserts row, assigning its ID when empty.
	CreateStrategy(ctx context.Context, row *store.GtmStrategy) error
	// UpdateStrategy writes row's mutable columns and revision expected+1
	// where the stored row is at expected; one that is not is
	// ErrRevisionConflict.
	UpdateStrategy(ctx context.Context, row *store.GtmStrategy, expected int32) error

	// ListChannels returns the channels f matches, by key.
	ListChannels(ctx context.Context, f ChannelFilter) ([]*store.GtmChannel, error)
	// CountChannels counts orgID's channels.
	CountChannels(ctx context.Context, orgID string) (int64, error)
	// GetChannel returns orgID's channel id.
	GetChannel(ctx context.Context, orgID, id string) (*store.GtmChannel, error)
	// SeedChannels inserts rows, each skipped when its org already holds its
	// key (ON CONFLICT (org_id, key) DO NOTHING).
	SeedChannels(ctx context.Context, rows []*store.GtmChannel) error
	// CreateChannel inserts row; a key the org holds is ErrChannelExists.
	CreateChannel(ctx context.Context, row *store.GtmChannel) error
	// UpdateChannel is UpdateStrategy for a channel (its key is never written).
	UpdateChannel(ctx context.Context, row *store.GtmChannel, expected int32) error

	// CampaignItemCounts counts orgID's campaign's items by channel, format
	// and status: every item, not a page.
	CampaignItemCounts(ctx context.Context, orgID, campaignID string) ([]ItemCount, error)

	// ListAssets returns the assets f matches, newest first.
	ListAssets(ctx context.Context, f AssetFilter) ([]*store.GtmAsset, error)
	// GetAsset returns orgID's asset id.
	GetAsset(ctx context.Context, orgID, id string) (*store.GtmAsset, error)
	// SumAssetBytes is the size of orgID's READY assets and of its PENDING
	// ones created after pendingAfter (those not yet expired).
	SumAssetBytes(ctx context.Context, orgID string, pendingAfter time.Time) (int64, error)
	// ListExpiredAssets returns up to limit of orgID's PENDING assets
	// created at or before createdBefore, oldest first.
	ListExpiredAssets(ctx context.Context, orgID string, createdBefore time.Time, limit int) ([]*store.GtmAsset, error)
	// CreateAsset inserts row (its ID and object key set by the caller).
	CreateAsset(ctx context.Context, row *store.GtmAsset) error
	// MarkAssetReady makes a PENDING asset created after createdAfter READY
	// with its checked type, size and sha256; any other (not PENDING, or
	// expired) is ErrAssetNotPending.
	MarkAssetReady(ctx context.Context, orgID, id, contentType string, size int64, sha256 string, createdAfter time.Time) error
	// DeletePendingAsset removes orgID's asset id only while it is PENDING
	// and, when createdBefore is not zero, created at or before it; it
	// reports whether it did.
	DeletePendingAsset(ctx context.Context, orgID, id string, createdBefore time.Time) (bool, error)
	// DeleteAsset removes orgID's asset id; a missing one is not an error.
	DeleteAsset(ctx context.Context, orgID, id string) error

	// ListCampaignWorkflows returns orgID's campaign's links, oldest first
	// (at most MaxCampaignWorkflows).
	ListCampaignWorkflows(ctx context.Context, orgID, campaignID string) ([]*store.GtmCampaignWorkflow, error)
	// ListWorkflowLinks returns orgID's links of every campaign with each
	// campaign's name, newest first, at most limit.
	ListWorkflowLinks(ctx context.Context, orgID string, limit int) ([]WorkflowLink, error)
	// CampaignNames returns the names of orgID's campaigns among ids, by id.
	CampaignNames(ctx context.Context, orgID string, ids []string) (map[string]string, error)
	// CountCampaignWorkflows counts orgID's campaign's links.
	CountCampaignWorkflows(ctx context.Context, orgID, campaignID string) (int64, error)
	// GetCampaignWorkflow returns the link of workflowID to orgID's campaign.
	GetCampaignWorkflow(ctx context.Context, orgID, campaignID, workflowID string) (*store.GtmCampaignWorkflow, error)
	// CreateCampaignWorkflow inserts row; a campaign the org does not have
	// is a *LinkError.
	CreateCampaignWorkflow(ctx context.Context, row *store.GtmCampaignWorkflow) error
	// DeleteCampaignWorkflow removes a link and reports whether it did.
	DeleteCampaignWorkflow(ctx context.Context, orgID, campaignID, workflowID string) (bool, error)
	// ListWorkflowTemplates returns orgID's workflow templates by key.
	ListWorkflowTemplates(ctx context.Context, orgID string) ([]*store.GtmWorkflowTemplate, error)
	// GetWorkflowTemplate returns orgID's template id.
	GetWorkflowTemplate(ctx context.Context, orgID, id string) (*store.GtmWorkflowTemplate, error)
	// GetWorkflowTemplateByKey returns orgID's template with key.
	GetWorkflowTemplateByKey(ctx context.Context, orgID, key string) (*store.GtmWorkflowTemplate, error)
	// SeedWorkflowTemplates inserts rows, each skipped when its org already
	// holds its key.
	SeedWorkflowTemplates(ctx context.Context, rows []*store.GtmWorkflowTemplate) error
	// RefreshSeededWorkflowTemplate rewrites the seeded content of row's key
	// while the stored row is still SEED and of an older seed_version.
	RefreshSeededWorkflowTemplate(ctx context.Context, row *store.GtmWorkflowTemplate) error
	// CreateWorkflowTemplate inserts row; a key the org holds is
	// ErrWorkflowTemplateExists.
	CreateWorkflowTemplate(ctx context.Context, row *store.GtmWorkflowTemplate) error
	// UpdateWorkflowTemplate is UpdateIdea for a template (its key is never
	// written).
	UpdateWorkflowTemplate(ctx context.Context, row *store.GtmWorkflowTemplate, expected int32) error

	// ListCampaignTemplates returns up to limit of orgID's templates, by key.
	ListCampaignTemplates(ctx context.Context, orgID string, limit int) ([]*store.GtmCampaignTemplate, error)
	// CountCampaignTemplates counts orgID's templates.
	CountCampaignTemplates(ctx context.Context, orgID string) (int64, error)
	// GetCampaignTemplateByKey returns orgID's template key.
	GetCampaignTemplateByKey(ctx context.Context, orgID, key string) (*store.GtmCampaignTemplate, error)
	// SeedCampaignTemplates inserts rows, each skipped when its org already
	// holds its key (ON CONFLICT (org_id, key) DO NOTHING).
	SeedCampaignTemplates(ctx context.Context, rows []*store.GtmCampaignTemplate) error
	// CreateCampaignTemplate inserts row; a key the org holds is
	// ErrRevisionConflict.
	CreateCampaignTemplate(ctx context.Context, row *store.GtmCampaignTemplate) error
	// UpdateCampaignTemplate is UpdateIdea for a template (its key is never
	// written).
	UpdateCampaignTemplate(ctx context.Context, row *store.GtmCampaignTemplate, expected int32) error
	// ListCampaignSteps returns orgID's campaign's steps, by position.
	ListCampaignSteps(ctx context.Context, orgID, campaignID string) ([]*store.GtmCampaignStep, error)
	// CountCampaignSteps counts orgID's campaign's steps.
	CountCampaignSteps(ctx context.Context, orgID, campaignID string) (int64, error)
	// GetCampaignStep returns orgID's step id.
	GetCampaignStep(ctx context.Context, orgID, id string) (*store.GtmCampaignStep, error)
	// CreateCampaignSteps inserts rows (their IDs set by the caller).
	CreateCampaignSteps(ctx context.Context, rows []*store.GtmCampaignStep) error
	// UpdateCampaignStep is UpdateIdea for a step (its campaign is never
	// written).
	UpdateCampaignStep(ctx context.Context, row *store.GtmCampaignStep, expected int32) error

	// ListAccounts returns the accounts f matches, newest first.
	ListAccounts(ctx context.Context, f AccountFilter) ([]*store.GtmAccount, error)
	// GetAccount returns orgID's account id.
	GetAccount(ctx context.Context, orgID, id string) (*store.GtmAccount, error)
	// GetAccountsByID returns those of ids that are orgID's accounts.
	GetAccountsByID(ctx context.Context, orgID string, ids []string) ([]*store.GtmAccount, error)
	// GetContactsByID returns those of ids that are orgID's contacts.
	GetContactsByID(ctx context.Context, orgID string, ids []string) ([]*store.GtmContact, error)
	// GetAccountByDomain returns orgID's account with domain.
	GetAccountByDomain(ctx context.Context, orgID, domain string) (*store.GtmAccount, error)
	// FindAccountByName returns orgID's oldest account with no domain whose
	// name is name, trimmed and case-insensitively.
	FindAccountByName(ctx context.Context, orgID, name string) (*store.GtmAccount, error)
	// CreateAccount inserts row (its ID set by the caller); a domain the org
	// holds is ErrAccountExists.
	CreateAccount(ctx context.Context, row *store.GtmAccount) error
	// UpdateAccount is UpdateIdea for an account.
	UpdateAccount(ctx context.Context, row *store.GtmAccount, expected int32) error
	// ListContacts returns the contacts f matches, newest first.
	ListContacts(ctx context.Context, f ContactFilter) ([]*store.GtmContact, error)
	// GetContact returns orgID's contact id.
	GetContact(ctx context.Context, orgID, id string) (*store.GtmContact, error)
	// GetContactByEmail returns orgID's contact with email.
	GetContactByEmail(ctx context.Context, orgID, email string) (*store.GtmContact, error)
	// FindContactBySourceRef returns orgID's oldest contact from source
	// with ref.
	FindContactBySourceRef(ctx context.Context, orgID string, source ProspectSource, ref string) (*store.GtmContact, error)
	// FindContactByName returns orgID's oldest contact at accountID ("" for
	// none) whose name is name, trimmed and case-insensitively.
	FindContactByName(ctx context.Context, orgID, accountID, name string) (*store.GtmContact, error)
	// CreateContact inserts row (its ID set by the caller); an address the
	// org holds is ErrContactExists.
	CreateContact(ctx context.Context, row *store.GtmContact) error
	// UpdateContact is UpdateIdea for a contact.
	UpdateContact(ctx context.Context, row *store.GtmContact, expected int32) error
	// StoredContactSourceRefs returns those of refs orgID holds a contact
	// of from source (a marked duplicate included).
	StoredContactSourceRefs(ctx context.Context, orgID string, source ProspectSource, refs []string) ([]string, error)

	// GetWorkAttempts returns orgID's rows in workflowKey's ledger for
	// those of ids of kind it has.
	GetWorkAttempts(ctx context.Context, orgID, workflowKey string, kind WorkSubjectKind, ids []string) ([]*store.GtmWorkAttempt, error)
	// ListSubjectWorkAttempts returns every ledger's rows for those of ids
	// of kind, by subject then workflow key.
	ListSubjectWorkAttempts(ctx context.Context, orgID string, kind WorkSubjectKind, ids []string) ([]*store.GtmWorkAttempt, error)
	// PutWorkAttempt inserts or replaces row (by its key).
	PutWorkAttempt(ctx context.Context, row *store.GtmWorkAttempt) error
	// DeleteWorkAttempt deletes one ledger row; a missing one is
	// ErrNotFound.
	DeleteWorkAttempt(ctx context.Context, orgID, workflowKey string, kind WorkSubjectKind, subjectID string) error
	// DeleteSubjectWorkAttempts deletes a subject's rows in every ledger.
	DeleteSubjectWorkAttempts(ctx context.Context, orgID string, kind WorkSubjectKind, subjectID string) error
	// DeleteContact deletes orgID's contact id with its campaign rows, and
	// unlinks its items; a missing one is ErrNotFound.
	DeleteContact(ctx context.Context, orgID, id string) error
	// GetCampaignContact returns contactID's row in orgID's campaignID.
	GetCampaignContact(ctx context.Context, orgID, campaignID, contactID string) (*store.GtmCampaignContact, error)
	// ListCampaignContacts returns the rows of contactIDs in orgID's
	// campaignID.
	ListCampaignContacts(ctx context.Context, orgID, campaignID string, contactIDs []string) ([]*store.GtmCampaignContact, error)
	// CreateCampaignContact inserts row; a contact already in the campaign
	// is ErrRevisionConflict.
	CreateCampaignContact(ctx context.Context, row *store.GtmCampaignContact) error
	// UpdateCampaignContact is UpdateIdea for a campaign contact.
	UpdateCampaignContact(ctx context.Context, row *store.GtmCampaignContact, expected int32) error
	// CampaignContactCounts counts orgID's campaign's contacts by status.
	CampaignContactCounts(ctx context.Context, orgID, campaignID string) ([]ContactCount, error)
	// ListStyleGuides returns up to limit of orgID's guides, of scope ("":
	// every scope).
	ListStyleGuides(ctx context.Context, orgID string, scope StyleScope, limit int) ([]*store.GtmStyleGuide, error)
	// GetStyleGuide returns orgID's guide for (scope, ref).
	GetStyleGuide(ctx context.Context, orgID string, scope StyleScope, ref string) (*store.GtmStyleGuide, error)
	// CreateStyleGuide inserts row; a scope the org holds a guide for is
	// ErrRevisionConflict.
	CreateStyleGuide(ctx context.Context, row *store.GtmStyleGuide) error
	// UpdateStyleGuide is UpdateIdea for a guide (only its text and who
	// wrote it are written).
	UpdateStyleGuide(ctx context.Context, row *store.GtmStyleGuide, expected int32) error
	// ListAngles returns up to limit of orgID's angles in status ("": any),
	// by key.
	ListAngles(ctx context.Context, orgID string, status AngleStatus, limit int) ([]*store.GtmAngle, error)
	// CountAngles counts orgID's angles.
	CountAngles(ctx context.Context, orgID string) (int64, error)
	// GetAngle returns orgID's angle id.
	GetAngle(ctx context.Context, orgID, id string) (*store.GtmAngle, error)
	// CreateAngle inserts row; a key the org holds is ErrAngleExists.
	CreateAngle(ctx context.Context, row *store.GtmAngle) error
	// UpdateAngle is UpdateIdea for an angle (its key is never written).
	UpdateAngle(ctx context.Context, row *store.GtmAngle, expected int32) error
	// ListAngleClaims returns orgID's proof links of angleIDs, by angle and
	// position.
	ListAngleClaims(ctx context.Context, orgID string, angleIDs []string) ([]*store.GtmAngleClaim, error)
	// ReplaceAngleClaims makes rows angleID's proof links, whole; a claim
	// the org does not hold is a *LinkError.
	ReplaceAngleClaims(ctx context.Context, orgID, angleID string, rows []*store.GtmAngleClaim) error
	// ListClaimsByID returns orgID's claims among ids (any order; a missing
	// one is left out).
	ListClaimsByID(ctx context.Context, orgID string, ids []string) ([]*store.GtmClaim, error)
	// GetCampaignAngle returns orgID's campaign's angle pick for segment
	// ("" is the default).
	GetCampaignAngle(ctx context.Context, orgID, campaignID, segment string) (*store.GtmCampaignAngle, error)
	// CreateCampaignAngle inserts row; a (campaign, segment) the org already
	// holds a pick for is ErrRevisionConflict.
	CreateCampaignAngle(ctx context.Context, row *store.GtmCampaignAngle) error
	// UpdateCampaignAngle points row's pick at row.AngleID if it is still
	// at revision expected (ErrRevisionConflict otherwise).
	UpdateCampaignAngle(ctx context.Context, row *store.GtmCampaignAngle, expected int32) error
	// DeleteCampaignAngle removes the (campaign, segment) pick if it is
	// still at revision expected (ErrRevisionConflict otherwise).
	DeleteCampaignAngle(ctx context.Context, orgID, campaignID, segment string, expected int32) error
	// CreateDraftFeedback inserts row; an item, campaign, channel or angle
	// the org does not hold is a *LinkError.
	CreateDraftFeedback(ctx context.Context, row *store.GtmDraftFeedback) error
	// ListDraftFeedbackReasons returns orgID's newest feedback rows that
	// carry a reason, at most limit, in campaignID ("" for any).
	ListDraftFeedbackReasons(ctx context.Context, orgID, campaignID string, limit int) ([]*store.GtmDraftFeedback, error)

	// CreateCRMOutbox inserts an outbox row (its ID set by the caller).
	CreateCRMOutbox(ctx context.Context, row *store.GtmCrmOutbox) error
	// ListCRMOutbox returns orgID's rows in status, oldest first.
	ListCRMOutbox(ctx context.Context, orgID string, status CRMOutboxStatus, limit, offset int) ([]*store.GtmCrmOutbox, error)
	// GetCRMOutbox returns orgID's row id.
	GetCRMOutbox(ctx context.Context, orgID, id string) (*store.GtmCrmOutbox, error)
	// SettleCRMOutbox writes row's status, attempts, error, CRM ref,
	// skipped_by and done_at while the stored row is still in status from at attempts
	// (ErrRevisionConflict otherwise).
	SettleCRMOutbox(ctx context.Context, row *store.GtmCrmOutbox, from CRMOutboxStatus, attempts int32) error
	// HasPendingCRMOutbox reports whether orgID holds a PENDING row of kind
	// for contactID.
	HasPendingCRMOutbox(ctx context.Context, orgID string, kind CRMOutboxKind, contactID string) (bool, error)
	// ListCRMOutboxFor returns orgID's rows in status linked to contactID,
	// or (contactID "") to accountID or one of its contacts, oldest first,
	// at most limit.
	ListCRMOutboxFor(ctx context.Context, orgID string, status CRMOutboxStatus, contactID, accountID string, limit int) ([]*store.GtmCrmOutbox, error)
	// SetContactCRMID and SetAccountCRMID record a CRM record id, writing
	// no revision.
	SetContactCRMID(ctx context.Context, orgID, id, system, crmID string) error
	SetAccountCRMID(ctx context.Context, orgID, id, system, crmID string) error
	// ListCRMConnectors returns orgID's connectors by name.
	ListCRMConnectors(ctx context.Context, orgID string) ([]*store.GtmCrmConnector, error)
	// GetCRMConnector returns orgID's connector id.
	GetCRMConnector(ctx context.Context, orgID, id string) (*store.GtmCrmConnector, error)
	// GetEnabledCRMConnector returns orgID's enabled connector
	// (ErrNotFound: none).
	GetEnabledCRMConnector(ctx context.Context, orgID string) (*store.GtmCrmConnector, error)
	// SeedCRMConnector inserts a seeded connector unless the org holds its
	// seed key or name.
	SeedCRMConnector(ctx context.Context, row *store.GtmCrmConnector) error
	// RefreshSeededCRMConnector rewrites a SEED row of an older version.
	RefreshSeededCRMConnector(ctx context.Context, row *store.GtmCrmConnector) error
	// CreateCRMConnector inserts row; a name the org holds is
	// ErrCRMConnectorExists.
	CreateCRMConnector(ctx context.Context, row *store.GtmCrmConnector) error
	// UpdateCRMConnector is UpdateIdea for a connector.
	UpdateCRMConnector(ctx context.Context, row *store.GtmCrmConnector, expected int32) error
	// DisableOtherCRMConnectors disables orgID's connectors but keepID.
	DisableOtherCRMConnectors(ctx context.Context, orgID, keepID string) error
	// SetCRMConnectorSetupState writes orgID's connector id's setup_state,
	// with no revision (ErrNotFound: no such connector).
	SetCRMConnectorSetupState(ctx context.Context, orgID, id string, state json.RawMessage) error
	// GetOrgSettings returns orgID's settings (ErrNotFound: none saved).
	GetOrgSettings(ctx context.Context, orgID string) (*store.GtmOrgSetting, error)
	// PutOrgSettings inserts (expected 0) or rewrites at revision expected;
	// ErrRevisionConflict otherwise.
	PutOrgSettings(ctx context.Context, row *store.GtmOrgSetting, expected int32) error
	// PutEventPreferences writes row's event preferences (the event_*
	// columns) and updated_by on orgID's settings row, as PutOrgSettings
	// does: insert at expected 0 (the other settings their defaults), else
	// rewrite at revision expected, moving the row's one revision. The
	// other settings are never written.
	PutEventPreferences(ctx context.Context, row *store.GtmOrgSetting, expected int32) error

	// Events (pgstore_events.go). ListEvents returns the events f
	// matches, by first day, then name, then id.
	ListEvents(ctx context.Context, f EventFilter) ([]*store.GtmEvent, error)
	// GetEvent returns orgID's event id.
	GetEvent(ctx context.Context, orgID, id string) (*store.GtmEvent, error)
	// GetEventsByID returns those of ids that are orgID's events.
	GetEventsByID(ctx context.Context, orgID string, ids []string) ([]*store.GtmEvent, error)
	// FindEventBySourceRef returns orgID's event from kind with ref.
	FindEventBySourceRef(ctx context.Context, orgID string, kind EventSourceKind, ref string) (*store.GtmEvent, error)
	// FindEventByNameDay returns orgID's event named name (trimmed,
	// white space collapsed, case-insensitively) whose first day is day's.
	FindEventByNameDay(ctx context.Context, orgID, name string, day time.Time) (*store.GtmEvent, error)
	// CreateEvent inserts row, assigning its ID when empty. One the org
	// holds (the same name on the same first day, or the same record of
	// the same source) is ErrEventExists; a campaign or source the org does
	// not have is a *LinkError.
	CreateEvent(ctx context.Context, row *store.GtmEvent) error
	// UpdateEvent is UpdateStrategy for an event (its source kind, ref
	// and creator are never written); a rename onto another event's name
	// and day is ErrEventExists.
	UpdateEvent(ctx context.Context, row *store.GtmEvent, expected int32) error
	// DeleteEvent deletes orgID's event id with its contact links, and
	// unlinks its items; a missing one is ErrNotFound.
	DeleteEvent(ctx context.Context, orgID, id string) error
	// ListEventContacts returns the event contacts f matches.
	ListEventContacts(ctx context.Context, f EventContactFilter) ([]*store.GtmEventContact, error)
	// GetEventContact returns contactID's link to orgID's eventID.
	GetEventContact(ctx context.Context, orgID, eventID, contactID string) (*store.GtmEventContact, error)
	// CreateEventContact inserts row; a contact already linked to the
	// event is ErrRevisionConflict, and an event, contact or item the org
	// does not have a *LinkError.
	CreateEventContact(ctx context.Context, row *store.GtmEventContact) error
	// UpdateEventContact writes row's role, note, follow-up item and
	// updated_by at revision expected (ErrRevisionConflict otherwise).
	UpdateEventContact(ctx context.Context, row *store.GtmEventContact, expected int32) error
	// DeleteEventContact removes contactID's link to orgID's eventID and
	// reports whether it did.
	DeleteEventContact(ctx context.Context, orgID, eventID, contactID string) (bool, error)
	// ListEventSources returns orgID's event sources, oldest first.
	ListEventSources(ctx context.Context, orgID string) ([]*store.GtmEventSource, error)
	// GetEventSource returns orgID's event source id.
	GetEventSource(ctx context.Context, orgID, id string) (*store.GtmEventSource, error)
	// CountEventSources counts orgID's event sources.
	CountEventSources(ctx context.Context, orgID string) (int64, error)
	// SeedEventSources inserts rows (their IDs set by the caller), each
	// skipped when its org already reads its URL.
	SeedEventSources(ctx context.Context, rows []*store.GtmEventSource) error
	// CreateEventSource inserts row (its ID set by the caller); a URL the
	// org reads is ErrEventSourceExists.
	CreateEventSource(ctx context.Context, row *store.GtmEventSource) error
	// UpdateEventSource writes row's kind, URL, label, enabled and
	// updated_by at revision expected (ErrRevisionConflict otherwise); a
	// URL the org reads in another source is ErrEventSourceExists.
	UpdateEventSource(ctx context.Context, row *store.GtmEventSource, expected int32) error
	// RecordEventSourceRead writes the finder's read of orgID's source id
	// (last_read_at, last_count, last_error), writing no revision; a
	// missing one is ErrNotFound.
	RecordEventSourceRead(ctx context.Context, orgID, id string, read EventSourceRead) error
	// DeleteEventSource deletes orgID's source id, unlinking its events; a
	// missing one is ErrNotFound.
	DeleteEventSource(ctx context.Context, orgID, id string) error

	// Signals (pgstore_signals.go). ListSignalMonitors returns orgID's
	// monitors in one of statuses (any, when none), oldest first.
	ListSignalMonitors(ctx context.Context, orgID string, statuses []SignalMonitorStatus) ([]*store.GtmSignalMonitor, error)
	// CountSignalMonitors counts orgID's monitors.
	CountSignalMonitors(ctx context.Context, orgID string) (int64, error)
	// GetSignalMonitor returns orgID's monitor id.
	GetSignalMonitor(ctx context.Context, orgID, id string) (*store.GtmSignalMonitor, error)
	// CreateSignalMonitor inserts row (its ID set by the caller); a
	// campaign the org does not have is a *LinkError.
	CreateSignalMonitor(ctx context.Context, row *store.GtmSignalMonitor) error
	// UpdateSignalMonitor is UpdateStrategy for a monitor.
	UpdateSignalMonitor(ctx context.Context, row *store.GtmSignalMonitor, expected int32) error
	// DeleteSignalMonitor deletes orgID's monitor id, unlinking its
	// signals; a missing one is ErrNotFound.
	DeleteSignalMonitor(ctx context.Context, orgID, id string) error
	// ListSignals returns the signals f matches.
	ListSignals(ctx context.Context, f SignalFilter) ([]*store.GtmSignal, error)
	// CountSignals counts orgID's signals in status.
	CountSignals(ctx context.Context, orgID string, status SignalStatus) (int64, error)
	// GetSignal returns orgID's signal id.
	GetSignal(ctx context.Context, orgID, id string) (*store.GtmSignal, error)
	// FindSignal returns orgID's signal from source with externalID.
	FindSignal(ctx context.Context, orgID string, source SignalSource, externalID string) (*store.GtmSignal, error)
	// StoredSignalIDs returns those of externalIDs orgID has a signal for
	// from source.
	StoredSignalIDs(ctx context.Context, orgID string, source SignalSource, externalIDs []string) ([]string, error)
	// InsertSignals inserts rows (their IDs set by the caller) in one
	// statement, skipping each the org already has from its source (the
	// unique index), and returns the IDs it inserted. A monitor, contact or
	// item the org does not have is a *LinkError.
	InsertSignals(ctx context.Context, rows []*store.GtmSignal) ([]string, error)
	// UpdateSignal writes row's status, reply URL, decision, dismiss
	// reason and links at revision expected, moving it on; a row that moved
	// on is ErrRevisionConflict.
	UpdateSignal(ctx context.Context, row *store.GtmSignal, expected int32) error
	// MarkSignalsDigested stamps digested_at on those of orgID's ids not
	// stamped yet, writing no revision, and returns how many it stamped.
	MarkSignalsDigested(ctx context.Context, orgID string, ids []string, at time.Time) (int64, error)
	// SweepSignals applies the retention rules to orgID's signals as of
	// now (SignalBelowThresholdTTL, SignalDismissedTextTTL, SignalNewTTL).
	SweepSignals(ctx context.Context, orgID string, now time.Time) (SignalSweep, error)
}

// Deps are the service's collaborators.
type Deps struct {
	// Store is the persistence (NewStore over the ORM).
	Store Store
	// Gate decides GTM entitlement (featuregate.Gate).
	Gate Gate
	// Clock is the time source; nil is the wall clock.
	// forge:optional-dep
	Clock Clock
	// Analytics runs product-analytics templates; nil means analytics is not
	// configured, and ReadProductAnalytics is ErrUnavailable.
	// forge:optional-dep
	Analytics Analytics
	// Email sends approved emails; nil means email is not configured, and
	// SendItemEmail is ErrUnavailable.
	// forge:optional-dep
	Email Email
	// Connections computes channels' connection_state; nil is UNKNOWN.
	// forge:optional-dep
	Connections Connections
	// Assets holds asset bytes; nil means assets are not configured, and
	// every byte-touching asset method is ErrAssetsUnavailable.
	// forge:optional-dep
	Assets AssetStore
	// Attachments reads chat attachments; nil makes AttachFromAttachment
	// ErrAttachmentsUnavailable.
	// forge:optional-dep
	Attachments Attachments
	// SendAs lists a person's Gmail send-as addresses; nil makes
	// ListGmailSendAs ErrSendAsUnavailable.
	// forge:optional-dep
	SendAs SendAs
	// Cfg is the GTM config block. Its send_as_alias_enabled
	// (GTM_SEND_AS_ALIAS_ENABLED, on by default in the config) lets a
	// person set a send-as alias on a channel or an auto-send rule. Off (an
	// operator's choice), setting one is ErrSendAsAliasesOff. Clearing one,
	// and sending as one already set, work either way. nil is off.
	// forge:optional-dep
	Cfg *configv1.GtmConfig
	// Threads reads a sent email's Gmail thread as its sender; nil leaves
	// GetItemThread with the stored copy only (a refresh says it is not
	// available here).
	// forge:optional-dep
	Threads Threads
	// BriefLimits is what the drafting brief shows of the org's sending
	// limits; nil leaves them out of the brief.
	// forge:optional-dep
	BriefLimits BriefLimits
	// Workflows reads and assigns saved workflows for linking; nil makes
	// LinkCampaignWorkflow ErrWorkflowsUnavailable and lists the links
	// without their workflows' names.
	// forge:optional-dep
	Workflows WorkflowCatalog
	// Triggers reads linked workflows' activations; nil lists the links
	// with no activity.
	// forge:optional-dep
	Triggers TriggerStatus
	// Pools names a template's default machine pool; nil leaves it unnamed.
	// forge:optional-dep
	Pools MachinePools
	// Tools says which agent tools are registered; nil reports every
	// workflow template available.
	// forge:optional-dep
	Tools ToolCatalog
	// ShareNotices tells a share link's creator of its first open (the
	// Inbox notice); nil records the open only.
	// forge:optional-dep
	ShareNotices ShareNotices
	// BlogHost publishes the org's hosted blog site (control-plane); nil
	// means this deployment cannot host a blog, and every blog write is
	// ErrBlogUnavailable.
	// forge:optional-dep
	BlogHost BlogHost
	// Evidence checks an agent's evidence for a fact itself; nil means an
	// agent cannot verify a fact (ErrEvidenceUnavailable), and a person
	// still can.
	// forge:optional-dep
	Evidence EvidenceChecker
	// Ads makes ads' calls to their platforms through the org's Cogny
	// connection; nil means this server makes none, and every press and
	// sync is ErrAdsUnavailable (drafts still save).
	// forge:optional-dep
	Ads AdCalls
	// Admins decides who is an org owner or admin (Activate, SetAdCaps);
	// nil refuses both.
	// forge:optional-dep
	Admins OrgAdmins
	// Mailboxes names the mailbox a send goes out from; nil makes ItemSender
	// say it cannot tell.
	// forge:optional-dep
	Mailboxes Mailboxes
	// Inbox tells a reviewer's open apps that what waits on them changed;
	// nil tells nobody (they see it at their next read).
	// forge:optional-dep
	Inbox InboxUpdates
	// Members says who is still in the org, for an item's reviewer; nil
	// answers ErrMembersUnavailable for anyone but the actor.
	// forge:optional-dep
	Members Members
}
