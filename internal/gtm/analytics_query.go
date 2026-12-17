// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"
)

// AnalyticsTemplate names one of the server-built product-analytics queries.
// A caller picks a template and its parameters; it never supplies SQL.
type AnalyticsTemplate string

// AnalyticsTemplate values (plan B.5).
const (
	// AnalyticsEventCounts is the top Limit events by count in the window.
	// Events, when given, restricts the count to those events.
	AnalyticsEventCounts AnalyticsTemplate = "event_counts"
	// AnalyticsEventTrend is the daily count of each of 1 to MaxTrendEvents
	// events.
	AnalyticsEventTrend AnalyticsTemplate = "event_trend"
	// AnalyticsPropertyBreakdown is one event's count grouped by the values of
	// one of its properties, the top Limit values.
	AnalyticsPropertyBreakdown AnalyticsTemplate = "property_breakdown"
	// AnalyticsFunnel is a funnel over MinFunnelSteps to MaxFunnelSteps
	// events, in order.
	AnalyticsFunnel AnalyticsTemplate = "funnel"
	// AnalyticsActiveUsers is the number of distinct signed-in users active
	// in each Period of the window (DAU, WAU, MAU). Events, when given,
	// counts only users who sent one of them.
	AnalyticsActiveUsers AnalyticsTemplate = "active_users"
	// AnalyticsRetention is, for each week or month Period of the window,
	// the users active in it and in the period before (retained), in the
	// period before only (churned), and in it only (new: first seen, or back
	// after a gap). Events, when given, counts only those events as activity.
	AnalyticsRetention AnalyticsTemplate = "retention"
	// AnalyticsCampaignAttribution is, per utm_campaign of Campaigns and
	// its utm_content and utm_source, the visitor-days whose page views
	// carried it and the signed-in users whose sign-up event (Events,
	// DefaultSignupEvents when empty) carried it: what a GTM campaign's
	// tagged links brought. A group is shown when either count reaches
	// MinAttributionGroup; a count under it is withheld (AnalyticsRow.Hidden),
	// and a group with both under it is hidden. utm_content values not in
	// Contents (nor an email's step-<n>) come back as OtherContent.
	AnalyticsCampaignAttribution AnalyticsTemplate = "campaign_attribution"
)

// The campaign_attribution template's limits and fixed values.
const (
	// MaxAttributionCampaigns bounds Campaigns: a campaign's current key
	// and the keys it had before.
	MaxAttributionCampaigns = 20
	// MaxAttributionContents bounds Contents: a campaign's item ids.
	MaxAttributionContents = 500
	// MinAttributionGroup is the k of campaign_attribution's k-anonymity:
	// a count of visitor-days or of signed-in users under it is withheld.
	MinAttributionGroup = 3
	// OtherContent is a utm_content the query did not name (and no
	// step-<n>): a hand-made or rewritten link.
	OtherContent = "(other)"
)

// DefaultSignupEvents are the sign-up events campaign_attribution reads when
// a query names none: Reliant's own, which carries the visit's utm_* (the
// control plane's first-touch attribution).
var DefaultSignupEvents = []string{"user_signed_up"}

// attributionKey is a utm_campaign key campaign_attribution reads, and
// attributionContent a utm_content it names.
var (
	attributionKey     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	attributionContent = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
)

// PeriodTemplate reports whether t reads its window as consecutive periods
// (active_users, retention).
func (t AnalyticsTemplate) PeriodTemplate() bool {
	return t == AnalyticsActiveUsers || t == AnalyticsRetention
}

// AnalyticsPeriod is how long one period of active_users or retention is.
type AnalyticsPeriod string

// AnalyticsPeriod values. A period is a fixed length of time, counted back
// from the window's end: a month is 30 days, never a calendar month, so each
// month is one read of the control plane's 30-day sql panel (a calendar
// month of 31 days would not fit in one).
const (
	PeriodDay   AnalyticsPeriod = "day"
	PeriodWeek  AnalyticsPeriod = "week"
	PeriodMonth AnalyticsPeriod = "month"
)

// Duration is the period's length; 0 for an unknown period.
func (p AnalyticsPeriod) Duration() time.Duration {
	switch p {
	case PeriodDay:
		return 24 * time.Hour
	case PeriodWeek:
		return 7 * 24 * time.Hour
	case PeriodMonth:
		return 30 * 24 * time.Hour
	}
	return 0
}

// MaxPeriods is the most periods one active_users or retention read
// returns: 90 days, 52 weeks or 13 months (one read of the control plane per
// 30 days of days, per 4 weeks, and per month, so at most 13).
func (p AnalyticsPeriod) MaxPeriods() int {
	switch p {
	case PeriodDay:
		return 90
	case PeriodWeek:
		return 52
	case PeriodMonth:
		return 13
	}
	return 0
}

// DefaultPeriods is how many periods a query with no From reads: 30 days,
// 12 weeks or 6 months.
func (p AnalyticsPeriod) DefaultPeriods() int {
	switch p {
	case PeriodDay:
		return 30
	case PeriodWeek:
		return 12
	case PeriodMonth:
		return 6
	}
	return 0
}

// Analytics limits.
const (
	// DefaultAnalyticsWindow is the window a query with no From covers.
	DefaultAnalyticsWindow = 7 * 24 * time.Hour
	// MaxAnalyticsWindow is the longest window a funnel reads (control
	// plane's QueryPanel funnel cap).
	MaxAnalyticsWindow = 90 * 24 * time.Hour
	// MaxSQLAnalyticsWindow is the longest window the sql templates
	// (event_counts, event_trend, property_breakdown) read: control plane's
	// QueryPanel caps sql panels at 30 days.
	MaxSQLAnalyticsWindow = 30 * 24 * time.Hour
	// DefaultAnalyticsRows and MaxAnalyticsRows bound a result's rows.
	DefaultAnalyticsRows = 50
	MaxAnalyticsRows     = 200
	// MaxTrendEvents bounds event_trend's and event_counts' event lists.
	MaxTrendEvents = 10
	// MinFunnelSteps and MaxFunnelSteps bound a funnel.
	MinFunnelSteps = 2
	MaxFunnelSteps = 10
)

// analyticsName is what an event or property name may be. Names are still
// emitted as escaped literals, never interpolated; this keeps them boring.
var analyticsName = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,64}$`)

// ValidAnalyticsName reports whether s may name an event or a property.
func ValidAnalyticsName(s string) bool { return analyticsName.MatchString(s) }

// analyticsID is what a project id may be.
var analyticsID = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)

// AnalyticsQuery is one template with its parameters.
type AnalyticsQuery struct {
	Template AnalyticsTemplate
	// Events are the event names the template reads: optional for
	// event_counts (at most MaxTrendEvents), 1 to MaxTrendEvents for
	// event_trend, exactly one for property_breakdown, and the steps in
	// order for a funnel.
	Events []string
	// Property is property_breakdown's property; empty for the others.
	Property string
	// Period is active_users' (day, week or month) and retention's (week or
	// month) period; empty for the others. The window is read as the whole
	// periods that end at To, counted back from it: Resolve moves From to
	// the first one's start.
	Period AnalyticsPeriod
	// The window, half-open: From <= event time < To. A zero To is now, a
	// zero From is To minus DefaultAnalyticsWindow (for active_users and
	// retention, DefaultPeriods periods); at most MaxSQLAnalyticsWindow long
	// for the sql templates, MaxAnalyticsWindow for a funnel, and
	// Period.MaxPeriods periods for active_users and retention.
	From time.Time
	To   time.Time
	// Limit caps the rows; 0 is DefaultAnalyticsRows (MaxAnalyticsRows for
	// active_users and retention, which return one row per period), at
	// most MaxAnalyticsRows.
	Limit int
	// Environment names the deploy environment to read ("prod", ...): the
	// Analytics implementation resolves the name to every live environment
	// of the org that carries it (narrowed by ProjectID when set) and reads
	// only their events; a name it cannot resolve is a *ValidationError
	// naming the environments there are. Empty reads every environment of
	// the org, events with no environment included.
	Environment string
	// ProjectID narrows Environment to one project's environments, or,
	// alone, the read to one project. Empty: every project.
	ProjectID string
	// CampaignID is campaign_attribution's campaign: ReadProductAnalytics
	// reads it for the org's own keys of it (Campaigns) and its items
	// (Contents), whatever the caller set there. Empty for the others.
	CampaignID string
	// Campaigns are campaign_attribution's utm_campaign keys (1 to
	// MaxAttributionCampaigns); empty for the others.
	Campaigns []string
	// Contents are the utm_content values campaign_attribution returns as
	// they are (a campaign's item ids, at most MaxAttributionContents); any
	// other is OtherContent. Empty for the others.
	Contents []string
}

// Resolve fills the zero window and limit from now, as the Service does
// before Analytics sees a query. For active_users and retention it also
// cuts To to the whole second and moves From up to the start of the first
// whole period that ends at To, so the window is exactly the periods read.
func (q AnalyticsQuery) Resolve(now time.Time) AnalyticsQuery {
	if q.To.IsZero() {
		q.To = now
	}
	period := q.Period.Duration()
	if q.Template.PeriodTemplate() && period > 0 {
		if q.From.IsZero() {
			q.From = q.To.Add(-time.Duration(q.Period.DefaultPeriods()) * period)
		}
		// Count before normalizing To: days-based windows have matching
		// fractional endpoints, and truncating only To would lose a period.
		n := int64(q.To.Sub(q.From) / period)
		q.To = q.To.Truncate(time.Second)
		if n >= 1 {
			q.From = q.To.Add(-time.Duration(n) * period)
		}
		if q.Limit == 0 {
			q.Limit = MaxAnalyticsRows
		}
	}
	if q.From.IsZero() {
		q.From = q.To.Add(-DefaultAnalyticsWindow)
	}
	if q.Template == AnalyticsCampaignAttribution && len(q.Events) == 0 {
		q.Events = slices.Clone(DefaultSignupEvents)
	}
	if q.Limit == 0 {
		q.Limit = DefaultAnalyticsRows
	}
	return q
}

// Periods is how many whole periods of q.Period end at q.To within the
// window; 0 for a template with no period.
func (q AnalyticsQuery) Periods() int {
	period := q.Period.Duration()
	if !q.Template.PeriodTemplate() || period <= 0 || !q.From.Before(q.To) {
		return 0
	}
	return int(q.To.Sub(q.From) / period)
}

// Validate reports the first thing wrong with a resolved query as a
// *ValidationError.
func (q AnalyticsQuery) Validate() error {
	n := len(q.Events)
	switch q.Template {
	case AnalyticsEventCounts:
		if n > MaxTrendEvents {
			return invalid("events", fmt.Sprintf("at most %d", MaxTrendEvents))
		}
	case AnalyticsEventTrend:
		if n < 1 || n > MaxTrendEvents {
			return invalid("events", fmt.Sprintf("1 to %d events", MaxTrendEvents))
		}
	case AnalyticsPropertyBreakdown:
		if n != 1 {
			return invalid("events", "exactly one event")
		}
		if !ValidAnalyticsName(q.Property) {
			return invalid("property", "must match "+analyticsName.String())
		}
	case AnalyticsFunnel:
		if n < MinFunnelSteps || n > MaxFunnelSteps {
			return invalid("events", fmt.Sprintf("a funnel has %d to %d steps", MinFunnelSteps, MaxFunnelSteps))
		}
		seen := make(map[string]bool, n)
		for _, e := range q.Events {
			if seen[e] {
				return invalid("events", fmt.Sprintf("a funnel names each step once; %q is twice", e))
			}
			seen[e] = true
		}
	case AnalyticsCampaignAttribution:
		if n < 1 || n > MaxTrendEvents {
			return invalid("events", fmt.Sprintf("1 to %d sign-up events", MaxTrendEvents))
		}
		if err := checkAttribution(q); err != nil {
			return err
		}
	case AnalyticsActiveUsers, AnalyticsRetention:
		if n > MaxTrendEvents {
			return invalid("events", fmt.Sprintf("at most %d", MaxTrendEvents))
		}
		switch {
		case q.Period == "":
			return invalid("period", string(q.Template)+" needs a period")
		case q.Template == AnalyticsRetention && q.Period != PeriodWeek && q.Period != PeriodMonth:
			return invalid("period", "retention takes week or month")
		case q.Period.Duration() == 0:
			return invalid("period", "day, week or month")
		}
	default:
		return invalid("template", fmt.Sprintf("unknown template %q", q.Template))
	}
	if q.Template != AnalyticsPropertyBreakdown && q.Property != "" {
		return invalid("property", "only property_breakdown takes a property")
	}
	if q.Template != AnalyticsCampaignAttribution && (len(q.Campaigns) > 0 || len(q.Contents) > 0 || q.CampaignID != "") {
		return invalid("campaign_id", "only campaign_attribution takes a campaign")
	}
	if !q.Template.PeriodTemplate() && q.Period != "" {
		return invalid("period", "only active_users and retention take a period")
	}
	for _, e := range q.Events {
		if !ValidAnalyticsName(e) {
			return invalid("events", fmt.Sprintf("%q must match %s", e, analyticsName.String()))
		}
	}
	if q.Environment != "" && !ValidAnalyticsName(q.Environment) {
		return invalid("environment", "must match "+analyticsName.String())
	}
	if q.ProjectID != "" && !analyticsID.MatchString(q.ProjectID) {
		return invalid("project_id", "must match "+analyticsID.String())
	}
	if !q.From.Before(q.To) {
		return invalid("window", "from must be before to")
	}
	if q.Template.PeriodTemplate() {
		periods, most := q.Periods(), q.Period.MaxPeriods()
		switch {
		case periods < 1:
			return invalid("window", fmt.Sprintf("holds no whole %s: make it at least one %s long", q.Period, q.Period))
		case periods > most:
			return invalid("window", fmt.Sprintf("at most %d %ss for %s", most, q.Period, q.Template))
		case q.Limit < periods || q.Limit > MaxAnalyticsRows:
			return invalid("limit", fmt.Sprintf("%s returns one row per period: give no limit, or %d to %d", q.Template, periods, MaxAnalyticsRows))
		}
		return nil
	}
	maxWindow, maxWord := MaxSQLAnalyticsWindow, "30 days"
	if q.Template == AnalyticsFunnel {
		maxWindow, maxWord = MaxAnalyticsWindow, "90 days"
	}
	if q.To.Sub(q.From) > maxWindow {
		return invalid("window", "at most "+maxWord+" for "+string(q.Template))
	}
	if q.Limit < 1 || q.Limit > MaxAnalyticsRows {
		return invalid("limit", fmt.Sprintf("1 to %d", MaxAnalyticsRows))
	}
	return nil
}

// checkAttribution checks campaign_attribution's campaigns and contents.
func checkAttribution(q AnalyticsQuery) error {
	if len(q.Campaigns) < 1 || len(q.Campaigns) > MaxAttributionCampaigns {
		return invalid("campaigns", fmt.Sprintf("1 to %d utm_campaign keys", MaxAttributionCampaigns))
	}
	for _, c := range q.Campaigns {
		if !attributionKey.MatchString(c) {
			return invalid("campaigns", fmt.Sprintf("%q must match %s", c, attributionKey.String()))
		}
	}
	if len(q.Contents) > MaxAttributionContents {
		return invalid("contents", fmt.Sprintf("at most %d", MaxAttributionContents))
	}
	for _, c := range q.Contents {
		if !attributionContent.MatchString(c) {
			return invalid("contents", fmt.Sprintf("%q must match %s", c, attributionContent.String()))
		}
	}
	return nil
}

// AnalyticsRow is one aggregate row. Which fields are set depends on the
// template; none is ever a user or any other identifier.
type AnalyticsRow struct {
	// Event is the event (event_counts, event_trend, property_breakdown) or
	// the step's event (funnel).
	Event string
	// Day is event_trend's UTC day.
	Day time.Time
	// Value is property_breakdown's property value ("" when unset).
	Value string
	// Step is the funnel step, from 1.
	Step int
	// Count is the number of events (or, for a funnel, of the accounts that
	// reached the step; for active_users and retention, of the distinct
	// users active in the period).
	Count int64
	// Rate is a funnel step's share of step 1, from 0 to 1.
	Rate float64
	// PeriodStart and PeriodEnd bound active_users' and retention's period,
	// [PeriodStart, PeriodEnd).
	PeriodStart time.Time
	PeriodEnd   time.Time
	// Retained, Churned and New are retention's: the users active in the
	// period before and in this one, in the period before only, and in this
	// one only (first seen, or back after a gap).
	Retained int64
	Churned  int64
	New      int64
	// Hidden are the counts withheld because 1 or 2 people were in them
	// (k-anonymity, k=3): each is 0 here and must be reported as withheld,
	// never as 0. A count of no one is 0 and not hidden.
	Hidden HiddenCounts
	// Campaign, Content and Source are campaign_attribution's group: the
	// utm_campaign, utm_content (an item id, an email's step-<n>, "" for
	// none, or OtherContent) and utm_source. Visitors are its visitor-days,
	// Signups its signed-in users who signed up (Hidden says which is
	// withheld).
	Campaign string
	Content  string
	Source   string
	Visitors int64
	Signups  int64
}

// HiddenCounts says which of an active_users or retention row's counts are
// withheld.
type HiddenCounts uint8

// HiddenCounts flags.
const (
	HiddenCount HiddenCounts = 1 << iota
	HiddenRetained
	HiddenChurned
	HiddenNew
	// HiddenVisitors and HiddenSignups are campaign_attribution's.
	HiddenVisitors
	HiddenSignups
)

// Has reports whether every count in c is withheld.
func (h HiddenCounts) Has(c HiddenCounts) bool { return h&c == c }

// AnalyticsResult is a template's answer.
type AnalyticsResult struct {
	Template AnalyticsTemplate
	// From and To are the window read.
	From time.Time
	To   time.Time
	Rows []AnalyticsRow
	// Truncated is true when rows beyond the limit were dropped.
	Truncated bool
	// HiddenGroups is how many groups were dropped because fewer than 3
	// people were in them (k-anonymity, k=3); for active_users and
	// retention, how many counts were withheld (AnalyticsRow.Hidden).
	// Analytics fills it in; the Service's re-cap of Rows keeps it as is.
	HiddenGroups int
	// Environment and ProjectID label the result with the scope read, as
	// the query named it (the Service sets them): "" is every environment
	// (or project). EnvironmentIDs are the environments Environment
	// resolved to, as Analytics fills them in; empty when unrestricted.
	Environment    string
	ProjectID      string
	EnvironmentIDs []string
}

// passesThrough reports whether an Analytics error reaches the caller as it
// is: one that wraps a *ValidationError, ErrAnalyticsUnavailable or
// ErrAnalyticsFailed, whose text the Analytics contract holds fixed.
func passesThrough(err error) bool {
	var ve *ValidationError
	return errors.As(err, &ve) || errors.Is(err, ErrAnalyticsUnavailable) || errors.Is(err, ErrAnalyticsFailed)
}

// ReadProductAnalytics gates, resolves and validates q, then hands it to
// Analytics with the actor's org.
func (s *service) ReadProductAnalytics(ctx context.Context, actor Actor, q AnalyticsQuery) (AnalyticsResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return AnalyticsResult{}, err
	}
	if s.analytics == nil {
		return AnalyticsResult{}, ErrAnalyticsUnavailable
	}
	if q.Template == AnalyticsCampaignAttribution {
		if err := s.attributionScope(ctx, actor.OrgID, &q); err != nil {
			return AnalyticsResult{}, err
		}
	}
	q = q.Resolve(s.now())
	if err := q.Validate(); err != nil {
		return AnalyticsResult{}, err
	}
	res, err := s.analytics.Query(ctx, actor.UserID, actor.OrgID, q)
	if err != nil {
		// The domain's own errors carry fixed, actionable messages (a refused
		// window, name or property is the caller's to fix, not to retry):
		// they pass through, and the Analytics contract holds their text
		// fixed. Anything else, a bare InvalidArgument included, can name
		// hosts and queries: log it, say less.
		if passesThrough(err) {
			return AnalyticsResult{}, err
		}
		s.log.WarnContext(ctx, "gtm: product analytics query failed", "template", string(q.Template), "error", err)
		return AnalyticsResult{}, ErrAnalyticsFailed
	}
	// The domain holds the caps, whatever the client returned.
	res.Template, res.From, res.To = q.Template, q.From, q.To
	res.Environment, res.ProjectID = q.Environment, q.ProjectID
	if len(res.Rows) > q.Limit {
		res.Rows = res.Rows[:q.Limit]
		res.Truncated = true
	}
	return res, nil
}

// attributionScope fills campaign_attribution's Campaigns and Contents from
// q.CampaignID, the org's own: every utm_campaign key the campaign has had
// (so links that went out under a key renamed since still count), and its
// items' ids (what a post's utm_content is). The read never names another
// campaign's key.
func (s *service) attributionScope(ctx context.Context, orgID string, q *AnalyticsQuery) error {
	if err := checkID("campaign_id", q.CampaignID); err != nil {
		return err
	}
	if _, err := s.store.GetCampaign(ctx, orgID, q.CampaignID); err != nil {
		return s.notFound(ctx, err, "campaign", q.CampaignID)
	}
	keys, err := s.store.ListCampaignUTMKeys(ctx, orgID, q.CampaignID)
	if err != nil {
		return err
	}
	if len(keys) == 0 {
		return invalid("campaign_id", "the campaign has no utm_campaign key yet: none of its links has been tagged, so there is nothing to attribute")
	}
	if len(keys) > MaxAttributionCampaigns {
		return invalid("campaign_id", "the campaign has too many historical utm_campaign keys to attribute completely")
	}
	items, err := s.store.ListItems(ctx, ItemFilter{OrgID: orgID, CampaignID: &q.CampaignID, Limit: MaxAttributionContents})
	if err != nil {
		return err
	}
	q.Campaigns, q.Contents = keys, make([]string, 0, len(items))
	for _, it := range items {
		if !ItemFormat(it.Format).EmailType() {
			q.Contents = append(q.Contents, it.ID)
		}
	}
	return nil
}
