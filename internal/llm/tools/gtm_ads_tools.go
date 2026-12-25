// Copyright (c) 2026 Reliant Labs
package tools

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/llm/tools/names"
)

// GTM ads (internal/gtm/ads.go). An agent drafts an AD item's platform spec
// (save_gtm_ad_draft) and reads where its ads stand (list_gtm_ads); it never
// creates, starts or pauses a campaign: those are a person's presses on the
// ad's card. sync_gtm_ad_results is the ads-results workflow's step, with no
// model: it reads each ad's daily spend with the platform's READ tools and
// runs only the one pause a person's Activate pre-approved.

const (
	ToolSaveGtmAdDraft    = names.ToolSaveGtmAdDraft
	ToolListGtmAds        = names.ToolListGtmAds
	ToolSyncGtmAdResults  = names.ToolSyncGtmAdResults
	gtmAdPlatformHelpText = "google_ads, meta_ads, openai_ads, x_ads, linkedin_ads or reddit_ads"
)

var gtmAdPlatformsIn = map[string]gtm.AdPlatform{
	"google_ads": gtm.AdPlatformGoogleAds, "meta_ads": gtm.AdPlatformMetaAds, "openai_ads": gtm.AdPlatformOpenAIAds,
	"x_ads": gtm.AdPlatformXAds, "linkedin_ads": gtm.AdPlatformLinkedInAds, "reddit_ads": gtm.AdPlatformRedditAds,
}

func gtmAdPlatformOut(p gtm.AdPlatform) string {
	for k, v := range gtmAdPlatformsIn {
		if v == p {
			return k
		}
	}
	return string(p)
}

// SaveGtmAdDraftParams are save_gtm_ad_draft's parameters.
type SaveGtmAdDraftParams struct {
	ItemID           string         `json:"item_id" jsonschema:"required,description=The AD item (format AD; DRAFT or REVIEW) the ad belongs to."`
	ExpectedRevision int32          `json:"expected_revision,omitempty" jsonschema:"description=0 (or omitted) drafts a new ad for the item; otherwise the ad's revision from list_gtm_ads."`
	Platform         string         `json:"platform" jsonschema:"required,enum=google_ads,enum=meta_ads,enum=openai_ads,enum=x_ads,enum=linkedin_ads,enum=reddit_ads,description=The ad platform."`
	AccountID        string         `json:"account_id" jsonschema:"required,description=The platform account: a Google Ads customer id, a Meta/LinkedIn/Reddit ad account id, an X Ads account id; any value for OpenAI Ads (one account per workspace)."`
	ConnectionID     string         `json:"connection_id" jsonschema:"required,description=The organization's Cogny connection id (list_integrations / the Settings page names it)."`
	CreateArguments  map[string]any `json:"create_arguments" jsonschema:"required,description=The arguments of the platform's create_campaign tool (cogny__<platform>_create_campaign), exactly as that tool's schema names them, budget included in the platform's unit. The status field is set to paused whatever it says, and the account argument to account_id."`
	BudgetArguments  map[string]any `json:"budget_arguments,omitempty" jsonschema:"description=Reddit only: cogny__reddit_ads_update_campaign_budget's arguments without ad_account_id and campaign_id: exactly one of daily_budget_micro or lifetime_budget_micro."`
	Currency         string         `json:"currency" jsonschema:"required,description=The account's currency, ISO 4217 (USD)."`
	DailyCapMinor    int64          `json:"daily_cap_minor" jsonschema:"required,description=The most the campaign may budget a day, in minor units of currency (cents for USD)."`
	LifetimeCapMinor int64          `json:"lifetime_cap_minor" jsonschema:"required,description=The most it may spend in all, in minor units; at least daily_cap_minor."`
	StartsOn         string         `json:"starts_on,omitempty" jsonschema:"description=First day, YYYY-MM-DD, not in the past."`
	EndsOn           string         `json:"ends_on,omitempty" jsonschema:"description=Last day, YYYY-MM-DD."`
	FinalURL         string         `json:"final_url,omitempty" jsonschema:"description=The https page the ad points at; tagged with the item's UTM parameters when the org tags links."`
}

// GtmAdOut is one ad in save_gtm_ad_draft's and list_gtm_ads' results.
type GtmAdOut struct {
	ID                 string `json:"id"`
	ItemID             string `json:"item_id"`
	CampaignID         string `json:"campaign_id,omitempty"`
	Platform           string `json:"platform"`
	AccountID          string `json:"account_id"`
	Status             string `json:"status"`
	Revision           int32  `json:"revision"`
	Currency           string `json:"currency"`
	DailyCapMinor      int64  `json:"daily_cap_minor"`
	LifetimeCapMinor   int64  `json:"lifetime_cap_minor"`
	StartsOn           string `json:"starts_on,omitempty"`
	EndsOn             string `json:"ends_on,omitempty"`
	FinalURL           string `json:"final_url,omitempty"`
	PlatformCampaignID string `json:"platform_campaign_id,omitempty"`
	// NextPress is what a person presses next: create_paused, activate or
	// pause; "" for none.
	NextPress     string `json:"next_press,omitempty"`
	BlockedReason string `json:"blocked_reason,omitempty"`
	SpendMinor    int64  `json:"spend_minor"`
	Impressions   int64  `json:"impressions"`
	Clicks        int64  `json:"clicks"`
	LastError     string `json:"last_error,omitempty"`
}

func gtmAdOut(a gtm.Ad) GtmAdOut {
	o := GtmAdOut{
		ID: a.ID, ItemID: a.ItemID, CampaignID: a.CampaignID, Platform: gtmAdPlatformOut(a.Platform), AccountID: a.AccountID,
		Status: string(a.Status), Revision: a.Revision, Currency: a.Currency, DailyCapMinor: a.DailyCapMinor,
		LifetimeCapMinor: a.LifetimeCapMinor, StartsOn: a.StartsOn, EndsOn: a.EndsOn, FinalURL: a.FinalURL,
		PlatformCampaignID: a.PlatformCampaignID, SpendMinor: a.Spend.SpendMinor, Impressions: a.Spend.Impressions,
		Clicks: a.Spend.Clicks, LastError: a.LastError,
	}
	if p := a.NextPress; p != nil {
		switch p.Kind {
		case gtm.AdPressCreatePaused:
			o.NextPress = "create_paused"
		case gtm.AdPressActivate:
			o.NextPress = "activate"
		case gtm.AdPressPause:
			o.NextPress = "pause"
		}
		o.BlockedReason = p.BlockedReason
	}
	return o
}

func jsonResult(out any) ToolResponse {
	b, err := json.Marshal(out)
	if err != nil {
		return NewTextErrorResponse("Could not encode the result: " + err.Error())
	}
	return WithResponseMetadata(NewTextResponse(string(b)), out)
}

const saveGtmAdDraftDescription = "Draft an ad: the platform campaign an AD item will create, through the organization's Cogny connection. " +
	"Give the platform (" + gtmAdPlatformHelpText + "), its account, the exact arguments of the platform's create_campaign tool " +
	"(read the tool's schema with load_tool first; Reliant always creates it paused), the currency and the caps. " +
	"Reliant checks the budget against the caps and the organization's ad caps after converting the platform's unit, and refuses what it cannot check. " +
	"Both caps must be limits the platform itself enforces: a daily budget needs a lifetime budget too, or ends_on where the platform takes one (Google, LinkedIn, OpenAI) with daily × days within the lifetime cap; a lifetime-only budget must be within the daily cap. " +
	"Nothing is created: a person presses Create paused, then Activate, on the ad's card. Use the platform's read tools (cogny__*_get_*, *_list_*) to find accounts and ids first."

func saveGtmAdDraft(ctx context.Context, svc GTMService, actor gtm.Actor, p SaveGtmAdDraftParams) ToolResponse {
	platform, ok := gtmAdPlatformsIn[p.Platform]
	if !ok {
		return NewTextErrorResponse("Invalid platform: use " + gtmAdPlatformHelpText + ". Nothing was saved.")
	}
	ad, err := svc.SaveAdDraft(ctx, actor, gtm.SaveAdDraftInput{
		ItemID: p.ItemID, ExpectedRevision: p.ExpectedRevision, Platform: platform, AccountID: p.AccountID,
		ConnectionID: p.ConnectionID, CreateArgs: p.CreateArguments, BudgetArgs: p.BudgetArguments, Currency: p.Currency,
		DailyCapMinor: p.DailyCapMinor, LifetimeCapMinor: p.LifetimeCapMinor, StartsOn: p.StartsOn, EndsOn: p.EndsOn, FinalURL: p.FinalURL,
	})
	if err != nil {
		return gtmFailure(err, "No such AD item in this organization.", true)
	}
	return jsonResult(gtmAdOut(ad))
}

// ListGtmAdsParams are list_gtm_ads' parameters.
type ListGtmAdsParams struct {
	CampaignID string `json:"campaign_id,omitempty" jsonschema:"description=Only this campaign's ads."`
	ItemID     string `json:"item_id,omitempty" jsonschema:"description=Only this item's ad."`
}

// ListGtmAdsOutput is list_gtm_ads' result.
type ListGtmAdsOutput struct {
	Ads []GtmAdOut `json:"ads"`
	// Caps are the organization's ad caps; nil when none are set (no press
	// can run until an owner or admin sets them).
	Caps *gtm.AdCaps `json:"caps,omitempty"`
}

const listGtmAdsDescription = "List the organization's ads: each AD item's platform, account, status (DRAFT, PAUSED, ACTIVE, ...), caps, synced spend, and the press a person makes next, with why it is blocked if it is. Read-only."

func listGtmAds(ctx context.Context, svc GTMService, actor gtm.Actor, p ListGtmAdsParams) ToolResponse {
	in := gtm.ListAdsInput{}
	if p.CampaignID != "" {
		in.CampaignID = &p.CampaignID
	}
	if p.ItemID != "" {
		in.ItemID = &p.ItemID
	}
	res, err := svc.ListAds(ctx, actor, in)
	if err != nil {
		return gtmFailure(err, "GTM is not available for this run's organization.", false)
	}
	out := ListGtmAdsOutput{Ads: make([]GtmAdOut, 0, len(res.Ads)), Caps: res.Caps}
	for _, a := range res.Ads {
		out.Ads = append(out.Ads, gtmAdOut(a))
	}
	return jsonResult(out)
}

// SyncGtmAdResultsParams are sync_gtm_ad_results' parameters.
type SyncGtmAdResultsParams struct {
	Days int `json:"days,omitempty" jsonschema:"minimum=0,maximum=30,description=How many past days to read (today excluded); 0 is 7."`
}

// SyncGtmAdResultsAd is one ad in sync_gtm_ad_results' result.
type SyncGtmAdResultsAd struct {
	AdID       string `json:"ad_id"`
	ItemID     string `json:"item_id"`
	Platform   string `json:"platform"`
	Days       int    `json:"days"`
	SpendMinor int64  `json:"spend_minor"`
	Currency   string `json:"currency"`
	Error      string `json:"error,omitempty"`
	AutoPaused bool   `json:"auto_paused"`
	// CapAlert is lifetime_80, lifetime_100, daily_exceeded or "".
	CapAlert string `json:"cap_alert,omitempty"`
}

// SyncGtmAdResultsOutput is sync_gtm_ad_results' structured result: what
// the workflow's next node reads.
type SyncGtmAdResultsOutput struct {
	Ads []SyncGtmAdResultsAd `json:"ads"`
	// Alerts counts the ads with a cap alert or an error: the workflow
	// tells a person when it is above 0.
	Alerts int `json:"alerts"`
	// Summary is one line per ad that needs a person.
	Summary string `json:"summary"`
}

const syncGtmAdResultsDescription = "Read every ad's daily spend, impressions and clicks from its platform (read tools only) into GTM, for campaign results. " +
	"The ads-results workflow's step, with no model. It changes nothing on a platform except the one pause a person's Activate pre-approved, when an ad's synced spend reaches its lifetime cap."

func syncGtmAdResults(ctx context.Context, svc GTMService, actor gtm.Actor, p SyncGtmAdResultsParams) ToolResponse {
	res, err := svc.SyncAdResults(ctx, actor, gtm.SyncAdResultsInput{Days: p.Days})
	if err != nil {
		return gtmFailure(err, "GTM is not available for this run's organization.", false)
	}
	out := SyncGtmAdResultsOutput{Ads: make([]SyncGtmAdResultsAd, 0, len(res.Ads))}
	for _, a := range res.Ads {
		out.Ads = append(out.Ads, SyncGtmAdResultsAd{
			AdID: a.AdID, ItemID: a.ItemID, Platform: gtmAdPlatformOut(a.Platform), Days: a.Days, SpendMinor: a.SpendMinor,
			Currency: a.Currency, Error: a.Error, AutoPaused: a.AutoPaused, CapAlert: a.CapAlert,
		})
		if a.Error != "" || a.CapAlert != "" {
			out.Alerts++
			line := fmt.Sprintf("- ad %s (%s):", a.AdID, gtmAdPlatformOut(a.Platform))
			if a.CapAlert != "" {
				line += " cap " + a.CapAlert
			}
			if a.AutoPaused {
				line += ", paused at its lifetime cap"
			}
			if a.Error != "" {
				line += " sync failed: " + a.Error
			}
			out.Summary += line + "\n"
		}
	}
	return jsonResult(out)
}

func NewSaveGtmAdDraftTool(repo runCallerStore, svc GTMService) Tool {
	return newGTMTool(gtmDeps{repo, svc}, ToolSaveGtmAdDraft, saveGtmAdDraftDescription, saveGtmAdDraft)
}

func NewListGtmAdsTool(repo runCallerStore, svc GTMService) Tool {
	return newGTMTool(gtmDeps{repo, svc}, ToolListGtmAds, listGtmAdsDescription, listGtmAds)
}

func NewSyncGtmAdResultsTool(repo runCallerStore, svc GTMService) Tool {
	return newGTMTool(gtmDeps{repo, svc}, ToolSyncGtmAdResults, syncGtmAdResultsDescription, syncGtmAdResults)
}

func (f *ToolsFactory) SaveGtmAdDraft() Tool   { return NewSaveGtmAdDraftTool(f.store(), f.gtm()) }
func (f *ToolsFactory) ListGtmAds() Tool       { return NewListGtmAdsTool(f.store(), f.gtm()) }
func (f *ToolsFactory) SyncGtmAdResults() Tool { return NewSyncGtmAdResultsTool(f.store(), f.gtm()) }
