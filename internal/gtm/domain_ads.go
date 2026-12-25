// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/gtm/adspec"
)

// AdPlatform is the ad platform an ad runs on; the proto enum value's name
// (GtmAdPlatform), as gtm_ad_specs stores it.
type AdPlatform string

// AdPlatform values.
const (
	AdPlatformGoogleAds   AdPlatform = "GTM_AD_PLATFORM_GOOGLE_ADS"
	AdPlatformMetaAds     AdPlatform = "GTM_AD_PLATFORM_META_ADS"
	AdPlatformOpenAIAds   AdPlatform = "GTM_AD_PLATFORM_OPENAI_ADS"
	AdPlatformXAds        AdPlatform = "GTM_AD_PLATFORM_X_ADS"
	AdPlatformLinkedInAds AdPlatform = "GTM_AD_PLATFORM_LINKEDIN_ADS"
	AdPlatformRedditAds   AdPlatform = "GTM_AD_PLATFORM_REDDIT_ADS"
)

// adPlatforms maps each AdPlatform to adspec's platform.
var adPlatforms = map[AdPlatform]adspec.Platform{
	AdPlatformGoogleAds:   adspec.GoogleAds,
	AdPlatformMetaAds:     adspec.MetaAds,
	AdPlatformOpenAIAds:   adspec.OpenAIAds,
	AdPlatformXAds:        adspec.XAds,
	AdPlatformLinkedInAds: adspec.LinkedInAds,
	AdPlatformRedditAds:   adspec.RedditAds,
}

// Spec is the platform's adspec name; ok false for an unknown platform.
func (p AdPlatform) Spec() (adspec.Platform, bool) {
	s, ok := adPlatforms[p]
	return s, ok
}

// AdStatus is where an ad's platform campaign stands (GtmAdStatus).
type AdStatus string

// AdStatus values.
const (
	AdDraft    AdStatus = "GTM_AD_STATUS_DRAFT"
	AdCreating AdStatus = "GTM_AD_STATUS_CREATING"
	AdPaused   AdStatus = "GTM_AD_STATUS_PAUSED"
	AdUpdating AdStatus = "GTM_AD_STATUS_UPDATING"
	AdActive   AdStatus = "GTM_AD_STATUS_ACTIVE"
	AdEnded    AdStatus = "GTM_AD_STATUS_ENDED"
	AdFailed   AdStatus = "GTM_AD_STATUS_FAILED"
)

// AdPressKind is what a press does (GtmAdPressKind).
type AdPressKind string

// AdPressKind values.
const (
	AdPressCreatePaused AdPressKind = "GTM_AD_PRESS_KIND_CREATE_PAUSED"
	AdPressActivate     AdPressKind = "GTM_AD_PRESS_KIND_ACTIVATE"
	AdPressPause        AdPressKind = "GTM_AD_PRESS_KIND_PAUSE"
)

// AdCall is one call a press makes: a Cogny action and its exact arguments.
type AdCall struct {
	// Action is the integration action, "cogny/<id>@1".
	Action string
	// Tool is the same action's agent tool name, "cogny__<id>".
	Tool string
	Args map[string]any
}

// AdPress is the press an ad waits for.
type AdPress struct {
	Kind  AdPressKind
	Calls []AdCall
	// Hash binds the press to its calls and the ad as it is now; the press
	// names it (AdPressInput.ExpectedHash).
	Hash string
	// NeedsAdmin: only an org owner or admin may press it.
	NeedsAdmin bool
	// Note says what else the press approves.
	Note string
	// BlockedReason says why it cannot be pressed now; "" when it can.
	BlockedReason string
}

// AdSpend is an ad's synced results summed over the days synced.
type AdSpend struct {
	SpendMinor          int64
	Impressions         int64
	Clicks              int64
	PlatformConversions float64
	FirstDay, LastDay   string
	FetchedAt           *time.Time
}

// Ad is an AD item's platform spec and state.
type Ad struct {
	ID           string
	ItemID       string
	CampaignID   string
	Platform     AdPlatform
	AccountID    string
	ConnectionID string
	Create       AdCall
	// Budget is Reddit's budget call; nil elsewhere.
	Budget             *AdCall
	Currency           string
	DailyCapMinor      int64
	LifetimeCapMinor   int64
	StartsOn, EndsOn   string
	FinalURL           string
	Status             AdStatus
	PlatformCampaignID string
	Revision           int32
	// NextPress is nil when the ad waits for no press.
	NextPress      *AdPress
	AutoPauseArmed bool
	Spend          AdSpend
	LastError      string
	CreatedBy      string
	CreatedAt      time.Time
	ActivatedBy    string
	ActivatedAt    *time.Time
	UpdatedAt      time.Time
}

// AdCaps are the org's ad caps.
type AdCaps struct {
	Currency         string
	MaxDailyMinor    int64
	MaxLifetimeMinor int64
	UpdatedBy        string
	UpdatedAt        time.Time
}

// ListAdsInput is the input to Service.ListAds.
type ListAdsInput struct {
	CampaignID *string
	ItemID     *string
}

// ListAdsResult is ListAds' answer. Caps is nil when the org set none.
type ListAdsResult struct {
	Ads  []Ad
	Caps *AdCaps
}

// SaveAdDraftInput is the input to Service.SaveAdDraft.
type SaveAdDraftInput struct {
	ItemID string
	// ExpectedRevision is 0 to draft a new spec.
	ExpectedRevision int32
	Platform         AdPlatform
	AccountID        string
	ConnectionID     string
	// CreateArgs are the platform create_campaign tool's arguments.
	CreateArgs map[string]any
	// BudgetArgs are Reddit's update_campaign_budget arguments; nil
	// elsewhere.
	BudgetArgs       map[string]any
	Currency         string
	DailyCapMinor    int64
	LifetimeCapMinor int64
	// StartsOn and EndsOn are YYYY-MM-DD or "".
	StartsOn string
	EndsOn   string
	FinalURL string
}

// AdPressInput names an ad and the press hash its card showed.
type AdPressInput struct {
	AdID         string
	ExpectedHash string
}

// SetAdCapsInput is the input to Service.SetAdCaps.
type SetAdCapsInput struct {
	Currency         string
	MaxDailyMinor    int64
	MaxLifetimeMinor int64
}

// SyncAdResultsInput is the input to Service.SyncAdResults.
type SyncAdResultsInput struct {
	// Days is how many days back to read, today excluded: 1..30, 0 is
	// DefaultAdResultsDays.
	Days int
}

// DefaultAdResultsDays is how far back a sync reads by default: a week, to
// take in a platform's late corrections.
const DefaultAdResultsDays = 7

// AdSyncOutcome is what a sync did for one ad.
type AdSyncOutcome struct {
	AdID     string
	ItemID   string
	Platform AdPlatform
	// Days is how many days it stored.
	Days       int
	SpendMinor int64
	Currency   string
	// Error is why the ad's read failed (its stored results are kept).
	Error string
	// AutoPaused: the armed pause ran (spend reached the lifetime cap).
	AutoPaused bool
	// CapAlert names a cap the ad's spend reached: "lifetime_80",
	// "lifetime_100" or "daily_exceeded"; "" for none.
	CapAlert string
}

// SyncAdResultsResult is SyncAdResults' answer.
type SyncAdResultsResult struct {
	Ads []AdSyncOutcome
}

// AdCallInput is one call to an ad platform through Cogny.
type AdCallInput struct {
	// ConnectionID is the org's Cogny connection.
	ConnectionID string
	// Action is "cogny/<id>@1".
	Action string
	Args   map[string]any
}

// AdCallResult is what the platform answered.
type AdCallResult struct {
	// IsError: the tool answered with an error (nothing changed, as far as
	// the platform said).
	IsError bool
	// Uncertain: an error that does not say whether the call was made (a
	// timeout, a dropped connection, an HTTP 5xx): its outcome is unknown,
	// never a refusal, so nothing is retried as if it had not happened.
	Uncertain bool
	// Text is the tool's text; Data its structured content, when any.
	Text string
	Data any
}

// AdCalls makes an ad's calls through the org's Cogny connection, as the
// actor: a person's press through a connection the org owns (or the
// person's own), a run's sync through the run's. A returned error wrapping
// ErrAdCallNotMade means nothing reached the platform; any other error
// leaves the outcome unknown.
type AdCalls interface {
	Call(ctx context.Context, actor Actor, in AdCallInput) (AdCallResult, error)
}

// OrgAdmins decides whether a person is an owner or admin of an org.
type OrgAdmins interface {
	// RequireAdmin is nil when userID is an owner or admin of orgID, and a
	// PermissionDenied naming action otherwise.
	RequireAdmin(ctx context.Context, userID, orgID, action string) error
}

// Members says who is in an org now.
type Members interface {
	// Member reports whether userID is a live member of orgID, and the name
	// they set ("" for none). An error is an answer that could not be had,
	// never a no.
	Member(ctx context.Context, userID, orgID string) (name string, live bool, err error)
}

// Ad errors.
var (
	// ErrAdsUnavailable is an ad call on a server that cannot make one
	// (Unavailable).
	ErrAdsUnavailable = svcerr.Unavailable("ads are not available on this server")
	// ErrAdCallNotMade wraps a call that never reached the platform.
	ErrAdCallNotMade = svcerr.FailedPrecondition("the call to the ad platform was not made")
	// ErrAdCapsNotSet is a press before the org has ad caps
	// (FailedPrecondition).
	ErrAdCapsNotSet = svcerr.FailedPrecondition("the organization has no ad caps yet; an owner or admin sets them in GTM settings first")
	// ErrAdCardStale is a press whose hash is not the ad's next press's
	// (Aborted): the ad, its item or the org's caps changed since the card
	// was shown.
	ErrAdCardStale = svcerr.Aborted("the ad changed since this card was shown; review it again")
	// ErrAdBusy is a press on an ad another press is calling the platform
	// for (FailedPrecondition).
	ErrAdBusy = svcerr.FailedPrecondition("another press on this ad is in progress")
	// ErrAdNoPress is a press the ad does not wait for (FailedPrecondition).
	ErrAdNoPress = svcerr.FailedPrecondition("the ad does not wait for this press")
)

// AdRefusedError is a press Reliant refused before calling the platform, or
// a call the platform refused; Reason is written for the person.
type AdRefusedError struct {
	Reason string
}

// Error implements error.
func (e *AdRefusedError) Error() string { return e.Reason }

// Unwrap returns svcerr's FailedPrecondition.
func (e *AdRefusedError) Unwrap() error { return svcerr.ErrFailedPrecondition }

func adRefused(reason string) error { return &AdRefusedError{Reason: reason} }
