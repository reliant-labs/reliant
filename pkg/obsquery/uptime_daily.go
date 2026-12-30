package obsquery

import (
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/release"
)

// An uptime check's availability per UTC day, beyond the metrics retention.
//
// otel_metrics_gauge keeps the prober's samples 30 days on hosting, so a
// longer history (a status page's 90 bars) reads uptimeRollupTable, a daily
// rollup in the tenant's schema filled at ingest from release.UptimeMetricUp
// and kept as long as the query rollups (395 days):
//
//	uptime_check_1d (EnvId, Check, Day Date in UTC, Probes, Passed,
//	                 MaintenanceProbes, MaintenancePassed, FirstFailure, LastFailure,
//	                 FirstIngestedAt)
//
// Its counts are plain numbers summed on merge (UInt64, or
// SimpleAggregateFunction(sum, UInt64)), never aggregate states, and a day of
// one check may still be several unmerged rows, so every read sums them.
// FirstIngestedAt is the ingest clock's moment the view wrote the row, kept
// at its minimum on merge.
//
// Each day comes from exactly one source, never the sum of both:
//
//   - the rollup, for the days from the first one it holds whole through the
//     day before the one holding {to};
//   - the raw samples, for every other day: the day holding {to} (the current
//     day, read up to {to}) and the days before the rollup's first whole day,
//     which the raw table holds while they are inside its retention.
//
// The rollup's first whole day is not derived from the rollup itself: the
// day its migration ran is partial (the view fills only what arrives after
// it), and a sample timestamped before that day but delivered after it lands
// on an even earlier day, so "the day after the oldest row" can be partial
// too. The caller passes the moment the rollup began filling by the ingest
// clock (UptimeRollupSinceSQL reads it), and UptimeRollupFirstWholeDay turns
// it into the first whole day; the same read tells it to run
// UptimeDailyRawSQL instead while the rollup holds nothing.
//
// The definitions are the Uptime dashboard's (uptime.go): a probe passed when
// uptime.check.up is at least 1, and an environment's checks are keyed by its
// reliant.env.id, so two environments' checks of one name never mix. A probe
// made inside a maintenance window carries uptime.maintenance = "true" (the
// attribute release.UptimeAttrMaintenance names once forge#3892 lands; read
// here by its value until then). Counts add across checks and days, and a
// caller computes availability as (Passed - MaintenancePassed) /
// (Probes - MaintenanceProbes) (UptimeDay.Availability).

// uptimeRollupTable is the tenant schema's daily uptime rollup.
const uptimeRollupTable = "uptime_check_1d"

// uptimeMaintenanceProbe is true for a sample made inside a maintenance
// window.
const uptimeMaintenanceProbe = "Attributes['uptime.maintenance'] = 'true'"

// uptimeRollupEnvScope is uptimeEnvScope over the rollup's EnvId column.
const uptimeRollupEnvScope = "(empty({env_ids:Array(String)}) OR has({env_ids:Array(String)}, EnvId))"

// UptimeDailyColumns are UptimeDailySQL's and UptimeDailyRawSQL's columns, in
// order.
var UptimeDailyColumns = []string{
	"env_id", "check", "day", "probes", "passed", "maintenance_probes", "maintenance_passed",
}

// UptimeRollupFirstWholeDay is the first UTC day the uptime rollup holds
// whole, given when it began filling (the moment the tenant's schema gained
// it): the next UTC day, or that day itself when the rollup began at its
// midnight. The zero time means the rollup has held every day there was.
func UptimeRollupFirstWholeDay(rollupSince time.Time) time.Time {
	if rollupSince.IsZero() {
		return time.Unix(0, 0).UTC()
	}
	t := rollupSince.UTC()
	day := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	if day.Before(t) {
		day = day.AddDate(0, 0, 1)
	}
	if day.Before(time.Unix(0, 0)) {
		return time.Unix(0, 0).UTC()
	}
	return day
}

// UptimeRollupSinceSQL is one row: since_ms, when the tenant's uptime rollup
// began filling by the ingest clock (Unix milliseconds; 0 while it holds no
// row), the rollupSince UptimeDailySQL takes. It is the oldest FirstIngestedAt
// over the whole table, every environment's: the view stamps each row it
// writes with the moment it wrote it, not the sample's time, so a late sample
// cannot move it before the migration. It takes no parameter. A tenant whose
// rollup holds no row yet reads UptimeDailyRawSQL.
func UptimeRollupSinceSQL() string {
	return `SELECT if(count() = 0, toInt64(0), toUnixTimestamp64Milli(min(FirstIngestedAt))) AS since_ms
FROM ` + uptimeRollupTable
}

// ParseUptimeRollupSince reads UptimeRollupSinceSQL's row: ok is false when
// the rollup holds no row yet.
func ParseUptimeRollupSince(rows Rows) (since time.Time, ok bool, err error) {
	defer rows.Close()
	var ms int64
	if rows.Next() {
		if err := rows.Scan(&ms); err != nil {
			return time.Time{}, false, err
		}
	}
	if err := rows.Err(); err != nil || ms <= 0 {
		return time.Time{}, false, err
	}
	return time.UnixMilli(ms).UTC(), true, nil
}

// UptimeDailySQL is one row per check in scope and UTC day with probes,
// reading the rollup where it holds the day whole and the raw samples
// otherwise (each day from one source). rollupSince is when the tenant's
// rollup began filling (UptimeRollupSinceSQL): never earlier (a later moment
// is safe: it only reads more days from the raw samples), the zero time when
// the rollup existed before any sample was written. A tenant whose schema
// has no rollup yet, or whose rollup holds no row, runs UptimeDailyRawSQL
// instead.
//
// The parameters are the Uptime dashboard's ({from}, {to}, {env_ids}): the
// days are {from}'s UTC day through the one holding the instant before {to},
// each read whole except the one holding {to}, read up to {to}. Columns
// (UptimeDailyColumns): env_id (reliant.env.id), check, day (its UTC
// midnight, Unix seconds), probes, passed, maintenance_probes and
// maintenance_passed (the probes, and the passing probes, made inside a
// maintenance window). A day with no probe of a check has no row. Ordered by
// env_id, check and day; uncapped: one row per check per day.
func UptimeDailySQL(rollupSince time.Time) string {
	first := UptimeRollupFirstWholeDay(rollupSince).Format("2006-01-02")
	return fmt.Sprintf(`WITH rollup AS (
  SELECT EnvId AS env_id, Check AS check, Day AS utc_day,
         toUInt64(sum(Probes)) AS probes, toUInt64(sum(Passed)) AS passed,
         toUInt64(sum(MaintenanceProbes)) AS maintenance_probes, toUInt64(sum(MaintenancePassed)) AS maintenance_passed
  FROM %[1]s
  WHERE Day >= greatest(toDate({from:DateTime64(9)}, 'UTC'), toDate('%[2]s'))
    AND Day < toDate({to:DateTime64(9)}, 'UTC')
    AND %[3]s AND Check != ''
  GROUP BY env_id, check, utc_day),
%[4]s
SELECT env_id, check, toUInt64(toUnixTimestamp(toDateTime(utc_day, 'UTC'))) AS day, probes, passed,
       maintenance_probes, maintenance_passed
FROM (SELECT * FROM rollup UNION ALL SELECT * FROM raw)
WHERE probes > 0
ORDER BY env_id, check, day`,
		uptimeRollupTable, first, uptimeRollupEnvScope,
		uptimeDailyRaw(fmt.Sprintf(`
    AND (TimeUnix < toDateTime('%s', 'UTC') OR TimeUnix >= toStartOfDay({to:DateTime64(9)}, 'UTC'))`, first)))
}

// UptimeDailyRawSQL is UptimeDailySQL over the raw samples alone, for a
// tenant whose schema has no rollup yet: the same parameters, columns and
// order, holding only the days the metrics retention still keeps.
func UptimeDailyRawSQL() string {
	return "WITH " + uptimeDailyRaw("") + `
SELECT env_id, check, toUInt64(toUnixTimestamp(toDateTime(utc_day, 'UTC'))) AS day, probes, passed,
       maintenance_probes, maintenance_passed
FROM raw
ORDER BY env_id, check, day`
}

// uptimeDailyRaw is the raw CTE: each check's probes per UTC day from
// {from}'s UTC midnight up to {to}, restricted further by and.
func uptimeDailyRaw(and string) string {
	return fmt.Sprintf(`raw AS (
  SELECT ResourceAttributes['reliant.env.id'] AS env_id, Attributes['%[1]s'] AS check, toDate(TimeUnix, 'UTC') AS utc_day,
         toUInt64(count()) AS probes, toUInt64(countIf(Value >= 1)) AS passed,
         toUInt64(countIf(%[2]s)) AS maintenance_probes,
         toUInt64(countIf(%[2]s AND Value >= 1)) AS maintenance_passed
  FROM otel_metrics_gauge
  WHERE MetricName = '%[3]s'
    AND TimeUnix >= toStartOfDay({from:DateTime64(9)}, 'UTC') AND TimeUnix < {to:DateTime64(9)}%[4]s
    AND %[5]s AND Attributes['%[1]s'] != ''
  GROUP BY env_id, check, utc_day)`,
		release.UptimeAttrCheck, uptimeMaintenanceProbe, release.UptimeMetricUp, and, uptimeEnvScope)
}

// UptimeDay is one check's probes on one UTC day.
type UptimeDay struct {
	// EnvID is the check's environment (reliant.env.id); Check its name.
	EnvID string `json:"env_id"`
	Check string `json:"check"`
	// Day is the day's UTC midnight.
	Day time.Time `json:"day"`
	// Probes and Passed count the day's probes and passing probes;
	// MaintenanceProbes and MaintenancePassed those of them made inside a
	// maintenance window.
	Probes            uint64 `json:"probes"`
	Passed            uint64 `json:"passed"`
	MaintenanceProbes uint64 `json:"maintenance_probes"`
	MaintenancePassed uint64 `json:"maintenance_passed"`
}

// Availability is the share of the day's probes outside maintenance that
// passed, 0 to 1; ok is false when every probe was inside maintenance.
func (d UptimeDay) Availability() (availability float64, ok bool) {
	if d.Probes <= d.MaintenanceProbes {
		return 0, false
	}
	return float64(d.Passed-d.MaintenancePassed) / float64(d.Probes-d.MaintenanceProbes), true
}

// ParseUptimeDaily reads UptimeDailySQL's or UptimeDailyRawSQL's rows.
func ParseUptimeDaily(rows Rows) ([]UptimeDay, error) {
	defer rows.Close()
	var out []UptimeDay
	for rows.Next() {
		var (
			d   UptimeDay
			day uint64
		)
		if err := rows.Scan(&d.EnvID, &d.Check, &day, &d.Probes, &d.Passed, &d.MaintenanceProbes, &d.MaintenancePassed); err != nil {
			return nil, err
		}
		d.Day = time.Unix(int64(day), 0).UTC()
		out = append(out, d)
	}
	return out, rows.Err()
}
