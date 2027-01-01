package obsquery

import (
	"math"
	"strconv"
	"strings"
	"time"
)

// `forge obs uptime` reads the same probes, incidents and definitions as the
// Uptime dashboard (uptime.go), in machine columns: every value a reader
// needs, no NULL (a flag column says whether its value is one) and every
// moment as Unix seconds, so the control plane's QueryPanel returns the rows
// as selected and the local ClickStack's reply scans the same way.

// The states of a check at the end of the range. UptimeUp, UptimeDown and
// UptimeUnknown are the statements' (UptimeStaleAfter, UptimeIncidentFailures);
// UptimeNoData is a reader's, for a declared check with no probe at all.
const (
	UptimeUp      = "up"
	UptimeDown    = "down"
	UptimeUnknown = "unknown"
	UptimeNoData  = "no-data"
)

// The result of a check's newest probe.
const (
	UptimePass = "pass"
	UptimeFail = "fail"
)

const (
	// MaxUptimeChecks is the most checks one uptime read returns.
	MaxUptimeChecks = 500
	// MaxUptimeIncidents is the most incidents one uptime read returns.
	MaxUptimeIncidents = 500
	// MaxRangeUptime is the longest range an uptime read takes: how long
	// metrics are kept.
	MaxRangeUptime = MaxRangeDashboards
	// UptimeStaleAfterSeconds is UptimeStaleAfter in seconds.
	UptimeStaleAfterSeconds = 15 * 60
)

// UptimeQuery is one `forge obs uptime` read: every check in scope and every
// incident that reaches the range.
type UptimeQuery struct {
	// Range is the length of the range read.
	Range time.Duration
	// Check restricts both reads before their row limits; empty reads all checks.
	Check string
}

// UptimeStatement is one compiled read of an UptimeQuery.
type UptimeStatement struct {
	// Purpose names what the statement reads: "checks" or "incidents".
	Purpose string
	SQL     string
}

// Statements compiles the query: the checks, then the incidents.
func (q UptimeQuery) Statements() ([]UptimeStatement, error) {
	if q.Range > MaxRangeUptime {
		return nil, invalid("the range is longer than the %s metrics are kept", MaxRangeUptime)
	}
	return []UptimeStatement{
		{Purpose: "checks", SQL: uptimeCheckRowsSQL(q.Check)},
		{Purpose: "incidents", SQL: uptimeIncidentRowsSQL(q.Check)},
	}, nil
}

// UptimeCheckRowsColumns are UptimeCheckRowsSQL's columns, in order.
var UptimeCheckRowsColumns = []string{
	"env", "check", "state", "probes", "failed", "incidents", "downtime_seconds", "down_since",
	"has_timing", "p50_ms", "p95_ms", "has_cert", "tls_days_left", "last_probe", "last_up", "last_status",
}

// UptimeCheckRowsSQL is one row per check with known probes through the
// range's end, including lookback (UptimeChecksSQL's checks): its env and name, its
// state at the end of the range, the range's probes and failed probes, its
// incidents and their downtime in seconds, the open incident's start (0 when
// none), the p50 and p95 probe time in milliseconds (has_timing 0 when none
// was timed), the TLS certificate's days left (has_cert 0 when none was
// seen), and its newest probe: when (Unix seconds), whether it passed, and its
// status (the HTTP status as "HTTP 200", or the error type). Down first, then
// unknown, then by availability, lowest first.
func UptimeCheckRowsSQL() string {
	return uptimeCheckRowsSQL("")
}

func uptimeCheckRowsSQL(check string) string {
	return uptimeChecksCTEs() + `,
newest AS (
  SELECT env_id, check, argMax(up, ts) AS last_up, argMax(error, ts) AS last_status FROM probes GROUP BY env_id, check)
SELECT c.env AS env, c.check AS check, c.state AS state, c.probes AS probes, c.failed AS failed,
       c.incidents AS incidents, c.downtime AS downtime_seconds,
       ifNull(toUnixTimestamp(c.down_since), 0) AS down_since,
       isNotNull(c.p50) AS has_timing, round(ifNull(c.p50, 0)) AS p50_ms, round(ifNull(c.p95, 0)) AS p95_ms,
       isNotNull(c.cert_days) AS has_cert, ifNull(c.cert_days, 0) AS tls_days_left,
       toUnixTimestamp(c.last_probe) AS last_probe, toUInt8(n.last_up) AS last_up, n.last_status AS last_status
FROM checks AS c
LEFT JOIN newest AS n ON n.env_id = c.env_id AND n.check = c.check
WHERE ` + uptimeCheckPredicate("c.check", check) + `
ORDER BY indexOf(['down', 'unknown', 'up'], c.state), ifNull(c.availability, 2), c.check, c.env
LIMIT ` + strconv.Itoa(MaxUptimeChecks+1)
}

// UptimeIncidentRowsColumns are UptimeIncidentRowsSQL's columns, in order.
var UptimeIncidentRowsColumns = []string{
	"env", "check", "started_at", "is_open", "ended_at", "duration_seconds", "failed_probes", "last_error",
}

// UptimeIncidentRowsSQL is every incident that reaches the range
// (UptimeIncidentsSQL's), newest first: its env and check, when it started
// (Unix seconds; perhaps before the range), whether it is still open, when
// the next passing probe closed it (0 while open), its seconds to that end (or
// to the end of the range while open), its failed probes and its last error.
func UptimeIncidentRowsSQL() string {
	return uptimeIncidentRowsSQL("")
}

func uptimeCheckPredicate(column, check string) string {
	if check == "" {
		return "1"
	}
	return column + " = " + sqlString(check)
}

func uptimeIncidentRowsSQL(check string) string {
	return uptimeIncidentCTEs() + `
SELECT env, check, toUnixTimestamp(started) AS started_at, toUInt8(ended IS NULL) AS is_open,
       ifNull(toUnixTimestamp(ended), 0) AS ended_at,
       dateDiff('second', started, ifNull(ended, {to:DateTime64(9)})) AS duration_seconds,
       failures AS failed_probes, last_error
FROM incidents
WHERE ` + uptimeCheckPredicate("check", check) + `
ORDER BY started DESC, check, env
LIMIT ` + strconv.Itoa(MaxUptimeIncidents+1)
}

// UptimeCheck is one check over a range, as `forge obs uptime` reports it.
type UptimeCheck struct {
	// Check is the check's name; Env the environment it probes.
	Check string `json:"check"`
	Env   string `json:"env,omitempty"`
	// State is UptimeUp, UptimeDown or UptimeUnknown at the end of the
	// range, or UptimeNoData for a declared check with no probe.
	State string `json:"state"`
	// AvailabilityPct is the share of the range's probes that passed, 0 to
	// 100; absent when the range holds no probe of the check.
	AvailabilityPct *float64 `json:"availability_pct,omitempty"`
	// Probes and Failures count the range's probes and failed probes.
	Probes   uint64 `json:"probes"`
	Failures uint64 `json:"failures"`
	// P50Ms and P95Ms are the probe time's percentiles, in milliseconds;
	// absent when no probe was timed.
	P50Ms *float64 `json:"p50_ms,omitempty"`
	P95Ms *float64 `json:"p95_ms,omitempty"`
	// LastProbeAt is the newest probe, LastResult whether it passed
	// (UptimePass or UptimeFail) and LastStatus its HTTP status ("HTTP 200")
	// or error type ("timeout", "dns", ...). Absent with no probe.
	LastProbeAt *time.Time `json:"last_probe_at,omitempty"`
	LastResult  string     `json:"last_result,omitempty"`
	LastStatus  string     `json:"last_status,omitempty"`
	// IncidentCount is how many incidents reach the range, and
	// DowntimeSeconds their seconds inside it.
	IncidentCount   uint64 `json:"incident_count"`
	DowntimeSeconds int64  `json:"downtime_seconds"`
	// DownSince is when the open incident started; absent while none is.
	DownSince *time.Time `json:"down_since,omitempty"`
	// TLSDaysLeft is the served certificate's days to expiry, negative once
	// it has expired; absent when the check saw no certificate.
	TLSDaysLeft *float64 `json:"tls_days_left,omitempty"`
}

// UptimeIncident is one run of at least UptimeIncidentFailures failed probes
// in a row that reaches the range.
type UptimeIncident struct {
	Check string `json:"check"`
	Env   string `json:"env,omitempty"`
	// StartedAt is the run's first failed probe, perhaps before the range.
	StartedAt time.Time `json:"started_at"`
	// Open is true while no probe has passed since; EndedAt is the passing
	// probe that closed it, absent while open.
	Open    bool       `json:"open"`
	EndedAt *time.Time `json:"ended_at,omitempty"`
	// DurationSeconds runs to EndedAt, or to the end of the range while open.
	DurationSeconds int64 `json:"duration_seconds"`
	// FailedProbes counts the run's failures; LastError is the last one's
	// error type, or its HTTP status.
	FailedProbes uint64 `json:"failed_probes"`
	LastError    string `json:"last_error,omitempty"`
}

// ParseUptimeChecks reads UptimeCheckRowsSQL's rows.
func ParseUptimeChecks(rows Rows) ([]UptimeCheck, error) {
	defer rows.Close()
	var out []UptimeCheck
	for rows.Next() {
		var (
			c                          UptimeCheck
			downSince, lastProbe       uint64
			hasTiming, hasCert, lastUp uint8
			p50, p95, tlsDays          float64
			lastStatus                 string
		)
		if err := rows.Scan(&c.Env, &c.Check, &c.State, &c.Probes, &c.Failures, &c.IncidentCount, &c.DowntimeSeconds,
			&downSince, &hasTiming, &p50, &p95, &hasCert, &tlsDays, &lastProbe, &lastUp, &lastStatus); err != nil {
			return nil, err
		}
		if c.Probes > 0 {
			pct := math.Round(100*float64(c.Probes-c.Failures)/float64(c.Probes)*1000) / 1000
			c.AvailabilityPct = &pct
		}
		if hasTiming != 0 {
			c.P50Ms, c.P95Ms = &p50, &p95
		}
		if hasCert != 0 {
			c.TLSDaysLeft = &tlsDays
		}
		c.DownSince = unixTime(downSince)
		if c.LastProbeAt = unixTime(lastProbe); c.LastProbeAt != nil {
			c.LastResult = UptimeFail
			if lastUp != 0 {
				c.LastResult = UptimePass
			}
			c.LastStatus = uptimeStatus(lastStatus)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ParseUptimeIncidents reads UptimeIncidentRowsSQL's rows.
func ParseUptimeIncidents(rows Rows) ([]UptimeIncident, error) {
	defer rows.Close()
	var out []UptimeIncident
	for rows.Next() {
		var (
			in             UptimeIncident
			started, ended uint64
			open           uint8
		)
		if err := rows.Scan(&in.Env, &in.Check, &started, &open, &ended, &in.DurationSeconds, &in.FailedProbes, &in.LastError); err != nil {
			return nil, err
		}
		if s := unixTime(started); s != nil {
			in.StartedAt = *s
		}
		in.Open = open != 0
		if !in.Open {
			in.EndedAt = unixTime(ended)
		}
		in.LastError = uptimeStatus(in.LastError)
		out = append(out, in)
	}
	return out, rows.Err()
}

// unixTime is a Unix-seconds column as a UTC moment; nil for 0, the
// statements' none.
func unixTime(s uint64) *time.Time {
	if s == 0 {
		return nil
	}
	t := time.Unix(int64(s), 0).UTC()
	return &t
}

// uptimeStatus drops the bare "HTTP " a probe with no status attribute makes.
func uptimeStatus(s string) string {
	s = strings.TrimSpace(s)
	if s == "HTTP" {
		return ""
	}
	return s
}
