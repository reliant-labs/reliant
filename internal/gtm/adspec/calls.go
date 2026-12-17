package adspec

import (
	"fmt"
	"strings"
	"time"
)

// BudgetCall is Reddit's budget call after the create (ok false elsewhere).
// budgetArgs is Prepared.BudgetArgs.
func BudgetCall(p Platform, accountID, campaignID string, budgetArgs map[string]any) (action string, args map[string]any, ok bool) {
	if p != RedditAds || budgetArgs == nil {
		return "", nil, false
	}
	args, _ = deepCopy(budgetArgs).(map[string]any)
	args["ad_account_id"] = accountID
	args["campaign_id"] = campaignID
	return BudgetAction(p), args, true
}

// StatusCall is the platform's update_campaign_status call, with the
// account argument where the tool takes one.
func StatusCall(p Platform, accountID, campaignID string, active bool) (action string, args map[string]any) {
	spec := specs[p]
	args = map[string]any{"campaign_id": campaignID}
	if active {
		args[spec.statusKey] = spec.activeValue
	} else {
		args[spec.statusKey] = spec.pausedValue
	}
	if spec.statusAccount {
		args[spec.accountKey] = accountID
	}
	return StatusAction(p), args
}

// gaqlID keeps only the digits of a Google campaign id, so nothing but a
// number ever reaches a GAQL query.
func gaqlID(campaignID string) string {
	var b strings.Builder
	for _, r := range normalizeCampaignID(campaignID) {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "0"
	}
	return b.String()
}

// listLimit is the page asked of list tools that cannot filter by id.
const listLimit = 500

// ReadBackCall is a read action returning this campaign's status and
// budget. Meta and Reddit cannot filter by campaign id: the campaign is
// looked for in a page of listLimit. X's get_campaigns returns no budget
// (it lives on line items), so an X read-back reports status only.
func ReadBackCall(p Platform, accountID, campaignID string) (action string, args map[string]any) {
	switch p {
	case GoogleAds:
		return Action("google_ads_execute_gaql"), map[string]any{
			"customer_id": accountID,
			"query": "SELECT campaign.id, campaign.status, campaign_budget.amount_micros, campaign.end_date_time, customer.currency_code FROM campaign WHERE campaign.id = " +
				gaqlID(campaignID),
		}
	case MetaAds:
		return Action("meta_ads_get_campaigns"), map[string]any{"ad_account_id": accountID, "limit": listLimit}
	case OpenAIAds:
		return Action("openai_ads_get_campaign"), map[string]any{"campaign_id": campaignID}
	case XAds:
		return Action("x_ads_get_campaigns"), map[string]any{"account_id": accountID, "campaign_ids": []any{campaignID}}
	case LinkedInAds:
		return Action("linkedin_ads_get_campaign"), map[string]any{"campaign_id": campaignID, "ad_account_id": accountID}
	case RedditAds:
		return Action("reddit_ads_get_campaigns"), map[string]any{"ad_account_id": accountID, "limit": listLimit}
	}
	return "", nil
}

// ResultsCall is the read action for daily spend, impressions and clicks
// of this campaign over [from, to] (dates, inclusive), one row per day.
func ResultsCall(p Platform, accountID, campaignID string, from, to time.Time) (action string, args map[string]any) {
	f, t := dateOf(from).Format(dateLayout), dateOf(to).Format(dateLayout)
	switch p {
	case GoogleAds:
		return Action("google_ads_execute_gaql"), map[string]any{
			"customer_id": accountID,
			"query": fmt.Sprintf("SELECT segments.date, campaign.id, metrics.cost_micros, metrics.impressions, "+
				"metrics.clicks, metrics.conversions FROM campaign WHERE campaign.id = %s "+
				"AND segments.date BETWEEN '%s' AND '%s'", gaqlID(campaignID), f, t),
		}
	case MetaAds:
		return Action("meta_ads_get_insights"), map[string]any{
			"ad_account_id": accountID, "level": "campaign", "campaign_id": campaignID,
			"time_range_since": f, "time_range_until": t, "time_increment": "1",
		}
	case OpenAIAds:
		return Action("openai_ads_get_insights"), map[string]any{
			"aggregation_level": "campaign", "entity_id": campaignID,
			"start_date": f, "end_date": t, "time_granularity": "daily",
		}
	case XAds:
		// X's end_time is exclusive: the day after `to`.
		return Action("x_ads_get_analytics"), map[string]any{
			"account_id": accountID, "entity": "CAMPAIGN", "entity_ids": []any{campaignID},
			"start_time":  dateOf(from).Format(time.RFC3339),
			"end_time":    dateOf(to).Add(24 * time.Hour).Format(time.RFC3339),
			"granularity": "DAY", "metric_groups": []any{"BILLING", "ENGAGEMENT", "WEB_CONVERSION"},
		}
	case LinkedInAds:
		return Action("linkedin_ads_get_analytics"), map[string]any{
			"ad_account_id": accountID, "start_date": f, "end_date": t,
			"time_granularity": "DAILY", "pivot": "CAMPAIGN", "campaign_ids": []any{campaignID},
		}
	case RedditAds:
		return Action("reddit_ads_get_reporting"), map[string]any{
			"ad_account_id": accountID, "start_date": f, "end_date": t,
			"level": "campaign", "time_granularity": "DAY", "campaign_ids": []any{campaignID},
		}
	}
	return "", nil
}
