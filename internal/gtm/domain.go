// Copyright (c) 2026 Reliant Labs

package gtm

import "time"

// Enum values are the GtmService proto enum value NAMES, which is also what
// the gtm_* tables store ('GTM_IDEA_STATUS_PROPOSED'). The empty string is
// "unset": a filter that matches anything, or a field left alone.

// CampaignStatus is a campaign's lifecycle state.
type CampaignStatus string

// CampaignStatus values.
const (
	CampaignDraft    CampaignStatus = "GTM_CAMPAIGN_STATUS_DRAFT"
	CampaignActive   CampaignStatus = "GTM_CAMPAIGN_STATUS_ACTIVE"
	CampaignDone     CampaignStatus = "GTM_CAMPAIGN_STATUS_DONE"
	CampaignArchived CampaignStatus = "GTM_CAMPAIGN_STATUS_ARCHIVED"
)

// ItemStatus is where an item is. SENT is written only by the email path.
type ItemStatus string

// ItemStatus values.
const (
	ItemDraft     ItemStatus = "GTM_ITEM_STATUS_DRAFT"
	ItemReview    ItemStatus = "GTM_ITEM_STATUS_REVIEW"
	ItemApproved  ItemStatus = "GTM_ITEM_STATUS_APPROVED"
	ItemScheduled ItemStatus = "GTM_ITEM_STATUS_SCHEDULED"
	ItemSent      ItemStatus = "GTM_ITEM_STATUS_SENT"
	ItemPublished ItemStatus = "GTM_ITEM_STATUS_PUBLISHED"
	ItemPaused    ItemStatus = "GTM_ITEM_STATUS_PAUSED"
)

// SendMethod is how a SENT email went out (gtm_items.sent_via): "" for an
// item not sent, or one a release before the column sent (through Gmail).
type SendMethod string

// SendMethod values.
const (
	SendGmail   SendMethod = "GTM_SEND_METHOD_GMAIL"
	SendMailApp SendMethod = "GTM_SEND_METHOD_MAIL_APP"
)

// ClaimCategory is what a claim states.
type ClaimCategory string

// ClaimCategory values.
const (
	ClaimPricing    ClaimCategory = "GTM_CLAIM_CATEGORY_PRICING"
	ClaimCapability ClaimCategory = "GTM_CLAIM_CATEGORY_CAPABILITY"
	ClaimLimit      ClaimCategory = "GTM_CLAIM_CATEGORY_LIMIT"
	ClaimLicense    ClaimCategory = "GTM_CLAIM_CATEGORY_LICENSE"
	ClaimTiming     ClaimCategory = "GTM_CLAIM_CATEGORY_TIMING"
	ClaimComparison ClaimCategory = "GTM_CLAIM_CATEGORY_COMPARISON"
)

// ClaimStatus is a registry claim's state.
type ClaimStatus string

// ClaimStatus values.
const (
	ClaimVerified   ClaimStatus = "GTM_CLAIM_STATUS_VERIFIED"
	ClaimUnverified ClaimStatus = "GTM_CLAIM_STATUS_UNVERIFIED"
	ClaimRetired    ClaimStatus = "GTM_CLAIM_STATUS_RETIRED"
	// ClaimSourced is backed by concrete first-party evidence (SourceURL,
	// SourceKind, Excerpt) no person has vouched for yet. An agent may set
	// it; claimcheck accepts it for first-party product claims only.
	ClaimSourced ClaimStatus = "GTM_CLAIM_STATUS_SOURCED"
)

// ClaimSourceKind is what backs a verified claim.
type ClaimSourceKind string

// ClaimSourceKind values. ClaimSourceNone is stored: "no source yet".
const (
	ClaimSourceNone              ClaimSourceKind = "GTM_CLAIM_SOURCE_KIND_UNSPECIFIED"
	ClaimSourceDocs              ClaimSourceKind = "GTM_CLAIM_SOURCE_KIND_DOCS"
	ClaimSourcePricingCatalog    ClaimSourceKind = "GTM_CLAIM_SOURCE_KIND_PRICING_CATALOG"
	ClaimSourceCode              ClaimSourceKind = "GTM_CLAIM_SOURCE_KIND_CODE"
	ClaimSourcePrimaryThirdParty ClaimSourceKind = "GTM_CLAIM_SOURCE_KIND_PRIMARY_THIRD_PARTY"
	ClaimSourceProductPage       ClaimSourceKind = "GTM_CLAIM_SOURCE_KIND_PRODUCT_PAGE"
)

// WrittenBy is who wrote a record, as stored (GtmActorKind names): a person,
// or an agent (any actor that is not a person: an agent tool, a token).
type WrittenBy string

// WrittenBy values.
const (
	WrittenByPerson WrittenBy = "GTM_ACTOR_KIND_PERSON"
	WrittenByAgent  WrittenBy = "GTM_ACTOR_KIND_AGENT"
)

// ClaimFindingKind is what the registry says about one mention in a text.
type ClaimFindingKind string

// ClaimFindingKind values.
const (
	FindingMatchedVerified   ClaimFindingKind = "GTM_CLAIM_FINDING_KIND_MATCHED_VERIFIED"
	FindingMatchedUnverified ClaimFindingKind = "GTM_CLAIM_FINDING_KIND_MATCHED_UNVERIFIED"
	FindingUnmatchedRisky    ClaimFindingKind = "GTM_CLAIM_FINDING_KIND_UNMATCHED_RISKY"
	// FindingMatchedSourced is a first-party claim a SOURCED registry claim
	// backs. It does not block.
	FindingMatchedSourced ClaimFindingKind = "GTM_CLAIM_FINDING_KIND_MATCHED_SOURCED"
)

// Access is whether an actor may use GTM.
type Access struct {
	Enabled bool
}

// Evidence is one thing behind a strategy: an analytics readout, a link, a
// note.
type Evidence struct {
	Kind       string     `json:"kind,omitempty"`
	Title      string     `json:"title,omitempty"`
	URL        string     `json:"url,omitempty"`
	SummaryMD  string     `json:"summaryMd,omitempty"`
	ObservedAt *time.Time `json:"observedAt,omitempty"`
}

// TailorAnswer is one of a library entry's tailor questions and its
// answer for this business.
type TailorAnswer struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
}

// Campaign groups items toward one goal over a period.
type Campaign struct {
	ID          string
	OrgID       string
	Name        string
	Goal        string
	PeriodStart *time.Time
	PeriodEnd   *time.Time
	Status      CampaignStatus
	// StrategyID is the strategy it belongs to; "" for none.
	StrategyID string
	// PlannedChannelIDs and PlannedFormats are what it plans to use.
	PlannedChannelIDs []string
	PlannedFormats    []ItemFormat
	Revision          int32
	CreatedAt         time.Time
	UpdatedAt         time.Time
	// DirectionMD is the agent direction every linked workflow reads.
	DirectionMD string
	// DirectionUpdatedBy, DirectionUpdatedByKind and DirectionUpdatedAt
	// say who last changed DirectionMD, and when; zero until it changes.
	DirectionUpdatedBy     string
	DirectionUpdatedByKind ActorKindName
	DirectionUpdatedAt     *time.Time
	// UTMCampaign is the utm_campaign its items' links are tagged with
	// (links.go); "" until the first tag assigns one from its name.
	UTMCampaign string
}

// CampaignDetail is a campaign with the items linked to it, capped at
// MaxCampaignItems.
type CampaignDetail struct {
	Campaign Campaign
	// Items are scheduled ones soonest first, then the rest newest first.
	Items []Item
	// Truncated is true when the items held more than the cap; ListItems
	// with the campaign pages through all of them.
	Truncated bool
	// Coverage is planned against actual over ALL its items: the planned
	// pairs first (PlannedChannelIDs order, then PlannedFormats order), then
	// the unplanned pairs its items use.
	Coverage []CoverageRow
}

// Item is a post, an email, a video, a pitch: with ScheduledAt it is on the
// calendar.
type Item struct {
	ID    string
	OrgID string
	// CampaignID is "" for none.
	CampaignID string
	Format     ItemFormat
	// ChannelID is the channel it goes out on; "" for none yet.
	ChannelID   string
	Title       string
	BodyMD      string
	Status      ItemStatus
	ScheduledAt *time.Time
	// EmailTo and EmailSubject are an email-type item's.
	EmailTo      []string
	EmailSubject string
	// The send record, set with SENT.
	GmailMessageID string
	SentAt         *time.Time
	SentBy         string
	ApprovalHash   string
	// PublishedURL is where it went out, recorded by a person; "" for none.
	PublishedURL string
	// ContactID is the contact it is for; "" for none.
	ContactID string
	// EventID is the event it was drafted for; "" for none. Not content.
	EventID string
	// ReviewerUserID is the member who reviews it, as stored: it may name
	// one who has left, who counts as none; "" for none. Not content.
	ReviewerUserID   string
	ReviewerEnforced bool
	// CreatedChatID and CreatedWorkflowID are the chat an agent created it
	// in and the saved workflow that chat ran; "" for none. Not access
	// checked: ItemDrafter says what a reader may see of them.
	CreatedChatID     string
	CreatedWorkflowID string
	// ContactNote, on a save's result only (never stored), says why the
	// save did not move the contact's campaign status (the contact is not
	// one of the recipients); "" otherwise.
	ContactNote string
	// IdempotencyKey is the key the item was saved with; "" for none.
	IdempotencyKey string
	// Existing, on a create's result only, says the org already held an
	// item saved with the create's idempotency key: that item came back and
	// nothing was saved.
	Existing bool
	// SentFrom is the address an email went out from, as Gmail recorded it;
	// SentNote a warning about that send (Gmail sent it from the primary
	// address, not the channel's alias). Both "" until SENT.
	SentFrom string
	SentNote string
	// SentVia is how a SENT email went out: Gmail, or the sender's own mail
	// app (MarkItemEmailSent); "" until SENT, and for a Gmail send made
	// before the field existed.
	SentVia SendMethod
	// The reply state of a SENT email (ThreadState): its Gmail thread ("" until
	// known), whether it waits on a response, the newest reply, and a
	// person's "no response needed".
	GmailThreadID       string
	NeedsResponse       bool
	LastInboundAt       *time.Time
	ResponseDismissedAt *time.Time
	ResponseDismissedBy string
	// FollowUpOfItemID is the email this one follows up; "" for none.
	// FollowUpAfterDays is how many days after that email is sent this one
	// falls due (its ScheduledAt), 0 for none; InThread, that it goes out as
	// a reply in that email's Gmail thread (followups.go).
	FollowUpOfItemID  string
	FollowUpAfterDays int32
	InThread          bool
	// PublishPRURL is the pull request a blog publisher opened for it; ""
	// for none.
	PublishPRURL string
	// LatestPublication is the item's newest publication (GetItem and
	// RecordItemPublication only; nil there for none, and in every list).
	LatestPublication *Publication
	Revision          int32
	CreatedAt         time.Time
	UpdatedAt         time.Time
	// UTMTagging is whether its links are tagged when it is saved
	// (links.go); OFF strips no tag already there.
	UTMTagging UTMTagging
	// TaggedLinks counts its links to the org's first-party domains that
	// carry utm_* parameters (GetItem and a save's result only; 0 in every
	// list).
	TaggedLinks int
	// LinkNote, on a save's result and GetItem only (never stored), says why
	// its links are not tagged, or why one was left untagged; "" otherwise.
	LinkNote string
	// UnfinishedMarkers is the template text left in it for a person to
	// delete or fill (UnfinishedMarkers): while any is, it is not approved,
	// sent, shared or published. Computed on every read, never stored.
	UnfinishedMarkers []UnfinishedMarker
}

// Positioning is the org's positioning and audiences. Revision 0 is "none yet".
type Positioning struct {
	OrgID         string
	PositioningMD string
	Audiences     []string
	UpdatedBy     string
	Revision      int32
	UpdatedAt     time.Time
	// BusinessType is what kind of business the org is; "" for not said.
	BusinessType BusinessType
	// BusinessModels is how it makes money (possibly several); empty for
	// not said. Both are what the library's FitsMyBusiness reads.
	BusinessModels []BusinessModel
	// UpdatedByKind is who wrote the latest revision.
	UpdatedByKind WrittenBy
}

// PositioningRevision is one recorded revision of the positioning: the
// whole record as written, and who wrote it.
type PositioningRevision struct {
	Revision       int32
	PositioningMD  string
	Audiences      []string
	BusinessType   BusinessType
	BusinessModels []BusinessModel
	ActorKind      WrittenBy
	// ActorUserID is the user who wrote it (for an agent, the person it
	// acted for).
	ActorUserID string
	// RestoredFromRevision is the revision it restored; 0 for an ordinary
	// write.
	RestoredFromRevision int32
	CreatedAt            time.Time
	// ConfirmedByPerson marks an agent's revision that changed fields a
	// person wrote, after that person (ActorUserID) said yes in its chat.
	ConfirmedByPerson bool
}

// Positioning revision paging.
const (
	DefaultPositioningRevisionPageSize = 20
	MaxPositioningRevisionPageSize     = 100
	// MaxPositioningRevisions is how many of the latest revisions an org's
	// history keeps; older ones are pruned on each write, except a revision
	// a kept one restored.
	MaxPositioningRevisions = 200
)

// PositioningField names one field of the positioning, as the agent tools
// and PersonWrittenError name it.
type PositioningField string

// PositioningField values, in the order they are reported.
const (
	FieldPositioningMD  PositioningField = "positioning_md"
	FieldAudiences      PositioningField = "audiences"
	FieldBusinessType   PositioningField = "business_type"
	FieldBusinessModels PositioningField = "business_models"
)

// PositioningFields are every positioning field, in report order.
var PositioningFields = []PositioningField{FieldPositioningMD, FieldAudiences, FieldBusinessType, FieldBusinessModels}

// FieldAuthor is who last changed one positioning field.
type FieldAuthor struct {
	Field PositioningField
	// Empty is a field that holds nothing now.
	Empty bool
	// Kind is who last changed it. A field unchanged since a revision
	// written before the history began is that revision's writer's: a
	// person's, since no agent wrote the positioning then.
	Kind WrittenBy
	// UserID is the user who changed it (for an agent, the person it
	// acted for).
	UserID string
	// Revision is the revision that last changed it (the earliest one
	// recorded, for a value older than the history); 0 when the history
	// read did not reach it, in which case Kind is a person's.
	Revision int32
	// At is when Revision was written; zero when Revision is 0.
	At time.Time
}

// RevisionChange is one recorded revision and the fields it changed.
type RevisionChange struct {
	PositioningRevision
	// Changed is the fields that differ from the revision before; every
	// non-empty field for revision 1. Nil when the revision before was
	// written before the history began.
	Changed []PositioningField
}

// Recent positioning revisions GetPositioningAuthorship returns.
const (
	DefaultRecentPositioningRevisions = 5
	MaxRecentPositioningRevisions     = 20
)

// GetPositioningAuthorshipInput is the input to
// Service.GetPositioningAuthorship.
type GetPositioningAuthorshipInput struct {
	// Recent is how many of the latest revisions to return: 0 is
	// DefaultRecentPositioningRevisions, at most
	// MaxRecentPositioningRevisions.
	Recent int
}

// PositioningAuthorship is the positioning, who last changed each of its
// fields, and its latest revisions.
type PositioningAuthorship struct {
	Positioning Positioning
	// Fields is one entry per PositioningFields, in that order.
	Fields []FieldAuthor
	// Recent is the latest revisions, newest first.
	Recent []RevisionChange
}

// ListPositioningRevisionsInput is the input to
// Service.ListPositioningRevisions.
type ListPositioningRevisionsInput struct {
	PageSize  int
	PageToken string
}

// ListPositioningRevisionsResult is the result of
// Service.ListPositioningRevisions.
type ListPositioningRevisionsResult struct {
	Revisions     []PositioningRevision
	NextPageToken string
}

// RestorePositioningRevisionInput is the input to
// Service.RestorePositioningRevision.
type RestorePositioningRevisionInput struct {
	// Revision is the recorded revision to restore.
	Revision int32
	// ExpectedRevision is the positioning's current revision, as read.
	ExpectedRevision int32
}

// Claim is one registry fact claimcheck matches a text's claims against.
type Claim struct {
	ID       string
	OrgID    string
	Text     string
	TextNorm string
	Category ClaimCategory
	Status   ClaimStatus
	// The evidence a VERIFIED claim carries.
	SourceURL  string
	SourceKind ClaimSourceKind
	VerifiedAt *time.Time
	VerifiedBy string
	// ExpiresOrRecheckAt, once passed, makes a verified claim stale.
	ExpiresOrRecheckAt *time.Time
	Notes              string
	// Excerpt is the words quoted from SourceURL; a SOURCED claim's
	// evidence.
	Excerpt string
	// CreatedByKind is who added it, fixed at creation.
	CreatedByKind WrittenBy
	// VerifiedByKind and VerificationMethod are who verified it and how;
	// "" when it is not verified, or a person verified it before they were
	// recorded.
	VerifiedByKind     WrittenBy
	VerificationMethod VerificationMethod
	Revision           int32
	CreatedAt          time.Time
	UpdatedAt          time.Time
	// SourceRevoked, set by ListClaims, marks a SOURCED claim whose source is
	// no longer one of the org's first-party sources: claim checks treat it as
	// unverified.
	SourceRevoked bool
}

// ClaimFinding is one mention claimcheck found in a text, and its outcome.
type ClaimFinding struct {
	Kind ClaimFindingKind
	// MentionKind is the rule that found it (claimcheck.Kind*).
	MentionKind string
	// Mention is the words in the text; Context the sentence around them.
	Mention string
	Context string
	// ClaimID and ClaimText are the registry claim it matched, if any.
	ClaimID   string
	ClaimText string
	// Reason says why a matched claim does not vouch for it (MATCHED_UNVERIFIED),
	// or, on UNMATCHED_RISKY, "ambiguous negation" when whether the text
	// negates the mention cannot be decided (claimcheck.Reason*).
	Reason string
	// Blocking is true for every kind but MATCHED_VERIFIED and
	// MATCHED_SOURCED.
	Blocking bool
	// ClaimClass is the mention's claim class (claimcheck.Class*): only a
	// first_party claim may rest on a SOURCED fact.
	ClaimClass string
	// ClaimVerifiedByKind, on MATCHED_VERIFIED, is who verified the claim
	// it matched: a person, or an agent on a quote the server found.
	ClaimVerifiedByKind WrittenBy
}

// Paging. A page size of 0 is the default; above the maximum is refused.
// A page token is the previous result's NextPageToken; "" is the first page,
// and an empty NextPageToken means the last.
const (
	DefaultCampaignPageSize = 50
	MaxCampaignPageSize     = 200
	DefaultItemPageSize     = 100
	MaxItemPageSize         = 500
	DefaultClaimPageSize    = 200
	MaxClaimPageSize        = 500

	// MaxCampaignItems caps GetCampaign's items.
	MaxCampaignItems = 200
	// MaxCheckedClaims caps the registry CheckClaims matches against.
	MaxCheckedClaims = 5000
)

// Field limits, matching the GtmService proto's.
const (
	MaxTitleLen        = 300
	MaxCampaignNameLen = 200
	MaxClaimTextLen    = 500
	MaxExcerptLen      = 2000
	MaxCheckTextLen    = 200000
	MaxBodyLen         = 200000
	MaxShortTextLen    = 10000
	MaxEvidence        = 50
	MaxEmailRecipients = 50
	MaxAudiences       = 50
	MaxURLLen          = 2048
	// MaxTailorAnswers caps a strategy's tailor answers; MaxTailorAnswerLen
	// each question and each answer.
	MaxTailorAnswers   = 20
	MaxTailorAnswerLen = 2000
	// MaxSuggestedWorkflowLen caps a strategy's suggested_workflow_md.
	MaxSuggestedWorkflowLen = 20000
)

// ListCampaignsInput is the input to Service.ListCampaigns.
type ListCampaignsInput struct {
	Status CampaignStatus
	// StrategyID filters when non-nil (it may not point at "").
	StrategyID *string
	PageSize   int
	PageToken  string
}

// ListCampaignsResult is the result of Service.ListCampaigns.
type ListCampaignsResult struct {
	Campaigns     []Campaign
	NextPageToken string
}

// GetCampaignInput is the input to Service.GetCampaign.
type GetCampaignInput struct {
	ID string
}

// CreateCampaignInput is the input to Service.CreateCampaign.
type CreateCampaignInput struct {
	Name        string
	Goal        string
	PeriodStart *time.Time
	PeriodEnd   *time.Time
	// Status "" is DRAFT.
	Status CampaignStatus
	// StrategyID is a strategy of the org; "" for none.
	StrategyID string
	// PlannedChannelIDs are channels of the org; PlannedFormats formats.
	PlannedChannelIDs []string
	PlannedFormats    []ItemFormat
	// TemplateKey, when set, starts the campaign with that template's steps
	// (and its default formats when PlannedFormats is empty).
	TemplateKey string
	// DirectionMD is the agent direction (MaxDirectionLen).
	DirectionMD string
	// UTMCampaign is its utm_campaign key; "" assigns one from its name
	// when an item's link first needs it.
	UTMCampaign string
}

// UpdateCampaignInput is the input to Service.UpdateCampaign. A nil field is
// left alone; a Clear flag wins over a value.
type UpdateCampaignInput struct {
	ID               string
	ExpectedRevision int32
	Name             *string
	Goal             *string
	PeriodStart      *time.Time
	PeriodEnd        *time.Time
	ClearPeriodStart bool
	ClearPeriodEnd   bool
	Status           *CampaignStatus
	// StrategyID, when set, moves it to that strategy of the org; "" takes
	// it off any strategy.
	StrategyID *string
	// PlannedChannelIDs and PlannedFormats, when non-nil, replace the lists
	// (empty clears them).
	PlannedChannelIDs *[]string
	PlannedFormats    *[]ItemFormat
	// DirectionMD, when set, replaces the agent direction ("" clears it).
	DirectionMD *string
	// UTMCampaign, when set, renames its utm_campaign key. Links already
	// out keep the old key, which stays the campaign's for attribution.
	UTMCampaign *string
}

// ListItemsInput is the input to Service.ListItems.
type ListItemsInput struct {
	// CampaignID filters when non-nil; a pointer to "" lists unlinked items.
	CampaignID *string
	Format     ItemFormat
	// ChannelID filters when non-nil; a pointer to "" lists items with no
	// channel.
	ChannelID *string
	Status    ItemStatus
	// The scheduled range, half-open: ScheduledFrom <= scheduled_at <
	// ScheduledTo. Either bound set lists only scheduled items.
	ScheduledFrom *time.Time
	ScheduledTo   *time.Time
	// DueBefore, when set, lists only follow-ups due before it: not yet
	// sent (DRAFT, REVIEW or APPROVED, not held), dated before it.
	DueBefore *time.Time
	// FollowUpOf, when set, lists only that email's follow-ups.
	FollowUpOf *string
	// NeedsResponse, when set, lists only items whose thread does (true)
	// or does not (false) wait on a response from us.
	NeedsResponse *bool
	// ContactID, when set, lists only the contact's items.
	ContactID *string
	// EventID, when set, lists only the event's items; "" those for no
	// event.
	EventID *string
	// SendInDoubt lists only emails held by a send whose outcome is
	// unknown and which can no longer be running (Attention.SendsInDoubt).
	SendInDoubt bool
	// ForMe lists only items the actor is to review: theirs, and those with
	// no reviewer (none stored, or one who has left the org).
	ForMe     bool
	PageSize  int
	PageToken string
}

// ListItemsResult is the result of Service.ListItems.
type ListItemsResult struct {
	Items         []Item
	NextPageToken string
}

// GetItemInput is the input to Service.GetItem.
type GetItemInput struct {
	ID string
}

// CreateItemInput is the input to Service.CreateItem.
type CreateItemInput struct {
	// Status is DRAFT or REVIEW; "" is DRAFT.
	Status ItemStatus
	Format ItemFormat
	Title  string
	BodyMD string
	// ChannelID is a channel of the org; "" for none yet.
	ChannelID string
	// CampaignID links a campaign of the org; "" for none.
	CampaignID  string
	ScheduledAt *time.Time
	// EmailTo and EmailSubject are for an email-type item only.
	EmailTo      []string
	EmailSubject string
	// ContactID is a contact of the org the item is for; "" for none. An
	// email-type item with no EmailTo gets the contact's address, and one
	// for a suppressed contact is ErrContactSuppressed.
	ContactID string
	// FollowUpOfItemID makes it a follow-up of that email (followups.go):
	// "" for none. It needs FollowUpAfterDays (1..60), and takes the first
	// email's channel, campaign, contact and recipients when it names none.
	FollowUpOfItemID  string
	FollowUpAfterDays int32
	// InThread is whether a follow-up replies in the first email's thread;
	// nil is true.
	InThread *bool
	// PublishPRURL is the pull request opened for it (http or https); ""
	// for none.
	PublishPRURL string
	// UTMTagging is whether its links are tagged; "" is AUTO.
	UTMTagging UTMTagging
	// EventID is an event of the org it is drafted for; "" for none.
	EventID string
	// ReviewerUserID is a live member of the org, or "" for no reviewer. nil
	// is the default: for a follow-up, who sent its first email, else that
	// email's reviewer; for any email, else the actor's person; none for
	// anything else.
	ReviewerUserID *string
	// ReviewerEnforced opts into reviewer-only email approval and sending,
	// including when the reviewer is defaulted or inherited. False without an
	// explicit ReviewerUserID preserves legacy callers' authorization.
	ReviewerEnforced bool
	// IdempotencyKey, when set, names the save: a key the org already
	// holds creates nothing and returns that item (Existing), so a workflow
	// retried between a save and its next step finds what it saved. At
	// most MaxIdempotencyKeyLen characters.
	IdempotencyKey string
}

// MaxIdempotencyKeyLen caps an item's idempotency key.
const MaxIdempotencyKeyLen = 200

// UpdateItemInput is the input to Service.UpdateItem. A nil field is left
// alone; ClearScheduledAt wins over ScheduledAt.
type UpdateItemInput struct {
	ID               string
	ExpectedRevision int32
	Format           *ItemFormat
	Title            *string
	BodyMD           *string
	// ChannelID, when non-nil, moves it to that channel; "" takes it off.
	ChannelID *string
	// CampaignID, when non-nil, links that campaign; "" unlinks.
	CampaignID       *string
	ScheduledAt      *time.Time
	ClearScheduledAt bool
	// EmailTo, when non-nil, replaces the recipients.
	EmailTo      *[]string
	EmailSubject *string
	// Status is DRAFT, REVIEW, APPROVED (a person only), SCHEDULED,
	// PUBLISHED or PAUSED; never SENT.
	Status *ItemStatus
	// PublishedURL, when non-nil, records where it went out (http or
	// https; "" clears it). A person's act; not a content edit.
	PublishedURL *string
	// ContactID, when non-nil, links that contact; "" unlinks it. As on
	// CreateItemInput.
	ContactID *string
	// FeedbackReason is a person's reason for this change, kept with the
	// draft feedback it makes (feedback.go); an agent's is refused.
	FeedbackReason *string
	// FollowUpOfItemID, when non-nil, makes it a follow-up of that email;
	// "" makes it none. FollowUpAfterDays and InThread, when non-nil, set
	// a follow-up's days and whether it replies in thread.
	FollowUpOfItemID  *string
	FollowUpAfterDays *int32
	InThread          *bool
	// PublishPRURL, when non-nil, records the pull request opened for it
	// (http or https; "" clears it). Not a content edit: an agent may
	// record it on an item it may not otherwise edit, alone.
	PublishPRURL *string
	// UTMTagging, when set, turns tagging its links on (AUTO) or off. Not a
	// content edit: turning it off strips no tag.
	UTMTagging *UTMTagging
	// EventID, when non-nil, links that event; "" unlinks it. Not a
	// content edit.
	EventID *string
	// ReviewerUserID, when non-nil, assigns a live member of the org; ""
	// takes the reviewer off. Not a content edit, but a new reviewer sends
	// an APPROVED email back to REVIEW.
	ReviewerUserID *string
}

// ResolveInDoubtSendInput is the input to Service.ResolveInDoubtSend.
type ResolveInDoubtSendInput struct {
	ItemID string
	// ApprovalHash is the hold's: the card the in-doubt send ran under.
	ApprovalHash string
	// GmailMessageID, when set, is the message the person found in the sent
	// mail, and the item is recorded SENT with it. It is the person's manual
	// marker, stored as given: nothing checks it against Gmail. nil releases
	// the hold ("it did not go out"), refused while the send may still be
	// running, and voids every earlier approval card.
	GmailMessageID *string
}

// SendItemEmailInput is the input to Service.SendItemEmail.
type SendItemEmailInput struct {
	ItemID string
	// ExpectedRevision is the revision the person approved.
	ExpectedRevision int32
	// ApprovalHash is the approval card's hash, which must be ApprovalHash
	// of the item as stored; it is recorded with the send.
	ApprovalHash string
	// Run is the credential context the email is sent with.
	Run EmailRun
	// Auto, when set, sends under the auto rule EvaluateAutoSend bound for
	// Run's call instead of a person's approval card (ApprovalHash is then
	// the item part of the bound card hash).
	Auto *AutoSendInput
}

// EmailRun is the run an email is sent from: the Gmail credential is the
// run owner's, resolved from the run record (connauth), never supplied.
type EmailRun struct {
	RunID      string
	NodeID     string
	ToolCallID string
	// ConnectionID names a Gmail connection of the owner's; "" is their
	// default.
	ConnectionID string
	// From is the send-as alias the caller resolved the send to go out as
	// ("" the primary address): SendItemEmail refuses the send unless it is
	// the item's channel's from_address as the hold reads it.
	From string
	// SenderAddress is the mailbox's own address as the caller resolved
	// it, recorded as the item's sent_from of a send with no alias
	// (display only: it decides nothing about the send).
	SenderAddress string
	// Thread is the Gmail thread the caller resolved a follow-up to reply
	// in (ResolveEmailThread; zero for a new thread): SendItemEmail
	// refuses the send unless it is the thread the hold resolves.
	Thread EmailThread
}

// EmailMessage is one email to send.
type EmailMessage struct {
	To      []string
	Subject string
	// BodyMD is the body, markdown.
	BodyMD string
	// From is the send-as alias it goes out as; "" is the primary address.
	From string
	// ThreadID, InReplyTo and References thread a follow-up as a reply in
	// an earlier email's Gmail thread (EmailThread); all "" for a new one.
	ThreadID   string
	InReplyTo  string
	References string
}

// UpdatePositioningInput is the input to Service.UpdatePositioning.
type UpdatePositioningInput struct {
	// ExpectedRevision is the revision read; 0 when the org has none yet.
	ExpectedRevision int32
	PositioningMD    string
	Audiences        []string
	// BusinessType: "" for not said.
	BusinessType BusinessType
	// BusinessModels: each at most once; empty for not said.
	BusinessModels []BusinessModel
	// ConfirmedByPerson is an agent's statement that the person it acts
	// for said yes to this change in the conversation. Without it, an
	// agent's write that changes a non-empty field a person last wrote is
	// a *PersonWrittenError. A person's write ignores it.
	ConfirmedByPerson bool
}

// ListClaimsInput is the input to Service.ListClaims.
type ListClaimsInput struct {
	Status   ClaimStatus
	Category ClaimCategory
	// Search matches claims whose text contains it, case-insensitively.
	Search    string
	PageSize  int
	PageToken string
}

// ListClaimsResult is the result of Service.ListClaims.
type ListClaimsResult struct {
	Claims        []Claim
	NextPageToken string
}

// UpsertClaimInput is the input to Service.UpsertClaim. With no ID it creates
// a claim (Text and Category required; Status nil is UNVERIFIED). With an ID
// it changes that claim at ExpectedRevision: Text and Category must be nil or
// equal to the stored ones. A nil field is left alone; the Clear flag wins.
type UpsertClaimInput struct {
	ID                      string
	ExpectedRevision        int32
	Text                    *string
	Category                *ClaimCategory
	Status                  *ClaimStatus
	SourceURL               *string
	SourceKind              *ClaimSourceKind
	ExpiresOrRecheckAt      *time.Time
	ClearExpiresOrRecheckAt bool
	Notes                   *string
	// Excerpt is the words quoted from SourceURL; required for SOURCED.
	Excerpt *string
}

// UpsertClaimResult is the result of Service.UpsertClaim.
type UpsertClaimResult struct {
	Claim Claim
	// Created is true when this call created the claim.
	Created bool
}

// CheckClaimsInput is the input to Service.CheckClaims.
type CheckClaimsInput struct {
	// Text is the markdown to check (an item's title and body).
	Text string
}

// CheckClaimsResult is the result of Service.CheckClaims.
type CheckClaimsResult struct {
	Findings []ClaimFinding
	// Blocking is true when any finding blocks approval.
	Blocking bool
}

// Store filters. OrgID is required; every other zero field matches anything.
// Limit and Offset page the result.

// CampaignFilter selects campaigns for Store.ListCampaigns.
type CampaignFilter struct {
	OrgID      string
	Status     CampaignStatus
	StrategyID string
	Limit      int
	Offset     int
}

// ItemFilter selects items for Store.ListItems.
type ItemFilter struct {
	OrgID         string
	CampaignID    *string
	Format        ItemFormat
	ChannelID     *string
	Status        ItemStatus
	ScheduledFrom *time.Time
	ScheduledTo   *time.Time
	// ContactID, when set, keeps the contact's items.
	ContactID *string
	// DueBefore, when set, keeps follow-ups due before it (ListItemsInput).
	DueBefore *time.Time
	// FollowUpOf, when set, keeps that email's follow-ups.
	FollowUpOf *string
	// NeedsResponse, when set, keeps items whose needs_response is it.
	NeedsResponse *bool
	// GmailThreadID, when not "", keeps the items sent in that thread.
	GmailThreadID string
	// EventID is a nil link (any), a pointer to "" (no event) or an
	// event's id: the items drafted for it.
	EventID *string
	// HeldBefore, when set, keeps items held by a send since at or before
	// it.
	HeldBefore *time.Time
	// NotReviewers drops the items these people review; one with no reviewer
	// stays.
	NotReviewers []string
	Limit        int
	Offset       int
}

// ClaimFilter selects claims for Store.ListClaims.
type ClaimFilter struct {
	OrgID    string
	Status   ClaimStatus
	Category ClaimCategory
	Search   string
	Limit    int
	Offset   int
}
