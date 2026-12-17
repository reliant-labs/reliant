package adspec

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Result is a tool call's answer.
type Result struct {
	Text string
	Data any // structured content (map/list) or nil
}

// tree decodes r into plain JSON values (maps, lists, json.Number,
// strings): Data when set, else JSON found in Text.
func (r Result) tree() (any, bool) {
	if r.Data != nil {
		b, err := json.Marshal(r.Data)
		if err == nil {
			if v, ok := decodeJSON(b); ok {
				return v, true
			}
		}
	}
	text := strings.TrimSpace(r.Text)
	if v, ok := decodeJSON([]byte(text)); ok {
		return v, true
	}
	// JSON after a line of prose.
	if i := strings.IndexAny(text, "{["); i > 0 {
		if v, ok := decodeJSON([]byte(text[i:])); ok {
			return v, true
		}
	}
	return nil, false
}

func decodeJSON(b []byte) (any, bool) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, false
	}
	if dec.More() {
		return nil, false
	}
	switch v.(type) {
	case map[string]any, []any:
		return v, true
	}
	return nil, false
}

// lookup reads key from m: a flat key ("campaign.id") first, then the
// nested path.
func lookup(m map[string]any, key string) (any, bool) {
	if v, ok := m[key]; ok {
		return v, true
	}
	head, rest, nested := strings.Cut(key, ".")
	if !nested {
		return nil, false
	}
	sub, ok := m[head].(map[string]any)
	if !ok {
		return nil, false
	}
	return lookup(sub, rest)
}

func lookupAny(m map[string]any, keys ...string) (any, bool) {
	for _, k := range keys {
		if v, ok := lookup(m, k); ok && v != nil {
			return v, true
		}
	}
	return nil, false
}

// maps lists every object in v, breadth first.
func maps(v any) []map[string]any {
	var out []map[string]any
	queue := []any{v}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		switch x := cur.(type) {
		case map[string]any:
			out = append(out, x)
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				queue = append(queue, x[k])
			}
		case []any:
			queue = append(queue, x...)
		}
	}
	return out
}

func idString(v any) (string, bool) {
	s, ok := numString(v)
	if !ok || s == "" || strings.ContainsAny(s, " \t\n") {
		return "", false
	}
	return normalizeCampaignID(s), true
}

// CampaignID reads the new campaign's id from create_campaign's result.
// Google answers a resource name customers/<c>/campaigns/<id>: <id> is
// returned. LinkedIn may answer a URN urn:li:sponsoredCampaign:<id>.
func CampaignID(p Platform, r Result) (string, bool) {
	if !p.Valid() {
		return "", false
	}
	v, ok := r.tree()
	if !ok {
		return "", false
	}
	all := maps(v)
	for _, key := range []string{"campaign_id", "campaign.id", "campaign_resource_name", "resource_name", "id", "urn"} {
		for _, m := range all {
			raw, found := m[key]
			if !found && strings.Contains(key, ".") {
				raw, found = lookup(m, key)
			}
			if !found {
				continue
			}
			if strings.HasSuffix(key, "resource_name") {
				if s, _ := raw.(string); !strings.Contains(s, "/campaigns/") {
					continue
				}
			}
			id, ok := idString(raw)
			if !ok || id == "" || strings.Contains(id, "/") || strings.Contains(id, ":") {
				continue
			}
			return id, true
		}
	}
	return "", false
}

// Observed is a campaign as a read-back found it.
type Observed struct {
	Found          bool // the campaign was found in the result
	Paused, Active bool // its status read as the platform's paused / active value (both false: unknown or other)
	RawStatus      string
	// DailyMinor and LifetimeMinor are the budgets read, converted like
	// Prepare (round up).
	DailyMinor, LifetimeMinor int64
	HasDaily, HasLifetime     bool
	// EndsOn is the last day the platform runs the campaign, as its
	// read-back reports it (HasEnd false: none, or none Reliant can read).
	EndsOn time.Time
	HasEnd bool
	// Currency is the budget's currency where the read-back reports it
	// (ISO 4217 upper); "" when it does not.
	Currency string
}

// readSpec names where a platform's read-back keeps each value.
type readSpec struct {
	idKeys      []string
	statusKeys  []string
	daily, life []string
	unit        string // "micros", "minor", "major"
	// end is where the campaign's end is kept, for the platforms that
	// enforce one (EnforcesEndDate): a date, a date and time, or unix
	// seconds or milliseconds of the end instant.
	end []string
	// currency is where the budget's currency is kept, where reported.
	currency []string
}

var readSpecs = map[Platform]readSpec{
	GoogleAds: {idKeys: []string{"campaign.id"}, statusKeys: []string{"campaign.status"},
		daily: []string{"campaign_budget.amount_micros"}, unit: "micros",
		end:      []string{"campaign.end_date_time", "campaign.end_date", "campaign.endDateTime", "campaign.endDate"},
		currency: []string{"customer.currency_code", "customer.currencyCode"}},
	MetaAds: {idKeys: []string{"id", "campaign_id"}, statusKeys: []string{"status", "configured_status"},
		daily: []string{"daily_budget"}, life: []string{"lifetime_budget"}, unit: "minor", currency: []string{"currency", "account_currency"}},
	OpenAIAds: {idKeys: []string{"id", "campaign_id"}, statusKeys: []string{"status"},
		daily: []string{"daily_spend_limit_micros", "budget.daily_spend_limit_micros"},
		life:  []string{"lifetime_spend_limit_micros", "budget.lifetime_spend_limit_micros"}, unit: "micros",
		end: []string{"end_time", "schedule.end_time"}, currency: []string{"currency", "budget.currency"}},
	XAds: {idKeys: []string{"id", "campaign_id"}, statusKeys: []string{"entity_status"},
		daily: []string{"daily_budget_amount_local_micro"}, life: []string{"total_budget_amount_local_micro"}, unit: "micros"},
	LinkedInAds: {idKeys: []string{"id", "campaign_id", "urn"}, statusKeys: []string{"status"},
		daily: []string{"daily_budget.amount", "daily_budget", "dailyBudget.amount"}, unit: "major",
		end:      []string{"run_schedule.end", "runSchedule.end", "end_date"},
		currency: []string{"daily_budget.currency_code", "daily_budget.currencyCode", "dailyBudget.currencyCode", "currency"}},
	// Reddit's `status` is the effective status; configured_status is what was set.
	RedditAds: {idKeys: []string{"id", "campaign_id"}, statusKeys: []string{"configured_status", "status"},
		daily: []string{"daily_budget_micro"}, life: []string{"lifetime_budget_micro"}, unit: "micros", currency: []string{"currency"}},
}

// ReadBack reads this campaign's status and budget from ReadBackCall's
// result. A budget that cannot be read is reported as not had.
func ReadBack(p Platform, campaignID, currency string, r Result) Observed {
	var o Observed
	rs, ok := readSpecs[p]
	if !ok {
		return o
	}
	v, ok := r.tree()
	if !ok {
		return o
	}
	want := normalizeCampaignID(campaignID)
	var camp map[string]any
	for _, m := range maps(v) {
		raw, found := lookupAny(m, rs.idKeys...)
		if !found {
			continue
		}
		if id, ok := idString(raw); ok && id == want {
			camp = m
			break
		}
	}
	if camp == nil {
		return o
	}
	o.Found = true
	if raw, found := lookupAny(camp, rs.statusKeys...); found {
		o.RawStatus, _ = raw.(string)
		spec := specs[p]
		o.Paused = strings.EqualFold(o.RawStatus, spec.pausedValue)
		o.Active = strings.EqualFold(o.RawStatus, spec.activeValue)
	}
	exp := MinorExponent(currency)
	// A zero budget is a limit the platform does not set, never a bound.
	if n, ok := readAmount(camp, rs.daily, rs.unit, exp); ok && n > 0 {
		o.DailyMinor, o.HasDaily = n, true
	}
	if n, ok := readAmount(camp, rs.life, rs.unit, exp); ok && n > 0 {
		o.LifetimeMinor, o.HasLifetime = n, true
	}
	if raw, found := lookupAny(camp, rs.currency...); found {
		if c, ok := raw.(string); ok {
			o.Currency = strings.ToUpper(strings.TrimSpace(c))
		}
	}
	if raw, found := lookupAny(camp, rs.end...); found {
		o.EndsOn, o.HasEnd = readEndDay(raw)
	}
	return o
}

// readEndDay reads a campaign's end as its last day: a "YYYY-MM-DD" date,
// one followed by a time (the day it names), or unix seconds or
// milliseconds of the end instant (an end at exactly midnight ends the
// day before, as prepareUnixArgs sends it).
func readEndDay(raw any) (time.Time, bool) {
	if s, ok := raw.(string); ok && len(s) >= len(dateLayout) && strings.Count(s[:len(dateLayout)], "-") == 2 {
		t, err := time.Parse(dateLayout, s[:len(dateLayout)])
		return t, err == nil
	}
	s, ok := numString(raw)
	if !ok {
		return time.Time{}, false
	}
	n, err := strictInt(s)
	if err != nil || n <= 0 {
		return time.Time{}, false
	}
	at := time.Unix(n, 0).UTC()
	if n > 100_000_000_000 { // milliseconds
		at = time.UnixMilli(n).UTC()
	}
	return dateOf(at.Add(-time.Nanosecond)), true
}

func readAmount(m map[string]any, keys []string, unit string, exp int) (int64, bool) {
	raw, found := lookupAny(m, keys...)
	if !found {
		return 0, false
	}
	s, ok := numString(raw)
	if !ok {
		return 0, false
	}
	switch unit {
	case "micros":
		n, err := strictInt(s)
		if err != nil {
			return 0, false
		}
		return microsToMinor(n, exp, true), true
	case "minor":
		n, err := strictInt(s)
		return n, err == nil
	default:
		n, err := decimalToMinor(s, exp, true)
		return n, err == nil
	}
}

// Day is one day of a campaign's results.
type Day struct {
	Date                            time.Time
	SpendMinor, Impressions, Clicks int64
	Conversions                     float64
}

// resultSpec names where a platform's report rows keep each value.
type resultSpec struct {
	idKeys, dateKeys, spendKeys, imprKeys, clickKeys, convKeys []string
	micros                                                     bool // spend in micros; else major units
}

var resultSpecs = map[Platform]resultSpec{
	GoogleAds: {idKeys: []string{"campaign.id"}, dateKeys: []string{"segments.date"},
		spendKeys: []string{"metrics.cost_micros"}, imprKeys: []string{"metrics.impressions"},
		clickKeys: []string{"metrics.clicks"}, convKeys: []string{"metrics.conversions"}, micros: true},
	MetaAds: {idKeys: []string{"campaign_id"}, dateKeys: []string{"date_start"},
		spendKeys: []string{"spend"}, imprKeys: []string{"impressions"}, clickKeys: []string{"clicks"},
		convKeys: []string{"conversions"}},
	OpenAIAds: {idKeys: []string{"campaign_id", "campaign.id", "entity_id"}, dateKeys: []string{"readable_time", "date"},
		spendKeys: []string{"spend", "campaign.spend"}, imprKeys: []string{"impressions", "campaign.impressions"},
		clickKeys: []string{"clicks", "campaign.clicks"}, convKeys: []string{"conversions", "campaign.conversions"}},
	LinkedInAds: {idKeys: []string{"campaign_id"}, dateKeys: []string{"date", "start_date", "date_range.start", "dateRange.start", "date_range"},
		spendKeys: []string{"cost_in_local_currency", "costInLocalCurrency"}, imprKeys: []string{"impressions"},
		clickKeys: []string{"clicks"}, convKeys: []string{"conversions", "externalWebsiteConversions"}},
	RedditAds: {idKeys: []string{"campaign_id"}, dateKeys: []string{"date", "day", "date_start", "start_date"},
		spendKeys: []string{"spend"}, imprKeys: []string{"impressions"}, clickKeys: []string{"clicks"},
		convKeys: []string{"conversions", "key_conversion_total_count"}},
}

// ParseResults reads the days in [from, to] of this campaign from
// ResultsCall's result. Spend is in minor units of currency, rounded to
// nearest (a report, not a cap). A result it cannot read is an error.
func ParseResults(p Platform, campaignID, currency string, from, to time.Time, r Result) ([]Day, error) {
	if !p.Valid() {
		return nil, fmt.Errorf("unsupported ad platform %q", p)
	}
	v, ok := r.tree()
	if !ok {
		return nil, errors.New("the result is not JSON")
	}
	exp := MinorExponent(currency)
	from, to = dateOf(from), dateOf(to)
	byDate := map[time.Time]*Day{}
	add := func(d Day) {
		if d.Date.Before(from) || d.Date.After(to) {
			return
		}
		cur, ok := byDate[d.Date]
		if !ok {
			byDate[d.Date] = &d
			return
		}
		cur.SpendMinor += d.SpendMinor
		cur.Impressions += d.Impressions
		cur.Clicks += d.Clicks
		cur.Conversions += d.Conversions
	}
	var err error
	if p == XAds {
		err = parseX(v, campaignID, exp, add)
	} else {
		err = parseRows(resultSpecs[p], v, campaignID, exp, add)
	}
	if err != nil {
		return nil, err
	}
	days := make([]Day, 0, len(byDate))
	for _, d := range byDate {
		days = append(days, *d)
	}
	sort.Slice(days, func(i, j int) bool { return days[i].Date.Before(days[j].Date) })
	return days, nil
}

// rowsOf finds the report rows: the list itself, or the list under a
// usual wrapper key.
func rowsOf(v any) ([]any, bool) {
	switch x := v.(type) {
	case []any:
		return x, true
	case map[string]any:
		for _, k := range []string{"rows", "data", "elements", "results", "insights", "result", "items"} {
			if sub, ok := x[k]; ok {
				if rows, ok := rowsOf(sub); ok {
					return rows, true
				}
			}
		}
	}
	return nil, false
}

func parseRows(rs resultSpec, v any, campaignID string, exp int, add func(Day)) error {
	rows, ok := rowsOf(v)
	if !ok {
		return errors.New("the result has no rows")
	}
	want := normalizeCampaignID(campaignID)
	for i, e := range rows {
		row, ok := e.(map[string]any)
		if !ok {
			return fmt.Errorf("row %d is not an object", i)
		}
		if isNoteRow(row) {
			continue
		}
		if raw, found := lookupAny(row, rs.idKeys...); found {
			if id, ok := idString(raw); ok && id != want {
				continue
			}
		}
		rawDate, found := lookupAny(row, rs.dateKeys...)
		if !found {
			return fmt.Errorf("row %d has no date", i)
		}
		date, err := parseDay(rawDate)
		if err != nil {
			return fmt.Errorf("row %d: %w", i, err)
		}
		rawSpend, found := lookupAny(row, rs.spendKeys...)
		if !found {
			return fmt.Errorf("row %d has no spend", i)
		}
		s, ok := numString(rawSpend)
		if !ok {
			return fmt.Errorf("row %d: spend %v is not a number", i, rawSpend)
		}
		var spend int64
		if rs.micros {
			n, err := strictInt(s)
			if err != nil {
				return fmt.Errorf("row %d: spend: %w", i, err)
			}
			spend = microsToMinor(n, exp, false)
		} else if spend, err = decimalToMinor(s, exp, false); err != nil {
			return fmt.Errorf("row %d: spend: %w", i, err)
		}
		d := Day{Date: date, SpendMinor: spend}
		if d.Impressions, err = optInt(row, rs.imprKeys); err != nil {
			return fmt.Errorf("row %d: impressions: %w", i, err)
		}
		if d.Clicks, err = optInt(row, rs.clickKeys); err != nil {
			return fmt.Errorf("row %d: clicks: %w", i, err)
		}
		if raw, found := lookupAny(row, rs.convKeys...); found {
			if d.Conversions, err = reportFloat(raw); err != nil {
				return fmt.Errorf("row %d: conversions: %w", i, err)
			}
		}
		add(d)
	}
	return nil
}

func optInt(row map[string]any, keys []string) (int64, error) {
	raw, found := lookupAny(row, keys...)
	if !found {
		return 0, nil
	}
	return reportInt(raw)
}

// isNoteRow: Cogny's Google note row carries only keys starting with "_".
func isNoteRow(row map[string]any) bool {
	if len(row) == 0 {
		return true
	}
	for k := range row {
		if !strings.HasPrefix(k, "_") {
			return false
		}
	}
	return true
}

// parseDay reads "YYYY-MM-DD" (or a datetime starting with it), or a
// {year, month, day} object.
func parseDay(v any) (time.Time, error) {
	switch x := v.(type) {
	case string:
		if len(x) >= 10 {
			if t, err := time.Parse(dateLayout, x[:10]); err == nil {
				return t, nil
			}
		}
	case map[string]any:
		if s, ok := x["start"]; ok {
			return parseDay(s)
		}
		y, ey := reportInt(x["year"])
		m, em := reportInt(x["month"])
		d, ed := reportInt(x["day"])
		if ey == nil && em == nil && ed == nil && y > 0 && m >= 1 && m <= 12 && d >= 1 && d <= 31 {
			return time.Date(int(y), time.Month(m), int(d), 0, 0, 0, 0, time.UTC), nil
		}
	}
	return time.Time{}, fmt.Errorf("%v is not a date", v)
}

// parseX reads X analytics: per entity, metric arrays with one value per
// day of the `dates` list beside them (or above them).
func parseX(v any, campaignID string, exp int, add func(Day)) error {
	want := normalizeCampaignID(campaignID)
	seen := false
	var walk func(cur any, anc []map[string]any) error
	walk = func(cur any, anc []map[string]any) error {
		switch x := cur.(type) {
		case []any:
			for _, e := range x {
				if err := walk(e, anc); err != nil {
					return err
				}
			}
		case map[string]any:
			chain := append(append([]map[string]any(nil), anc...), x)
			if _, ok := x["billed_charge_local_micro"]; ok {
				seen = true
				return xEntry(x, chain, want, exp, add)
			}
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				if err := walk(x[k], chain); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk(v, nil); err != nil {
		return err
	}
	if !seen {
		return errors.New("the result has no billed_charge_local_micro")
	}
	return nil
}

func xEntry(metrics map[string]any, chain []map[string]any, want string, exp int, add func(Day)) error {
	var dates []any
	for i := len(chain) - 1; i >= 0; i-- {
		if raw, ok := chain[i]["id"]; ok {
			if id, ok := idString(raw); ok && id != want {
				return nil
			}
			break
		}
	}
	for i := len(chain) - 1; i >= 0; i-- {
		if d, ok := chain[i]["dates"].([]any); ok {
			dates = d
			break
		}
	}
	if dates == nil {
		return errors.New("the analytics carry no dates")
	}
	series := func(key string) ([]any, error) {
		raw, ok := metrics[key]
		if !ok || raw == nil {
			return make([]any, len(dates)), nil
		}
		list, ok := raw.([]any)
		if !ok || len(list) != len(dates) {
			return nil, fmt.Errorf("%s does not hold one value per date", key)
		}
		return list, nil
	}
	spend, err := series("billed_charge_local_micro")
	if err != nil {
		return err
	}
	impr, err := series("impressions")
	if err != nil {
		return err
	}
	clicks, err := series("clicks")
	if err != nil {
		return err
	}
	for i, rawDate := range dates {
		date, err := parseDay(rawDate)
		if err != nil {
			return err
		}
		d := Day{Date: date}
		if spend[i] != nil {
			n, err := strictInt(spend[i])
			if err != nil {
				return fmt.Errorf("billed_charge_local_micro: %w", err)
			}
			d.SpendMinor = microsToMinor(n, exp, false)
		}
		if d.Impressions, err = reportInt(impr[i]); err != nil {
			return fmt.Errorf("impressions: %w", err)
		}
		if d.Clicks, err = reportInt(clicks[i]); err != nil {
			return fmt.Errorf("clicks: %w", err)
		}
		add(d)
	}
	return nil
}
