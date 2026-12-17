package adspec

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// Draft is an agent's proposed campaign on one platform, with the caps a
// person approved.
type Draft struct {
	Platform   Platform
	AccountID  string
	CreateArgs map[string]any // the agent's create_campaign arguments
	BudgetArgs map[string]any // Reddit only (nil elsewhere; non-nil elsewhere is an *Error)
	Currency   string         // ISO 4217 upper
	// DailyCapMinor and LifetimeCapMinor are the approved caps in minor
	// units of Currency.
	DailyCapMinor, LifetimeCapMinor int64
	StartsOn, EndsOn                *time.Time // dates (UTC midnight) or nil
}

// Prepared is what is stored and sent for a Draft.
type Prepared struct {
	// CreateArgs is a deep copy with the status forced paused, the account
	// argument set and the currency argument set where the platform has one.
	CreateArgs map[string]any
	// BudgetArgs (Reddit) is a deep copy without ad_account_id/campaign_id,
	// which BudgetCall fills; nil elsewhere.
	BudgetArgs map[string]any
	// DailyMinor and LifetimeMinor are the budget the calls ask for, in
	// minor units (0 = that kind not set).
	DailyMinor, LifetimeMinor int64
}

const (
	fCreate   = "create_arguments"
	fBudget   = "budget_arguments"
	fAccount  = "account_id"
	fCurrency = "currency"
	fDailyCap = "daily_cap_minor"
	fLifeCap  = "lifetime_cap_minor"
	fStarts   = "starts_on"
	fEnds     = "ends_on"
	fPlatform = "platform"

	// dateLayout is the start_date/end_date format of Google's and
	// LinkedIn's create tools ("YYYY-MM-DD", the account's timezone).
	dateLayout = "2006-01-02"
)

var currencyRe = regexp.MustCompile(`^[A-Z]{3}$`)

// EnforcesEndDate reports whether the create call carries the approved end date.
func EnforcesEndDate(p Platform) bool {
	return p == GoogleAds || p == LinkedInAds || p == OpenAIAds
}

// ActivationBlock explains platform limitations before offering activation.
func ActivationBlock(p Platform, hasEndDate bool) string {
	if p == XAds {
		return "X Ads activation is unavailable: its campaign read-back does not return a verifiable campaign budget."
	}
	if hasEndDate && !EnforcesEndDate(p) {
		return "This platform cannot enforce the approved end date; this ad cannot be activated."
	}
	return ""
}

// SpendBoundBlock says why a campaign's budgets leave a cap enforced only by
// Reliant's delayed results sync rather than by the platform, or "" when
// both are platform limits: a daily budget bounds a day only when it is
// set, or when a lifetime-only budget is itself within the daily cap; a
// lifetime budget, or a daily budget with an end date the platform
// enforces, bounds the whole run. dailyMinor and lifetimeMinor are 0 when
// absent. Prepare checks the end date's arithmetic; Activate applies this
// to what the platform reads back.
func SpendBoundBlock(p Platform, dailyMinor, lifetimeMinor int64, hasEndDate bool, dailyCapMinor int64) string {
	if dailyMinor == 0 && lifetimeMinor > dailyCapMinor {
		return fmt.Sprintf("a lifetime-only budget of %d exceeds the daily cap %d, and all of it could be spent in one day: set a daily budget too where the platform allows it, or a lifetime budget within the daily cap", lifetimeMinor, dailyCapMinor)
	}
	if lifetimeMinor == 0 && (!hasEndDate || !EnforcesEndDate(p)) {
		if EnforcesEndDate(p) {
			return "a daily budget alone has no limit " + p.DisplayName() + " enforces within the lifetime cap: set an end date (ends_on) or a lifetime budget"
		}
		return "a daily budget alone has no limit " + p.DisplayName() + " enforces within the lifetime cap: use a lifetime budget within the daily cap instead"
	}
	return ""
}

// ActivationBound says why a paused campaign, as its read-back obs shows
// it, may not be started today, or "" when the platform itself holds it to
// the caps. It reads the platform's own budget and end date, never the
// draft's, so a budget raised or an end date removed or moved on the
// platform is caught. spentMinor is the most the campaign may already have
// spent (its earlier runs' bound, or its synced spend when that is more);
// A budget whose currency the read-back does not state, or states as
// another than the caps', or none above zero (a zero budget is an unset
// limit), is refused. What the lifetime cap
// leaves after spentMinor must hold this run: a lifetime
// budget within it, or a daily budget times the days from today to the end
// date the platform reports. A lifetime-only budget must also be within the
// daily cap, since all of it could be spent in one day. Each budget against
// its own cap is the caller's check.
func ActivationBound(p Platform, obs Observed, today time.Time, currency string, dailyCapMinor, lifetimeCapMinor, spentMinor int64) string {
	left := max(lifetimeCapMinor-spentMinor, 0)
	switch {
	case obs.Currency == "":
		return p.DisplayName() + "'s answer did not say which currency the budget is in, so Reliant could not check it against caps in " + currency
	case obs.Currency != currency:
		return fmt.Sprintf("%s reports its budget in %s, not the %s its caps are in", p.DisplayName(), obs.Currency, currency)
	case !obs.HasDaily && !obs.HasLifetime:
		return "it reports no budget above zero, so nothing on the platform limits what it spends"
	case !obs.HasDaily && obs.HasLifetime && obs.LifetimeMinor > dailyCapMinor:
		return fmt.Sprintf("its lifetime-only budget of %d is above the daily cap %d, and all of it could be spent in one day", obs.LifetimeMinor, dailyCapMinor)
	case obs.HasLifetime:
		if obs.LifetimeMinor > left {
			return fmt.Sprintf("its lifetime budget of %d is more than the %d the lifetime cap leaves after what its earlier runs could have spent", obs.LifetimeMinor, left)
		}
		return ""
	case !EnforcesEndDate(p):
		return "it has a daily budget and no lifetime budget, and " + p.DisplayName() + " enforces no end date Reliant can check, so nothing on the platform holds it to the lifetime cap"
	case !obs.HasEnd:
		return p.DisplayName() + "'s answer did not include an end date Reliant could read, so nothing it reported holds the daily budget to the lifetime cap"
	}
	today = dateOf(today)
	if obs.EndsOn.Before(today) {
		return "it ended on " + obs.EndsOn.Format(dateLayout) + " on " + p.DisplayName()
	}
	days := int64(obs.EndsOn.Sub(today)/(24*time.Hour)) + 1
	if obs.DailyMinor > left/days || obs.DailyMinor*days > left {
		return fmt.Sprintf("its daily budget of %d for the %d days to its end on %s is more than the %d the lifetime cap leaves after what its earlier runs could have spent", obs.DailyMinor, days, obs.EndsOn.Format(dateLayout), left)
	}
	return ""
}

// Prepare validates d at today (a date) and returns what is stored and
// sent. Every refusal is an *Error naming the field.
//
// Budgets are converted to minor units of d.Currency rounding up, then
// checked against the caps. Both caps must be limits the platform itself
// enforces (SpendBoundBlock), never only the ads-results sync's pause,
// which reports a day late: a campaign with only a daily budget needs an
// end date with daily × days within the lifetime cap, and one with only a
// lifetime budget needs that budget within the daily cap.
//
// Dates: Google and LinkedIn take start_date/end_date as "YYYY-MM-DD";
// OpenAI takes start_time/end_time as unix seconds, filled here as UTC
// midnight of StartsOn and UTC midnight after EndsOn (end of that day).
// Meta, X and Reddit reject EndsOn because their campaign create calls
// cannot enforce it here (Reddit's start_time and end_time are also refused).
func Prepare(d Draft, today time.Time) (Prepared, error) {
	spec, ok := specs[d.Platform]
	if !ok {
		return Prepared{}, refuse(fPlatform, "unsupported ad platform %q", d.Platform)
	}
	if strings.TrimSpace(d.AccountID) == "" {
		return Prepared{}, refuse(fAccount, "an ad account is required")
	}
	if !currencyRe.MatchString(d.Currency) {
		return Prepared{}, refuse(fCurrency, "%q is not an ISO 4217 currency code (three upper-case letters)", d.Currency)
	}
	if d.DailyCapMinor <= 0 {
		return Prepared{}, refuse(fDailyCap, "the daily cap must be positive")
	}
	if d.LifetimeCapMinor <= 0 {
		return Prepared{}, refuse(fLifeCap, "the lifetime cap must be positive")
	}
	if d.LifetimeCapMinor < d.DailyCapMinor {
		return Prepared{}, refuse(fLifeCap, "the lifetime cap is below the daily cap")
	}
	today = dateOf(today)
	if d.StartsOn != nil && dateOf(*d.StartsOn).Before(today) {
		return Prepared{}, refuse(fStarts, "the start date %s is in the past", dateOf(*d.StartsOn).Format(dateLayout))
	}
	if d.EndsOn != nil {
		if !EnforcesEndDate(d.Platform) {
			return Prepared{}, refuse(fEnds, "%s cannot enforce an approved end date; omit ends_on", d.Platform.DisplayName())
		}
		end := dateOf(*d.EndsOn)
		if end.Before(today) {
			return Prepared{}, refuse(fEnds, "the end date %s is in the past", end.Format(dateLayout))
		}
		if d.StartsOn != nil && end.Before(dateOf(*d.StartsOn)) {
			return Prepared{}, refuse(fEnds, "the end date is before the start date")
		}
	}

	if d.CreateArgs == nil {
		return Prepared{}, refuse(fCreate, "the create_campaign arguments are missing")
	}
	args, _ := deepCopy(d.CreateArgs).(map[string]any)
	var unknown []string
	for k := range args {
		if !slices.Contains(spec.createKeys, k) {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return Prepared{}, refuse(fCreate, "%s has no argument %s", CreateAction(d.Platform), strings.Join(unknown, ", "))
	}
	for _, k := range spec.required {
		if k == spec.accountKey {
			continue
		}
		if v, ok := args[k]; !ok || v == nil {
			return Prepared{}, refuse(fCreate, "the required argument %s is missing", k)
		}
	}

	// Account.
	if spec.accountKey != "" {
		if v, ok := args[spec.accountKey]; ok && v != nil {
			s, isStr := v.(string)
			if !isStr {
				return Prepared{}, refuse(fCreate, "%s must be a string", spec.accountKey)
			}
			if normalizeAccount(d.Platform, s) != normalizeAccount(d.Platform, d.AccountID) {
				return Prepared{}, refuse(fCreate, "%s %q is not the campaign's ad account %q", spec.accountKey, s, d.AccountID)
			}
		}
		args[spec.accountKey] = d.AccountID
	}

	// Status: always created paused, whatever the draft says.
	args[spec.statusKey] = spec.pausedValue

	if d.Platform != RedditAds && d.BudgetArgs != nil {
		return Prepared{}, refuse(fBudget, "%s takes its budget in the create arguments", d.Platform.DisplayName())
	}

	out := Prepared{CreateArgs: args}
	exp := MinorExponent(d.Currency)
	var err error
	switch d.Platform {
	case GoogleAds:
		out.DailyMinor, err = microsArg(args, fCreate, "budget_amount_micros", exp)
	case MetaAds:
		err = prepareMeta(args, &out)
	case OpenAIAds:
		if out.DailyMinor, err = microsArg(args, fCreate, "daily_spend_limit_micros", exp); err == nil {
			out.LifetimeMinor, err = microsArg(args, fCreate, "lifetime_spend_limit_micros", exp)
		}
	case XAds:
		err = prepareX(args, &out, exp)
	case LinkedInAds:
		err = prepareLinkedIn(args, &out, d.Currency, exp)
	case RedditAds:
		err = prepareReddit(args, d.BudgetArgs, &out, exp)
	}
	if err != nil {
		return Prepared{}, err
	}
	if out.DailyMinor == 0 && out.LifetimeMinor == 0 {
		field := fCreate
		if d.Platform == RedditAds {
			field = fBudget
		}
		return Prepared{}, refuse(field, "no budget: Reliant checks a campaign-level budget before it is created")
	}
	if out.DailyMinor > d.DailyCapMinor {
		return Prepared{}, refuse(fDailyCap, "the daily budget %d exceeds the daily cap %d (minor units of %s)", out.DailyMinor, d.DailyCapMinor, d.Currency)
	}
	if out.LifetimeMinor > d.LifetimeCapMinor {
		return Prepared{}, refuse(fLifeCap, "the lifetime budget %d exceeds the lifetime cap %d (minor units of %s)", out.LifetimeMinor, d.LifetimeCapMinor, d.Currency)
	}
	if reason := SpendBoundBlock(d.Platform, out.DailyMinor, out.LifetimeMinor, d.EndsOn != nil, d.DailyCapMinor); reason != "" {
		field := fCreate
		switch {
		case out.DailyMinor == 0:
			field = fDailyCap
		case EnforcesEndDate(d.Platform):
			field = fEnds
		case d.Platform == RedditAds:
			field = fBudget
		}
		return Prepared{}, refuse(field, "%s", reason)
	}
	if out.LifetimeMinor == 0 && d.EndsOn != nil {
		start := today
		if d.StartsOn != nil {
			start = dateOf(*d.StartsOn)
		}
		days := int64(dateOf(*d.EndsOn).Sub(start)/(24*time.Hour)) + 1
		if out.DailyMinor > d.LifetimeCapMinor/days || out.DailyMinor*days > d.LifetimeCapMinor {
			return Prepared{}, refuse(fLifeCap, "a daily budget of %d over %d days exceeds the lifetime cap %d (minor units of %s)", out.DailyMinor, days, d.LifetimeCapMinor, d.Currency)
		}
	}

	switch d.Platform {
	case GoogleAds, LinkedInAds:
		err = prepareDateArgs(args, d, today)
	case OpenAIAds:
		err = prepareUnixArgs(args, d, today)
	case RedditAds:
		for _, k := range []string{"start_time", "end_time"} {
			if v, ok := args[k]; ok && v != nil {
				return Prepared{}, refuse(fCreate, "%s is not supported: Reliant does not check Reddit campaign times; omit it", k)
			}
		}
	}
	if err != nil {
		return Prepared{}, err
	}
	return out, nil
}

// microsArg reads an optional micros argument as minor units (round up);
// absent or null is 0.
func microsArg(args map[string]any, field, key string, exp int) (int64, error) {
	v, ok := args[key]
	if !ok || v == nil {
		return 0, nil
	}
	n, err := strictInt(v)
	if err != nil {
		return 0, refuse(field, "%s: %v", key, err)
	}
	if n == 0 {
		return 0, refuse(field, "%s must be positive", key)
	}
	return microsToMinor(n, exp, true), nil
}

func prepareMeta(args map[string]any, out *Prepared) error {
	if v, ok := args["use_campaign_budget"]; ok && v != nil {
		b, isBool := v.(bool)
		if !isBool {
			return refuse(fCreate, "use_campaign_budget must be true or false")
		}
		if !b {
			return refuse(fCreate, "use_campaign_budget false puts the budget on ad sets, which Reliant cannot check; set a campaign budget")
		}
	}
	var err error
	// Meta's daily_budget / lifetime_budget are already minor units ("cents").
	if out.DailyMinor, err = minorArg(args, "daily_budget"); err != nil {
		return err
	}
	if out.LifetimeMinor, err = minorArg(args, "lifetime_budget"); err != nil {
		return err
	}
	if out.DailyMinor > 0 && out.LifetimeMinor > 0 {
		return refuse(fCreate, "set only one of daily_budget and lifetime_budget")
	}
	return nil
}

func minorArg(args map[string]any, key string) (int64, error) {
	v, ok := args[key]
	if !ok || v == nil {
		return 0, nil
	}
	n, err := strictInt(v)
	if err != nil {
		return 0, refuse(fCreate, "%s: %v", key, err)
	}
	if n == 0 {
		return 0, refuse(fCreate, "%s must be positive", key)
	}
	return n, nil
}

func prepareX(args map[string]any, out *Prepared, exp int) error {
	if v, ok := args["budget_optimization"]; ok && v != nil {
		s, _ := v.(string)
		switch strings.ToUpper(s) {
		case "CAMPAIGN":
		case "LINE_ITEM":
			return refuse(fCreate, "budget_optimization LINE_ITEM puts the budget on line items, which Reliant cannot check; use CAMPAIGN")
		default:
			return refuse(fCreate, "budget_optimization %v is not CAMPAIGN", v)
		}
	}
	var err error
	if out.DailyMinor, err = microsArg(args, fCreate, "daily_budget_amount_local_micro", exp); err != nil {
		return err
	}
	out.LifetimeMinor, err = microsArg(args, fCreate, "total_budget_amount_local_micro", exp)
	return err
}

func prepareLinkedIn(args map[string]any, out *Prepared, currency string, exp int) error {
	v := args["daily_budget_amount"]
	s, isStr := v.(string)
	if !isStr {
		return refuse(fCreate, `daily_budget_amount must be a decimal string such as "50.00"`)
	}
	n, err := decimalToMinor(s, exp, true)
	if err != nil {
		return refuse(fCreate, "daily_budget_amount: %v", err)
	}
	if n == 0 {
		return refuse(fCreate, "daily_budget_amount must be positive")
	}
	out.DailyMinor = n
	if c, ok := args["daily_budget_currency"]; ok && c != nil {
		cs, _ := c.(string)
		if cs != currency {
			return refuse(fCreate, "daily_budget_currency %v is not the campaign currency %s", c, currency)
		}
	}
	args["daily_budget_currency"] = currency
	return nil
}

func prepareReddit(args, budget map[string]any, out *Prepared, exp int) error {
	if budget == nil {
		return refuse(fBudget, "no budget: Reliant checks a campaign-level budget before it is created")
	}
	b, _ := deepCopy(budget).(map[string]any)
	for k := range b {
		switch k {
		case "daily_budget_micro", "lifetime_budget_micro":
		case "ad_account_id", "campaign_id":
			return refuse(fBudget, "%s is filled by Reliant; omit it", k)
		case "daily_budget", "lifetime_budget", "goal_value_micro":
			return refuse(fBudget, "%s is not accepted; give daily_budget_micro or lifetime_budget_micro so the units are exact", k)
		default:
			return refuse(fBudget, "%s has no argument %s", BudgetAction(RedditAds), k)
		}
	}
	var err error
	if out.DailyMinor, err = microsArg(b, fBudget, "daily_budget_micro", exp); err != nil {
		return err
	}
	if out.LifetimeMinor, err = microsArg(b, fBudget, "lifetime_budget_micro", exp); err != nil {
		return err
	}
	if (out.DailyMinor > 0) == (out.LifetimeMinor > 0) {
		return refuse(fBudget, "give exactly one of daily_budget_micro and lifetime_budget_micro")
	}
	out.BudgetArgs = b
	return nil
}

// prepareDateArgs checks and fills Google/LinkedIn start_date/end_date.
func prepareDateArgs(args map[string]any, d Draft, today time.Time) error {
	start, err := dateArg(args, "start_date")
	if err != nil {
		return err
	}
	end, err := dateArg(args, "end_date")
	if err != nil {
		return err
	}
	if err := checkWindow(start, end, d, today); err != nil {
		return err
	}
	if start == nil && d.StartsOn != nil {
		args["start_date"] = dateOf(*d.StartsOn).Format(dateLayout)
	}
	if end == nil && d.EndsOn != nil {
		args["end_date"] = dateOf(*d.EndsOn).Format(dateLayout)
	}
	return nil
}

func dateArg(args map[string]any, key string) (*time.Time, error) {
	v, ok := args[key]
	if !ok || v == nil {
		return nil, nil
	}
	s, isStr := v.(string)
	if !isStr {
		return nil, refuse(fCreate, "%s must be a YYYY-MM-DD string", key)
	}
	t, err := time.Parse(dateLayout, s)
	if err != nil {
		return nil, refuse(fCreate, "%s %q is not a YYYY-MM-DD date", key, s)
	}
	return &t, nil
}

// prepareUnixArgs checks and fills OpenAI's start_time/end_time.
func prepareUnixArgs(args map[string]any, d Draft, today time.Time) error {
	var start, end *time.Time
	for _, k := range []string{"start_time", "end_time"} {
		v, ok := args[k]
		if !ok || v == nil {
			continue
		}
		n, err := strictInt(v)
		if err != nil {
			return refuse(fCreate, "%s must be unix seconds: %v", k, err)
		}
		t := time.Unix(n, 0).UTC()
		if k == "start_time" {
			start = &t
		} else {
			// The end instant's day; an end at exactly midnight ends the day before.
			e := dateOf(t.Add(-time.Second))
			if t.Equal(dateOf(t)) {
				end = &e
			} else {
				e = dateOf(t)
				end = &e
			}
		}
	}
	var startDay *time.Time
	if start != nil {
		s := dateOf(*start)
		startDay = &s
	}
	if err := checkWindow(startDay, end, d, today); err != nil {
		return err
	}
	if start == nil && d.StartsOn != nil {
		args["start_time"] = dateOf(*d.StartsOn).Unix()
	}
	if end == nil && d.EndsOn != nil {
		args["end_time"] = dateOf(*d.EndsOn).Add(24 * time.Hour).Unix()
	}
	return nil
}

// checkWindow requires argument dates to be today or later and inside
// [StartsOn, EndsOn] where those are set.
func checkWindow(start, end *time.Time, d Draft, today time.Time) error {
	if start != nil {
		if start.Before(today) {
			return refuse(fCreate, "the campaign start %s is in the past", start.Format(dateLayout))
		}
		if d.StartsOn != nil && start.Before(dateOf(*d.StartsOn)) {
			return refuse(fCreate, "the campaign start %s is before the approved start %s", start.Format(dateLayout), dateOf(*d.StartsOn).Format(dateLayout))
		}
		if d.EndsOn != nil && start.After(dateOf(*d.EndsOn)) {
			return refuse(fCreate, "the campaign start %s is after the approved end %s", start.Format(dateLayout), dateOf(*d.EndsOn).Format(dateLayout))
		}
	}
	if end != nil {
		if end.Before(today) {
			return refuse(fCreate, "the campaign end %s is in the past", end.Format(dateLayout))
		}
		if d.EndsOn != nil && end.After(dateOf(*d.EndsOn)) {
			return refuse(fCreate, "the campaign end %s is after the approved end %s", end.Format(dateLayout), dateOf(*d.EndsOn).Format(dateLayout))
		}
		if d.StartsOn != nil && end.Before(dateOf(*d.StartsOn)) {
			return refuse(fCreate, "the campaign end %s is before the approved start %s", end.Format(dateLayout), dateOf(*d.StartsOn).Format(dateLayout))
		}
		if start != nil && end.Before(*start) {
			return refuse(fCreate, "the campaign ends before it starts")
		}
	}
	return nil
}

func dateOf(t time.Time) time.Time {
	y, m, dd := t.Date()
	return time.Date(y, m, dd, 0, 0, 0, 0, time.UTC)
}

func deepCopy(v any) any {
	switch x := v.(type) {
	case map[string]any:
		m := make(map[string]any, len(x))
		for k, e := range x {
			m[k] = deepCopy(e)
		}
		return m
	case []any:
		s := make([]any, len(x))
		for i, e := range x {
			s[i] = deepCopy(e)
		}
		return s
	case []string:
		return slices.Clone(x)
	}
	return v
}
