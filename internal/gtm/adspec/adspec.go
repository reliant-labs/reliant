package adspec

import (
	"fmt"
	"strings"
)

// Platform is one ad platform Cogny exposes.
type Platform string

const (
	GoogleAds   Platform = "google_ads"
	MetaAds     Platform = "meta_ads"
	OpenAIAds   Platform = "openai_ads"
	XAds        Platform = "x_ads"
	LinkedInAds Platform = "linkedin_ads"
	RedditAds   Platform = "reddit_ads"
)

// Platforms lists every supported platform.
func Platforms() []Platform {
	return []Platform{GoogleAds, MetaAds, OpenAIAds, XAds, LinkedInAds, RedditAds}
}

// Valid reports whether p is a supported platform.
func (p Platform) Valid() bool {
	_, ok := specs[p]
	return ok
}

// DisplayName is the platform's name for people.
func (p Platform) DisplayName() string {
	if s, ok := specs[p]; ok {
		return s.display
	}
	return string(p)
}

// Action returns the catalog action for a Cogny tool id: "cogny/<id>@1".
func Action(id string) string { return "cogny/" + id + "@1" }

// Tool returns the agent tool name of a Cogny action: "cogny/x@1" ->
// "cogny__x". It returns "" for anything that is not a Cogny action.
func Tool(action string) string {
	rest, ok := strings.CutPrefix(action, "cogny/")
	if !ok {
		return ""
	}
	at := strings.LastIndexByte(rest, '@')
	if at <= 0 {
		return ""
	}
	return "cogny__" + rest[:at]
}

// CreateAction is the platform's create_campaign action.
func CreateAction(p Platform) string { return Action(string(p) + "_create_campaign") }

// StatusAction is the platform's update_campaign_status action.
func StatusAction(p Platform) string { return Action(string(p) + "_update_campaign_status") }

// BudgetAction is the action setting a campaign's budget after the
// create: only Reddit has one ("" elsewhere, the budget is in the create).
func BudgetAction(p Platform) string {
	if p == RedditAds {
		return Action("reddit_ads_update_campaign_budget")
	}
	return ""
}

// Error is a refusal a person or agent can act on.
type Error struct {
	Field   string
	Message string
}

func (e *Error) Error() string { return fmt.Sprintf("%s: %s", e.Field, e.Message) }

func refuse(field, format string, args ...any) *Error {
	return &Error{Field: field, Message: fmt.Sprintf(format, args...)}
}

// platformSpec is what differs between platforms' create tools.
type platformSpec struct {
	display string
	// createKeys is every property of the create tool's input schema.
	createKeys []string
	// required is the schema's required keys.
	required []string
	// accountKey is the create (and status) tool's account argument; ""
	// when the tool takes none (OpenAI: the account is the connection).
	accountKey string
	// statusAccount: update_campaign_status takes accountKey too.
	statusAccount bool
	statusKey     string
	pausedValue   string
	activeValue   string
}

var specs = map[Platform]platformSpec{
	GoogleAds: {
		display: "Google Ads",
		createKeys: []string{"name", "app_id", "status", "end_date", "app_store", "feed_label", "start_date",
			"customer_id", "merchant_id", "target_roas", "enable_local", "geo_target_ids", "language_codes",
			"geo_target_type", "network_settings", "campaign_priority", "login_customer_id", "target_cpa_micros",
			"budget_amount_micros", "bidding_strategy_type", "cpc_bid_ceiling_micros", "advertising_channel_type",
			"geo_target_country_codes", "logo_asset_resource_name", "advertising_channel_sub_type",
			"ad_serving_optimization_status", "business_name_asset_resource_name",
			"landscape_logo_asset_resource_name", "ignore_brand_exclusion_in_shopping_ads",
			"app_campaign_bidding_strategy_goal_type"},
		required:      []string{"customer_id", "name", "budget_amount_micros"},
		accountKey:    "customer_id",
		statusAccount: true,
		statusKey:     "status", pausedValue: "PAUSED", activeValue: "ENABLED",
	},
	MetaAds: {
		display: "Meta Ads",
		createKeys: []string{"name", "status", "objective", "bid_strategy", "daily_budget", "ad_account_id",
			"lifetime_budget", "use_campaign_budget", "special_ad_categories", "is_skadnetwork_attribution"},
		required:   []string{"ad_account_id", "name", "objective"},
		accountKey: "ad_account_id",
		statusKey:  "status", pausedValue: "PAUSED", activeValue: "ACTIVE",
	},
	OpenAIAds: {
		display: "OpenAI Ads",
		createKeys: []string{"mode", "name", "status", "end_time", "targeting", "start_time", "description",
			"bidding_type", "product_feed_id", "daily_spend_limit_micros", "lifetime_spend_limit_micros",
			"conversion_event_setting_ids", "landing_page_query_string_template"},
		required:  []string{"name"},
		statusKey: "status", pausedValue: "paused", activeValue: "active",
	},
	XAds: {
		display: "X Ads",
		createKeys: []string{"name", "account_id", "entity_status", "standard_delivery", "budget_optimization",
			"funding_instrument_id", "daily_budget_amount_local_micro", "total_budget_amount_local_micro"},
		required:      []string{"account_id", "name", "funding_instrument_id"},
		accountKey:    "account_id",
		statusAccount: true,
		statusKey:     "entity_status", pausedValue: "PAUSED", activeValue: "ACTIVE",
	},
	LinkedInAds: {
		display: "LinkedIn Ads",
		createKeys: []string{"name", "status", "end_date", "cost_type", "start_date", "ad_account_id",
			"locale_country", "objective_type", "locale_language", "political_intent", "unit_cost_amount",
			"campaign_group_id", "targeting_criteria", "daily_budget_amount", "daily_budget_currency",
			"offsite_delivery_enabled", "optimization_target_type"},
		required:      []string{"name", "campaign_group_id", "objective_type", "daily_budget_amount"},
		accountKey:    "ad_account_id",
		statusAccount: true,
		statusKey:     "status", pausedValue: "PAUSED", activeValue: "ACTIVE",
	},
	RedditAds: {
		display: "Reddit Ads",
		createKeys: []string{"name", "status", "end_time", "objective", "start_time", "ad_account_id",
			"funding_instrument_id"},
		required:      []string{"ad_account_id", "name", "objective"},
		accountKey:    "ad_account_id",
		statusAccount: true,
		statusKey:     "status", pausedValue: "PAUSED", activeValue: "ACTIVE",
	},
}

// normalizeAccount strips the spellings a platform accepts for the same
// account: Google's dashes, Meta's act_ prefix, LinkedIn's URN.
func normalizeAccount(p Platform, id string) string {
	id = strings.TrimSpace(id)
	switch p {
	case GoogleAds:
		id = strings.ReplaceAll(id, "-", "")
	case MetaAds:
		id = strings.TrimPrefix(id, "act_")
	case LinkedInAds:
		id = strings.TrimPrefix(id, "urn:li:sponsoredAccount:")
	}
	return id
}

// normalizeCampaignID reduces a Google resource name or a LinkedIn URN to
// the bare id.
func normalizeCampaignID(id string) string {
	id = strings.TrimSpace(id)
	if i := strings.LastIndex(id, "/campaigns/"); i >= 0 {
		id = id[i+len("/campaigns/"):]
	}
	id = strings.TrimPrefix(id, "urn:li:sponsoredCampaign:")
	return id
}
