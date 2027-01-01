package obsquery

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// Core Web Vitals from real page views: the browser SDK
// (@hyperdx/otel-web, which @reliantlabs/forge-web-runtime drives) emits one
// `webvitals` span per measurement, with the metric as a span attribute named
// for it (lcp, inp, cls, fcp, ttfb) and the page as location.href. A span of
// this project's frontends carries the rum.sessionId resource attribute.
//
// Every statement here is ONE read-only SELECT in the sql-panel form
// (dashspec.KindSQL) over otel_traces, bound by SQLPanel.Compile like any sql
// panel ({from}, {to}, {env_ids}, {envs}, {services}): `forge obs vitals` runs
// it through the backend's sql-panel path (the local ClickStack's, or the
// control plane's QueryPanel), and `forge obs query` runs it as written. The
// grouping is chosen from a closed set, never a parameter.

// VitalsBy is what a vitals table is grouped by.
type VitalsBy string

// The groupings of `forge obs vitals --by`.
const (
	VitalsByRoute   VitalsBy = "route"
	VitalsByRelease VitalsBy = "release"
)

// VitalsBys lists every grouping, for help text.
var VitalsBys = []VitalsBy{VitalsByRoute, VitalsByRelease}

// VitalsClass is whose measurements a vitals read's samples and p75s count.
// A crawler that renders the page measures it like a visitor, so a read for
// the people using a frontend asks for VitalsHuman. The default stays
// VitalsAll, what every vitals read counted before there was a class.
type VitalsClass string

// The classes of `forge obs vitals --class`, named as `forge obs traffic
// --class` names its groups.
const (
	// VitalsHuman counts every measurement not from a bot (BotClientSQL), an
	// unknown client (no device type, no User-Agent) included.
	VitalsHuman VitalsClass = "human"
	// VitalsBot counts only bots' measurements.
	VitalsBot VitalsClass = "bot"
	// VitalsAll counts every measurement, bots' included. The default.
	VitalsAll VitalsClass = "all"
)

// VitalsClasses lists every class, for help text.
var VitalsClasses = []VitalsClass{VitalsAll, VitalsHuman, VitalsBot}

const (
	// VitalsSpanName is the span the browser SDK writes one measurement on.
	VitalsSpanName = "webvitals"
	// DefaultVitalsLimit is the default row cap for a vitals table.
	DefaultVitalsLimit = 20
	// MaxVitalsLimit is the maximum row cap for a vitals table.
	MaxVitalsLimit = 200
	// MaxRangeVitals is the longest range a vitals read takes: how long
	// telemetry is kept (ClientChronologyDays' note), the dashboards' range.
	MaxRangeVitals = MaxRangeDashboards
)

// Vital is one Core Web Vitals metric and the p75 thresholds it is graded by
// (web.dev's): at or below Good is good, above Poor is poor, and between them
// needs improvement.
type Vital struct {
	// Name is the metric's span attribute and its JSON field: lcp, inp, cls,
	// fcp or ttfb.
	Name string `json:"metric"`
	// Unit is "ms", or "" for CLS, which has none.
	Unit string  `json:"unit"`
	Good float64 `json:"good"`
	Poor float64 `json:"poor"`
}

// Vitals are the metrics a vitals read reports, in column order.
var Vitals = []Vital{
	{Name: "lcp", Unit: "ms", Good: 2500, Poor: 4000},
	{Name: "inp", Unit: "ms", Good: 200, Poor: 500},
	{Name: "cls", Unit: "", Good: 0.1, Poor: 0.25},
	{Name: "fcp", Unit: "ms", Good: 1800, Poor: 3000},
	{Name: "ttfb", Unit: "ms", Good: 800, Poor: 1800},
}

// The grades of a p75, as the web-vitals library rates a value.
const (
	VitalGood             = "good"
	VitalNeedsImprovement = "needs-improvement"
	VitalPoor             = "poor"
)

// Grade rates a p75 against v's thresholds.
func (v Vital) Grade(p75 float64) string {
	switch {
	case p75 <= v.Good:
		return VitalGood
	case p75 > v.Poor:
		return VitalPoor
	}
	return VitalNeedsImprovement
}

// round keeps a p75 at display precision only: whole milliseconds,
// CLS to three decimals.
func (v Vital) round(x float64) float64 {
	if v.Unit == "" {
		return math.Round(x*1000) / 1000
	}
	return math.Round(x)
}

// VitalsQuery is one `forge obs vitals` read: the p75 of each metric per
// frontend, and a table of them grouped By route or release.
type VitalsQuery struct {
	// By groups the table; "" is VitalsByRoute.
	By VitalsBy
	// Limit is the table's row cap; 0 is DefaultVitalsLimit.
	Limit int
	// Range is the length of the range read.
	Range time.Duration
	// Class is whose measurements count; "" is VitalsAll.
	Class VitalsClass
}

// VitalsStatement is one compiled read of a VitalsQuery.
type VitalsStatement struct {
	// Purpose names what the statement reads: "totals", or the grouping.
	Purpose string
	SQL     string
}

func (q VitalsQuery) by() VitalsBy {
	if q.By == "" {
		return VitalsByRoute
	}
	return q.By
}

func (q VitalsQuery) class() VitalsClass {
	if q.Class == "" {
		return VitalsAll
	}
	return q.Class
}

// cond is the condition a span meets to be one of the class's, "" for
// VitalsAll, whose statements need none.
func (c VitalsClass) cond() string {
	switch c {
	case VitalsHuman:
		return "NOT " + BotClientSQL()
	case VitalsBot:
		return BotClientSQL()
	}
	return ""
}

// counted narrows has, a metric's presence, to the class's measurements.
func (c VitalsClass) counted(has string) string {
	if cond := c.cond(); cond != "" {
		return has + " AND " + cond
	}
	return has
}

func (q VitalsQuery) limit() int {
	if q.Limit == 0 {
		return DefaultVitalsLimit
	}
	return q.Limit
}

// Statements compiles the query: the totals per frontend, then the table.
func (q VitalsQuery) Statements() ([]VitalsStatement, error) {
	switch q.By {
	case "", VitalsByRoute, VitalsByRelease:
	default:
		return nil, invalid("by %q: use route or release", q.By)
	}
	switch q.Class {
	case "", VitalsAll, VitalsHuman, VitalsBot:
	default:
		return nil, invalid("class %q: use all, human or bot", q.Class)
	}
	if q.Limit < 0 || q.Limit > MaxVitalsLimit {
		return nil, invalid("limit must be 1-%d", MaxVitalsLimit)
	}
	if q.Range > MaxRangeVitals {
		return nil, invalid("the range is longer than the %s telemetry is kept", MaxRangeVitals)
	}
	by := q.by()
	return []VitalsStatement{
		{Purpose: "totals", SQL: vitalsTotalsSQL(q.class())},
		{Purpose: string(by), SQL: vitalsTableSQL(by, q.limit(), q.class())},
	}, nil
}

// vitalsWhere is the scope of every vitals statement: the range, env and
// services, and only this project's browser spans that carry a measurement.
// A class is counted in each column (VitalsClass.counted), not here, so under
// VitalsHuman a frontend only bots measured still has a totals row, which says
// how many.
var vitalsWhere = clientWhere("Timestamp") + `
    AND SpanName = '` + VitalsSpanName + `'
    AND ResourceAttributes['rum.sessionId'] != ''`

// vitalsColumns selects, per metric, the class's sample count then its p75
// (0 when there is no sample: the quantile of nothing is nan, which a JSON
// reply cannot carry), then per metric the bots' sample count whatever the
// class, so every read says how many bots are in its numbers or left out.
func vitalsColumns(class VitalsClass) string {
	cols := make([]string, 0, 3*len(Vitals))
	for _, v := range Vitals {
		has := class.counted(fmt.Sprintf("SpanAttributes['%s'] != ''", v.Name))
		cols = append(cols,
			fmt.Sprintf("countIf(%s) AS %s_samples", has, v.Name),
			fmt.Sprintf("if(%[1]s_samples = 0, 0, quantileIf(0.75)(toFloat64OrZero(SpanAttributes['%[1]s']), %[2]s)) AS %[1]s_p75", v.Name, has))
	}
	for _, v := range Vitals {
		cols = append(cols, fmt.Sprintf("countIf(SpanAttributes['%[1]s'] != '' AND %[2]s) AS %[1]s_bot_samples", v.Name, BotClientSQL()))
	}
	return strings.Join(cols, ",\n       ")
}

// VitalsTotalsColumns are VitalsTotalsSQL's columns, in order: the frontend,
// then each metric's samples and p75 (Vitals' order), then each metric's bot
// samples.
//
// Deprecated: Use GetVitalsTotalsColumns for a fresh slice.
var VitalsTotalsColumns = GetVitalsTotalsColumns()

// VitalsTableColumns are a vitals table's columns, in order.
//
// Deprecated: Use GetVitalsTableColumns for a fresh slice.
var VitalsTableColumns = GetVitalsTableColumns()

// GetVitalsTotalsColumns returns VitalsTotalsSQL's columns in a fresh slice.
func GetVitalsTotalsColumns() []string {
	return append([]string{"service"}, vitalsColumnNames()...)
}

// GetVitalsTableColumns returns a vitals table's columns in a fresh slice.
func GetVitalsTableColumns() []string {
	return append([]string{"service", "key"}, vitalsColumnNames()...)
}

func vitalsColumnNames() []string {
	var out []string
	for _, v := range Vitals {
		out = append(out, v.Name+"_samples", v.Name+"_p75")
	}
	for _, v := range Vitals {
		out = append(out, v.Name+"_bot_samples")
	}
	return out
}

// VitalsTotalsSQL is the p75 of each metric per frontend over the range, from
// every measurement (VitalsAll), the bots' among them counted beside.
func VitalsTotalsSQL() string { return vitalsTotalsSQL(VitalsAll) }

// vitalsTotalsSQL keeps every frontend with a measurement, one the class never
// measured included, the class's busiest first.
func vitalsTotalsSQL(class VitalsClass) string {
	order := "count() DESC, service"
	if cond := class.cond(); cond != "" {
		order = "countIf(" + cond + ") DESC, " + order
	}
	return `SELECT ServiceName AS service,
       ` + vitalsColumns(class) + `
FROM otel_traces
WHERE ` + vitalsWhere + `
GROUP BY service ORDER BY ` + order + ` LIMIT ` + fmt.Sprint(MaxVitalsLimit+1)
}

// vitalsKey is the expression a table groups by: the page's path (no query
// string or fragment), or the release (the frontend's service.version).
func vitalsKey(by VitalsBy) string {
	if by == VitalsByRelease {
		return "if(ResourceAttributes['service.version'] = '', '(unknown)', ResourceAttributes['service.version'])"
	}
	return "if(path(SpanAttributes['location.href']) = '', '(unknown)', path(SpanAttributes['location.href']))"
}

// vitalsTableSQL is the p75 of each metric per frontend and route (the
// pages with the most measurements first) or release (last observed first,
// not deployment chronology), over the class's measurements. A route or
// release the class never measured (one only bots loaded) has no row; the
// frontend's totals row counts its bot measurements.
// It reads one row past limit, so the reader can tell the table was cut.
func vitalsTableSQL(by VitalsBy, limit int, class VitalsClass) string {
	measured, last, having := "count()", "max(Timestamp)", ""
	if cond := class.cond(); cond != "" {
		measured, last = "countIf("+cond+")", "maxIf(Timestamp, "+cond+")"
		having = " HAVING " + measured + " > 0"
	}
	order := measured + " DESC, service, key"
	if by == VitalsByRelease {
		order = last + " DESC, service, key"
	}
	return `SELECT ServiceName AS service, ` + vitalsKey(by) + ` AS key,
       ` + vitalsColumns(class) + `
FROM otel_traces
WHERE ` + vitalsWhere + `
GROUP BY service, key` + having + ` ORDER BY ` + order + ` LIMIT ` + fmt.Sprint(limit+1)
}

// VitalsByRouteSQL is the by-route table of every measurement (VitalsAll),
// for a panel or `forge obs query`.
func VitalsByRouteSQL() string {
	return vitalsTableSQL(VitalsByRoute, DefaultVitalsLimit, VitalsAll)
}

// VitalReading is one metric's p75 over a set of measurements. P75 and
// Grade are absent when there was no measurement: unknown is not good.
type VitalReading struct {
	P75     *float64 `json:"p75,omitempty"`
	Samples uint64   `json:"samples"`
	Grade   string   `json:"grade,omitempty"`
	// BotSamples is how many of the metric's measurements in the same scope
	// bots made (BotClientSQL), whatever the class: among Samples and P75
	// under VitalsAll and VitalsBot, left out of them under VitalsHuman.
	BotSamples uint64 `json:"bot_samples"`
}

// VitalsRow is the p75 of each metric for one frontend (a totals row, Key
// "") or one frontend's route or release.
type VitalsRow struct {
	Service string       `json:"service"`
	Key     string       `json:"key,omitempty"`
	LCP     VitalReading `json:"lcp"`
	INP     VitalReading `json:"inp"`
	CLS     VitalReading `json:"cls"`
	FCP     VitalReading `json:"fcp"`
	TTFB    VitalReading `json:"ttfb"`
}

// Readings are the row's metrics in Vitals' order.
func (r *VitalsRow) Readings() []*VitalReading {
	return []*VitalReading{&r.LCP, &r.INP, &r.CLS, &r.FCP, &r.TTFB}
}

// ParseVitalsTotals reads a totals statement's rows.
func ParseVitalsTotals(rows Rows) ([]VitalsRow, error) { return parseVitals(rows, false) }

// ParseVitalsTable reads a table statement's rows.
func ParseVitalsTable(rows Rows) ([]VitalsRow, error) { return parseVitals(rows, true) }

func parseVitals(rows Rows, keyed bool) ([]VitalsRow, error) {
	defer rows.Close()
	var out []VitalsRow
	for rows.Next() {
		var r VitalsRow
		samples := make([]uint64, len(Vitals))
		p75s := make([]float64, len(Vitals))
		dest := []any{&r.Service}
		if keyed {
			dest = append(dest, &r.Key)
		}
		bots := make([]uint64, len(Vitals))
		for i := range Vitals {
			dest = append(dest, &samples[i], &p75s[i])
		}
		for i := range Vitals {
			dest = append(dest, &bots[i])
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		for i, rd := range r.Readings() {
			*rd = Vitals[i].reading(samples[i], p75s[i])
			rd.BotSamples = bots[i]
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// reading grades one metric's p75; with no sample there is nothing to grade.
func (v Vital) reading(samples uint64, p75 float64) VitalReading {
	r := VitalReading{Samples: samples}
	if samples == 0 || math.IsNaN(p75) || math.IsInf(p75, 0) {
		return r
	}
	p := v.round(p75)
	r.P75, r.Grade = &p, v.Grade(p75)
	return r
}
