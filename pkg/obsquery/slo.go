package obsquery

// SLO budgets from the rpc.server.* metrics (`forge obs slo`).
//
// An SLO (release.ShapeSlo) counts a workload's eligible rpc requests and the
// bad ones among them over rolling windows that end now. These statements
// read the same counters, with the same rules, as the burn-rate alerts forge
// derives (internal/obsdash SloBurnRules): availability counts rpc.server.calls
// and the rpc.server.errors whose error_class is a server fault (never user,
// never canceled); latency counts rpc.server.duration's buckets at or below
// the threshold, a bucket bound itself, so the count is exact. A cumulative
// series is differenced point to point, a counter reset read as a restart from
// 0; a delta series is summed as it is. An initial cumulative snapshot counts
// only if StartTimeUnix establishes that it began inside the queried range.
// Attribute that snapshot to its start, so shorter windows do not inherit a
// pre-window baseline. Never spans: they are sampled.
//
// Every statement is a sql panel with only the scope parameters ({from}, {to},
// {env_ids}, {envs}), so the local ClickStack and the control plane's
// QueryPanel run it unchanged, exactly as `forge obs query --sql` would. The
// windows end at {to}; {from} must reach back past the longest window by at
// least one scrape interval (SloLookback), so a cumulative series has the
// point before the window to difference against.

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/release"
)

// SloLookback is how far before the longest window a statement's {from} must
// reach: a cumulative series' increase over a window is its last point minus
// the one before the window, and metrics are exported once a minute.
const SloLookback = 2 * time.Minute

// sloEnvScope keeps the env's series: by reliant.env.id on Reliant Cloud (the
// gateway stamps it), by deployment.environment.name on a local stack, whose
// rows carry no id.
const sloEnvScope = clientEnvScope

// SloCountsQuery counts one SLO's eligible and bad requests over each of
// Windows, ending at {to}, per service.version (the release that served
// them). Rows: window_seconds, version, total, bad.
type SloCountsQuery struct {
	Slo     release.ShapeSlo
	Windows []time.Duration
}

// SloCount is one row of a SloCountsQuery: the requests of one release over
// one window.
type SloCount struct {
	Window  time.Duration
	Version string
	Total   float64
	Bad     float64
}

// SQL is the statement.
func (q SloCountsQuery) SQL() (string, error) {
	if len(q.Windows) == 0 {
		return "", invalid("an SLO count needs at least one window")
	}
	var secs []string
	for _, w := range q.Windows {
		if w < time.Minute {
			return "", invalid("SLO window %s is shorter than a minute", w)
		}
		secs = append(secs, strconv.FormatInt(int64(w/time.Second), 10))
	}
	counted, err := sloCounted(q.Slo)
	if err != nil {
		return "", err
	}
	return `WITH ` + counted + `
SELECT toFloat64(w) AS window_seconds, version,
       sum(arraySum(arrayFilter((x, t) -> t > subtractSeconds({to:DateTime64(9)}, w), tot, ts))) AS total,
       sum(arraySum(arrayFilter((x, t) -> t > subtractSeconds({to:DateTime64(9)}, w), bad, ts))) AS bad
FROM counted
ARRAY JOIN [` + strings.Join(secs, ", ") + `] AS w
GROUP BY window_seconds, version
ORDER BY window_seconds, version`, nil
}

// ParseSloCounts reads a SloCountsQuery's rows.
func ParseSloCounts(rows Rows) ([]SloCount, error) {
	defer rows.Close()
	var out []SloCount
	for rows.Next() {
		var c SloCount
		var secs float64
		if err := rows.Scan(&secs, &c.Version, &c.Total, &c.Bad); err != nil {
			return nil, err
		}
		c.Window = time.Duration(secs) * time.Second
		out = append(out, c)
	}
	return out, rows.Err()
}

// sloSeriesWhere scopes a metric query to the range, the env, the SLO's
// service and its selected procedures.
func sloSeriesWhere(s release.ShapeSlo) string {
	match := func(ps []string) string {
		var or []string
		for _, p := range ps {
			if prefix, ok := strings.CutSuffix(p, "*"); ok {
				or = append(or, "startsWith(Attributes['procedure'], "+sqlString(prefix)+")")
			} else {
				or = append(or, "Attributes['procedure'] = "+sqlString(p))
			}
		}
		return "(" + strings.Join(or, " OR ") + ")"
	}
	f := `TimeUnix >= {from:DateTime64(9)} AND TimeUnix <= {to:DateTime64(9)}
      AND ` + sloEnvScope + `
      AND ServiceName = ` + sqlString(s.Service)
	if len(s.Procedures) > 0 {
		f += "\n      AND " + match(s.Procedures)
	}
	if len(s.ExcludeProcedures) > 0 {
		f += "\n      AND NOT " + match(s.ExcludeProcedures)
	}
	return f
}

// sloCounted is the CTEs that turn the SLO's series into per-point
// increases: `counted` holds, per series, its release (version), the point
// times (ts) and each point's requests (tot) and bad requests (bad).
func sloCounted(s release.ShapeSlo) (string, error) {
	if strings.TrimSpace(s.Service) == "" {
		return "", invalid("SLO %s has no service", s.Key())
	}
	where := sloSeriesWhere(s)
	switch s.Kind {
	case release.SloKindLatency:
		th := s.Threshold()
		if th <= 0 {
			return "", invalid("SLO %s: latency threshold %q is not a duration", s.Key(), s.LatencyThreshold)
		}
		// A request is good when it landed in a bucket whose upper bound is
		// at most the threshold (a bound itself, so exact).
		return fmt.Sprintf(`series AS (
    SELECT any(ResourceAttributes['service.version']) AS version,
           arraySort(x -> x.1, groupArray((TimeUnix, arrayMap(c -> toFloat64(c), BucketCounts), StartTimeUnix))) AS pts,
           any(ExplicitBounds) AS bounds,
           any(AggregationTemporality) AS temporality
    FROM otel_metrics_histogram
    WHERE MetricName = 'rpc.server.duration'
      AND %s
    GROUP BY ServiceName, ResourceAttributes, Attributes, ExplicitBounds
), steps AS (
    SELECT version,
           arrayMap((p, i) -> if(temporality != 1 AND i = 1, least(p.1, p.3), p.1), pts, arrayEnumerate(pts)) AS ts,
           arrayMap(p -> p.2, pts) AS snaps,
           arrayCount(b -> b <= %s, bounds) AS good_buckets,
           if(temporality = 1, snaps,
              arrayMap((cur, prev) -> arrayMap((c, q) -> if(c < q, c, c - q), cur, prev),
                       snaps, arrayPushFront(arrayPopBack(snaps),
                           if(pts[1].3 > {from:DateTime64(9)} AND pts[1].3 <= pts[1].1, arrayMap(x -> 0., snaps[1]), snaps[1])))) AS incs
    FROM series
), counted AS (
    SELECT version, ts,
           arrayMap(x -> arraySum(x), incs) AS tot,
           arrayMap(x -> arraySum(x) - arraySum(arraySlice(x, 1, good_buckets)), incs) AS bad
    FROM steps
)`, where, strconv.FormatFloat(th.Seconds()+1e-9, 'f', -1, 64)), nil
	case release.SloKindAvailability:
		// A request is bad when it failed with a server fault: the errors
		// ServiceErrorRateHigh counts (not user, not canceled).
		return fmt.Sprintf(`series AS (
    SELECT MetricName = 'rpc.server.errors' AS is_bad,
           any(ResourceAttributes['service.version']) AS version,
           arraySort(x -> x.1, groupArray((TimeUnix, Value, StartTimeUnix))) AS pts,
           any(AggregationTemporality) AS temporality
    FROM otel_metrics_sum
    WHERE MetricName IN ('rpc.server.calls', 'rpc.server.errors')
      AND (MetricName = 'rpc.server.calls' OR Attributes['error_class'] NOT IN ('user', 'canceled'))
      AND %s
    GROUP BY ServiceName, ResourceAttributes, Attributes, MetricName
), steps AS (
    SELECT is_bad, version,
           arrayMap((p, i) -> if(temporality != 1 AND i = 1, least(p.1, p.3), p.1), pts, arrayEnumerate(pts)) AS ts,
           arrayMap(p -> p.2, pts) AS vs,
           if(temporality = 1, vs, arrayMap((v, d, i) -> if(d < 0 OR (i = 1 AND pts[1].3 > {from:DateTime64(9)} AND pts[1].3 <= pts[1].1), v, d), vs, arrayDifference(vs), arrayEnumerate(vs))) AS inc
    FROM series
), counted AS (
    SELECT version, ts,
           if(is_bad, arrayMap(x -> 0., inc), inc) AS tot,
           if(is_bad, inc, arrayMap(x -> 0., inc)) AS bad
    FROM steps
)`, where), nil
	default:
		return "", invalid("SLO %s: kind %q (expected %s or %s)", s.Key(), s.Kind, release.SloKindAvailability, release.SloKindLatency)
	}
}

// SloObservedQuery reads what every rpc of the env achieved over the range
// ({from} to {to}), the evidence `forge obs slo suggest` proposes targets
// from. Services narrows to those service.names (empty: all).
//
// AvailabilitySQL's rows: service, procedure, total, bad (server faults, as
// an availability SLO counts them). LatencySQL's rows: service, procedure,
// bound (seconds), total, good (requests at or below the bound), one per
// bucket bound of rpc.server.duration.
type SloObservedQuery struct {
	Services []string
}

// SloObservedLimit caps the rpcs a SloObservedQuery reads, the busiest first.
const SloObservedLimit = 500

func (q SloObservedQuery) where() string {
	w := `TimeUnix >= {from:DateTime64(9)} AND TimeUnix <= {to:DateTime64(9)}
      AND ` + sloEnvScope
	if len(q.Services) > 0 {
		svcs := slices.Clone(q.Services)
		slices.Sort(svcs)
		w += "\n      AND ServiceName IN " + sqlStrings(svcs)
	}
	return w
}

// AvailabilitySQL is the per-rpc availability statement.
func (q SloObservedQuery) AvailabilitySQL() string {
	return `WITH series AS (
    SELECT ServiceName AS service, Attributes['procedure'] AS procedure,
           MetricName = 'rpc.server.errors' AS is_bad,
           arraySort(x -> x.1, groupArray((TimeUnix, Value, StartTimeUnix))) AS pts,
           any(AggregationTemporality) AS temporality
    FROM otel_metrics_sum
    WHERE MetricName IN ('rpc.server.calls', 'rpc.server.errors')
      AND (MetricName = 'rpc.server.calls' OR Attributes['error_class'] NOT IN ('user', 'canceled'))
      AND Attributes['procedure'] != ''
      AND ` + q.where() + `
    GROUP BY ServiceName, ResourceAttributes, Attributes, MetricName
), steps AS (
    SELECT service, procedure, is_bad,
           arrayMap(p -> p.2, pts) AS vs,
           if(temporality = 1, vs, arrayMap((v, d, i) -> if(d < 0 OR (i = 1 AND pts[1].3 > {from:DateTime64(9)} AND pts[1].3 <= pts[1].1), v, d), vs, arrayDifference(vs), arrayEnumerate(vs))) AS inc
    FROM series
)
SELECT service, procedure,
       sumIf(arraySum(inc), NOT is_bad) AS total,
       sumIf(arraySum(inc), is_bad) AS bad
FROM steps
GROUP BY service, procedure
ORDER BY total DESC, service, procedure
LIMIT ` + strconv.Itoa(SloObservedLimit)
}

// LatencySQL is the per-rpc latency statement.
func (q SloObservedQuery) LatencySQL() string {
	return `WITH series AS (
    SELECT ServiceName AS service, Attributes['procedure'] AS procedure,
           arraySort(x -> x.1, groupArray((TimeUnix, arrayMap(c -> toFloat64(c), BucketCounts), StartTimeUnix))) AS pts,
           any(ExplicitBounds) AS bounds,
           any(AggregationTemporality) AS temporality
    FROM otel_metrics_histogram
    WHERE MetricName = 'rpc.server.duration'
      AND Attributes['procedure'] != ''
      AND ` + q.where() + `
    GROUP BY ServiceName, ResourceAttributes, Attributes, ExplicitBounds
), steps AS (
    SELECT service, procedure, bounds,
           arrayMap(p -> p.2, pts) AS snaps,
           if(temporality = 1, snaps,
              arrayMap((cur, prev) -> arrayMap((c, q) -> if(c < q, c, c - q), cur, prev),
                       snaps, arrayPushFront(arrayPopBack(snaps),
                           if(pts[1].3 > {from:DateTime64(9)} AND pts[1].3 <= pts[1].1, arrayMap(x -> 0., snaps[1]), snaps[1])))) AS incs
    FROM series
), per AS (
    SELECT service, procedure, bounds, sumForEach(arrayReduce('sumForEach', incs)) AS buckets
    FROM steps
    GROUP BY service, procedure, bounds
), busiest AS (
    SELECT service, procedure FROM per
    GROUP BY service, procedure
    ORDER BY sum(arraySum(buckets)) DESC, service, procedure
    LIMIT ` + strconv.Itoa(SloObservedLimit) + `
)
SELECT service, procedure, bound, total, good
FROM (
    SELECT service, procedure, b AS bound, arraySum(buckets) AS total, arraySum(arraySlice(buckets, 1, i)) AS good
    FROM per
    ARRAY JOIN bounds AS b, arrayEnumerate(bounds) AS i
    WHERE (service, procedure) IN (SELECT service, procedure FROM busiest)
)
ORDER BY service, procedure, bound`
}

// SloObservedRPC is one rpc's availability over the range.
type SloObservedRPC struct {
	Service, Procedure string
	Total, Bad         float64
}

// SloObservedBucket is one rpc's requests at or below one bucket bound.
type SloObservedBucket struct {
	Service, Procedure string
	Bound              float64
	Total, Good        float64
}

// ParseSloObservedAvailability reads AvailabilitySQL's rows.
func ParseSloObservedAvailability(rows Rows) ([]SloObservedRPC, error) {
	defer rows.Close()
	var out []SloObservedRPC
	for rows.Next() {
		var r SloObservedRPC
		if err := rows.Scan(&r.Service, &r.Procedure, &r.Total, &r.Bad); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ParseSloObservedLatency reads LatencySQL's rows.
func ParseSloObservedLatency(rows Rows) ([]SloObservedBucket, error) {
	defer rows.Close()
	var out []SloObservedBucket
	for rows.Next() {
		var r SloObservedBucket
		if err := rows.Scan(&r.Service, &r.Procedure, &r.Bound, &r.Total, &r.Good); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
